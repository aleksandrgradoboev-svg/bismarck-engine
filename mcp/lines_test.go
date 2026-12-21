package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The cases of pi's lines.test.ts (f6278a472).

type lineCapture struct {
	reader   *lineReader
	messages []string
	errors   []string
}

func startLineReader(t *testing.T, maxMessageBytes int) *lineCapture {
	c := &lineCapture{}
	c.reader = newLineReader(maxMessageBytes, 0, nil, func(m Message) {
		data, err := marshalNoEscape(m)
		if err != nil {
			t.Fatal(err)
		}
		c.messages = append(c.messages, string(data))
	}, func(err error) { c.errors = append(c.errors, err.Error()) })
	return c
}

func feedLines(r *lineReader, data []byte, chunkSize int) {
	chunk := make([]byte, chunkSize)
	for i := 0; i < len(data); i += chunkSize {
		// One buffer reused for every chunk, as StdioTransport's reads do.
		n := copy(chunk, data[i:min(i+chunkSize, len(data))])
		r.readStdout(chunk[:n])
	}
}

func jsonLine(t *testing.T, v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLineReaderJoinsALargeMessageInLinearTime(t *testing.T) {
	text := strings.Repeat("x", 32<<20)
	line := `{"jsonrpc":"2.0","id":1,"result":{"text":"` + text + `"}}` + "\n"
	c := startLineReader(t, 64<<20)
	started := time.Now()
	// 1 KiB chunks: rescanning what is buffered on every chunk would scan
	// about 512 GB here.
	feedLines(c.reader, []byte(line), 1024)
	// The race detector slows this loop several times over (6.3s on a CI
	// runner), so only the plain run holds the bound; the rescanning mutant
	// takes about 24s there.
	if elapsed := time.Since(started); !raceEnabled && elapsed > 5*time.Second {
		t.Fatalf("framing a 32 MiB message took %v", elapsed)
	}
	if len(c.errors) != 0 || len(c.messages) != 1 || !strings.Contains(c.messages[0], text) {
		t.Fatalf("errors %v, %d messages", c.errors, len(c.messages))
	}
}

func TestLineReaderReadsTheSameAtEverySplit(t *testing.T) {
	input := strings.Join([]string{
		jsonLine(t, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"text": "héllo 🌍"}}),
		"",
		jsonLine(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/x"}) + "\r",
		"not json",
		jsonLine(t, map[string]any{"jsonrpc": "2.0", "id": 2, "result": map[string]any{}}),
		"",
	}, "\n")
	var want []string
	for size := 1; size <= len(input); size++ {
		c := startLineReader(t, 0)
		feedLines(c.reader, []byte(input), size)
		c.reader.end()
		if want == nil {
			want = c.messages
			if len(want) != 3 || !strings.Contains(want[0], "héllo 🌍") || !strings.Contains(want[1], "notifications/x") {
				t.Fatalf("messages %v", want)
			}
		}
		if strings.Join(c.messages, "\n") != strings.Join(want, "\n") || len(c.errors) != 1 {
			t.Fatalf("chunk size %d: messages %v, errors %v", size, c.messages, c.errors)
		}
	}
}

func TestLineReaderDropsAnOversizedMessageAndKeepsReading(t *testing.T) {
	c := startLineReader(t, 64)
	next := jsonLine(t, map[string]any{"jsonrpc": "2.0", "id": 2, "result": map[string]any{}})
	feedLines(c.reader, []byte(strings.Repeat("a", 50)), 10)
	feedLines(c.reader, []byte(strings.Repeat("a", 50)+"\n"+next+"\n"), 10)
	if len(c.errors) == 0 || c.errors[0] != "MCP stdio message exceeds 64 bytes" {
		t.Fatalf("errors %v", c.errors)
	}
	if len(c.messages) != 1 || !strings.Contains(c.messages[0], `"id":2`) {
		t.Fatalf("messages %v", c.messages)
	}
}

func TestLineReaderReportsAMessageWithoutItsNewlineAtTheEnd(t *testing.T) {
	c := startLineReader(t, 0)
	feedLines(c.reader, []byte(`{"jsonrpc":"2.0",`), 4)
	c.reader.end()
	if strings.Join(c.errors, "|") != "MCP stdio server closed with an incomplete JSON-RPC message" {
		t.Fatalf("errors %v", c.errors)
	}
}
