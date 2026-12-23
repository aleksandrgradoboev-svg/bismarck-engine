// Package pathspell knows the spellings under which a path that a model
// typed may name an existing file, and Node's reading of file:// URLs. Port
// of what pi's coding-agent path-utils.ts and durable path-utils.ts share
// (upstream d5d8eb72, 93529941, 8555976a, 91b9b157, ef38d684).
package pathspell

import (
	"errors"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	unicodeSpaces = regexp.MustCompile(`[\x{00A0}\x{2000}-\x{200A}\x{202F}\x{205F}\x{3000}]`)
	amPMDot       = regexp.MustCompile(`(?i) (AM|PM)\.`)
)

const (
	narrowNoBreakSpace = "\u202F"
	curlyApostrophe    = "\u2019"
)

// Forms is path's variants, then those of path with its Unicode spaces as
// plain ones: as many for every path, in that order, repeats included. The
// first is path as written.
func Forms(path string) []string {
	return append(variants(path), variants(unicodeSpaces.ReplaceAllString(path, " "))...)
}

// variants is path and the spellings macOS gives names a model types
// otherwise: a narrow no-break space before AM/PM in screenshot names,
// decomposed (NFD) accents, and a curly apostrophe. They are only looked up,
// never written.
func variants(path string) []string {
	decomposed := norm.NFD.String(path)
	return []string{
		path,
		amPMDot.ReplaceAllString(path, narrowNoBreakSpace+"$1."),
		decomposed,
		strings.ReplaceAll(path, "'", curlyApostrophe),
		strings.ReplaceAll(decomposed, "'", curlyApostrophe),
	}
}

// IsFileURL reports whether path is given as a file:// URL.
func IsFileURL(path string) bool { return strings.HasPrefix(path, "file://") }

// URLForms is the changed spellings of a file URL: the forms of its decoded
// path, name by name, each name written back percent-encoded, so its `%`,
// `\`, `?`, `#`, tab or an encoded `/` stays part of it, and the host and a
// drive (`C:`) stay as they are. It fails for a malformed URL.
func URLForms(href string) ([]string, error) {
	u, err := parseFileURL(href)
	if err != nil {
		return nil, err
	}
	raw := strings.Split(u.path, "/")
	names := make([][]string, len(raw))
	for i, name := range raw {
		decoded, err := decodeComponent(name)
		if err != nil {
			return nil, err
		}
		names[i] = Forms(decoded)
	}
	var changed []string
	encoded := make([]string, len(names))
	for form := 1; form < len(names[0]); form++ {
		same := true
		for i, name := range names {
			same = same && name[form] == name[0]
			encoded[i] = encodeName(name[form])
		}
		if !same {
			changed = append(changed, "file://"+u.host+strings.Join(encoded, "/")+u.suffix)
		}
	}
	return changed, nil
}

type fileURL struct {
	host string
	path string // percent-encoded, starting with "/"
	// suffix is the query and fragment, which name no file.
	suffix string
}

var (
	errInvalidURL   = errors.New("Invalid URL")
	errMalformedURI = errors.New("URI malformed")
)

// parseFileURL splits a file:// URL as the URL constructor does.
func parseFileURL(href string) (fileURL, error) {
	if !IsFileURL(href) {
		return fileURL{}, errInvalidURL
	}
	rest := strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(href[len("file://"):])
	rest = strings.TrimRightFunc(rest, func(r rune) bool { return r <= ' ' })
	var u fileURL
	if i := strings.IndexAny(rest, "?#"); i != -1 {
		rest, u.suffix = rest[:i], rest[i:]
	}
	rest = strings.ReplaceAll(rest, `\`, "/")
	host, path, _ := strings.Cut(rest, "/")
	if isDrive(strings.Replace(host, "|", ":", 1)) {
		host, path = "", rest
	}
	if host = strings.ToLower(host); host == "localhost" {
		host = ""
	}
	if strings.ContainsAny(host, " %:@<>^|[]") {
		return fileURL{}, errInvalidURL
	}
	u.host, u.path = host, "/"+resolveDots(path)
	return u, nil
}

// resolveDots drops the "." and ".." names of a URL path (without its leading
// slash), which never climb over a drive, and spells the drive "C|" as "C:".
func resolveDots(path string) string {
	names := strings.Split(path, "/")
	var kept []string
	for i, name := range names {
		if i == 0 && len(name) == 2 && name[1] == '|' && isDrive(name[:1]+":") {
			name = name[:1] + ":"
		}
		switch strings.ReplaceAll(strings.ToLower(name), "%2e", ".") {
		case "..":
			if len(kept) > 1 || (len(kept) == 1 && !isDrive(kept[0])) {
				kept = kept[:len(kept)-1]
			}
		case ".":
		default:
			kept = append(kept, name)
			continue
		}
		if i == len(names)-1 {
			kept = append(kept, "") // a folder: the path keeps its last slash
		}
	}
	return strings.Join(kept, "/")
}

func isDrive(s string) bool {
	return len(s) == 2 && s[1] == ':' && (s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z')
}

// decodeComponent is JavaScript's decodeURIComponent.
func decodeComponent(s string) (string, error) {
	decoded, err := url.PathUnescape(s)
	if err != nil || !utf8.ValidString(decoded) {
		return "", errMalformedURI
	}
	return decoded, nil
}

// encodeName is JavaScript's encodeURIComponent, with ":" kept for drives.
func encodeName(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', strings.IndexByte("-_.!~*'():", c) != -1:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

// FileURLPath is Node's fileURLToPath: the local path a file:// URL names.
func FileURLPath(href string) (string, error) {
	return fileURLPath(href, runtime.GOOS == "windows")
}

func fileURLPath(href string, windows bool) (string, error) {
	u, err := parseFileURL(href)
	if err != nil {
		return "", err
	}
	lower := strings.ToLower(u.path)
	if windows {
		if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
			return "", errors.New(`File URL path must not include encoded \ or / characters`)
		}
	} else {
		if u.host != "" {
			return "", errors.New(`File URL host must be "localhost" or empty on ` + runtime.GOOS)
		}
		if strings.Contains(lower, "%2f") {
			return "", errors.New("File URL path must not include encoded / characters")
		}
	}
	path, err := decodeComponent(u.path)
	if err != nil || !windows {
		return path, err
	}
	path = strings.ReplaceAll(path, "/", `\`)
	if u.host != "" {
		return `\\` + u.host + path, nil
	}
	if len(path) < 3 || !isDrive(path[1:3]) {
		return "", errors.New("File URL path must be absolute")
	}
	return path[1:], nil
}
