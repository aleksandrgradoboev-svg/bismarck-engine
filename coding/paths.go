package coding

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/pathspell"
)

// normalizePath is pi's normalizePath (utils/paths.ts) with its defaults: a
// Git Bash, MSYS, Cygwin or WSL drive path as a Windows one (on Windows), "~"
// and "~/..." under the home directory, a file:// URL as its path, and
// anything else as written: a leading "@" and Unicode spaces are part of a
// name (upstream 7d0211f5, d5d8eb72). It fails only for a malformed URL.
func normalizePath(input string) (string, error) {
	normalized := input
	if runtime.GOOS == "windows" {
		normalized = normalizeWindowsShellPath(normalized)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if normalized == "~" {
			return home, nil
		}
		if strings.HasPrefix(normalized, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(normalized, `~\`)) {
			return filepath.Join(home, normalized[2:]), nil
		}
	}
	if pathspell.IsFileURL(normalized) {
		return pathspell.FileURLPath(normalized)
	}
	return normalized, nil
}

// normalizeWindowsShellPath turns /c/dir, /mnt/c/dir and /cygdrive/c/dir into
// C:\dir, which is what a model that works in Git Bash or WSL types (upstream
// 9524d3a5).
func normalizeWindowsShellPath(path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Contains(path, `\`) {
		return path
	}
	rest := path[1:]
	for _, mount := range []string{"mnt/", "cygdrive/"} {
		if len(rest) > len(mount) && strings.EqualFold(rest[:len(mount)], mount) {
			rest = rest[len(mount):]
			break
		}
	}
	drive, suffix, _ := strings.Cut(rest, "/")
	if len(drive) != 1 || drive[0]|0x20 < 'a' || drive[0]|0x20 > 'z' {
		return path
	}
	return strings.ToUpper(drive) + `:\` + strings.ReplaceAll(suffix, "/", `\`)
}

// resolveToCwd is path placed in cwd as written: what write creates (pi
// resolveToCwd).
func resolveToCwd(path, cwd string) (string, error) {
	normalized, err := normalizePath(path)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(normalized) {
		return filepath.Clean(normalized), nil
	}
	if runtime.GOOS == "windows" && normalized != "" && os.IsPathSeparator(normalized[0]) {
		// Rooted without a drive: on the current drive, as Node resolves it.
		return filepath.Abs(normalized)
	}
	base, err := normalizePath(cwd)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, normalized), nil
}

// pathCandidate is one spelling of a path a tool was given, and where it
// places.
type pathCandidate struct {
	// spelling is relative or absolute as given: the path as written, or one
	// varied from it.
	spelling     string
	absolutePath string
}

// readCandidates is where a path given to a tool that needs an existing entry
// may name one, in the order tried: the path as written, then its variants,
// then the path with its Unicode spaces as plain ones and that path's
// variants (pi readCandidates). Only the given spelling is varied, never the
// cwd or home folder it is placed in. Deduplicated by place; never empty.
func readCandidates(path, cwd string) ([]pathCandidate, error) {
	var spellings []string
	if pathspell.IsFileURL(path) {
		// Placing a malformed URL reports what is wrong with it.
		forms, _ := pathspell.URLForms(path)
		spellings = append([]string{path}, forms...)
	} else {
		spellings = pathspell.Forms(path)
	}
	seen := make(map[string]bool, len(spellings))
	var candidates []pathCandidate
	for _, spelling := range spellings {
		absolute, err := resolveToCwd(spelling, cwd)
		if err != nil {
			return nil, err
		}
		if !seen[absolute] {
			seen[absolute] = true
			candidates = append(candidates, pathCandidate{spelling: spelling, absolutePath: absolute})
		}
	}
	return candidates, nil
}

// pathProbe asks whether a place names an entry: its answer and true if so;
// false, or an error that isAbsence knows, if it names nothing. Any other
// error ends the lookup.
type pathProbe[T any] func(absolutePath string) (answer T, found bool, err error)

type lookupKind int

const (
	// lookupUnchecked is a path with one spelling, which nothing was asked
	// about: the tool's own check answers.
	lookupUnchecked lookupKind = iota
	lookupFound
	// lookupMissing is a path none of whose spellings names an entry.
	lookupMissing
	// lookupFailed is a probe that failed otherwise than by absence.
	lookupFailed
)

// pathLookup is what findExisting found. The candidate is the path as written
// for lookupUnchecked and lookupMissing, the spelling found or the one whose
// probe failed otherwise.
type pathLookup[T any] struct {
	kind      lookupKind
	candidate pathCandidate
	// answer is the probe's, for lookupFound.
	answer T
	// err is the failure, or for lookupMissing the first absence a probe
	// reported as an error, if one did.
	err error
}

// findExisting is the first of candidates that probe says names an entry,
// asked one at a time in order (pi findExisting). It fails only when ctx
// ends, which it looks at before and after every probe.
func findExisting[T any](ctx context.Context, candidates []pathCandidate, probe pathProbe[T]) (pathLookup[T], error) {
	lookup := pathLookup[T]{candidate: candidates[0]}
	if len(candidates) == 1 {
		return lookup, nil
	}
	lookup.kind = lookupMissing
	for _, candidate := range candidates {
		if err := throwIfAborted(ctx); err != nil {
			return pathLookup[T]{}, err
		}
		answer, found, err := probe(candidate.absolutePath)
		if aborted := throwIfAborted(ctx); aborted != nil {
			return pathLookup[T]{}, aborted
		}
		switch {
		case err != nil && !isAbsence(err):
			return pathLookup[T]{kind: lookupFailed, candidate: candidate, err: err}, nil
		case err != nil:
			if lookup.err == nil {
				lookup.err = err
			}
		case found:
			return pathLookup[T]{kind: lookupFound, candidate: candidate, answer: answer}, nil
		}
	}
	return lookup, nil
}

// isAbsence reports whether err says that a path names nothing: Node's
// ENOENT, which on Windows is also what a path that cannot be a name gives.
// ENOTDIR is not: a file where a folder was expected is an entry, and the
// lookup stops there.
func isAbsence(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var errno syscall.Errno
	if runtime.GOOS != "windows" || !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case 15, 123, 161, 267: // ERROR_INVALID_DRIVE, _INVALID_NAME, _BAD_PATHNAME, _DIRECTORY
		return true
	}
	return false
}

// localEntry is a probe of the local file system by lstat, so a folder or a
// dangling link named as written wins over another spelling and the tool then
// reports why it can't use it. Its answer is false: the tool's own check is
// still due.
func localEntry(absolutePath string) (checked, found bool, err error) {
	_, err = os.Lstat(absolutePath)
	return false, err == nil, err
}

// findPath is findExisting for ls and find: by lstat, or through the exists
// check of custom operations. checked says that exists has answered for the
// candidate. The error is the one the tool reports.
func findPath(ctx context.Context, path, cwd string, exists func(context.Context, string) (bool, error), custom bool) (absolutePath string, checked bool, err error) {
	candidates, err := readCandidates(path, cwd)
	if err != nil {
		return "", false, err
	}
	probe := pathProbe[bool](localEntry)
	if custom {
		probe = func(p string) (bool, bool, error) {
			found, err := exists(ctx, p)
			return true, found, err
		}
	}
	lookup, err := findExisting(ctx, candidates, probe)
	if err != nil {
		return "", false, err
	}
	switch lookup.kind {
	case lookupFailed:
		return "", false, lookupFailure(lookup.candidate, lookup.err)
	case lookupMissing:
		return "", false, pathNotFound(lookup.candidate)
	}
	return lookup.candidate.absolutePath, lookup.answer, nil
}

func pathNotFound(candidate pathCandidate) error {
	return fmt.Errorf("Path not found: %s", candidate.absolutePath)
}

// lookupFailure is the error a tool reports when asking about candidate
// failed for another reason than its absence.
func lookupFailure(candidate pathCandidate, err error) error {
	return fmt.Errorf("Could not check %s: %w", candidate.absolutePath, err)
}

// findFile is the file read and edit work on: the first of candidates that
// names an entry, asked of the local file system by lstat or of custom
// operations through access, then checked with access unless that was the
// probe (pi findFile). accessErr is what failed, on the returned candidate:
// the path as written when no spelling names an entry. err is set only when
// ctx ended. A nil access checks nothing and takes the path as written.
func findFile(ctx context.Context, candidates []pathCandidate, access func(context.Context, string) error, custom bool) (file pathCandidate, accessErr, err error) {
	if err := throwIfAborted(ctx); err != nil {
		return pathCandidate{}, nil, err
	}
	if access == nil {
		return candidates[0], nil, nil
	}
	probe := pathProbe[bool](localEntry)
	if custom {
		probe = func(p string) (bool, bool, error) {
			err := access(ctx, p)
			return true, err == nil, err
		}
	}
	lookup, err := findExisting(ctx, candidates, probe)
	if err != nil {
		return pathCandidate{}, nil, err
	}
	if lookup.kind == lookupFailed || lookup.kind == lookupMissing {
		return lookup.candidate, lookup.err, nil
	}
	if lookup.kind == lookupFound && lookup.answer {
		return lookup.candidate, nil, nil
	}
	accessErr = access(ctx, lookup.candidate.absolutePath)
	if err := throwIfAborted(ctx); err != nil {
		return pathCandidate{}, nil, err
	}
	return lookup.candidate, accessErr, nil
}

// findSearchRoot is the first of candidates that names an entry, and whether
// it is a folder: grep's lookup. Custom isDirectory answers for each spelling
// and fails with an absence for a path that names nothing; locally the entry
// is found by lstat and then asked.
func findSearchRoot(ctx context.Context, candidates []pathCandidate, isDirectory func(context.Context, string) (bool, error), custom bool) (root string, isDir bool, err error) {
	type answer struct{ checked, isDir bool }
	lookup, err := findExisting(ctx, candidates, func(p string) (answer, bool, error) {
		if !custom {
			_, found, err := localEntry(p)
			return answer{}, found, err
		}
		isDir, err := isDirectory(ctx, p)
		return answer{checked: true, isDir: isDir}, err == nil, err
	})
	if err != nil {
		return "", false, err
	}
	switch lookup.kind {
	case lookupFailed:
		return "", false, lookupFailure(lookup.candidate, lookup.err)
	case lookupMissing:
		return "", false, pathNotFound(lookup.candidate)
	}
	root = lookup.candidate.absolutePath
	if lookup.answer.checked {
		return root, lookup.answer.isDir, nil
	}
	if err := throwIfAborted(ctx); err != nil {
		return "", false, err
	}
	isDir, err = isDirectory(ctx, root)
	if aborted := throwIfAborted(ctx); aborted != nil {
		return "", false, aborted
	}
	switch {
	case err == nil:
		return root, isDir, nil
	case isAbsence(err):
		return "", false, pathNotFound(lookup.candidate)
	}
	return "", false, lookupFailure(lookup.candidate, err)
}
