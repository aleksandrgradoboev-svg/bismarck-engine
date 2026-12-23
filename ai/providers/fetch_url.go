package providers

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// errInvalidURL is the TypeError `new URL(...)` throws for a URL the WHATWG
// URL parser refuses.
var errInvalidURL = errors.New("Invalid URL")

// specialSchemePorts are the WHATWG URL Standard's special schemes but file,
// each with its default port.
var specialSchemePorts = map[string]int{"http": 80, "https": 443, "ws": 80, "wss": 443, "ftp": 21}

// sdkJoinURL is the string an SDK adapter's request URL is parsed from: its
// base URL and an endpoint path that starts with a slash, joined as
// @anthropic-ai/sdk's and openai's buildURL join them — the path's slash
// dropped when the base ends with one — and as @google/genai's constructUrl
// does, which drops one trailing slash from the base and joins with a slash:
// the same string. One slash goes, so a base that ends in two sends a path
// with an empty segment, "/v1//chat/completions". (pi-messages strips every
// trailing slash itself.)
func sdkJoinURL(base, path string) string {
	if strings.HasSuffix(base, "/") {
		return base + strings.TrimPrefix(path, "/")
	}
	return base + path
}

// openaiRequestURL is the URL openai 7.59.0's buildURL makes of a base URL and
// an endpoint path, as fetch sends it. A base URL with a query — a gateway
// that wants "?api-version=…" on every request — has the path joined to its
// path, and its query put after it, re-encoded:
//
//   - Object.fromEntries of the base's search params, so one value for each
//     name (the last), array-index names first, written by the SDK's qs with
//     everything but RFC 3986's unreserved characters percent-encoded;
//   - or, when a name repeats, URLSearchParams' own encoding (a space is "+"),
//     the names given once first and then every value of the repeated ones.
//
// Any fragment is dropped. A base URL without a "?" is joined as a string
// (sdkJoinURL).
func openaiRequestURL(base, path string) (string, error) {
	if !strings.Contains(base, "?") {
		return requestURL(sdkJoinURL(base, path))
	}
	parsed, err := requestURL(base)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(parsed)
	if err != nil {
		return "", errInvalidURL
	}
	params := parseURLSearchParams(u.RawQuery)
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	joined, err := requestURL(sdkJoinURL(u.String(), path))
	if err != nil || len(params) == 0 {
		return joined, err
	}
	count := map[string]int{}
	var once []urlSearchParam // Object.fromEntries: a name's first place, its last value
	for _, p := range params {
		if count[p.name]++; count[p.name] == 1 {
			once = append(once, p)
			continue
		}
		once[slices.IndexFunc(once, func(o urlSearchParam) bool { return o.name == p.name })].value = p.value
	}
	slices.SortStableFunc(once, func(a, b urlSearchParam) int {
		an, aIndex := jstext.ArrayIndexKey(a.name)
		bn, bIndex := jstext.ArrayIndexKey(b.name)
		switch {
		case aIndex && bIndex:
			return cmp.Compare(an, bn)
		case aIndex:
			return -1
		case bIndex:
			return 1
		}
		return 0
	})
	encode := rfc3986Encode
	if len(once) < len(params) {
		encode = formEncode
		once = slices.DeleteFunc(once, func(p urlSearchParam) bool { return count[p.name] > 1 })
		for _, p := range params {
			if count[p.name] > 1 {
				once = append(once, p)
			}
		}
	}
	pairs := make([]string, len(once))
	for i, p := range once {
		pairs[i] = encode(p.name) + "=" + encode(p.value)
	}
	return joined + "?" + strings.Join(pairs, "&"), nil
}

type urlSearchParam struct{ name, value string }

// parseURLSearchParams is `new URLSearchParams(query)`: "&"-separated pairs,
// empty ones skipped, split at the first "=", "+" a space, percent escapes
// decoded where they are whole and left where they are not, the bytes read as
// UTF-8 with U+FFFD for what is not.
func parseURLSearchParams(query string) []urlSearchParam {
	decode := func(s string) string {
		out := make([]byte, 0, len(s))
		for i := 0; i < len(s); i++ {
			switch {
			case s[i] == '+':
				out = append(out, ' ')
			case s[i] == '%' && i+2 < len(s):
				if b, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
					out = append(out, b[0])
					i += 2
					continue
				}
				out = append(out, '%')
			default:
				out = append(out, s[i])
			}
		}
		return jstext.DecodeUTF8(out)
	}
	var params []urlSearchParam
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		params = append(params, urlSearchParam{decode(name), decode(value)})
	}
	return params
}

// rfc3986Encode percent-encodes every byte of s but RFC 3986's unreserved
// characters, as the SDK's qs writes a name or a value.
func rfc3986Encode(s string) string { return percentEncodeBut(s, "-._~") }

// formEncode is the application/x-www-form-urlencoded serializer's encoding of
// a name or a value, URLSearchParams.toString()'s: a space is "+".
func formEncode(s string) string {
	return strings.ReplaceAll(percentEncodeBut(s, "*-._ "), " ", "+")
}

// percentEncodeBut percent-encodes every byte of s but ASCII letters, digits
// and the bytes of keep.
func percentEncodeBut(s, keep string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// requestURL is the URL a request an adapter built from rawURL is sent to:
// what pi's `new URL(rawURL)` — the WHATWG URL parser, which every adapter's
// request URL goes through — makes of it, as net/url can hold it; or
// errInvalidURL where that parser refuses it, as far as net/url tells: a URL
// with no scheme, one net/url cannot parse, a special one with no host, or a
// port past 65535.
//
// net/url parses rawURL after the WHATWG parser's own handling of its input
// (whatwgURLInput). A special URL (http, https, ws, wss, ftp) is then held as
// that parser holds it: its host lowercased (ASCII), its port normalized — a
// default port dropped, leading zeros too — and an empty path read as "/".
//
// The parsers still differ elsewhere, and there the port reads as net/url
// (testdata/base-url tags each measured case): dot segments stay in the path,
// an IPv4 shorthand or a part past 255 is a host name, a pipe in the path is
// escaped, a malformed percent escape or a space in the userinfo is refused,
// and a query or fragment in the base URL stays where the string puts it
// (openaiRequestURL moves it for the openai adapters).
func requestURL(rawURL string) (string, error) {
	u, err := url.Parse(whatwgURLInput(rawURL))
	if err != nil || u.Scheme == "" {
		return "", errInvalidURL
	}
	defaultPort, special := specialSchemePorts[u.Scheme]
	if !special {
		return u.String(), nil
	}
	host := u.Hostname()
	if host == "" {
		return "", errInvalidURL
	}
	host = asciiLower(host)
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n > 65535 {
			return "", errInvalidURL
		}
		if n != defaultPort {
			host += ":" + strconv.Itoa(n)
		}
	}
	u.Host = host
	if u.Path == "" {
		u.Path = "/" // a special URL's path is never empty
	}
	// An empty username and password are no credentials, and serialize as
	// nothing (net/http would send them as Basic auth).
	if u.User != nil && u.User.Username() == "" {
		if password, _ := u.User.Password(); password == "" {
			u.User = nil
		}
	}
	return u.String(), nil
}

// fetchCredentialsError is the TypeError undici's fetch throws, sending
// nothing, for a request URL that includes credentials (a username or a
// password): "Request cannot be constructed from a URL that includes
// credentials: " and the URL's href.
type fetchCredentialsError struct{ href string }

func (e *fetchCredentialsError) Error() string {
	return "Request cannot be constructed from a URL that includes credentials: " + e.href
}

// fetchRefusal is the error undici's fetch refuses req with before it sends
// anything, or nil: a URL with credentials (fetchCredentialsError). It
// applies only to a request the port's own client sends; a custom
// HTTPClient, pi's custom fetch, takes whatever it is handed.
func fetchRefusal(req *http.Request) error {
	if req.URL.User != nil {
		return &fetchCredentialsError{href: req.URL.String()}
	}
	return nil
}

// whatwgURLInput is rawURL as the WHATWG basic URL parser reads it before
// net/url can: leading and trailing C0 controls and spaces stripped, and
// every tab, LF and CR removed; for a special scheme but file, the run of
// slashes and backslashes after "scheme:" read as the authority's "//" and a
// backslash before the query or fragment as a path "/"; then any other C0
// control, or DEL, percent-encoded, as the parser encodes one wherever it may
// stand (in a scheme or host, where it may not, net/url refuses the escape).
func whatwgURLInput(s string) string {
	start, end := 0, len(s)
	for start < end && s[start] <= ' ' {
		start++
	}
	for end > start && s[end-1] <= ' ' {
		end--
	}
	s = s[start:end]
	if strings.ContainsAny(s, "\t\n\r") {
		s = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(s)
	}
	if scheme, rest, ok := urlScheme(s); ok {
		if _, special := specialSchemePorts[scheme]; special {
			rest = strings.TrimLeft(rest, `/\`)
			end := strings.IndexAny(rest, "?#")
			if end < 0 {
				end = len(rest)
			}
			rest = strings.ReplaceAll(rest[:end], `\`, "/") + rest[end:]
			s = scheme + "://" + rest
		}
	}
	return percentEncodeControls(s)
}

// urlScheme splits s at the end of a leading URL scheme — an ASCII letter,
// then letters, digits, "+", "-" and "." up to a ":" — lowercased, and
// reports whether it has one.
func urlScheme(s string) (scheme, rest string, ok bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case i > 0 && ('0' <= c && c <= '9' || c == '+' || c == '-' || c == '.'):
		case i > 0 && c == ':':
			return asciiLower(s[:i]), s[i+1:], true
		default:
			return "", s, false
		}
	}
	return "", s, false
}

// percentEncodeControls percent-encodes each C0 control and DEL in s, with
// uppercase hex digits as the WHATWG parser writes them.
func percentEncodeControls(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			b.WriteString(s[last:i])
			fmt.Fprintf(&b, "%%%02X", c)
			last = i + 1
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// asciiLower lowercases the ASCII letters of s, as the WHATWG host parser
// does; anything else it leaves as it is.
func asciiLower(s string) string {
	i := strings.IndexFunc(s, func(r rune) bool { return 'A' <= r && r <= 'Z' })
	if i < 0 {
		return s
	}
	b := []byte(s)
	for ; i < len(b); i++ {
		if 'A' <= b[i] && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}
