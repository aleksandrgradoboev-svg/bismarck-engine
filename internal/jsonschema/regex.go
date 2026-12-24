package jsonschema

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// A schema's patterns are ECMAScript regular expressions. pattern runs one on
// Go's regexp (linear in the text) when it can express it, and on a
// backtracking matcher otherwise: lookaround, back references and counts past
// 1000. Characters are code points, as with JavaScript's u flag.
//
// A pattern that is not valid ECMAScript, that uses something unsupported (a
// Unicode property Go has no table for), or whose match takes too long is not
// enforced. pi fails every call of a tool with an invalid pattern.
type pattern struct {
	re    *regexp.Regexp
	node  *regexNode
	valid bool
}

// compilePattern reads source with the u flag and, when it is invalid there
// (older schemas escape characters u rejects), without it.
func compilePattern(source string) *pattern {
	if p := compileMode(source, true); p.valid {
		return p
	}
	return compileMode(source, false)
}

// compileMode compiles source with or without the u flag.
func compileMode(source string, unicodeMode bool) *pattern {
	node, err := parseRegex(source, unicodeMode)
	if err != nil {
		return &pattern{}
	}
	p := &pattern{node: node, valid: true}
	var b strings.Builder
	if node.writeRE2(&b) {
		p.re, _ = regexp.Compile(b.String())
	}
	return p
}

// match reports whether s has a match; enforced is false when the pattern
// cannot tell.
func (p *pattern) match(s string) (hit, enforced bool) {
	if !p.valid {
		return false, false
	}
	if p.re != nil {
		return p.re.MatchString(s), true
	}
	return backtrack(p.node, []rune(s))
}

// passes reports whether s satisfies the pattern as a constraint.
func (p *pattern) passes(s string) bool {
	hit, enforced := p.match(s)
	return hit || !enforced
}

// isRegex reports whether s is an ECMAScript regular expression with the u
// flag, the "regex" format.
func isRegex(s string) bool {
	_, err := parseRegex(s, true)
	return err == nil || errors.Is(err, errUnsupportedRegex)
}

var errUnsupportedRegex = errors.New("unsupported regular expression")

// runeSet is a set of code points as sorted, disjoint [low, high] ranges.
type runeSet [][2]rune

func (s runeSet) has(r rune) bool {
	_, ok := slices.BinarySearchFunc(s, r, func(span [2]rune, r rune) int {
		if span[1] < r {
			return -1
		}
		if span[0] > r {
			return 1
		}
		return 0
	})
	return ok
}

func (s runeSet) normalized() runeSet {
	slices.SortFunc(s, func(a, b [2]rune) int { return int(a[0] - b[0]) })
	var out runeSet
	for _, span := range s {
		if n := len(out); n > 0 && span[0] <= out[n-1][1]+1 {
			out[n-1][1] = max(out[n-1][1], span[1])
			continue
		}
		out = append(out, span)
	}
	return out
}

func (s runeSet) negated() runeSet {
	var out runeSet
	next := rune(0)
	for _, span := range s {
		if span[0] > next {
			out = append(out, [2]rune{next, span[0] - 1})
		}
		next = span[1] + 1
	}
	if next <= unicode.MaxRune {
		out = append(out, [2]rune{next, unicode.MaxRune})
	}
	return out
}

// folded adds the case variants of a set's characters; a large set is left as
// it is, since it already holds both cases in practice. Without the u flag no
// character past ASCII has an ASCII variant: the Kelvin sign is not a k.
func (s runeSet) folded(unicodeMode bool) runeSet {
	out := slices.Clone(s)
	n := 0
	for _, span := range s {
		for r := span[0]; r <= span[1]; r++ {
			if n++; n > 10_000 {
				return s
			}
			for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
				if unicodeMode || (f < 0x80) == (r < 0x80) {
					out = append(out, [2]rune{f, f})
				}
			}
		}
	}
	return out.normalized()
}

func tableSet(tables ...*unicode.RangeTable) runeSet {
	var out runeSet
	add := func(low, high, stride rune) {
		if stride == 1 {
			out = append(out, [2]rune{low, high})
			return
		}
		for r := low; r <= high; r += stride {
			out = append(out, [2]rune{r, r})
		}
	}
	for _, t := range tables {
		for _, r := range t.R16 {
			add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
		}
		for _, r := range t.R32 {
			add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
		}
	}
	return out.normalized()
}

var (
	digitSet      = runeSet{{'0', '9'}}
	wordSet       = runeSet{{'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}}
	spaceSet      = append(runeSet{{'\t', '\r'}, {0xfeff, 0xfeff}, {0x2028, 0x2029}}, tableSet(unicode.Zs)...).normalized()
	terminatorSet = runeSet{{'\n', '\n'}, {'\r', '\r'}, {0x2028, 0x2029}}
	anySet        = runeSet{{0, unicode.MaxRune}}
)

type regexKind int

const (
	regexSet       regexKind = iota // one character of set
	regexSequence                   // the children in order
	regexChoice                     // one of the children
	regexRepeat                     // children[0], low to high times
	regexGroup                      // children[0], captured as group
	regexBackref                    // the text group captured
	regexLook                       // lookaround on children[0]
	regexStart                      // ^
	regexEnd                        // $
	regexLineStart                  // ^ with the m flag
	regexLineEnd                    // $ with the m flag
	regexBoundary                   // \b, or \B when negated
)

type regexNode struct {
	kind      regexKind
	set       runeSet
	children  []*regexNode
	low, high int // of a repeat; high is -1 without a bound
	lazy      bool
	group     int
	negated   bool
	behind    bool
	// The groups inside a repeat, [firstGroup, lastGroup): each round clears
	// them.
	firstGroup, lastGroup int
}

// writeRE2 writes the node for Go's regexp; false when it has no equivalent.
func (n *regexNode) writeRE2(b *strings.Builder) bool {
	switch n.kind {
	case regexSet:
		if len(n.set) == 0 {
			b.WriteString(`[^\x{0}-\x{10ffff}]`)
			return true
		}
		b.WriteByte('[')
		for _, span := range n.set {
			fmt.Fprintf(b, `\x{%x}-\x{%x}`, span[0], span[1])
		}
		b.WriteByte(']')
	case regexSequence, regexGroup:
		b.WriteString("(?:")
		for _, child := range n.children {
			if !child.writeRE2(b) {
				return false
			}
		}
		b.WriteByte(')')
	case regexChoice:
		b.WriteString("(?:")
		for i, child := range n.children {
			if i > 0 {
				b.WriteByte('|')
			}
			if !child.writeRE2(b) {
				return false
			}
		}
		b.WriteByte(')')
	case regexRepeat:
		b.WriteString("(?:")
		if !n.children[0].writeRE2(b) {
			return false
		}
		b.WriteByte(')')
		switch {
		case n.high < 0:
			fmt.Fprintf(b, "{%d,}", n.low)
		default:
			fmt.Fprintf(b, "{%d,%d}", n.low, n.high)
		}
	case regexStart:
		b.WriteString(`\A`)
	case regexEnd:
		b.WriteString(`\z`)
	case regexBoundary:
		if n.negated {
			b.WriteString(`\B`)
		} else {
			b.WriteString(`\b`)
		}
	default:
		return false
	}
	return true
}

// regexParser reads an ECMAScript pattern; unicode is the u flag.
type regexParser struct {
	src     []rune
	pos     int
	unicode bool
	// The flags in force: i, m and s, which a group can set.
	ignoreCase, multiline, dotAll bool

	groups     int
	groupCount int             // groups in the whole pattern
	names      map[string]int  // the group of a name; 0 for a name used twice
	taken      map[string]bool // the names already used on this path of alternatives
	depth      int
}

type regexSyntaxError string

func (e regexSyntaxError) Error() string { return string(e) }

func parseRegex(source string, unicodeMode bool) (node *regexNode, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(error)
			if !ok {
				panic(r)
			}
			if _, isSyntax := e.(regexSyntaxError); !isSyntax && e != errUnsupportedRegex {
				panic(r)
			}
			node, err = nil, e
		}
	}()
	p := &regexParser{src: []rune(source), unicode: unicodeMode, names: map[string]int{}, taken: map[string]bool{}}
	p.scanGroups()
	node = p.choice()
	if p.pos < len(p.src) {
		p.fail("unmatched parenthesis")
	}
	return node, nil
}

func (p *regexParser) fail(what string) { panic(regexSyntaxError(what)) }

// scanGroups counts the capture groups and reads their names ahead: a back
// reference may come before its group.
func (p *regexParser) scanGroups() {
	inClass := false
	for i := 0; i < len(p.src); i++ {
		switch p.src[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '(':
			if inClass {
				continue
			}
			rest := string(p.src[i+1 : min(len(p.src), i+4)])
			if !strings.HasPrefix(rest, "?") {
				p.groupCount++
			} else if strings.HasPrefix(rest, "?<") && rest != "?<=" && rest != "?<!" {
				p.groupCount++
				if end := slices.Index(p.src[i:], '>'); end > 0 {
					name := string(p.src[i+3 : i+end])
					if _, again := p.names[name]; again {
						p.names[name] = 0
					} else {
						p.names[name] = p.groupCount
					}
				}
			}
		}
	}
}

func (p *regexParser) peek() rune {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return -1
}

func (p *regexParser) next() rune {
	r := p.peek()
	p.pos++
	return r
}

func (p *regexParser) eat(text string) bool {
	want := []rune(text)
	if len(p.src)-p.pos < len(want) || !slices.Equal(p.src[p.pos:p.pos+len(want)], want) {
		return false
	}
	p.pos += len(want)
	return true
}

func (p *regexParser) choice() *regexNode {
	if p.depth++; p.depth > 1000 {
		panic(errUnsupportedRegex)
	}
	defer func() { p.depth-- }()
	// Two groups may share a name only in different alternatives.
	before, all := p.taken, maps.Clone(p.taken)
	alternative := func() *regexNode {
		p.taken = maps.Clone(before)
		n := p.sequence()
		maps.Copy(all, p.taken)
		return n
	}
	n := &regexNode{kind: regexChoice, children: []*regexNode{alternative()}}
	for p.eat("|") {
		n.children = append(n.children, alternative())
	}
	p.taken = all
	if len(n.children) == 1 {
		return n.children[0]
	}
	return n
}

func (p *regexParser) sequence() *regexNode {
	n := &regexNode{kind: regexSequence}
	for p.pos < len(p.src) && p.peek() != '|' && p.peek() != ')' {
		n.children = append(n.children, p.term())
	}
	return n
}

func (p *regexParser) term() *regexNode {
	before := p.groups
	atom, quantifiable := p.atom()
	low, high, ok := p.quantifier()
	if !ok {
		return atom
	}
	if !quantifiable {
		p.fail("nothing to repeat")
	}
	return &regexNode{
		kind: regexRepeat, children: []*regexNode{atom}, low: low, high: high, lazy: p.eat("?"),
		firstGroup: before + 1, lastGroup: p.groups + 1,
	}
}

func (p *regexParser) quantifier() (low, high int, ok bool) {
	switch p.peek() {
	case '*':
		p.pos++
		return 0, -1, true
	case '+':
		p.pos++
		return 1, -1, true
	case '?':
		p.pos++
		return 0, 1, true
	case '{':
		start := p.pos
		p.pos++
		low, ok = p.count()
		high = low
		if ok && p.eat(",") {
			if high, ok = p.count(); !ok {
				high, ok = -1, true
			}
		}
		if ok && p.eat("}") {
			if high >= 0 && high < low {
				p.fail("numbers out of order in quantifier")
			}
			return low, high, true
		}
		p.pos = start
		if p.unicode {
			p.fail("incomplete quantifier")
		}
	}
	return 0, 0, false
}

func (p *regexParser) count() (int, bool) {
	start := p.pos
	for p.peek() >= '0' && p.peek() <= '9' {
		p.pos++
	}
	if start == p.pos {
		return 0, false
	}
	n, err := strconv.ParseInt(string(p.src[start:p.pos]), 10, 32)
	if err != nil {
		n = math.MaxInt32
	}
	return int(n), true
}

func (p *regexParser) setNode(s runeSet) *regexNode {
	if p.ignoreCase {
		s = s.folded(p.unicode)
	}
	return &regexNode{kind: regexSet, set: s}
}

func (p *regexParser) char(r rune) *regexNode { return p.setNode(runeSet{{r, r}}) }

func (p *regexParser) atom() (n *regexNode, quantifiable bool) {
	switch r := p.next(); r {
	case '^':
		if p.multiline {
			return &regexNode{kind: regexLineStart}, false
		}
		return &regexNode{kind: regexStart}, false
	case '$':
		if p.multiline {
			return &regexNode{kind: regexLineEnd}, false
		}
		return &regexNode{kind: regexEnd}, false
	case '.':
		if p.dotAll {
			return p.setNode(anySet), true
		}
		return p.setNode(terminatorSet.negated()), true
	case '(':
		return p.group()
	case '[':
		return p.class(), true
	case '\\':
		return p.escape()
	case '*', '+', '?':
		p.fail("nothing to repeat")
	case '{', '}', ']':
		if p.unicode {
			p.fail("lone quantifier bracket")
		}
		if r == '{' {
			// Without u a brace is literal unless it reads as a quantifier.
			p.pos--
			if _, _, ok := p.quantifier(); ok {
				p.fail("nothing to repeat")
			}
			p.pos++
		}
		return p.char(r), true
	default:
		return p.char(r), true
	}
	return nil, false
}

func (p *regexParser) group() (n *regexNode, quantifiable bool) {
	closed := func(n *regexNode) *regexNode {
		n.children = []*regexNode{p.choice()}
		if !p.eat(")") {
			p.fail("unterminated group")
		}
		return n
	}
	capture := func() *regexNode {
		p.groups++
		return closed(&regexNode{kind: regexGroup, group: p.groups})
	}
	if !p.eat("?") {
		return capture(), true
	}
	for _, look := range []struct {
		text            string
		behind, negated bool
	}{{"=", false, false}, {"!", false, true}, {"<=", true, false}, {"<!", true, true}} {
		if p.eat(look.text) {
			// Only without u can a lookahead be repeated.
			return closed(&regexNode{kind: regexLook, behind: look.behind, negated: look.negated}), !p.unicode && !look.behind
		}
	}
	if p.eat("<") {
		name := p.name()
		if p.taken[name] {
			p.fail("duplicate capture group name")
		}
		p.taken[name] = true
		return capture(), true
	}
	i, m, s := p.ignoreCase, p.multiline, p.dotAll
	p.flags()
	n = closed(&regexNode{kind: regexSequence})
	p.ignoreCase, p.multiline, p.dotAll = i, m, s
	return n, true
}

// name reads a group name up to its closing bracket.
func (p *regexParser) name() string {
	start := p.pos
	for p.peek() != '>' {
		r := p.next()
		if r == -1 || !(r == '$' || r == '_' || unicode.IsLetter(r) || (p.pos-1 > start && (unicode.IsDigit(r) || unicode.IsMark(r) || r == 0x200c || r == 0x200d))) {
			p.fail("invalid capture group name")
		}
	}
	name := string(p.src[start:p.pos])
	p.pos++
	if name == "" {
		p.fail("invalid capture group name")
	}
	return name
}

// flags reads a group's modifiers, "ims-ims:" with any part absent.
func (p *regexParser) flags() {
	on, seen := true, ""
	for !p.eat(":") {
		r := p.next()
		if r == '-' && on {
			on = false
			continue
		}
		if r == -1 || strings.ContainsRune(seen, r) {
			p.fail("invalid group")
		}
		seen += string(r)
		switch r {
		case 'i':
			p.ignoreCase = on
		case 'm':
			p.multiline = on
		case 's':
			p.dotAll = on
		default:
			p.fail("invalid group")
		}
	}
	if !on && seen == "" {
		p.fail("invalid group")
	}
}

func (p *regexParser) escape() (n *regexNode, quantifiable bool) {
	switch r := p.peek(); {
	case r == 'b' || r == 'B':
		p.pos++
		return &regexNode{kind: regexBoundary, negated: r == 'B'}, false
	case r == 'k' && (p.unicode || len(p.names) > 0):
		p.pos++
		if !p.eat("<") {
			p.fail("invalid named reference")
		}
		group, ok := p.names[p.name()]
		if !ok {
			p.fail("invalid named capture referenced")
		}
		if group == 0 {
			panic(errUnsupportedRegex)
		}
		return &regexNode{kind: regexBackref, group: group}, true
	case r >= '1' && r <= '9':
		start := p.pos
		if group, _ := p.count(); group <= p.groupCount {
			if p.ignoreCase {
				panic(errUnsupportedRegex)
			}
			return &regexNode{kind: regexBackref, group: group}, true
		}
		if p.unicode {
			p.fail("invalid escape")
		}
		p.pos = start
	}
	set, _ := p.escapedSet()
	return p.setNode(set), true
}

// escapedSet reads what follows a backslash, in a class or out of it; single
// is false for a class escape such as \d.
func (p *regexParser) escapedSet() (set runeSet, single bool) {
	one := func(r rune) (runeSet, bool) { return runeSet{{r, r}}, true }
	r := p.next()
	switch r {
	case -1:
		p.fail("\\ at end of pattern")
	case 'd':
		return digitSet, false
	case 'D':
		return digitSet.negated(), false
	case 'w':
		return wordSet, false
	case 'W':
		return wordSet.negated(), false
	case 's':
		return spaceSet, false
	case 'S':
		return spaceSet.negated(), false
	case 'p', 'P':
		if p.unicode {
			set = p.property()
			if r == 'P' {
				set = set.negated()
			}
			return set, false
		}
	case 't':
		return one('\t')
	case 'n':
		return one('\n')
	case 'v':
		return one('\v')
	case 'f':
		return one('\f')
	case 'r':
		return one('\r')
	case 'c':
		if c := p.peek(); (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			p.pos++
			return one(c % 32)
		}
		if p.unicode {
			p.fail("invalid unicode escape")
		}
		p.pos--
		return one('\\')
	case 'x':
		if c, ok := p.hex(2); ok {
			return one(c)
		}
		if p.unicode {
			p.fail("invalid escape")
		}
	case 'u':
		if c, ok := p.unicodeEscape(); ok {
			return one(c)
		}
		if p.unicode {
			p.fail("invalid Unicode escape")
		}
	case '0', '1', '2', '3', '4', '5', '6', '7':
		digit := p.peek() >= '0' && p.peek() <= '9'
		if r == '0' && !digit {
			return one(0)
		}
		if p.unicode {
			p.fail("invalid decimal escape")
		}
		// A legacy octal escape, up to \377.
		n := r - '0'
		for i := 0; i < 2 && p.peek() >= '0' && p.peek() <= '7' && n*8+p.peek()-'0' <= 0o377; i++ {
			n = n*8 + p.next() - '0'
		}
		return one(n)
	}
	if p.unicode && !strings.ContainsRune(`^$\.*+?()[]{}|/`, r) {
		p.fail("invalid escape")
	}
	return one(r)
}

func (p *regexParser) hex(digits int) (rune, bool) {
	if len(p.src)-p.pos < digits {
		return 0, false
	}
	n, err := strconv.ParseUint(string(p.src[p.pos:p.pos+digits]), 16, 32)
	if err != nil {
		return 0, false
	}
	p.pos += digits
	return rune(n), true
}

// unicodeEscape reads what follows \u: four digits, a surrogate pair of two
// such escapes, or with u a code point in braces.
func (p *regexParser) unicodeEscape() (rune, bool) {
	if p.unicode && p.eat("{") {
		end := slices.Index(p.src[p.pos:], '}')
		if end < 1 {
			return 0, false
		}
		n, err := strconv.ParseUint(string(p.src[p.pos:p.pos+end]), 16, 32)
		if err != nil || n > unicode.MaxRune {
			return 0, false
		}
		p.pos += end + 1
		return rune(n), true
	}
	high, ok := p.hex(4)
	if !ok || high < 0xd800 || high > 0xdbff {
		return high, ok
	}
	start := p.pos
	if p.eat(`\u`) {
		if low, ok := p.hex(4); ok && low >= 0xdc00 && low <= 0xdfff {
			return (high-0xd800)<<10 + low - 0xdc00 + 0x10000, true
		}
	}
	p.pos = start
	return high, true
}

// property reads a Unicode property name in braces.
func (p *regexParser) property() runeSet {
	if !p.eat("{") {
		p.fail("invalid property name")
	}
	end := slices.Index(p.src[p.pos:], '}')
	if end < 1 {
		p.fail("invalid property name")
	}
	text := string(p.src[p.pos : p.pos+end])
	p.pos += end + 1
	name, value, hasValue := strings.Cut(text, "=")
	if strings.ContainsFunc(name+value, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		p.fail("invalid property name")
	}
	category := func(name string) *unicode.RangeTable {
		if long, ok := unicode.CategoryAliases[name]; ok {
			name = long
		}
		return unicode.Categories[name]
	}
	if hasValue {
		var table *unicode.RangeTable
		switch name {
		case "General_Category", "gc":
			table = category(value)
		case "Script", "sc":
			table = unicode.Scripts[value]
		}
		if table == nil {
			panic(errUnsupportedRegex)
		}
		return tableSet(table)
	}
	switch name {
	case "Any":
		return anySet
	case "ASCII":
		return runeSet{{0, unicode.MaxASCII}}
	case "Alphabetic", "Alpha":
		return tableSet(unicode.L, unicode.Nl, unicode.Other_Alphabetic)
	case "Uppercase", "Upper":
		return tableSet(unicode.Lu, unicode.Other_Uppercase)
	case "Lowercase", "Lower":
		return tableSet(unicode.Ll, unicode.Other_Lowercase)
	}
	if table := category(name); table != nil {
		return tableSet(table)
	}
	if table := unicode.Properties[name]; table != nil && !strings.HasPrefix(name, "Other_") {
		return tableSet(table)
	}
	panic(errUnsupportedRegex)
}

func (p *regexParser) class() *regexNode {
	negated := p.eat("^")
	var set runeSet
	member := func() (runeSet, bool) {
		if !p.eat(`\`) {
			r := p.next()
			return runeSet{{r, r}}, true
		}
		if p.eat("b") {
			return runeSet{{'\b', '\b'}}, true
		}
		if p.eat("-") {
			return runeSet{{'-', '-'}}, true
		}
		return p.escapedSet()
	}
	for !p.eat("]") {
		if p.pos >= len(p.src) {
			p.fail("unterminated character class")
		}
		from, single := member()
		if p.peek() != '-' || p.pos+1 >= len(p.src) || p.src[p.pos+1] == ']' {
			set = append(set, from...)
			continue
		}
		p.pos++
		to, toSingle := member()
		if !single || !toSingle {
			if p.unicode {
				p.fail("invalid character class")
			}
			set = append(append(append(set, from...), to...), [2]rune{'-', '-'})
			continue
		}
		if from[0][0] > to[0][0] {
			p.fail("range out of order in character class")
		}
		set = append(set, [2]rune{from[0][0], to[0][0]})
	}
	set = set.normalized()
	if p.ignoreCase {
		set = set.folded(p.unicode)
	}
	if negated {
		set = set.negated()
	}
	return &regexNode{kind: regexSet, set: set}
}

// The backtracking matcher gives up after this many steps, or this deep; the
// pattern is then not enforced for that text.
const (
	maxRegexSteps = 2_000_000
	maxRegexDepth = 50_000
)

var errRegexBudget = errors.New("regular expression takes too long")

type matcher struct {
	text  []rune
	caps  []([2]int) // of each group, {-1, -1} when it captured nothing
	steps int
	depth int
}

func backtrack(n *regexNode, text []rune) (hit, enforced bool) {
	defer func() {
		if r := recover(); r != nil {
			if r != errRegexBudget {
				panic(r)
			}
			hit, enforced = false, false
		}
	}()
	m := &matcher{text: text, caps: make([][2]int, n.maxGroup()+1)}
	for start := 0; start <= len(text); start++ {
		m.clear(0, len(m.caps))
		if m.match(n, start, false, func(int) bool { return true }) {
			return true, true
		}
	}
	return false, true
}

func (n *regexNode) maxGroup() int {
	highest := n.group
	for _, child := range n.children {
		highest = max(highest, child.maxGroup())
	}
	return highest
}

func (m *matcher) clear(first, last int) {
	for i := first; i < last && i < len(m.caps); i++ {
		m.caps[i] = [2]int{-1, -1}
	}
}

// one consumes a character of set at i, reading backwards in a lookbehind.
func (m *matcher) one(set runeSet, i int, back bool) (int, bool) {
	if back {
		if i > 0 && set.has(m.text[i-1]) {
			return i - 1, true
		}
		return i, false
	}
	if i < len(m.text) && set.has(m.text[i]) {
		return i + 1, true
	}
	return i, false
}

func (m *matcher) wordAt(i int) bool { return i >= 0 && i < len(m.text) && wordSet.has(m.text[i]) }

// match matches n from i and then the rest, which then runs.
func (m *matcher) match(n *regexNode, i int, back bool, then func(i int) bool) bool {
	m.steps++
	m.depth++
	defer func() { m.depth-- }()
	if m.steps > maxRegexSteps || m.depth > maxRegexDepth {
		panic(errRegexBudget)
	}
	switch n.kind {
	case regexSet:
		next, ok := m.one(n.set, i, back)
		return ok && then(next)
	case regexSequence:
		return m.sequence(n.children, i, back, then)
	case regexChoice:
		return slices.ContainsFunc(n.children, func(child *regexNode) bool { return m.match(child, i, back, then) })
	case regexRepeat:
		if n.children[0].kind == regexSet {
			return m.repeatSet(n, i, back, then)
		}
		return m.repeat(n, 0, i, back, then)
	case regexGroup:
		return m.match(n.children[0], i, back, func(end int) bool {
			saved := m.caps[n.group]
			m.caps[n.group] = [2]int{min(i, end), max(i, end)}
			if then(end) {
				return true
			}
			m.caps[n.group] = saved
			return false
		})
	case regexBackref:
		captured := m.caps[n.group]
		if captured[0] < 0 {
			return then(i)
		}
		want := m.text[captured[0]:captured[1]]
		from, to, end := i, i+len(want), i+len(want)
		if back {
			from, to, end = i-len(want), i, i-len(want)
		}
		return from >= 0 && to <= len(m.text) && slices.Equal(m.text[from:to], want) && then(end)
	case regexLook:
		saved := slices.Clone(m.caps)
		found := m.match(n.children[0], i, n.behind, func(int) bool { return true })
		if n.negated || !found {
			copy(m.caps, saved)
		}
		if found == n.negated {
			return false
		}
		if then(i) {
			return true
		}
		copy(m.caps, saved)
		return false
	case regexStart:
		return i == 0 && then(i)
	case regexEnd:
		return i == len(m.text) && then(i)
	case regexLineStart:
		return (i == 0 || terminatorSet.has(m.text[i-1])) && then(i)
	case regexLineEnd:
		return (i == len(m.text) || terminatorSet.has(m.text[i])) && then(i)
	default: // regexBoundary
		return (m.wordAt(i-1) != m.wordAt(i)) != n.negated && then(i)
	}
}

func (m *matcher) sequence(nodes []*regexNode, i int, back bool, then func(i int) bool) bool {
	if len(nodes) == 0 {
		return then(i)
	}
	first, rest := nodes[0], nodes[1:]
	if back {
		first, rest = nodes[len(nodes)-1], nodes[:len(nodes)-1]
	}
	return m.match(first, i, back, func(i int) bool { return m.sequence(rest, i, back, then) })
}

// repeatSet repeats a single character without recursion.
func (m *matcher) repeatSet(n *regexNode, i int, back bool, then func(i int) bool) bool {
	step := 1
	if back {
		step = -1
	}
	count, at := 0, i
	advance := func() bool {
		if n.high >= 0 && count >= n.high {
			return false
		}
		next, ok := m.one(n.children[0].set, at, back)
		if ok {
			at = next
			count++
			m.steps++
		}
		return ok
	}
	for count < n.low {
		if !advance() {
			return false
		}
	}
	if n.lazy {
		for {
			if then(at) {
				return true
			}
			if !advance() {
				return false
			}
		}
	}
	for advance() {
	}
	for ; count >= n.low; count, at = count-1, at-step {
		m.steps++
		if m.steps > maxRegexSteps {
			panic(errRegexBudget)
		}
		if then(at) {
			return true
		}
	}
	return false
}

func (m *matcher) repeat(n *regexNode, count, i int, back bool, then func(i int) bool) bool {
	more := func() bool {
		if n.high >= 0 && count >= n.high {
			return false
		}
		saved := slices.Clone(m.caps[min(n.firstGroup, len(m.caps)):min(n.lastGroup, len(m.caps))])
		m.clear(n.firstGroup, n.lastGroup)
		if m.match(n.children[0], i, back, func(next int) bool {
			// A round that consumes nothing past the minimum ends the loop.
			if next == i && count >= n.low {
				return false
			}
			return m.repeat(n, count+1, next, back, then)
		}) {
			return true
		}
		copy(m.caps[min(n.firstGroup, len(m.caps)):], saved)
		return false
	}
	if count < n.low {
		return more()
	}
	if n.lazy {
		return then(i) || more()
	}
	return more() || then(i)
}
