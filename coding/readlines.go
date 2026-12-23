package coding

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// errOperationAborted is what the file tools return when their context ended
// (pi's new Error("Operation aborted")).
var errOperationAborted = errors.New("Operation aborted")

func throwIfAborted(ctx context.Context) error {
	if ctx.Err() != nil {
		return errOperationAborted
	}
	return nil
}

// readChunkSize is the size of the reads of a streamed file, Node's too.
const readChunkSize = 64 * 1024

// selectedLines are the lines a read shows, with the file's line count (pi
// SelectedLines); lines are counted as splitting the text at "\n" does.
type selectedLines struct {
	totalFileLines int
	truncation     TruncationResult
	// firstLineBytes is the size of the first selected line, for the notice
	// when it alone exceeds the byte limit.
	firstLineBytes int
}

// selectLinesFromBuffer selects lines of a whole file in memory (pi's function
// of the same name): for operations without CreateReadStream and for a
// negative limit, which JavaScript's slice defines (-1 is all lines but the
// last). A nil limit is no limit.
func selectLinesFromBuffer(data []byte, startLine int, limit *int) selectedLines {
	allLines := strings.Split(jstext.DecodeUTF8(data), "\n")
	total := len(allLines)
	if startLine >= total {
		return selectedLines{totalFileLines: total}
	}
	end := total
	if limit != nil && *limit < total-startLine {
		if end = startLine + *limit; end < 0 {
			end += total
		}
		end = max(end, startLine)
	}
	return selectedLines{
		totalFileLines: total,
		truncation:     TruncateHead(strings.Join(allLines[startLine:end], "\n"), 0, 0),
		firstLineBytes: len(allLines[startLine]),
	}
}

// selectLinesFromStream selects lines of a file read in chunks (pi's function
// of the same name). It stores only lines TruncateHead can show and counts the
// rest, so memory does not grow with the file. When ctx ends it closes stream,
// which it closes in any case, and returns "Operation aborted".
func selectLinesFromStream(ctx context.Context, stream io.ReadCloser, startLine int, limit *int) (selectedLines, error) {
	closeStream := sync.OnceFunc(func() { _ = stream.Close() })
	defer closeStream()
	defer context.AfterFunc(ctx, closeStream)()

	s := lineSelector{startLine: startLine, limit: limit}
	decoder := jstext.TextDecoder{IgnoreBOM: true}
	chunk := make([]byte, readChunkSize)
	for {
		n, err := stream.Read(chunk)
		if aborted := throwIfAborted(ctx); aborted != nil {
			return selectedLines{}, aborted
		}
		s.add(decoder.Decode(chunk[:n]))
		if err == io.EOF {
			break
		}
		if err != nil {
			return selectedLines{}, err
		}
	}
	s.add(decoder.Flush())
	return s.finish(), nil
}

type lineSelector struct {
	startLine int
	limit     *int

	line          int // the line being read, from 0
	selected      int // finished selected lines
	selectedBytes int // their size, joined with "\n"
	lastLineEmpty bool
	firstBytes    int

	stored      []string
	storedBytes int
	pastCaps    bool // nothing more is stored

	// The selected line being read: its text, while it is stored, and its size.
	text      strings.Builder
	lineBytes int
}

func (s *lineSelector) isSelected() bool {
	return s.line >= s.startLine && (s.limit == nil || s.line-s.startLine < *s.limit)
}

func (s *lineSelector) add(text string) {
	for {
		piece, rest, newline := strings.Cut(text, "\n")
		if s.isSelected() {
			// A line over the byte cap is never shown, and a first line over it
			// is only measured: never store all of a 1 GB line.
			if !s.pastCaps && s.lineBytes <= DefaultMaxBytes {
				s.text.WriteString(piece)
			}
			s.lineBytes += len(piece)
			if newline {
				s.finishLine()
			}
		}
		if !newline {
			return
		}
		s.line++
		text = rest
	}
}

func (s *lineSelector) finishLine() {
	separator := 1
	if s.selected == 0 {
		separator = 0
		s.firstBytes = s.lineBytes
	}
	if !s.pastCaps {
		// Storing continues one line past the caps: TruncateHead ignores a
		// trailing empty line, so the line after the cap must be there for it to
		// decide truncation as for the full text.
		s.pastCaps = len(s.stored) > DefaultMaxLines || s.storedBytes > DefaultMaxBytes
		s.stored = append(s.stored, s.text.String())
		s.storedBytes += s.text.Len() + separator
	}
	s.selected++
	s.selectedBytes += s.lineBytes + separator
	s.lastLineEmpty = s.lineBytes == 0
	s.text.Reset()
	s.lineBytes = 0
}

func (s *lineSelector) finish() selectedLines {
	if s.isSelected() {
		s.finishLine()
	}
	truncation := TruncateHead(strings.Join(s.stored, "\n"), 0, 0)
	// TruncateHead's counts for all selected lines, without a trailing empty one.
	truncation.TotalBytes = s.selectedBytes
	truncation.TotalLines = s.selected
	if s.lastLineEmpty {
		truncation.TotalLines--
	}
	return selectedLines{totalFileLines: s.line + 1, truncation: truncation, firstLineBytes: s.firstBytes}
}

// openLocalReadStream streams a local file as Node's fs.readFile reads it (pi
// readLocalFileChunks): a regular file up to its size when opened, so text
// appended meanwhile is not counted and a growing file still ends; a file of
// size 0 (as /proc files report) and other file types until EOF.
func openLocalReadStream(path string) (io.ReadCloser, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && info.IsDir() {
		err = errReadDirectory
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return file, nil
	}
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(file, info.Size()), file}, nil
}
