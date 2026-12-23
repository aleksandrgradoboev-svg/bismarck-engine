package jstext

import (
	"unicode/utf16"
	"unicode/utf8"
)

// UTF16Len is the length of s in UTF-16 code units: JavaScript's
// String.prototype.length.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// SliceHead is the longest start of s of at most maxUnits UTF-16 code units
// that does not split a surrogate pair (pi sliceHead): JavaScript's
// slice(0, maxUnits), less one unit when the cut falls inside a character
// outside the BMP.
func SliceHead(s string, maxUnits int) string {
	units := 0
	for i, r := range s {
		units += utf16.RuneLen(r)
		if units > maxUnits {
			return s[:i]
		}
	}
	return s
}

// SliceTail is the longest end of s of at most maxUnits UTF-16 code units that
// does not split a surrogate pair (pi sliceTail).
func SliceTail(s string, maxUnits int) string {
	units, start := 0, len(s)
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:start])
		units += utf16.RuneLen(r)
		if units > maxUnits {
			break
		}
		start -= size
	}
	return s[start:]
}
