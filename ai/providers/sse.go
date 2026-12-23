package providers

import (
	"bytes"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// sseEvent is one server-sent event (pi ServerSentEvent): its event field, its
// data lines joined by "\n", and its raw lines for diagnostics.
type sseEvent struct {
	event string
	data  string
	raw   []string
}

// sseDecoder decodes server-sent events from a UTF-8 byte stream (pi
// utils/sse.ts SseDecoder, upstream da7e26cc8). Lines end with LF, CRLF or CR,
// a CRLF split across reads included, and a blank line ends an event. Only new
// bytes are scanned, so a large event arriving in many reads costs time linear
// in its size.
//
// The body is text as pi's TextDecoder makes it: one byte-order mark at the
// very start is dropped, and invalid UTF-8 becomes U+FFFD per maximal subpart
// (jstext.DecodeUTF8). A line break never belongs to a multi-byte sequence, so
// decoding each line is decoding the body.
type sseDecoder struct {
	// maxLine, when positive, is the longest line in bytes; a longer one fails
	// with lineTooLong(). pi has no limit.
	maxLine     int
	lineTooLong func() error

	pending       []byte // the incomplete last line
	skipLeadingLF bool   // the last read ended with CR
	started       bool   // the first line has been decoded
	event         string
	data          []string
	raw           []string
}

// push takes the next bytes and returns the events they complete. With an
// error, the events are those completed before it.
func (d *sseDecoder) push(chunk []byte) ([]sseEvent, error) {
	if len(chunk) == 0 {
		return nil, nil
	}
	if d.skipLeadingLF && chunk[0] == '\n' {
		chunk = chunk[1:]
	}
	d.skipLeadingLF = false
	var events []sseEvent
	for {
		i := bytes.IndexAny(chunk, "\r\n")
		if i < 0 {
			break
		}
		if d.tooLong(i) {
			return events, d.lineTooLong()
		}
		line := chunk[:i]
		if len(d.pending) > 0 {
			line = append(d.pending, line...)
		}
		if event, ok := d.decodeLine(line); ok {
			events = append(events, event)
		}
		d.pending = nil
		if chunk[i] == '\r' {
			if i+1 == len(chunk) {
				d.skipLeadingLF = true
			} else if chunk[i+1] == '\n' {
				i++
			}
		}
		chunk = chunk[i+1:]
	}
	if d.tooLong(len(chunk)) {
		return events, d.lineTooLong()
	}
	d.pending = append(d.pending, chunk...)
	return events, nil
}

// end ends the stream and returns its last event, when it ended without a
// blank line after one.
func (d *sseDecoder) end() []sseEvent {
	var events []sseEvent
	if len(d.pending) > 0 {
		// A line that is only a byte-order mark is no line to pi, whose decoder
		// drops it; decoded here it is blank, and the flush below is the same.
		if event, ok := d.decodeLine(d.pending); ok {
			events = append(events, event)
		}
		d.pending = nil
	}
	if event, ok := d.flush(); ok {
		events = append(events, event)
	}
	return events
}

func (d *sseDecoder) tooLong(more int) bool {
	return d.maxLine > 0 && len(d.pending)+more > d.maxLine
}

func (d *sseDecoder) decodeLine(b []byte) (sseEvent, bool) {
	if !d.started {
		b, d.started = stripBOM(b), true
	}
	line := jstext.DecodeUTF8(b)
	if line == "" {
		return d.flush()
	}
	d.raw = append(d.raw, line)
	field, value, found := strings.Cut(line, ":")
	if found {
		value = strings.TrimPrefix(value, " ")
	}
	switch field { // "" for a comment, which starts with a colon
	case "event":
		d.event = value
	case "data":
		d.data = append(d.data, value)
	}
	return sseEvent{}, false
}

// flush ends the event so far; a block with neither an event name nor data is
// none, and its lines are dropped.
func (d *sseDecoder) flush() (sseEvent, bool) {
	event := sseEvent{event: d.event, data: strings.Join(d.data, "\n"), raw: d.raw}
	ok := d.event != "" || len(d.data) > 0
	d.event, d.data, d.raw = "", nil, nil
	return event, ok
}
