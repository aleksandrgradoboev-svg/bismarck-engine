package codemode

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// The ranker behind tool discovery: Okapi BM25 over a tool's name, its
// description and parameters, and its namespace's text (pi's ranking.ts).
// Hosts search through SearchCatalog.

// searchDocument is a tool as the ranker sees it.
type searchDocument struct {
	name string
	// text is the description and the parameters' names and descriptions; not
	// the name, which the ranker reads from name.
	text string
	// namespaceText is the name, description and instructions of the tool's
	// namespace.
	namespaceText string
}

const (
	bm25K1 = 1.2
	bm25B  = 0.75
	// nameWeight: a query term in the name counts this many times its IDF. The
	// text part of a term is at most bm25K1+1 (2.2) times its IDF and about 1
	// for a single mention, so a name match beats any number of mentions.
	nameWeight = 3
	// namespaceWeight: a query term in the namespace text counts this many
	// times its IDF. Every tool of the namespace shares it, so it helps find
	// the namespace but not the tool in it.
	namespaceWeight = 0.5
)

// indexedDocument is a document split into the fields the ranker weighs
// differently.
type indexedDocument struct {
	name string
	// nameTerms: mcp, app, thread, read for mcp__app__thread_read.
	nameTerms map[string]bool
	// localNameTerms are the terms after the last "__", the part models say.
	localNameTerms []string
	textCounts     map[string]int
	textLength     float64
	namespaceTerms map[string]bool
}

func termSet(text string) map[string]bool {
	set := map[string]bool{}
	for _, term := range tokenize(text) {
		set[term] = true
	}
	return set
}

func indexDocument(document searchDocument) indexedDocument {
	counts := map[string]int{}
	terms := tokenize(document.text)
	for _, term := range terms {
		counts[term]++
	}
	return indexedDocument{
		name:           document.name,
		nameTerms:      termSet(document.name),
		localNameTerms: tokenize(document.name[strings.LastIndex("__"+document.name, "__"):]),
		textCounts:     counts,
		textLength:     float64(len(terms)),
		namespaceTerms: termSet(document.namespaceText),
	}
}

// rankDocuments are the indices of the best matches, best first; ties keep
// document order. It is BM25 (k1 1.2, b 0.75) over text, with the name and
// the namespace as separate fields:
//   - A tool that matches more of the query's terms, in any field, ranks above
//     one that matches fewer, whatever their scores: for "screenshot window" a
//     tool whose description has both words beats one named window.
//   - A query term in the name scores more than any number of mentions in the
//     text.
//   - A tool whose whole local name (after the last "__") is in the query gets
//     a bonus worth one more match of every query term, so among tools matching
//     as many terms "peekaboo app" finds mcp__peekaboo__app over tools that
//     only mention the words.
//   - A query that is exactly a tool's name, or its name after a "__", ranks
//     that tool first, before coverage.
//
// Only text is length-normalized, so a long name or long namespace
// instructions do not lower a tool's score. Leave namespaceText out when every
// document shares one namespace: its words would match every document.
func rankDocuments(query string, documents []searchDocument, limit int) []int {
	var queryTerms []string
	for _, term := range tokenize(query) {
		if !slices.Contains(queryTerms, term) {
			queryTerms = append(queryTerms, term)
		}
	}
	if len(queryTerms) == 0 || len(documents) == 0 || limit <= 0 {
		return nil
	}
	indexed := make([]indexedDocument, len(documents))
	averageLength := 0.0
	for i, document := range documents {
		indexed[i] = indexDocument(document)
		averageLength += indexed[i].textLength
	}
	averageLength /= float64(len(indexed))
	if averageLength == 0 {
		averageLength = 1
	}
	idf := make([]float64, len(queryTerms))
	fullNameBonus := 0.0
	for i, term := range queryTerms {
		frequency := 0.0
		for _, document := range indexed {
			if document.nameTerms[term] || document.textCounts[term] > 0 || document.namespaceTerms[term] {
				frequency++
			}
		}
		idf[i] = math.Log(1 + (float64(len(indexed))-frequency+0.5)/(frequency+0.5))
		fullNameBonus += idf[i]
	}
	exactQuery := normalizeName(query)
	type match struct {
		index   int
		score   float64
		covered int
		exact   bool
	}
	var matches []match
	for i, document := range indexed {
		norm := bm25K1 * (1 - bm25B + (bm25B*document.textLength)/averageLength)
		m := match{index: i, exact: isExactNameQuery(exactQuery, document.name)}
		for t, term := range queryTerms {
			count := float64(document.textCounts[term])
			weight := 0.0
			if document.nameTerms[term] {
				weight += nameWeight
			}
			if document.namespaceTerms[term] {
				weight += namespaceWeight
			}
			weight += (count * (bm25K1 + 1)) / (count + norm)
			if weight > 0 {
				m.covered++
			}
			m.score += idf[t] * weight
		}
		if m.score == 0 {
			continue
		}
		if local := document.localNameTerms; len(local) > 0 &&
			!slices.ContainsFunc(local, func(term string) bool { return !slices.Contains(queryTerms, term) }) {
			m.score += fullNameBonus
		}
		matches = append(matches, m)
	}
	slices.SortStableFunc(matches, func(x, y match) int {
		if x.exact != y.exact {
			if x.exact {
				return -1
			}
			return 1
		}
		return cmp.Or(y.covered-x.covered, cmp.Compare(y.score, x.score))
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]int, len(matches))
	for i, m := range matches {
		out[i] = m.index
	}
	return out
}

var searchStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "for": true, "from": true, "in": true, "is": true, "it": true, "of": true,
	"on": true, "or": true, "that": true, "the": true, "this": true, "to": true, "with": true,
}

var (
	camelLower  = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	camelUpper  = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
	sibilantEnd = regexp.MustCompile(`(ches|shes|sses|xes|zes)$`)
)

// tokenize is Unicode word segmentation with identifier boundaries and English
// stop words and singular forms.
func tokenize(text string) []string {
	text = norm.NFC.String(text)
	text = camelLower.ReplaceAllString(text, "$1 $2")
	text = camelUpper.ReplaceAllString(text, "$1 $2")
	var terms []string
	for _, word := range words(jstext.ToLower(text)) {
		if searchStopWords[word] {
			continue
		}
		if strings.IndexFunc(word, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
			word = stem(word)
		}
		terms = append(terms, word)
	}
	return terms
}

// unspacedScripts are written without spaces between words.
var unspacedScripts = []*unicode.RangeTable{
	unicode.Han, unicode.Hiragana, unicode.Bopomofo, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar,
	unicode.Tai_Le, unicode.New_Tai_Lue, unicode.Tai_Tham, unicode.Tai_Viet, unicode.Ahom,
}

// words are the words of lowercased text by the default Unicode rules (UAX #29)
// for letters, marks and digits: a run of letters and digits with their marks is
// one word, a run of Katakana another, and anything else separates words. pi
// segments with ICU, whose dictionaries also find the words of scripts written
// without spaces (Chinese, Japanese, Thai); here each of their characters is a
// word, so a query still finds a text sharing its characters.
func words(text string) []string {
	const (
		none = iota
		run
		katakana
		single
	)
	var out []string
	start, state := 0, none
	flush := func(end int) {
		if state != none {
			out = append(out, text[start:end])
		}
		state = none
	}
	for i, r := range text {
		next := none
		switch {
		case unicode.Is(unicode.M, r):
			// A mark belongs to the word before it; alone it is no word.
			continue
		case unicode.In(r, unspacedScripts...) && !unicode.Is(unicode.Nd, r):
			next = single
		case unicode.Is(unicode.Katakana, r) && unicode.IsLetter(r), r == 'ー', r == 'ｰ':
			next = katakana
		case unicode.IsLetter(r), unicode.Is(unicode.Nd, r), unicode.Is(unicode.Nl, r):
			next = run
		}
		if next == state && next != single {
			continue
		}
		flush(i)
		start, state = i, next
	}
	flush(len(text))
	return out
}

// stem is a naive singular form, so issues matches issue and searches matches
// search.
func stem(term string) string {
	switch {
	case len(term) > 4 && strings.HasSuffix(term, "ies"):
		return term[:len(term)-3] + "y"
	case len(term) > 4 && sibilantEnd.MatchString(term):
		return term[:len(term)-2]
	case len(term) > 3 && strings.HasSuffix(term, "s") && !strings.HasSuffix(term, "ss"):
		return term[:len(term)-1]
	}
	return term
}

// normalizeName is lowercase with every UTF-16 code unit invalid in script
// identifiers as "_", so dev-radius matches dev_radius.
func normalizeName(name string) string {
	var b strings.Builder
	for _, r := range jstext.ToLower(jstext.Trim(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '$':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("__")
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// isExactNameQuery reports whether the whole normalized query is the tool's
// name: its full name or a suffix after a "__" separator, so thread_read and
// app__thread_read both name mcp__app__thread_read.
func isExactNameQuery(query, name string) bool {
	normalized := normalizeName(name)
	return normalized == query || strings.HasSuffix(normalized, "__"+query)
}

// toolSearchText is the search text of a tool: its description and its
// parameters' names and descriptions, following local $refs. The ranker reads
// the name from the document's name.
func toolSearchText(tool DiscoveryTool) string {
	parts := []string{tool.Description}
	if schema, ok := parseOrdered(tool.InputSchema); ok {
		seen := map[*schemaObject]bool{}
		if object, isObject := schema.(*schemaObject); isObject {
			seen[object] = true
		}
		parts = schemaText(schema, schema, parts, seen)
	}
	parts = slices.DeleteFunc(parts, func(part string) bool { return jstext.Trim(part) == "" })
	return strings.Join(parts, " ")
}

// schemaText appends schema descriptions and property names, recursively,
// following local $refs into root. seen holds the subschemas already reached
// through a reference, so recursive and shared definitions are read once, and
// definitions no property references are not read.
func schemaText(value, root any, parts []string, seen map[*schemaObject]bool) []string {
	schema, ok := value.(*schemaObject)
	if !ok {
		return parts
	}
	if ref, ok := schema.get("$ref").(string); ok {
		if target, ok := resolveOrderedRef(ref, root); ok {
			if object, ok := target.(*schemaObject); ok && !seen[object] {
				seen[object] = true
				parts = schemaText(object, root, parts, seen)
			}
		}
	}
	if description, ok := schema.get("description").(string); ok {
		parts = append(parts, description)
	}
	if properties, ok := schema.get("properties").(*schemaObject); ok {
		for _, name := range properties.keys {
			parts = append(parts, name)
			parts = schemaText(properties.values[name], root, parts, seen)
		}
	}
	parts = schemaText(schema.get("items"), root, parts, seen)
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		variants, _ := schema.get(key).([]any)
		for _, variant := range variants {
			parts = schemaText(variant, root, parts, seen)
		}
	}
	return parts
}
