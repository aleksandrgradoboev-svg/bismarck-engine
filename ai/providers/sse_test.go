package providers

import (
	"reflect"
	"strings"
	"testing"
)

func decodeSSE(t *testing.T, text string, size int) []sseEvent {
	t.Helper()
	var d sseDecoder
	var events []sseEvent
	for b := []byte(text); len(b) > 0; {
		n := min(size, len(b))
		got, err := d.push(b[:n])
		if err != nil {
			t.Fatal(err)
		}
		events, b = append(events, got...), b[n:]
	}
	return append(events, d.end()...)
}

// pi sse.test.ts (da7e26cc8): the same events for every chunk size and line
// ending.
func TestSSEDecoderSameEventsForEveryChunkSizeAndLineEnding(t *testing.T) {
	lines := []string{": comment", "", "event: first", "data: {\"a\":1}", "data:second é line", "", "event:", "", "data: no name", "id: 7", "", "event: last", "data: unterminated"}
	want := []sseEvent{
		{event: "first", data: "{\"a\":1}\nsecond é line", raw: []string{"event: first", "data: {\"a\":1}", "data:second é line"}},
		{data: "no name", raw: []string{"data: no name", "id: 7"}},
		{event: "last", data: "unterminated", raw: []string{"event: last", "data: unterminated"}},
	}
	for _, ending := range []string{"\n", "\r\n", "\r"} {
		for _, bom := range []string{"", "\ufeff"} {
			text := bom + strings.Join(lines, ending)
			for size := 1; size <= len(text); size++ {
				if got := decodeSSE(t, text, size); !reflect.DeepEqual(got, want) {
					t.Fatalf("ending %q, bom %q, %d bytes per read: %+v", ending, bom, size, got)
				}
			}
		}
	}
}

// Events do not share memory with the read buffer, which the callers reuse.
func TestSSEDecoderKeepsNothingOfTheReadBuffer(t *testing.T) {
	var d sseDecoder
	buf := []byte("data: one")
	if _, err := d.push(buf); err != nil {
		t.Fatal(err)
	}
	copy(buf, "XXXXXXXXX")
	events, err := d.push([]byte("\n\n"))
	if err != nil || len(events) != 1 || events[0].data != "one" {
		t.Fatalf("events = %+v, %v", events, err)
	}
}
