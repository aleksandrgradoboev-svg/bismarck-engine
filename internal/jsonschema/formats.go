package jsonschema

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// Formats are the formats JSON Schema 2020-12 defines, by name, plus url and
// json-pointer-uri-fragment, as pi checks them (packages/schema/src/formats).
var Formats = map[string]func(string) bool{
	"date":                      isDate,
	"date-time":                 isDateTime,
	"duration":                  durationPattern,
	"email":                     emailPattern,
	"hostname":                  isHostname,
	"idn-email":                 func(s string) bool { return idnEmailPattern(norm.NFC.String(s)) },
	"idn-hostname":              isIDNHostname,
	"ipv4":                      ipv4Pattern,
	"ipv6":                      ipv6Pattern,
	"iri":                       isIRI,
	"iri-reference":             isIRIReference,
	"json-pointer":              jsonPointerPattern,
	"json-pointer-uri-fragment": jsonPointerFragmentPattern,
	"regex":                     isRegex,
	"relative-json-pointer":     relativeJSONPointerPattern,
	"time":                      isTime,
	"uri":                       uriPattern,
	"uri-reference":             uriReferencePattern,
	"uri-template":              uriTemplatePattern,
	"url":                       func(s string) bool { return canParseURL(s, false) },
	"uuid":                      uuidPattern,
}

var datePattern = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)$`)

func isDate(s string) bool {
	m := datePattern.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	year, month, day := atoi(m[1]), atoi(m[2]), atoi(m[3])
	if month < 1 || month > 12 {
		return false
	}
	days := []int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[month-1]
	if month == 2 && year%4 == 0 && (year%100 != 0 || year%400 == 0) {
		days = 29
	}
	return day >= 1 && day <= days
}

// atoi reads digits a pattern matched, 0 for none.
func atoi(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}

func isDateTime(s string) bool {
	parts := strings.Split(strings.ReplaceAll(s, "t", "T"), "T")
	return len(parts) == 2 && isDate(parts[0]) && isTime(parts[1])
}

var timePattern = regexp.MustCompile(`^(\d\d):(\d\d):(\d\d)(?:\.\d+)?(?:[Zz]|([+-])(\d\d):(\d\d))$`)

func isTime(s string) bool {
	m := timePattern.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	hour, minute, second := atoi(m[1]), atoi(m[2]), atoi(m[3])
	zoneHour, zoneMinute := atoi(m[5]), atoi(m[6])
	if hour > 23 || minute > 59 || second > 60 || zoneHour > 23 || zoneMinute > 59 {
		return false
	}
	if second < 60 {
		return true
	}
	// A leap second is the last second of a UTC day.
	zone := zoneHour*60 + zoneMinute
	if m[4] == "-" {
		zone = -zone
	}
	return (hour*60+minute-zone+2*1440)%1440 == 1439
}

var (
	invalidIRI          = regexp.MustCompile("[\\x00-\\x20<>^`{|}\\\\]")
	invalidIRIReference = regexp.MustCompile(`[\x00-\x20\x7F\\]`)
	ipvFuture           = regexp.MustCompile(`\[[vV][0-9a-fA-F]+\.[^\]]+\]`)
	schemelessAuthority = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+\-.]*//`)
	percentEncoded      = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
)

func malformedPercent(s string) bool {
	return strings.Count(s, "%") != len(percentEncoded.FindAllStringIndex(s, -1))
}

func isIRI(s string) bool {
	if invalidIRI.MatchString(s) || malformedPercent(s) {
		return false
	}
	// The URL parser refuses an IPvFuture address, which RFC 3987 allows.
	if at := ipvFuture.FindStringIndex(s); at != nil && len(s) < 2048 {
		s = s[:at[0]] + "[::1]" + s[at[1]:]
	}
	return canParseURL(s, false)
}

func isIRIReference(s string) bool {
	return !invalidIRIReference.MatchString(s) && !malformedPercent(s) && !schemelessAuthority.MatchString(s) && canParseURL(s, true)
}
