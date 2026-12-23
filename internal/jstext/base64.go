package jstext

import (
	"encoding/base64"
	"strings"
)

// DecodeBase64 decodes base64 the way Node's Buffer.from(value, "base64")
// does, which is the semantics pi's images and MCP blobs rely on. Node ignores
// characters outside the base64 alphabet (whitespace, newlines, stray bytes),
// accepts the base64url alphabet alongside the standard one, treats padding as
// optional, and drops a trailing orphan character rather than failing.
//
// Go's base64.StdEncoding is strict about all three, so a whitespace-wrapped or
// base64url payload failed to decode and the image was passed through
// unresized — partially defeating the resize of tool-returned images.
//
// Node also STOPS at the first `=`: whatever follows it is ignored, alphabet
// characters included. Filtering `=` out like any other stray byte instead
// decoded base64 assembled from separately padded chunks ("QUJD=QUJD") as the
// concatenation of every chunk, and realigned the bit groups across the gap
// into bytes that appear in none of them. Measured against Node, row by row,
// in TestDecodeNodeBase64StopsAtPadding (package coding).
//
// It cannot fail, so it returns no error. The filter keeps only alphabet
// characters and stops before any `=`, the trim removes a lone remainder, and
// non-strict raw decoding accepts every length and trailing-bit pattern left
// after that. Node's Buffer.from never throws either. The impossible error is
// discarded HERE, beside the filter and trim that make it impossible, so an
// edit to either one is made next to the proof that depends on it.
func DecodeBase64(value string) []byte {
	var b strings.Builder
	b.Grow(len(value))
scan:
	for _, r := range value {
		switch {
		case r == '=':
			break scan
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '+', r == '/':
			b.WriteRune(r)
		case r == '-': // base64url
			b.WriteByte('+')
		case r == '_': // base64url
			b.WriteByte('/')
		}
	}
	cleaned := b.String()
	// A group of one leftover character carries no whole byte; Node discards it.
	if len(cleaned)%4 == 1 {
		cleaned = cleaned[:len(cleaned)-1]
	}
	out, _ := base64.RawStdEncoding.DecodeString(cleaned)
	return out
}
