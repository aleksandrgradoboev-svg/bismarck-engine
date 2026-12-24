// Captures pi's format checks and JavaScript's regular expressions, the oracle
// behind TestFormatsMatchPi and TestPatternsMatchJavaScript.
//
//   node --experimental-strip-types capture.mts <pi-schema package> <out.json> [mutations per string] [seed]
//
// <pi-schema package> is an installed @earendil-works/pi-schema. The strings
// are those of the vendored suite's format tests, the ones below and mutations
// of both; `formats` holds, by format, the indices of the strings it accepts.
// A pattern case is [pattern, does it compile with the u flag, does it compile
// without, [string, matches]...], run with u when it compiles so.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const [pkg, outFile, mutationsText = "1", seedText = "1"] = process.argv.slice(2);
if (!pkg || !outFile) {
	console.error("usage: node --experimental-strip-types capture.mts <pi-schema package> <out.json> [mutations] [seed]");
	process.exit(2);
}
const { formats } = await import(pathToFileURL(path.resolve(pkg, "dist/formats/index.js")).href);

let state = Number(seedText);
function random(): number {
	state = (state + 0x6d2b79f5) | 0;
	let t = Math.imul(state ^ (state >>> 15), 1 | state);
	t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
	return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const pick = <T,>(list: T[]): T => list[Math.floor(random() * list.length)] as T;

const texts = new Set<string>([
	"", "http://example.com:80", "http://example.com:99999", "http://exa mple.com", "https://user:pw@host:8080/p?q#f", "http://1.2.3.4", "http://256.1.1.1", "http://1.2.3", "http://0x7f.1", "http://[::1]:80/", "http://[::1", "http://", "http:///x", "http:x", "file:///c:/x", "file://host/x", "mailto:a@b.co", "data:,x", "ws://h", "foo://", "foo://h:1/", "foo://h^/", "foo://a b/", "//host/path", "//", "/path", "?q", "#f", "http://a..b", "http://a%20b", "http://a%41b", "http://%zz", "http://ex%", "http://пример.рф/путь", "http://xn--e1afmkfd.xn--p1ai", "http://xn--/", "http://a_b.c", "http://a:b", "http://a:/", "http://@/", "http://u@/x", " http://trim.me ", "ht\ttp://x", "http://1.2.3.4.5", "http://1e3", "http://09.1", "javascript:alert(1)", "C:\\x", "http:\\\\host\\x", "1http://x", "a b", "a%2", "a\\b", "http://[v1.a]/",
	"user@example.com", "a.b+c@d-e.org", ".a@b.c", "a@-b.c", '"q s"@b.c', "дом@пример.рф", "a@b", "a@[127.0.0.1]",
	"2024-02-29", "2023-02-29", "1900-02-29", "2000-02-29", "2024-13-01", "2024-01-01T23:59:60Z", "2024-01-01T23:59:60+01:00", "2024-01-02T00:59:60+01:00", "2024-01-01t00:00:00z", "2024-01-01 00:00:00Z", "12:00:00", "12:00:00Z", "12:00:00.5-05:30", "24:00:00Z",
	"P1D", "P1Y2M3DT4H5M6S", "PT", "P1W", "P1.5D", "PT1.5S", "/a/b", "/a~1b", "/a~2", "#/a%25b", "0#", "1/a", "01/a", "-1/a", "{id}", "/{+path}/{?q,r*}", "{", "{}", "{a:3}", "{a:0}",
	"00000000-0000-0000-0000-000000000000", "ABCDEFAB-1234-1234-1234-abcdefabcdef", "1.2.3.4", "01.2.3.4", "::", "1::", "::ffff:1.2.3.4", "fe80::1%eth0", "1:2:3:4:5:6:7:8", "1:2:3:4:5:6:7::",
	"a-b.example", "-a.b", "a--b.c", "ab--c.d", "xn--ihqwcrb4cv8a8dqg056pqjye.com", "xn--X", "a".repeat(63), "a".repeat(64), `${"a.".repeat(127)}a`, "straße.de", "l·l.cat", "ａｂｃ.com", "例え。テスト", "אבג.com", "אa.com", "א1.com", "١א1", "a\u200db", "क्\u200dष", "・a", "ア・a", "\u0301a", "a\u0640b", "xn--l-fda",
	"[a-z]+", "(?<n>a)\\k<n>", "\\p{L}", "\\-", "(", "a{2,1}", "[", "\\u{1F600}",
]);
const suite = path.join(path.dirname(fileURLToPath(import.meta.url)), "../suite/tests");
for (const draft of ["draft2020-12", "draft7"]) {
	for (const file of fs.readdirSync(path.join(suite, draft, "optional/format"))) {
		for (const group of JSON.parse(fs.readFileSync(path.join(suite, draft, "optional/format", file), "utf8")))
			for (const test of group.tests) if (typeof test.data === "string") texts.add(test.data);
	}
}
const alphabet = [..."abzZ019.-:/@%#?[]{}~\\ +_*,;=()'\"<>|^$TPxn", "é", "א", "ا", "例", "。", "\u200d", "😀", "xn--", "::", "//", "%41", "\n"];
for (const text of [...texts]) {
	for (let i = 0; i < Number(mutationsText); i++) {
		const chars = [...text];
		const at = Math.floor(random() * (chars.length + 1));
		chars.splice(at, random() < 0.6 ? 1 : 0, ...(random() < 0.75 ? [pick(alphabet)] : []));
		texts.add(chars.join(""));
	}
}
const strings = [...texts].filter((text) => text.isWellFormed());
const accepted = Object.fromEntries(
	Object.entries(formats as Record<string, (value: string) => boolean>).map(([name, check]) => [
		name,
		strings.flatMap((text, i) => (check(text) ? [i] : [])),
	]),
);

const atoms = ["a", "b", ".", "\\d", "\\w", "\\s", "\\W", "[ab]", "[^a]", "[a-c]", "(a|b)", "(?:ab)", "\\b", "\\B", "^", "$", "(?=a)", "(?!b)", "(?<=a)", "(?<!a)", "(a)", "\\1", "\\2", "(?<n>b)", "\\k<n>", "\\p{L}", "\\P{Lu}", "\\u0061", "\\x62", "\\-", "[\\w-]", "[\\w-a]", "\\.", "(?i:A)", "[]", "[^]", "\\/", "é", "😀", "\\u{1F600}", "\\ud83d\\ude00", "{", "}", "]", "(", ")", "\\c", "\\cA", "\\07", "[\\b]", "-", "\\S", "|"];
const quantifiers = ["", "", "", "", "*", "+", "?", "*?", "+?", "{2}", "{1,2}", "{0,1}?", "{,2}", "{2,1}", "**"];
const subjects = ["", "a", "b", "ab", "ba", "aa", "abab", "aab ba", "é", "😀", "A", "1a", "a-b", "a\nb", " a", "{", "a.b", "]", "\u2028"];
const patternCount = 400 * Number(mutationsText);
const compile = (pattern: string, flags: string) => {
	try {
		return new RegExp(pattern, flags);
	} catch {
		return undefined;
	}
};
const patterns = new Set<string>();
while (patterns.size < patternCount)
	patterns.add(Array.from({ length: 1 + Math.floor(random() * 5) }, () => pick(atoms) + pick(quantifiers)).join(""));
const patternCases = [...patterns].map((pattern) => {
	const unicode = compile(pattern, "u");
	const plain = compile(pattern, "");
	const regex = unicode ?? plain;
	// Without u JavaScript counts a character past U+FFFF as two, the port as one.
	const astral = /😀|ud83d/;
	const used = subjects.filter((text) => unicode || !astral.test(text + pattern));
	return [pattern, !!unicode, !!plain, regex ? used.filter((text) => regex.test(text)) : [], regex ? used.filter((text) => !regex.test(text)) : []];
});
const version = JSON.parse(fs.readFileSync(path.join(pkg, "package.json"), "utf8")).version;
fs.writeFileSync(outFile, `${JSON.stringify({ source: { "pi-schema": version, node: process.version }, strings, formats: accepted })
	.slice(0, -1)},\n"patterns":[\n${patternCases.map((c) => JSON.stringify(c)).join(",\n")}\n]}\n`);
console.log(`${strings.length} strings, ${patternCases.length} patterns`);
