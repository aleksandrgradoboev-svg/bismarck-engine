package coding

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// referenceRead is the read tool's text path before it streamed (pi #9654),
// the reference the streaming path must match.
func referenceRead(text, path string, offset, limit *int) (string, *TruncationResult, error) {
	allLines := strings.Split(text, "\n")
	total := len(allLines)
	startLine := 0
	if offset != nil && *offset > 0 {
		startLine = *offset - 1
	}
	if startLine >= total {
		return "", nil, fmt.Errorf("Offset %d is beyond end of file (%d lines total)", *offset, total)
	}
	end := total
	if limit != nil {
		end = min(startLine+*limit, total)
	}
	tr := TruncateHead(strings.Join(allLines[startLine:end], "\n"), 0, 0)
	first := startLine + 1
	last := first + tr.OutputLines - 1
	switch {
	case tr.FirstLineExceedsLimit:
		return fmt.Sprintf("[Line %d is %s, exceeds 50.0KB limit. Use bash: sed -n '%dp' %s | head -c %d]", first, FormatSize(len(allLines[startLine])), first, path, DefaultMaxBytes), &tr, nil
	case tr.Truncated && tr.TruncatedBy == "lines":
		return fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", tr.Content, first, last, total, last+1), &tr, nil
	case tr.Truncated:
		return fmt.Sprintf("%s\n\n[Showing lines %d-%d of %d (50.0KB limit). Use offset=%d to continue.]", tr.Content, first, last, total, last+1), &tr, nil
	case end < total:
		return fmt.Sprintf("%s\n\n[%d more lines in file. Use offset=%d to continue.]", tr.Content, total-end, end+1), nil, nil
	}
	return tr.Content, nil, nil
}

// chunkReader returns at most size bytes per Read, so characters and lines
// split at chunk ends.
type chunkReader struct {
	data []byte
	size int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p[:min(r.size, len(p))], r.data)
	r.data = r.data[n:]
	return n, nil
}

func streamingOps(data []byte, chunkSize int) *ReadOperations {
	return &ReadOperations{
		ReadFile: func(context.Context, string) ([]byte, error) {
			return nil, errors.New("ReadFile must not be used when CreateReadStream is present")
		},
		Access: func(context.Context, string) error { return nil },
		CreateReadStream: func(context.Context, string) (io.ReadCloser, error) {
			return io.NopCloser(&chunkReader{data, chunkSize}), nil
		},
	}
}

func checkRead(t *testing.T, label string, ops *ReadOperations, path, text string, offset, limit *int) {
	t.Helper()
	params := map[string]any{"path": path}
	if offset != nil {
		params["offset"] = float64(*offset)
	}
	if limit != nil {
		params["limit"] = float64(*limit)
	}
	wantText, wantTruncation, wantErr := referenceRead(text, path, offset, limit)
	res, err := readToolOps("/nowhere", ops, nil).Execute(context.Background(), "1", params, nil)
	if fmt.Sprint(err) != fmt.Sprint(wantErr) {
		t.Errorf("%s: error %v, want %v", label, err, wantErr)
		return
	}
	var truncation *TruncationResult
	if d, ok := res.Details.(map[string]any); ok {
		tr := d["truncation"].(TruncationResult)
		truncation = &tr
	}
	if resultText(res) != wantText || !reflect.DeepEqual(truncation, wantTruncation) {
		t.Errorf("%s:\n got  %.200q %+v\n want %.200q %+v", label, resultText(res), truncation, wantText, wantTruncation)
	}
}

func numberedLines(n int, line func(i int) string) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = line(i)
	}
	return strings.Join(lines, "\n")
}

// Inputs around the boundaries the notices and truncation depend on.
func TestReadStreamMatchesWholeFile(t *testing.T) {
	fiftyKB := numberedLines(512, func(int) string { return strings.Repeat("y", 99) }) + "y"
	lines2001 := numberedLines(2001, func(i int) string { return fmt.Sprint("line ", i) })
	for name, text := range map[string]string{
		"empty":               "",
		"no trailing newline": "alpha\nbeta\ngamma",
		"trailing newline":    "alpha\nbeta\n",
		"CRLF":                "alpha\r\nbeta\r\n\r\ngamma\r\n",
		"multi-byte and BOM":  "\uFEFFé€😀\nñ\U00010348字\n😀😀😀",
		"2001 lines":          lines2001,
		// TruncateHead drops a trailing empty line: the empty line at the line cap
		// must not end the stored lines.
		"2001 lines, an empty line and more": lines2001 + "\n\nmore",
		"2000 lines, an empty line and more": numberedLines(2000, func(i int) string { return "x" }) + "\n\nmore",
		"first line over 50KB":               strings.Repeat("é", DefaultMaxBytes/2+1) + "\nsecond",
		"line over 50KB after short lines":   "a\nb\n" + strings.Repeat("z", 60*1024) + "\nc",
		// 50KB + 1 byte: truncated, yet every line fits.
		"exactly 50KB and a trailing newline":  fiftyKB + "\n",
		"exactly 50KB, an empty line and more": fiftyKB + "\n\nmore",
		"multi-byte over 50KB":                 numberedLines(700, func(i int) string { return fmt.Sprint(i, " ", strings.Repeat("€😀", 13)) }),
	} {
		total := strings.Count(text, "\n") + 1
		for _, offset := range []*int{nil, ptr(2), ptr(3), ptr(total), ptr(total + 1)} {
			for _, limit := range []*int{nil, ptr(0), ptr(1), ptr(total), ptr(1 << 40)} {
				for _, chunk := range []int{1, 4096} {
					label := fmt.Sprintf("%s, offset %v, limit %v, chunks of %d", name, deref(offset), deref(limit), chunk)
					checkRead(t, label, streamingOps([]byte(text), chunk), "f.txt", text, offset, limit)
				}
			}
		}
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestReadStreamDecodesAsWholeFile(t *testing.T) {
	data := append([]byte("aé€😀\n😀b\U00010348\n"), 0x61, 0xc3, 0x0a, 0xe2, 0x82, 0x0a, 0xff, 0xfe, 0x80, 0xf0, 0x9f, 0x98, 0x0a, 0xed, 0xa0, 0x80, 0xe2, 0x82)
	text := jstext.DecodeUTF8(data)
	for _, chunk := range []int{1, 2, 3} {
		checkRead(t, fmt.Sprint("chunks of ", chunk), streamingOps(data, chunk), "f.txt", text, nil, nil)
	}
	whole := streamingOps(data, 1)
	whole.CreateReadStream = nil
	whole.ReadFile = func(context.Context, string) ([]byte, error) { return data, nil }
	checkRead(t, "whole file", whole, "f.txt", text, nil, nil)
}

func TestReadUsesReadFileWithoutStreamAndForNegativeLimit(t *testing.T) {
	text := "one\ntwo\nthree\nfour"
	ops := streamingOps(nil, 1)
	ops.ReadFile = func(context.Context, string) ([]byte, error) { return []byte(text), nil }
	res, err := readToolOps("/nowhere", ops, nil).Execute(context.Background(), "1", map[string]any{"path": "f", "limit": float64(-1)}, nil)
	if err != nil || !strings.HasPrefix(resultText(res), "one\ntwo\nthree\n\n[") {
		t.Fatalf("limit -1: %q, %v", resultText(res), err)
	}
	ops.CreateReadStream = nil
	for _, c := range [][2]*int{{nil, nil}, {ptr(2), ptr(1)}, {ptr(9), nil}} {
		checkRead(t, "no stream", ops, "f", text, c[0], c[1])
	}
}

func TestReadLocalFileStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.txt")
	text := numberedLines(3000, func(i int) string { return fmt.Sprint(i, " ", strings.Repeat("w", i%40)) })
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	checkRead(t, "local", nil, path, text, nil, nil)
	checkRead(t, "local range", nil, path, text, ptr(1500), ptr(10))
}

// A regular file is read up to its size when opened, as fs.readFile does.
func TestReadLocalStreamStopsAtSizeWhenOpened(t *testing.T) {
	path := filepath.Join(t.TempDir(), "growing.txt")
	if err := os.WriteFile(path, []byte("head\nx"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops := resolveReadOperations(nil)
	open := ops.CreateReadStream
	ops.CreateReadStream = func(ctx context.Context, p string) (io.ReadCloser, error) {
		stream, err := open(ctx, p)
		if err == nil {
			err = os.WriteFile(p, []byte("head\nx\nadded"), 0o644)
		}
		return stream, err
	}
	checkRead(t, "growing", &ops, path, "head\nx", nil, ptr(1))
}

// hugeFile yields left bytes of chunk and samples the live heap on the way.
type hugeFile struct {
	chunk []byte
	left  int
	peak  uint64
	tick  int
}

func (r *hugeFile) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	if r.tick++; r.tick%400 == 0 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		r.peak = max(r.peak, m.HeapAlloc)
	}
	n := copy(p, r.chunk[:min(len(r.chunk), r.left)])
	r.left -= n
	return n, nil
}

func TestReadStreamDoesNotKeepHugeFile(t *testing.T) {
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	for want, chunk := range map[string][]byte{
		"[Line 1 is 200.0MB, exceeds 50.0KB limit. Use bash: sed -n '1p' big.log | head -c 51200]": bytes.Repeat([]byte("x"), 64<<10),
		"[Showing lines 1-800 of 3276801 (50.0KB limit). Use offset=801 to continue.]":             bytes.Repeat([]byte(strings.Repeat("x", 63)+"\n"), 1<<10),
	} {
		file := &hugeFile{chunk: chunk, left: 200 << 20}
		ops := streamingOps(nil, 1)
		ops.CreateReadStream = func(context.Context, string) (io.ReadCloser, error) { return io.NopCloser(file), nil }
		res, err := readToolOps("/nowhere", ops, nil).Execute(context.Background(), "1", map[string]any{"path": "big.log"}, nil)
		if err != nil || !strings.HasSuffix(resultText(res), want) {
			t.Fatalf("got ...%q, %v, want %s", resultText(res)[max(0, len(resultText(res))-100):], err, want)
		}
		if file.peak == 0 || file.peak > before.HeapAlloc+20<<20 {
			t.Fatalf("live heap %d MB, %d MB before", file.peak>>20, before.HeapAlloc>>20)
		}
	}
}

type closeSpy struct {
	io.Reader
	closed chan struct{}
}

func (c *closeSpy) Close() error { close(c.closed); return nil }

func TestReadStreamStopsWhenAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reads := 0
	spy := &closeSpy{closed: make(chan struct{}), Reader: readerFunc(func(p []byte) (int, error) {
		if reads++; reads == 3 {
			cancel()
		}
		return copy(p, "line\n"), nil
	})}
	ops := streamingOps(nil, 1)
	ops.CreateReadStream = func(context.Context, string) (io.ReadCloser, error) { return spy, nil }
	_, err := readToolOps("/nowhere", ops, nil).Execute(ctx, "1", map[string]any{"path": "f"}, nil)
	if err == nil || err.Error() != "Operation aborted" || reads != 3 {
		t.Fatalf("%d reads, error %v", reads, err)
	}
	<-spy.closed
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// A Read that waits for data is ended by closing the stream.
func TestReadStreamAbortEndsWaitingRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	spy := &closeSpy{closed: make(chan struct{})}
	spy.Reader = readerFunc(func([]byte) (int, error) {
		cancel()
		select {
		case <-spy.closed:
			return 0, io.ErrClosedPipe
		case <-time.After(5 * time.Second):
			t.Error("the stream was not closed")
			return 0, io.EOF
		}
	})
	ops := streamingOps(nil, 1)
	ops.CreateReadStream = func(context.Context, string) (io.ReadCloser, error) { return spy, nil }
	_, err := readToolOps("/nowhere", ops, nil).Execute(ctx, "1", map[string]any{"path": "f"}, nil)
	if err == nil || err.Error() != "Operation aborted" {
		t.Fatalf("error %v", err)
	}
}

// Without a stream the abort is seen once the whole file is there.
func TestReadWholeFileAborted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ops := streamingOps(nil, 1)
	ops.CreateReadStream = nil
	ops.ReadFile = func(context.Context, string) ([]byte, error) { cancel(); return []byte("a"), nil }
	for _, reached := range []bool{true, false} { // then with ctx ended from the start
		_, err := readToolOps("/nowhere", ops, nil).Execute(ctx, "1", map[string]any{"path": "f"}, nil)
		if err == nil || err.Error() != "Operation aborted" {
			t.Fatalf("reading reached %v: error %v", reached, err)
		}
		ops.Access = func(context.Context, string) error { t.Error("access after the abort"); return nil }
	}
}

func TestReadStreamErrorIsReturned(t *testing.T) {
	broken := errors.New("connection lost")
	ops := streamingOps(nil, 1)
	ops.CreateReadStream = func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(readerFunc(func([]byte) (int, error) { return 0, broken })), nil
	}
	if _, err := readToolOps("/nowhere", ops, nil).Execute(context.Background(), "1", map[string]any{"path": "f"}, nil); !errors.Is(err, broken) {
		t.Fatalf("error %v", err)
	}
}

// An edit or write must not touch the file once the run is aborted, whichever
// step it had reached; a call waiting in the file's queue is the common case.
func TestMutatingToolsStopWhenAborted(t *testing.T) {
	type step struct{ name, want string }
	run := func(tool, abortAt string) (steps string, err error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		at := func(name string) {
			steps += name + " "
			if name == abortAt {
				cancel()
			}
		}
		if abortAt == "start" {
			cancel()
		}
		params := map[string]any{"path": "f", "content": "b", "edits": []any{map[string]any{"oldText": "a", "newText": "b"}}}
		if tool == "edit" {
			_, err = editToolOps("/nowhere", &EditOperations{
				Access:    func(context.Context, string) error { at("access"); return nil },
				ReadFile:  func(context.Context, string) ([]byte, error) { at("read"); return []byte("a"), nil },
				WriteFile: func(context.Context, string, string) error { at("write"); return nil },
			}).Execute(ctx, "1", params, nil)
		} else {
			_, err = writeToolOps("/nowhere", &WriteOperations{
				Mkdir:     func(context.Context, string) error { at("mkdir"); return nil },
				WriteFile: func(context.Context, string, string) error { at("write"); return nil },
			}).Execute(ctx, "1", params, nil)
		}
		return steps, err
	}
	for tool, steps := range map[string][]step{
		"edit":  {{"start", ""}, {"access", "access "}, {"read", "access read "}, {"write", "access read write "}},
		"write": {{"start", ""}, {"mkdir", "mkdir "}, {"write", "mkdir write "}},
	} {
		for _, s := range steps {
			got, err := run(tool, s.name)
			if got != s.want || err == nil || err.Error() != "Operation aborted" {
				t.Errorf("%s aborted at %s: steps %q, error %v", tool, s.name, got, err)
			}
		}
		if _, err := run(tool, "never"); err != nil {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

func TestEditChecksAccessFirst(t *testing.T) {
	_, err := editToolOps("/nowhere", &EditOperations{
		Access: func(context.Context, string) error { return os.ErrPermission },
		ReadFile: func(context.Context, string) ([]byte, error) {
			t.Fatal("read after a failed access check")
			return nil, nil
		},
	}).Execute(context.Background(), "1", map[string]any{"path": "f", "edits": []any{map[string]any{"oldText": "a", "newText": "b"}}}, nil)
	if err == nil || err.Error() != "Could not edit file: f. Error code: EACCES." {
		t.Fatalf("error %v", err)
	}
}

// A host that replaces only ReadFile in the defaults controls text reads too.
func TestReplacedDefaultReadFileIsUsed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	ops := DefaultReadOperations()
	ops.ReadFile = func(context.Context, string) ([]byte, error) { return []byte("replaced"), nil }
	res, err := CreateReadTool(dir, &ops).Execute(context.Background(), "1", map[string]any{"path": "f.txt"}, nil)
	if err != nil || textOfResult(res) != "replaced" {
		t.Fatalf("read %q, %v", textOfResult(res), err)
	}
	if resolveReadOperations(nil).CreateReadStream == nil {
		t.Error("the local read tool does not stream")
	}
}
