package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// lineReader reads a program's output as MCP's stdio framing: newline-delimited
// JSON-RPC messages on stdout, and a bounded tail of stderr for diagnostics
// (pi JsonRpcLineReader, transports/lines.ts). StdioTransport and
// PipeTransport share it.
//
// readStdout and end run on one goroutine at a time; readStderr may run on
// another, and stderrTail on any.
type lineReader struct {
	maxMessageBytes int
	maxStderrBytes  int
	onStderr        func(chunk string)
	onMessage       func(Message)
	onError         func(error)

	// The bytes of the incomplete message received so far, kept as chunks
	// and joined once when its newline arrives, so a large message that
	// arrives in many chunks is copied and scanned only once (pi f6278a472).
	pending      [][]byte
	pendingBytes int

	mu     sync.Mutex
	stderr []byte
}

func newLineReader(maxMessageBytes, maxStderrBytes int, onStderr func(string), onMessage func(Message), onError func(error)) *lineReader {
	if maxMessageBytes <= 0 {
		maxMessageBytes = DefaultMaxMessageBytes
	}
	if maxStderrBytes <= 0 {
		maxStderrBytes = defaultMaxStderrBytes
	}
	return &lineReader{
		maxMessageBytes: maxMessageBytes,
		maxStderrBytes:  maxStderrBytes,
		onStderr:        onStderr,
		onMessage:       onMessage,
		onError:         onError,
	}
}

// readStdout takes the next stdout bytes and reports every complete message,
// or the error parsing it. The caller may reuse data afterwards.
func (r *lineReader) readStdout(data []byte) {
	start := 0
	for {
		newline := bytes.IndexByte(data[start:], '\n')
		if newline < 0 {
			if start < len(data) {
				r.pending = append(r.pending, append([]byte(nil), data[start:]...))
				r.pendingBytes += len(data) - start
			}
			if r.pendingBytes > r.maxMessageBytes {
				r.pending, r.pendingBytes = nil, 0
				r.onError(fmt.Errorf("MCP stdio message exceeds %d bytes", r.maxMessageBytes))
			}
			return
		}
		newline += start
		line := data[start:newline]
		if len(r.pending) > 0 {
			joined := make([]byte, 0, r.pendingBytes+len(line))
			for _, chunk := range r.pending {
				joined = append(joined, chunk...)
			}
			line = append(joined, line...)
			r.pending, r.pendingBytes = nil, 0
		}
		start = newline + 1
		if len(line) > r.maxMessageBytes {
			r.onError(fmt.Errorf("MCP stdio message exceeds %d bytes", r.maxMessageBytes))
			continue
		}
		text := trimCR(string(line))
		if strings.TrimSpace(text) == "" {
			continue
		}
		msg, err := ParseMessage([]byte(text))
		if err != nil {
			r.onError(err)
			continue
		}
		r.onMessage(msg)
	}
}

// readStderr takes the next stderr bytes into the tail and passes them to
// onStderr.
func (r *lineReader) readStderr(data []byte) {
	r.mu.Lock()
	r.stderr = append(r.stderr, data...)
	if len(r.stderr) > r.maxStderrBytes {
		r.stderr = append([]byte(nil), r.stderr[len(r.stderr)-r.maxStderrBytes:]...)
	}
	r.mu.Unlock()
	if r.onStderr != nil {
		r.onStderr(string(data))
	}
}

// stderrTail is the last maxStderrBytes of stderr.
func (r *lineReader) stderrTail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.stderr)
}

// end ends stdout: a message without its newline is reported as an error and
// dropped.
func (r *lineReader) end() {
	var rest []byte
	for _, chunk := range r.pending {
		rest = append(rest, chunk...)
	}
	r.pending, r.pendingBytes = nil, 0
	if strings.TrimSpace(string(rest)) != "" {
		r.onError(errors.New("MCP stdio server closed with an incomplete JSON-RPC message"))
	}
}
