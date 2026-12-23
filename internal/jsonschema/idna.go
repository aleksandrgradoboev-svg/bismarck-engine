package jsonschema

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// The hostname and idn-hostname formats (pi's formats/typebox/idna): RFC 5891
// labels, the Bidi rule of RFC 5893 and Punycode, RFC 3492.

func validLabelLength(label string) bool {
	n := jstext.UTF16Len(label)
	return n > 0 && n <= 63
}

func isHostname(s string) bool {
	if s == "" || jstext.UTF16Len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !validLabelLength(label) || !(isPunyLabel(label) || isASCIILabel(label)) {
			return false
		}
	}
	return true
}

func isASCIILabel(label string) bool {
	return !strings.HasPrefix(label, "-") && !strings.HasSuffix(label, "-") &&
		!(len(label) >= 4 && label[2:4] == "--") &&
		!strings.ContainsFunc(label, func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '-'
		})
}

func isIDNHostname(s string) bool {
	if s == "" || strings.Contains(s, " ") {
		return false
	}
	s = normalizeHostname(s)
	if jstext.UTF16Len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	bidi := slices.ContainsFunc(labels, hasBidi)
	for _, label := range labels {
		if !validLabelLength(label) || !(isPunyLabel(label) || isUnicodeLabel(label)) || (bidi && !satisfiesBidiRule(label)) {
			return false
		}
	}
	return true
}

// normalizeHostname maps fullwidth characters to ASCII, composes, drops the
// characters IDNA ignores and makes every full stop a dot.
func normalizeHostname(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 0xff01 && r <= 0xff5e {
			return r - 0xfee0
		}
		return r
	}, s)
	return strings.Map(func(r rune) rune {
		switch {
		case r == 0xad, r == 0x34f, r >= 0x180b && r <= 0x180d, r == 0x200b, r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0100 && r <= 0xe01ef:
			return -1
		case r == 0x3002, r == 0xff0e, r == 0xff61:
			return '.'
		}
		return r
	}, norm.NFC.String(s))
}

const punyBase = 36

func hasACEPrefix(label string) bool { return len(label) >= 4 && strings.EqualFold(label[:4], "xn--") }

func punyThreshold(k, bias int) int { return min(max(k-bias, 1), 26) }

func punyAdapt(delta, points int, first bool) int {
	if first {
		delta /= 700
	} else {
		delta /= 2
	}
	delta += delta / points
	k := 0
	for ; delta > 35*26/2; k += punyBase {
		delta /= 35
	}
	return k + 36*delta/(delta+38)
}

// punyDecode decodes a label's lowercase Punycode, without its prefix.
func punyDecode(s string) (string, bool) {
	var out []rune
	if at := strings.LastIndexByte(s, '-'); at > 0 {
		for _, r := range s[:at] {
			if r >= 0x80 {
				return "", false
			}
			out = append(out, r)
		}
		s = s[at+1:]
	} else if at == 0 {
		s = s[1:]
	}
	n, i, bias := 128, 0, 72
	for pos := 0; pos < len(s); {
		old, w := i, 1
		for k := punyBase; ; k += punyBase {
			if pos >= len(s) {
				return "", false
			}
			c := s[pos]
			pos++
			digit := 0
			switch {
			case c >= 'a' && c <= 'z':
				digit = int(c - 'a')
			case c >= '0' && c <= '9':
				digit = int(c-'0') + 26
			default:
				return "", false
			}
			if digit > (math.MaxInt32-i)/w {
				return "", false
			}
			i += digit * w
			t := punyThreshold(k, bias)
			if digit < t {
				break
			}
			if w > math.MaxInt32/(punyBase-t) {
				return "", false
			}
			w *= punyBase - t
		}
		size := len(out) + 1
		bias = punyAdapt(i-old, size, old == 0)
		n += i / size
		i %= size
		if n > unicode.MaxRune {
			return "", false
		}
		out = slices.Insert(out, i, rune(n))
		i++
	}
	return string(out), true
}

// punyLength is the length of a label's Punycode, without its prefix.
func punyLength(label string) int {
	points := []rune(label)
	basic := 0
	for _, r := range points {
		if r < 0x80 {
			basic++
		}
	}
	length, handled := basic, basic
	if basic > 0 {
		length++
	}
	n, delta, bias := rune(128), 0, 72
	for handled < len(points) {
		m := rune(math.MaxInt32)
		for _, r := range points {
			if r >= n {
				m = min(m, r)
			}
		}
		delta += int(m-n) * (handled + 1)
		n = m
		for _, r := range points {
			if r < n {
				delta++
			}
			if r != n {
				continue
			}
			q := delta
			for k := punyBase; ; k += punyBase {
				length++
				t := punyThreshold(k, bias)
				if q < t {
					break
				}
				q = (q - t) / (punyBase - t)
			}
			bias = punyAdapt(delta, handled+1, handled == basic)
			delta = 0
			handled++
		}
		delta++
		n++
	}
	return length
}

func isASCII(s string) bool { return !strings.ContainsFunc(s, func(r rune) bool { return r >= 0x80 }) }

// isPunyLabel is an A-label: Punycode of a valid label with a non-ASCII
// character.
func isPunyLabel(label string) bool {
	if !hasACEPrefix(label) {
		return false
	}
	body := strings.ToLower(label[4:])
	if strings.LastIndexByte(body, '-') == 0 {
		return false
	}
	decoded, ok := punyDecode(body)
	return ok && !isASCII(decoded) && isUnicodeLabel(decoded)
}

const (
	viramas = "\u094d\u09cd\u0a4d\u0acd\u0b4d\u0bcd\u0c4d\u0ccd\u0d3b\u0d3c\u0d4d\u0dca\u1b44\u1baa\u1bab\ua9c0" +
		"\U00011046\U0001107f\U000110b9\U00011133\U00011134\U000111c0\U00011235\U0001134d\U00011442\U000114c2" +
		"\U000115bf\U0001163f\U000116b6\U00011c3f\U00011d44\U00011d45"
	disallowed = "\u0640\u07fa\u302e\u302f\u3031\u3032\u3033\u3034\u3035\u303b"
	// Characters allowed whatever their category: separators, and the
	// exceptions of RFC 5892.
	permitted = "-+.,:/\u00b7\u0375\u05f3\u05f4\u200c\u200d\u30fb\u00df\u03c2\u06fd\u06fe\u0f0b\u3007"
)

func isUnicodeLabel(label string) bool {
	if !isASCII(label) && punyLength(label)+4 > 63 {
		return false
	}
	if hasRTL(label) && !satisfiesBidiRule(label) {
		return false
	}
	points := []rune(label)
	n := len(points)
	if n == 0 || points[0] == '-' || points[n-1] == '-' || (n >= 4 && points[2] == '-' && points[3] == '-') || unicode.IsMark(points[0]) {
		return false
	}
	at := func(i int) rune {
		if i < 0 || i >= n {
			return 0
		}
		return points[i]
	}
	japanese := false
	for i, r := range points {
		if strings.ContainsRune(disallowed, r) || !(unicode.In(r, unicode.L, unicode.Nd, unicode.Mn, unicode.Mc) || strings.ContainsRune(permitted, r)) {
			return false
		}
		japanese = japanese || unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han)
		before, after := at(i-1), at(i+1)
		ok := true
		switch r {
		case 0xb7: // middle dot, between two l
			ok = before == 'l' && after == 'l'
		case 0x375: // Greek keraia
			ok = unicode.Is(unicode.Greek, after)
		case 0x5f3, 0x5f4: // Hebrew geresh
			ok = unicode.Is(unicode.Hebrew, before)
		case 0x200c: // zero width non-joiner
			ok = before >= 0x80
		case 0x200d: // zero width joiner
			ok = before != 0 && strings.ContainsRune(viramas, before)
		}
		if !ok {
			return false
		}
	}
	return japanese || !strings.ContainsRune(label, 0x30fb) // katakana middle dot
}

// bidiClass is the direction class of a character, as far as the Bidi rule
// needs it.
func bidiClass(r rune) string {
	switch {
	case r >= '0' && r <= '9', r >= 0x6f0 && r <= 0x6f9:
		return "EN"
	case r >= 0x660 && r <= 0x669:
		return "AN"
	case unicode.Is(unicode.Mn, r):
		return "NSM"
	case unicode.Is(unicode.Hebrew, r):
		return "R"
	case unicode.In(r, unicode.Arabic, unicode.Syriac, unicode.Thaana, unicode.Mandaic):
		return "AL"
	case unicode.IsLetter(r):
		return "L"
	}
	return "ON"
}

func hasBidi(label string) bool {
	if hasACEPrefix(label) {
		decoded, ok := punyDecode(strings.ToLower(label[4:]))
		return ok && hasRTL(decoded)
	}
	return hasRTL(label)
}

func hasRTL(label string) bool {
	return strings.ContainsFunc(label, func(r rune) bool {
		class := bidiClass(r)
		return class == "R" || class == "AL" || class == "AN"
	})
}

func satisfiesBidiRule(label string) bool {
	rtl, european, arabic := false, false, false
	for i, r := range label {
		class := bidiClass(r)
		if i == 0 {
			if class != "L" && class != "R" && class != "AL" {
				return false
			}
			rtl = class != "L"
		}
		switch class {
		case "L":
			if rtl {
				return false
			}
		case "R", "AL", "AN":
			if !rtl {
				return false
			}
		}
		european = european || class == "EN"
		arabic = arabic || class == "AN"
	}
	return !(rtl && european && arabic)
}
