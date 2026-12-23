package coding

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// grepSearch is one grep call: the lines ripgrep would send pi's grep tool
// (matches, and the lines around them), and how the tool keeps them.
type grepSearch struct {
	re       *regexp.Regexp
	context  int
	limit    int
	readFile func(ctx context.Context, absolutePath string) ([]byte, error)

	lines          []string
	matchCount     int
	linesTruncated bool
	// matchLimitReached says that the limit cut results off, which only a
	// match past the last allowed one proves (upstream 8da141c2).
	matchLimitReached bool
	// limitHit is set at the last allowed match. Its trailing context, in
	// lastFile up to line trailingEnd, is still shown.
	limitHit    bool
	lastFile    string
	trailingEnd int
	done        bool
}

// line takes the next line of file, 1-based: a match, or a line within the
// context of one.
func (s *grepSearch) line(file string, number int, text string, isMatch bool) {
	if !s.limitHit {
		s.push(file, number, text, isMatch)
		if isMatch {
			s.matchCount++
			if s.matchCount >= s.limit {
				s.limitHit = true
				s.lastFile = file
				s.trailingEnd = number + s.context
			}
		}
		return
	}
	inWindow := file == s.lastFile && number <= s.trailingEnd
	if inWindow {
		// A match inside the last match's trailing context is shown as context.
		s.push(file, number, text, false)
	}
	if isMatch {
		s.matchLimitReached = true
	}
	if s.matchLimitReached && !(inWindow && number < s.trailingEnd) {
		s.done = true
	}
}

func (s *grepSearch) push(file string, number int, text string, isMatch bool) {
	shown, truncated := TruncateLine(jstext.DecodeUTF8([]byte(text)), 0)
	s.linesTruncated = s.linesTruncated || truncated
	// Match line: "path:N: text". Context line: "path-N- text".
	format := "%s-%d- %s"
	if isMatch {
		format = "%s:%d: %s"
	}
	s.lines = append(s.lines, fmt.Sprintf(format, file, number, shown))
}

// file searches one file, shown as name. skipBinary mirrors rg's NUL sniff (a
// NUL byte in the first 8KB marks the file binary), which applies only during
// directory traversal: a file given explicitly is always searched.
func (s *grepSearch) file(ctx context.Context, path, name string, skipBinary bool) {
	data, err := s.readFile(ctx, path)
	if err != nil {
		return
	}
	data = decodeBOM(data)
	if skipBinary && bytes.IndexByte(data[:min(len(data), 8*1024)], 0) != -1 {
		return
	}
	// Lines end at LF only, as ripgrep counts them, and a CR before it is part
	// of the terminator. A lone CR stays in its line, as in the read tool, so
	// the text can be copied into edit.
	lines := strings.Split(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	// Overlapping contexts are merged: a line is shown once.
	sent, contextEnd := 0, 0
	for i, line := range lines {
		if s.done {
			return
		}
		switch {
		case s.re.MatchString(line):
			for j := max(sent, i-s.context); j < i; j++ {
				s.line(name, j+1, lines[j], false)
			}
			s.line(name, i+1, line, true)
			sent, contextEnd = i+1, i+s.context
		case i <= contextEnd && sent == i && sent > 0:
			s.line(name, i+1, line, false)
			sent = i + 1
		}
	}
}

// decodeBOM is the text of a file as ripgrep searches it: a file that starts
// with a UTF-16 byte-order mark is transcoded, and a UTF-8 mark is dropped.
func decodeBOM(data []byte) []byte {
	var bigEndian bool
	switch {
	case bytes.HasPrefix(data, []byte("\xef\xbb\xbf")):
		return data[3:]
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		bigEndian = true
	default:
		return data
	}
	units := make([]uint16, 0, len(data)/2)
	for i := 2; i+1 < len(data); i += 2 {
		low, high := data[i], data[i+1]
		if bigEndian {
			low, high = high, low
		}
		units = append(units, uint16(low)|uint16(high)<<8)
	}
	if len(data)%2 == 1 {
		units = append(units, 0xFFFD)
	}
	return []byte(string(utf16.Decode(units)))
}

// searchable says whether the walk reads an entry of this type. rg follows no
// links, and a pipe would block the read. An irregular file is read: on
// Windows that is any file with a reparse point Go does not know, such as one
// of a container image layer (a junction is one too, and its read fails).
func searchable(mode fs.FileMode) bool {
	return mode.Type()&^fs.ModeIrregular == 0
}

// dir searches the files under root that glob ("" for all) and the ignore
// files let through.
func (s *grepSearch) dir(ctx context.Context, root, glob string) error {
	filter := newRgGlob(glob)
	// rg semantics: gitignore applies only inside a git repository, and a
	// nested one starts afresh. A glob that includes a file overrides both.
	ig := newIgnoreStack(root, true, true)
	return filepath.WalkDir(walkRoot(root), func(p string, d os.DirEntry, walkErr error) error {
		if err := throwIfAborted(ctx); err != nil {
			return err
		}
		if s.done {
			return filepath.SkipAll
		}
		if walkErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			return nil
		}
		decision := filter(rel, d.IsDir())
		if decision == globExcludes || (decision == globSilent && ig.ignored(rel, d.IsDir())) || d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !searchable(d.Type()) {
			return nil
		}
		// Model-facing paths use forward slashes on every OS, as the find tool
		// already does.
		s.file(ctx, p, filepath.ToSlash(rel), true)
		return nil
	})
}
