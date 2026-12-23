// Package editmatch applies exact-text edits to a file's content, as pi's
// edit-diff.ts does: exact matching, then whitespace- and Unicode-tolerant
// matching, with the uniqueness, overlap and no-change checks. pi's coding
// agent and pi-durable share this core, and so do the coding and durable
// edit tools here.
package editmatch

import (
	"fmt"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Edit is a single OldText→NewText replacement.
type Edit struct {
	OldText string
	NewText string
}

// NormalizeToLF turns CRLF and lone CR line endings into LF.
func NormalizeToLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// DetectLineEnding returns CRLF only if the first CRLF precedes the first bare
// LF.
func DetectLineEnding(s string) string {
	crlfIdx := strings.Index(s, "\r\n")
	lfIdx := strings.Index(s, "\n")
	if lfIdx == -1 || crlfIdx == -1 {
		return "\n"
	}
	if crlfIdx < lfIdx {
		return "\r\n"
	}
	return "\n"
}

// RestoreLineEndings turns LF back into ending.
func RestoreLineEndings(s, ending string) string {
	if ending == "\r\n" {
		return strings.ReplaceAll(s, "\n", "\r\n")
	}
	return s
}

// NormalizeForFuzzyMatch normalizes text for whitespace/Unicode-tolerant matching
// (port of pi's normalizeForFuzzyMatch, edit-diff.ts:34). It applies Unicode NFKC,
// strips trailing per-line whitespace (JS trimEnd set), and folds smart quotes,
// dashes, and exotic spaces to ASCII.
func NormalizeForFuzzyMatch(text string) string {
	text = norm.NFKC.String(text)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = jstext.TrimEnd(line)
	}
	joined := strings.Join(lines, "\n")
	return strings.Map(func(r rune) rune {
		switch r {
		case '‘', '’', '‚', '‛':
			return '\''
		case '“', '”', '„', '‟':
			return '"'
		case '‐', '‑', '‒', '–', '—', '―', '−':
			return '-'
		case ' ', ' ', ' ', ' ', ' ', ' ', ' ',
			' ', ' ', ' ', ' ', ' ', '　':
			return ' '
		}
		return r
	}, joined)
}

type fuzzyMatch struct {
	found       bool
	index       int // byte offset into the content used for replacement
	matchLength int // byte length of the match
	usedFuzzy   bool
}

// fuzzyFindText finds oldText in content, trying exact match then fuzzy
// (normalized) match (port of fuzzyFindText). When fuzzy, indices/lengths are in
// the normalized content space.
func fuzzyFindText(content, oldText string) fuzzyMatch {
	if i := strings.Index(content, oldText); i != -1 {
		return fuzzyMatch{found: true, index: i, matchLength: len(oldText), usedFuzzy: false}
	}
	fuzzyContent := NormalizeForFuzzyMatch(content)
	fuzzyOldText := NormalizeForFuzzyMatch(oldText)
	if i := strings.Index(fuzzyContent, fuzzyOldText); i != -1 {
		return fuzzyMatch{found: true, index: i, matchLength: len(fuzzyOldText), usedFuzzy: true}
	}
	return fuzzyMatch{found: false, index: -1}
}

func countFuzzyOccurrences(content, oldText string) int {
	fuzzyContent, fuzzyOldText := NormalizeForFuzzyMatch(content), NormalizeForFuzzyMatch(oldText)
	if fuzzyOldText == "" {
		// Text of spaces only: pi's split("") counts UTF-16 code units, less one.
		return jstext.UTF16Len(fuzzyContent) - 1
	}
	return strings.Count(fuzzyContent, fuzzyOldText)
}

// Replacement of Length bytes at Index with NewText (pi TextReplacement).
type Replacement struct {
	Index   int
	Length  int
	NewText string
}

type matchedEdit struct {
	Replacement
	editIndex int
}

// splitLinesWithEndings splits content into lines that keep their trailing "\n"
// (port of pi's /[^\n]*\n|[^\n]+/g). A trailing "\n" yields no empty final
// element, and "" yields no elements — unlike strings.Split on "\n".
func splitLinesWithEndings(content string) []string {
	var out []string
	for i := 0; i < len(content); {
		if j := strings.IndexByte(content[i:], '\n'); j == -1 {
			out = append(out, content[i:])
			break
		} else {
			out = append(out, content[i:i+j+1])
			i += j + 1
		}
	}
	return out
}

type lineSpan struct{ start, end int }

// getLineSpans returns the byte [start,end) span of each line (with ending).
func getLineSpans(content string) []lineSpan {
	lines := splitLinesWithEndings(content)
	spans := make([]lineSpan, len(lines))
	offset := 0
	for i, line := range lines {
		spans[i] = lineSpan{start: offset, end: offset + len(line)}
		offset = spans[i].end
	}
	return spans
}

// getReplacementLineRange widens a replacement to the [startLine,endLine) lines
// it touches (port of pi's getReplacementLineRange). endLine is exclusive.
func getReplacementLineRange(lines []lineSpan, m Replacement) (startLine, endLine int, err error) {
	repStart, repEnd := m.Index, m.Index+m.Length
	startLine = -1
	for i, line := range lines {
		if repStart >= line.start && repStart < line.end {
			startLine = i
			break
		}
	}
	if startLine == -1 {
		return 0, 0, fmt.Errorf("Replacement range is outside the base content.")
	}
	endLine = startLine
	for endLine < len(lines) && lines[endLine].end < repEnd {
		endLine++
	}
	if endLine >= len(lines) {
		return 0, 0, fmt.Errorf("Replacement range is outside the base content.")
	}
	return startLine, endLine + 1, nil
}

// applyReplacements rewrites content with the given replacements, applied in
// reverse so earlier offsets stay valid (port of pi's applyReplacements). offset
// shifts each replacement's Index into content-local coordinates.
func applyReplacements(content string, replacements []Replacement, offset int) string {
	result := content
	for i := len(replacements) - 1; i >= 0; i-- {
		r := replacements[i]
		mi := r.Index - offset
		result = result[:mi] + r.NewText + result[mi+r.Length:]
	}
	return result
}

// widenReplacementsToLines turns replacements matched against baseContent, a
// normalized view of originalContent, into replacements of originalContent
// (port of pi's function of the same name). Each is widened to the lines it
// touches, which are rewritten from baseContent; all other lines keep their
// text. The replacement ranges drive this, so duplicate normalized lines cannot
// align to the wrong occurrence. replacements are sorted.
func widenReplacementsToLines(originalContent, baseContent string, replacements []Replacement) ([]Replacement, error) {
	originalLines := getLineSpans(originalContent)
	baseLines := getLineSpans(baseContent)
	if len(originalLines) != len(baseLines) {
		return nil, fmt.Errorf("Cannot preserve unchanged lines because the base content has a different line count.")
	}

	type group struct {
		startLine, endLine int
		replacements       []Replacement
	}
	var groups []group
	for _, r := range replacements {
		startLine, endLine, err := getReplacementLineRange(baseLines, r)
		if err != nil {
			return nil, err
		}
		if n := len(groups); n > 0 && startLine < groups[n-1].endLine {
			groups[n-1].endLine = max(groups[n-1].endLine, endLine)
			groups[n-1].replacements = append(groups[n-1].replacements, r)
			continue
		}
		groups = append(groups, group{startLine: startLine, endLine: endLine, replacements: []Replacement{r}})
	}

	widened := make([]Replacement, len(groups))
	for i, g := range groups {
		baseStart, baseEnd := baseLines[g.startLine].start, baseLines[g.endLine-1].end
		start := originalLines[g.startLine].start
		widened[i] = Replacement{
			Index:   start,
			Length:  originalLines[g.endLine-1].end - start,
			NewText: applyReplacements(baseContent[baseStart:baseEnd], g.replacements, baseStart),
		}
	}
	return widened, nil
}

// ApplyReplacementsToOriginal applies replacements matched in
// NormalizeToLF(original) to original itself (port of pi's function of the same
// name). Text outside the replaced ranges keeps its bytes, including its line
// endings; line breaks in the new text get the line ending of the line where
// the replaced range starts. The result, normalized to LF, equals the
// replacements applied to the normalized content. replacements are sorted.
func ApplyReplacementsToOriginal(original string, replacements []Replacement) string {
	// Only CRLF changes length when normalizing: the LF of the n-th CRLF (at
	// original offset p) is at p - n in the normalized text. Adding the number
	// of CRLFs before a normalized offset gives the original offset, and a range
	// that covers that LF covers the whole CRLF.
	crlfBefore := 0
	nextCRLF := strings.Index(original, "\r\n")
	toOriginal := func(offset int) int {
		for nextCRLF != -1 && nextCRLF-crlfBefore < offset {
			crlfBefore++
			next := strings.Index(original[nextCRLF+2:], "\r\n")
			if next != -1 {
				next += nextCRLF + 2
			}
			nextCRLF = next
		}
		return offset + crlfBefore
	}

	var out strings.Builder
	endsWithCR := false
	push := func(part string) {
		if part == "" {
			return
		}
		// A CR before a seam and an LF after it would merge into one CRLF line
		// break, for example a kept lone CR followed by inserted text that starts
		// with LF, or both sides of a deleted range. Adding an LF turns the CR
		// into a CRLF of its own.
		if endsWithCR && part[0] == '\n' {
			out.WriteByte('\n')
		}
		out.WriteString(part)
		endsWithCR = part[len(part)-1] == '\r'
	}
	position := 0
	for _, r := range replacements {
		start := toOriginal(r.Index)
		push(original[position:start])
		push(strings.ReplaceAll(r.NewText, "\n", lineEndingAt(original, start)))
		position = toOriginal(r.Index + r.Length)
	}
	push(original[position:])
	return out.String()
}

// lineEndingAt is the line ending of the line containing offset: its own LF or
// CRLF, or that of the line before for an unterminated last line. A lone CR
// only counts in files without any LF (classic Mac line endings); elsewhere it
// is more likely a control character inside a line.
func lineEndingAt(content string, offset int) string {
	lineFeed := strings.IndexByte(content[offset:], '\n')
	if lineFeed != -1 {
		lineFeed += offset
	} else if lineFeed = strings.LastIndexByte(content[:offset], '\n'); lineFeed == -1 {
		if strings.Contains(content, "\r") {
			return "\r"
		}
		return "\n"
	}
	if lineFeed > 0 && content[lineFeed-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// ApplyEditsToNormalizedContent applies edits to LF-normalized content using
// exact-then-fuzzy matching, with pi's uniqueness/overlap/no-change checks
// (port of applyEditsToNormalizedContent). Returns the base content used for
// matching, the resulting content, and the sorted replacements of base that
// turn it into result.
func ApplyEditsToNormalizedContent(normalizedContent string, edits []Edit, path string) (base, result string, replacements []Replacement, err error) {
	n := len(edits)
	norm := make([]Edit, n)
	for i, e := range edits {
		norm[i] = Edit{OldText: NormalizeToLF(e.OldText), NewText: NormalizeToLF(e.NewText)}
		if norm[i].OldText == "" {
			return "", "", nil, emptyOldTextError(path, i, n)
		}
	}

	anyFuzzy := false
	for _, e := range norm {
		if fuzzyFindText(normalizedContent, e.OldText).usedFuzzy {
			anyFuzzy = true
			break
		}
	}
	// Matching runs in fuzzy-normalized space when any edit needed fuzzy matching,
	// but unchanged lines are overlaid back from the original (pi 128330e3): the
	// returned base is always the LF-normalized original, not the fuzzy view.
	replacementBase := normalizedContent
	if anyFuzzy {
		replacementBase = NormalizeForFuzzyMatch(normalizedContent)
	}

	matched := make([]matchedEdit, 0, n)
	for i, e := range norm {
		m := fuzzyFindText(replacementBase, e.OldText)
		if !m.found {
			return "", "", nil, notFoundError(path, i, n)
		}
		if occ := countFuzzyOccurrences(replacementBase, e.OldText); occ > 1 {
			return "", "", nil, duplicateError(path, i, n, occ)
		}
		matched = append(matched, matchedEdit{Replacement{Index: m.index, Length: m.matchLength, NewText: e.NewText}, i})
	}

	sort.Slice(matched, func(a, b int) bool { return matched[a].Index < matched[b].Index })
	for i := 1; i < len(matched); i++ {
		prev, cur := matched[i-1], matched[i]
		if prev.Index+prev.Length > cur.Index {
			return "", "", nil, fmt.Errorf("edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions.", prev.editIndex, cur.editIndex, path)
		}
	}

	replacements = make([]Replacement, len(matched))
	for i, m := range matched {
		replacements[i] = m.Replacement
	}
	base = normalizedContent
	if anyFuzzy {
		replacements, err = widenReplacementsToLines(normalizedContent, replacementBase, replacements)
		if err != nil {
			return "", "", nil, err
		}
	}
	result = applyReplacements(base, replacements, 0)
	if base == result {
		return "", "", nil, noChangeError(path, n)
	}
	return base, result, replacements, nil
}

func emptyOldTextError(path string, i, total int) error {
	if total == 1 {
		return fmt.Errorf("oldText must not be empty in %s.", path)
	}
	return fmt.Errorf("edits[%d].oldText must not be empty in %s.", i, path)
}

func notFoundError(path string, i, total int) error {
	if total == 1 {
		return fmt.Errorf("Could not find the exact text in %s. The old text must match exactly including all whitespace and newlines.", path)
	}
	return fmt.Errorf("Could not find edits[%d] in %s. The oldText must match exactly including all whitespace and newlines.", i, path)
}

func duplicateError(path string, i, total, occ int) error {
	if total == 1 {
		return fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occ, path)
	}
	return fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context to make it unique.", occ, i, path)
}

func noChangeError(path string, total int) error {
	if total == 1 {
		return fmt.Errorf("No changes made to %s. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected.", path)
	}
	return fmt.Errorf("No changes made to %s. The replacements produced identical content.", path)
}
