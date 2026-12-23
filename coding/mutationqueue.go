package coding

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/realpath"
)

// mutationQueues holds the tail of the mutation chain of each file, keyed by
// its real path: a channel closed when the last mutation to join the chain
// has finished. An entry is deleted once drained. Port of pi's
// file-mutation-queue.ts.
var (
	// registrationMu is held while a mutation finds its keys and joins their
	// chains, so mutations join in the order they were requested.
	registrationMu sync.Mutex
	mutationMu     sync.Mutex
	mutationQueues = map[string]chan struct{}{}
)

// isMissingPathError mirrors pi's isMissingPathError (ENOENT or ENOTDIR).
func isMissingPathError(err error) bool {
	return isAbsence(err) || errors.Is(err, syscall.ENOTDIR)
}

// mutationQueueKey is the real path, so two paths to one file share a queue,
// or the absolute path of a file that does not exist yet. Any other error of
// finding the real path is returned.
func mutationQueueKey(path string) (string, error) {
	abs := absolutePath(path)
	real, err := realpath.Of(abs)
	if err == nil {
		return pathComparisonKey(real), nil
	}
	if isMissingPathError(err) {
		return pathComparisonKey(abs), nil
	}
	return "", err
}

func absolutePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}

// pathComparisonKey folds case on Windows, where a.txt and A.txt are one
// file; one that does not exist yet has no real path to tell (pi
// getPathComparisonKey, upstream ef78485a).
func pathComparisonKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// withFileMutationQueue runs fn after every mutation of path requested before
// it. Mutations of different files run in parallel.
func withFileMutationQueue[T any](path string, fn func() (T, error)) (T, error) {
	return withFileMutationQueues([]string{path}, fn)
}

// withFileMutationQueues runs fn after every mutation of any of paths
// requested before it, for a tool that picks its file among a path's
// spellings (readCandidates) inside fn (upstream 93529941). The first is the
// path as written; the others are places the lookup may pick, and one that
// does not resolve (a link loop, a name too long) is queued by its lexical
// place, so it never fails the mutation. Mutations that share none of the
// files run in parallel.
func withFileMutationQueues[T any](paths []string, fn func() (T, error)) (T, error) {
	previous, release, err := joinMutationQueues(paths)
	if err != nil {
		var zero T
		return zero, err
	}
	defer release()
	for _, done := range previous {
		<-done
	}
	return fn()
}

// joinMutationQueues puts one mutation at the end of the queue of each path.
// It returns what to wait for, and the function that lets the next ones run.
func joinMutationQueues(paths []string) (previous []chan struct{}, release func(), err error) {
	registrationMu.Lock()
	defer registrationMu.Unlock()
	var keys []string
	for i, path := range paths {
		key, err := mutationQueueKey(path)
		if err != nil {
			if i == 0 {
				return nil, nil, err
			}
			key = pathComparisonKey(absolutePath(path))
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}

	done := make(chan struct{})
	mutationMu.Lock()
	defer mutationMu.Unlock()
	for _, key := range keys {
		if tail := mutationQueues[key]; tail != nil {
			previous = append(previous, tail)
		}
		mutationQueues[key] = done
	}
	return previous, func() {
		mutationMu.Lock()
		defer mutationMu.Unlock()
		for _, key := range keys {
			if mutationQueues[key] == done {
				delete(mutationQueues, key)
			}
		}
		close(done)
	}, nil
}
