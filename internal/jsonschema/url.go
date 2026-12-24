package jsonschema

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// specialPort is the default port of a URL scheme the WHATWG URL standard
// calls special, "" for any other scheme.
func specialPort(scheme string) string {
	switch scheme {
	case "http", "ws":
		return "80"
	case "https", "wss":
		return "443"
	case "ftp":
		return "21"
	}
	return ""
}

func isScheme(s string) bool {
	for i, r := range s {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || !((r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.')) {
			return false
		}
	}
	return s != ""
}

// canParseURL is URL.canParse(value), or with relative
// URL.canParse(value, "http://example.com"): what the WHATWG URL parser
// takes, which is far more than net/url does. Only what makes the parser fail
// is read: the scheme, the host and the port. A non-ASCII host is normalized
// with NFKC, not checked against the full IDNA mapping table, so a rare one
// (right-to-left letters mixed with others, Punycode of such) can differ.
func canParseURL(value string, relative bool) bool {
	value = strings.TrimFunc(value, func(r rune) bool { return r <= ' ' })
	value = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(value)
	slash := func(r rune) bool { return r == '/' || r == '\\' }
	scheme, rest, ok := strings.Cut(value, ":")
	if !ok || !isScheme(scheme) {
		if !relative {
			return false
		}
		if len(value) < 2 || !slash(rune(value[0])) || !slash(rune(value[1])) {
			return true
		}
		return validAuthority(strings.TrimLeftFunc(value, slash), true)
	}
	scheme = strings.ToLower(scheme)
	switch {
	case scheme == "file":
		if len(rest) < 2 || !slash(rune(rest[0])) || !slash(rune(rest[1])) {
			return true
		}
		host := rest[2:]
		if i := strings.IndexAny(host, `/\?#`); i >= 0 {
			host = host[:i]
		}
		isDrive := len(host) == 2 && isScheme(host[:1]) && (host[1] == ':' || host[1] == '|')
		return host == "" || isDrive || validHost(host)
	case specialPort(scheme) != "":
		if relative && scheme == "http" && (len(rest) < 2 || !slash(rune(rest[0])) || !slash(rune(rest[1]))) {
			return true // relative to a base of the same scheme
		}
		return validAuthority(strings.TrimLeftFunc(rest, slash), true)
	case strings.HasPrefix(rest, "//"):
		return validAuthority(rest[2:], false)
	}
	return true
}

// validAuthority reads user info, host and port up to the path.
func validAuthority(s string, special bool) bool {
	end := "/?#"
	if special {
		end = `/\?#`
	}
	if i := strings.IndexAny(s, end); i >= 0 {
		s = s[:i]
	}
	at := strings.LastIndexByte(s, '@')
	host := s[at+1:]
	port, hasPort := "", false
	if i := strings.LastIndexByte(host, ':'); i > strings.LastIndexByte(host, ']') {
		// The host ends at the first colon outside brackets.
		if j := strings.IndexByte(host, ':'); !strings.HasPrefix(host, "[") {
			i = j
		}
		host, port, hasPort = host[:i], host[i+1:], true
	}
	if host == "" {
		return !special && at < 0 && !hasPort
	}
	if port != "" {
		if n, err := strconv.ParseUint(port, 10, 64); err != nil || n > 65535 {
			return false
		}
	}
	if strings.HasPrefix(host, "[") {
		return strings.HasSuffix(host, "]") && isIPv6(host[1:len(host)-1])
	}
	if special {
		return validHost(host)
	}
	return !strings.ContainsAny(host, "\x00\t\n\r #/:<>?@[\\]^|")
}

// isIPv6 is an IPv6 address without a zone.
func isIPv6(s string) bool {
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is6() && addr.Zone() == ""
}

// validHost reports whether the host of a special URL parses: a domain
// without forbidden characters, and a valid IPv4 address when it ends in a
// number.
func validHost(host string) bool {
	if strings.HasPrefix(host, "[") {
		return strings.HasSuffix(host, "]") && isIPv6(host[1:len(host)-1])
	}
	domain := lenientUnescape(host)
	if !utf8.ValidString(domain) {
		return false
	}
	domain = strings.ReplaceAll(strings.ToLower(norm.NFKC.String(domain)), "\u3002", ".")
	domain = strings.ReplaceAll(domain, "\u00ad", "")
	if domain == "" || strings.ContainsFunc(domain, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune("#/:<>?@[\\]^|%", r) || (r > 0x7f && !unicode.IsPrint(r))
	}) {
		return false
	}
	labels := strings.Split(strings.TrimSuffix(domain, "."), ".")
	bidi := slices.ContainsFunc(labels, hasBidi)
	for _, label := range labels {
		if strings.HasPrefix(label, "xn--") {
			if !isPunyLabel(label) {
				return false
			}
			label, _ = punyDecode(label[4:])
		}
		if bidi && label != "" && !satisfiesBidiRule(label) {
			return false
		}
	}
	last := labels[len(labels)-1]
	if _, ok := ipv4Number(last); !ok && (last == "" || strings.Trim(last, "0123456789") != "") {
		return true
	}
	if len(labels) > 4 {
		return false
	}
	for i, label := range labels {
		n, ok := ipv4Number(label)
		limit := uint64(255)
		if i == len(labels)-1 {
			limit = 1<<(8*(5-len(labels))) - 1
		}
		if !ok || n > limit {
			return false
		}
	}
	return true
}

// ipv4Number is one part of an IPv4 address: decimal, 0x hexadecimal or 0
// octal.
func ipv4Number(s string) (uint64, bool) {
	base := 10
	if strings.HasPrefix(s, "0x") {
		s, base = s[2:], 16
		if s == "" {
			return 0, true
		}
	} else if len(s) > 1 && s[0] == '0' {
		s, base = s[1:], 8
	}
	n, err := strconv.ParseUint(s, base, 64)
	return n, err == nil && !strings.ContainsAny(s, "+-_")
}

// lenientUnescape decodes the percent-encoded bytes and leaves a malformed
// one as it is.
func lenientUnescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
