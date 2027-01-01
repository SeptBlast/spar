// Package ai is Spar's AI layer. Redact and SanitizeObject are its security
// boundary: nothing read from a cluster leaves the machine without passing
// through them (ADR 0011). They err on the side of removing too much.
package ai

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const redacted = "[REDACTED]"

// base64Run is what the body of a private key looks like.
const base64Run = `[A-Za-z0-9+/]{32}`

// pemHeader ends the first and last line of a private key, plain or URL
// encoded.
const pemHeader = `(?:[A-Z0-9 +]|%20)*PRIVATE(?:[ +]|%20)KEY(?:(?:[ +]|%20)BLOCK)?-----`

var (
	ansiEscape = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|[@-_])")

	pemBlock = regexp.MustCompile(`(?s)-----BEGIN` + pemHeader + `.*?-----END` + pemHeader)
	// A header without its other half counts only with key material near it.
	pemStart = regexp.MustCompile(`-----BEGIN` + pemHeader)
	pemEnd   = regexp.MustCompile(`-----END` + pemHeader)
	keyBody  = regexp.MustCompile(base64Run)
	// base64PEM starts with "-----BEGIN" in base64, and may be line wrapped.
	base64PEM = regexp.MustCompile(`(?m)LS0tLS1CRUdJTi[A-Za-z0-9+/]+={0,2}(?:\n[ \t]*[A-Za-z0-9+/]+={0,2}[ \t]*$)*`)

	basicAuth = regexp.MustCompile(`(?i)(\bbasic(?:[ \t]|%20|\+)+)([A-Za-z0-9+/]{8,}={0,2})`)
	// slackWebhook finds webhook URLs anywhere in text so they can be masked;
	// it is deliberately unanchored (it never decides whether a host is trusted).
	slackWebhook = regexp.MustCompile(`(hooks\.slack\.com(?:\\*/)services(?:\\*/))[A-Za-z0-9/\\_+-]+`)
	awsPair      = regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}([ \t\n,:;/|]+)[A-Za-z0-9/+=]{40,}`)
	bearer       = regexp.MustCompile(`(Bearer(?:[ \t]|%20|\+)+)[A-Za-z0-9._~+/=%-]+|((?i:bearer)(?:[ \t]|%20|\+)+)[A-Za-z0-9._~+/=%-]{8,}`)
	// JWTs, cut short ones included, then keys and tokens with a well-known
	// prefix.
	knownToken = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]*)*` +
		`|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_.-]*` +
		`|(?:AKIA|ASIA)[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_\w{20,}|gl(?:pat|rt)-[\w-]{20,}` +
		`|xox[abprs]-[A-Za-z0-9-]{10,}|xapp-[A-Za-z0-9-]{10,}|\bsk-[A-Za-z0-9_-]{20,}` +
		`|(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{10,}|whsec_[A-Za-z0-9+/=]{16,}|AIza[\w-]{35}` +
		`|\bhf_[A-Za-z0-9]{30,}|\bhvs\.[\w-]{20,}|\bnpm_[A-Za-z0-9]{30,}|dckr_pat_[\w-]{20,}|pypi-[\w-]{20,}` +
		`|\bSG\.[\w-]{16,}\.[\w-]{16,}|GOCSPX-[\w-]{10,}|\bya29\.[\w-]{20,}|dop_v1_[a-f0-9]{32,}` +
		`|glsa_\w{20,}|AGE-SECRET-KEY-1[A-Z0-9]{20,}`)

	// urlUserinfo is everything up to the last "@" of a URL; userinfo reports
	// whether it is one.
	urlUserinfo = regexp.MustCompile(`(?i)((?::|%3a)(?:\\*/){2})([^\s"'<>]*)@`)
	encodedURL  = regexp.MustCompile(`(?i)(%3a%2f%2f)[^\s"'&/]{1,512}?%40`)
	mysqlDSN    = regexp.MustCompile(`([\w.-]+:)[^\s"'/]*(@(?:tcp|unix)\()`)
	dockerAuth  = regexp.MustCompile(`(\\*"auth\\*"[ \t]*:[ \t]*\\*")[A-Za-z0-9+/]+={0,2}`)
	// passwordArg is the password given to a well-known command.
	passwordArg = regexp.MustCompile(`((?:(?:-u|--user)[ \t"',=]+[^\s:"',]+:` +
		`|sshpass["', \t]+-p["', \t]*` +
		`|redis-(?:cli|benchmark)\b(?:[^\n]|\n[ \t]*- )*?(?:[ \t"',]|\n[ \t]*- )-a(?:["', \t]|\n[ \t]*- )+` +
		`|\b(?:mysql\w*|mariadb[\w-]*)\b[^\n]*?[ \t"',]-p))(?:\[REDACTED\]|[^\s"',\]]+)`)
	// xmlElement is an opening tag and the start of its text, CDATA or not.
	xmlElement = regexp.MustCompile(`<([\w.:-]+)(?:[ \t][^<>\n]*)?>[ \t\n]*(<!\[CDATA\[[ \t\n]*)?`)
	// sqlPassword is the quoted password of CREATE USER and its like.
	sqlPassword = regexp.MustCompile(`(?i)(\b(?:IDENTIFIED[ \t]+BY|PASSWORD)[ \t]+')(?:''|[^'\n])+`)

	// secretManifest marks text that holds a Secret, as YAML or JSON.
	secretManifest = regexp.MustCompile(`(?i)\bkind(?:\\*["'])?[ \t]*:[ \t]*(?:\\*["'])?Secret(?:List)?\b`)
)

// The rules below mask the value that follows a name. Their expressions match
// the name only, so that a name inside a value is looked at too.
var (
	keyValue = regexp.MustCompile(`(?i)([\w.-]+)((?:\\*["']|%22|\])*)[ \t]*(:=|=>|==|=|:|%(?:25)*3[ad])[ \t]*`)
	// A flag and its value, on a command line or as two items of a list.
	cliFlag = regexp.MustCompile(`(--?[\w.-]+)(?:[ \t]+|["'][ \t]*,[ \t]*|["']?\n[ \t]*- )`)
	// directive is how redis.conf sets a password, with no separator.
	directive = regexp.MustCompile(`(?m)^([ \t]*(?:requirepass|masterauth|auth_pass)[ \t]+)\S.*$`)
	// invalidValue is how the API server repeats a value it rejects.
	invalidValue = regexp.MustCompile(`([\w.\[\]-]+):[ \t]+(?:Invalid|Unsupported|Duplicate) value:[ \t]*`)
	rejected     = regexp.MustCompile(`^(?:Invalid|Unsupported|Duplicate) value:[ \t]*`)
	// namedValue and valueNamed are {name: DB_PASSWORD, value: …} in either
	// order, and XML's key="DbPassword" value="…".
	namedValue = regexp.MustCompile(`(?i)\b(?:name|key)(?:\\*["'])?[ \t]*[:=][ \t]*(?:\\*["'])?([\w.-]+)(?:\\*["'])?` +
		`(?:[ \t]*,[ \t]*|[ \t]*\n[ \t]*|[ \t]+)(?:\\*["'])?value(?:\\*["'])?[ \t]*([:=])[ \t]*`)
	valueNamed = regexp.MustCompile(`(?i)\bvalue(?:\\*["'])?[ \t]*[:=][ \t]*((?:\\*")(?:\\.|[^"\\\n])*?(?:\\*")|'[^'\n]*'|[^\s,"'{}\[\]]+)` +
		`(?:[ \t]*,[ \t]*|[ \t]*\n[ \t]*|[ \t]+)(?:\\*["'])?(?:name|key)(?:\\*["'])?[ \t]*[:=][ \t]*(?:\\*["'])?([\w.-]+)`)

	linePrefix   = regexp.MustCompile(`^[ \t]*(?:- )*(?:export )?(?:\\*["'])?$`)
	yamlTags     = regexp.MustCompile(`^(?:[!&]\S*[ \t]+)+`)
	blockValue   = regexp.MustCompile(`^(?:[!&]\S*[ \t]*)?(?:([|>])[-+0-9]*)?[ \t]*(?:#.*)?$`)
	openingQuote = regexp.MustCompile(`^\\*["']`)
	// alreadyMasked is a value that was replaced before, followed by nothing
	// but closers or the next member of a structure.
	alreadyMasked = regexp.MustCompile(`^\[REDACTED\][\]})"';>]*(?:[ \t]*$|,[ \t]*(?:\\*["'])?[\w.-]*(?:\\*["'])?[ \t]*(?::|$)| [\w.-]+:\S)`)
	// trailer is what may follow a bracketed value on its line.
	trailer = regexp.MustCompile(`^[ \t,\]})>;"']*(?:#.*)?$|^[ \t]*,`)
	// complaint is the API server saying something about a field, not its value.
	complaint      = regexp.MustCompile(`^(?:Required value|Forbidden:)`)
	authScheme     = regexp.MustCompile(`(?i)^(?:basic|bearer|token|apikey)[ \t]+`)
	stackFrame     = regexp.MustCompile(`^(?:at .*(?:\)|:\d+)$|\.\.\. \d+ more)`)
	count          = regexp.MustCompile(`^\d+(?:[ \t,;/]|$)`)
	emptyValue     = regexp.MustCompile(`(?i)^(?:true|false|null|nil|none|~|<none>|\*\*\*|[\[\]{}();]*),?$`)
	afterDelimiter = " \t\n,}])>;:&|/\\\"'.<"
)

// CompilePattern compiles a redaction pattern of the user's (ai.redact). One
// that matches the empty string would mark every position, and is refused.
func CompilePattern(pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	if re.MatchString("") {
		return nil, fmt.Errorf("pattern %q matches empty text", pattern)
	}
	return re, nil
}

// Redact removes what looks like a credential from text, then what matches the
// user's own patterns.
func Redact(text string, extra []*regexp.Regexp) string {
	text = clean(text)
	text = redactKeys(text)
	text = replaceGroups(basicAuth, text, func(g []string) string {
		// "Basic authentication" is prose; credentials are "user:password".
		b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(g[2], "="))
		if err != nil || !utf8.Valid(b) || !strings.Contains(string(b), ":") {
			return g[0]
		}
		return g[1] + redacted
	})
	text = slackWebhook.ReplaceAllString(text, "${1}"+redacted)
	text = awsPair.ReplaceAllString(text, redacted+"${1}"+redacted)
	text = bearer.ReplaceAllString(text, "${1}${2}"+redacted)
	text = knownToken.ReplaceAllLiteralString(text, redacted)
	text = replaceGroups(urlUserinfo, text, func(g []string) string {
		if !userinfo(g[2]) {
			return g[0]
		}
		return g[1] + redacted + "@"
	})
	text = encodedURL.ReplaceAllString(text, "${1}"+redacted+"%40")
	text = mysqlDSN.ReplaceAllString(text, "${1}"+redacted+"${2}")
	text = dockerAuth.ReplaceAllString(text, "${1}"+redacted)
	text = redactNamed(text)
	for _, re := range extra {
		text = re.ReplaceAllStringFunc(text, func(m string) string {
			if m == "" {
				return m
			}
			return redacted
		})
	}
	return text
}

// Altered reports whether Redact changes characters of text without marking
// it: a copy of text made from what Redact returns would differ.
func Altered(text string) bool { return clean(text) != text }

// clean drops what could hide a name from the patterns, or a tag from the
// reader: terminal escapes and control and format characters. All line breaks
// become "\n".
func clean(text string) string {
	if strings.IndexByte(text, '\x1b') >= 0 {
		text = ansiEscape.ReplaceAllLiteralString(text, "")
	}
	if strings.Contains(text, "\r\n") {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r' || r == '\v' || r == '\f' || r == 0x85 || r == 0x2028 || r == 0x2029:
			return '\n'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		case r > unicode.MaxASCII && unicode.IsSpace(r):
			return ' '
		}
		return r
	}, text)
}

// redactKeys removes private keys, whole or cut off at either end.
func redactKeys(text string) string {
	// near is how far from a lone header key material is looked for.
	const near = 512
	text = pemBlock.ReplaceAllLiteralString(text, redacted)
	if ends := pemEnd.FindAllStringIndex(text, -1); ends != nil {
		// What is left starts before the text does, as in a log's tail.
		for i := len(ends) - 1; i >= 0; i-- {
			if start, end := ends[i][0], ends[i][1]; keyBody.MatchString(text[max(start-near, 0):start]) {
				text = redacted + text[end:]
				break
			}
		}
	}
	for _, m := range pemStart.FindAllStringIndex(text, -1) {
		if keyBody.MatchString(text[m[1]:min(m[1]+near, len(text))]) {
			text = text[:m[0]] + redacted
			break
		}
	}
	return base64PEM.ReplaceAllStringFunc(text, func(s string) string {
		// A certificate is public; only a private key is a secret.
		joined := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || r == '=' {
				return -1
			}
			return r
		}, s)
		b, _ := base64.RawStdEncoding.DecodeString(joined)
		if strings.Contains(string(b), "PRIVATE KEY") {
			return redacted
		}
		return s
	})
}

// redactNamed masks the values of names that hold credentials.
func redactNamed(text string) string {
	// In a Secret manifest "data" is as secret as "stringData" is anywhere.
	manifest := secretManifest.MatchString(text)
	forced := func(name string) bool {
		return name == "stringData" || manifest && name == "data"
	}
	text = rewrite(invalidValue, text, func(t string, m []int) (int, int, string, bool) {
		if !secretName(t[m[2]:m[3]]) {
			return 0, 0, "", false
		}
		return maskRejected(t, m[1])
	})
	unclosedCDATA := false
	text = rewrite(xmlElement, text, func(t string, m []int) (int, int, string, bool) {
		if !secretName(t[m[2]:m[3]]) {
			return 0, 0, "", false
		}
		return maskElement(t, m[1], m[4] >= 0, &unclosedCDATA)
	})
	text = sqlPassword.ReplaceAllString(text, "${1}"+redacted)
	text = passwordArg.ReplaceAllString(text, "${1}"+redacted)
	text = directive.ReplaceAllString(text, "${1}"+redacted)
	values := func(val value) (int, int, string, bool) {
		return val.mask()
	}
	nameLine, valueLine := newLines(), newLines()
	text = rewrite(namedValue, text, func(t string, m []int) (int, int, string, bool) {
		if !secretName(t[m[2]:m[3]]) {
			return 0, 0, "", false
		}
		// After "value:" YAML may continue on the lines below.
		colon := t[m[4]] == ':'
		return values(value{text: t, name: m[0], from: m[1], colon: colon, closed: true, nameLine: &nameLine, valueLine: &valueLine})
	})
	text = replaceGroups(valueNamed, text, func(g []string) string {
		body := strings.Trim(g[1], `\"'`)
		if !secretName(g[2]) || body == "" || body == redacted {
			return g[0]
		}
		return strings.Replace(g[0], body, redacted, 1)
	})
	nameLine, valueLine = newLines(), newLines()
	text = rewrite(cliFlag, text, func(t string, m []int) (int, int, string, bool) {
		if !secretName(t[m[2]:m[3]]) || m[1] >= len(t) || t[m[1]] == '-' || t[m[1]] == '\n' {
			return 0, 0, "", false
		}
		// A flag's value is one word, or quoted.
		return values(value{text: t, name: m[0], from: m[1], closed: true, word: true, nameLine: &nameLine, valueLine: &valueLine})
	})
	nameLine, valueLine = newLines(), newLines()
	return rewrite(keyValue, text, func(t string, m []int) (int, int, string, bool) {
		name := t[m[2]:m[3]]
		if !forced(name) && !secretName(name) {
			return 0, 0, "", false
		}
		sep := t[m[6]:m[7]]
		colon := strings.Contains(sep, ":") || strings.HasSuffix(strings.ToLower(sep), "3a")
		// "pass: 12 fail: 3" counts tests.
		if strings.EqualFold(name, "pass") && count.MatchString(t[m[1]:min(m[1]+16, len(t))]) {
			return 0, 0, "", false
		}
		return values(value{
			text: t, name: m[0], from: m[1], all: forced(name),
			// Only a password, or a header, goes on to the end of a line.
			colon: colon, closed: m[5] > m[4], word: !colon || !longValue(name),
			nameLine: &nameLine, valueLine: &valueLine,
		})
	})
}

// rewrite calls replace for each match of re, and puts repl in place of
// text[start:end] when it says so. Matches before end are skipped, whether it
// was replaced or only found to hold nothing, so that no text is examined
// again for each name in it.
func rewrite(re *regexp.Regexp, text string, replace func(text string, m []int) (start, end int, repl string, ok bool)) string {
	var out strings.Builder
	done, examined := 0, 0
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		if m[0] < max(done, examined) {
			continue
		}
		start, end, repl, ok := replace(text, m)
		if !ok {
			examined = max(examined, end)
			continue
		}
		if start < done {
			continue
		}
		out.WriteString(text[done:start])
		out.WriteString(repl)
		done = end
	}
	if done == 0 {
		return text
	}
	out.WriteString(text[done:])
	return out.String()
}

// maskRejected masks a rejected value at from: the string if it is quoted,
// else the rest of the line, as its end cannot be told.
func maskRejected(text string, from int) (start, end int, repl string, ok bool) {
	rest := text[from : from+indexOrEnd(text[from:], "\n")]
	if q := openingQuote.FindString(rest); q != "" {
		if n := closingQuote(rest, q); n >= 0 {
			inner := rest[len(q):n]
			return from + len(q), from + n, redacted, inner != "" && inner != redacted
		}
		from, rest = from+len(q), rest[len(q):]
	}
	return from, from + len(rest), redacted, rest != "" && rest != redacted
}

// maskElement masks the text of an XML element, which starts at from: up to
// its delimiter, however far, or to the end of the line when there is none. A
// tag on a later line that closes nothing, as in "<nil>", is no delimiter.
// rewrite skips what was masked. unclosedCDATA is set once no "]]>" is left, so
// that it is not looked for again.
func maskElement(text string, from int, cdata bool, unclosedCDATA *bool) (start, end int, repl string, ok bool) {
	rest := text[from:]
	eol := indexOrEnd(rest, "\n")
	n := -1
	switch {
	case !cdata:
		if n = strings.IndexByte(rest, '<'); n > eol && !strings.HasPrefix(rest[n:], "</") {
			n = -1
		}
	case !*unclosedCDATA:
		n = strings.Index(rest, "]]>")
		*unclosedCDATA = n < 0
	}
	if n < 0 {
		n = eol
	}
	val := strings.TrimRight(rest[:n], " \t\n")
	return from, from + len(val), redacted, val != "" && val != redacted
}

// lines finds the line around a position without searching it again for each
// match on it. Positions must not go back beyond the last line found.
type lines struct{ start, end int }

func newLines() lines { return lines{start: 1} }

func (l *lines) around(text string, pos int) (start, end int) {
	if pos < l.start || pos > l.end {
		l.start = strings.LastIndexByte(text[:pos], '\n') + 1
		l.end = pos + indexOrEnd(text[pos:], "\n")
	}
	return l.start, l.end
}

// value is what follows a credential's name in a text.
type value struct {
	text string
	// name and from are where the name and the value start.
	name, from int
	// colon is a ":" separator, after which YAML may continue the value on
	// the lines below.
	colon bool
	// closed is a quote between the name and the separator.
	closed bool
	// word ends an unquoted value at a space, unless the name starts its line.
	word bool
	// all masks every part of a structure, reference fields included.
	all bool
	// nameLine and valueLine are shared by the values of one text.
	nameLine, valueLine *lines
}

// mask finds the extent of the value and what to put in its place.
func (v value) mask() (start, end int, repl string, ok bool) {
	text, from := v.text, v.from
	_, eol := v.valueLine.around(text, from)
	lineStart, _ := v.nameLine.around(text, v.name)
	atStart := linePrefix.MatchString(text[lineStart:v.name])
	// A quote that opened before the name and did not close after it ends
	// the value too: -H "Authorization: …" https://…
	if !v.closed && v.name > 0 && strings.IndexByte(`"'`, text[v.name-1]) >= 0 && !atStart {
		eol = from + indexOrEnd(text[from:eol], text[v.name-1:v.name])
	}
	rest := text[from:eol]
	if v.colon {
		if b := blockValue.FindStringSubmatch(rest); b != nil {
			return v.block(eol, lineStart, atStart, b[1] != "")
		}
		skip := len(yamlTags.FindString(rest))
		from, rest = from+skip, rest[skip:]
	}
	if p := rejected.FindString(rest); p != "" {
		// The API server repeats the value, maybe on the next line.
		at := from + len(p)
		if strings.TrimSpace(text[at:eol]) == "" && eol < len(text) {
			at = eol + 1
			for at < len(text) && (text[at] == ' ' || text[at] == '\t') {
				at++
			}
		}
		return maskRejected(text, at)
	}
	if rest == "" || complaint.MatchString(rest) {
		return 0, 0, "", false
	}

	if q := openingQuote.FindString(rest); q != "" {
		quoted, n := rest, closingQuote(rest, q)
		if n < 0 && v.colon {
			// A quoted scalar goes on in deeper lines.
			_, deeper := indented(text, eol, v.indent(lineStart, atStart), false)
			quoted = text[from:max(eol, deeper)]
			n = closingQuote(quoted, q)
		}
		if n < 0 {
			inner := quoted[len(q):]
			return from + len(q), from + len(quoted), redacted, inner != "" && inner != redacted
		}
		if after := from + n + len(q); after >= len(text) || strings.IndexByte(afterDelimiter, text[after]) >= 0 {
			inner := quoted[len(q):n]
			return from + len(q), from + n, redacted, inner != "" && inner != redacted
		}
	}
	if (rest[0] == '[' || rest[0] == '{') && !strings.HasPrefix(rest, redacted) {
		n := matchBracket(text[from:])
		if n < 0 && len(rest) < 8 && strings.Trim(rest, "[]{} \t") == "" {
			// Cut off: what is written below it still goes.
			return v.block(eol, lineStart, atStart, true)
		}
		// A value that starts a line ends with its bracket; more after it
		// makes it a plain scalar.
		whole := n > 0 && (from+n >= len(text) || strings.IndexByte(afterDelimiter, text[from+n]) >= 0)
		if whole && v.colon && atStart && from+n < eol {
			whole = trailer.MatchString(text[from+n : min(from+n+64, eol)])
		}
		// Braces inside escaped strings cannot be told apart.
		if whole && !strings.Contains(text[from:from+n], `\"`) {
			seg := text[from : from+n]
			if holdsSecret(seg, v.all) {
				return from, from + n, redacted, true
			}
			if v.colon && atStart && strings.Trim(seg, "[]{} ") == "" {
				// "{}" with a value below it.
				return v.block(eol, lineStart, atStart, true)
			}
			return 0, from + n, "", false
		}
	}

	end = eol
	if v.word && !atStart {
		n := indexOrEnd(rest, " \t")
		if scheme := authScheme.FindString(rest); scheme != "" {
			n = len(scheme) + indexOrEnd(rest[len(scheme):], " \t")
		}
		word := rest[:n]
		end = from + len(strings.TrimRight(word, "\"'}]),;>"))
		// The "]" of an earlier replacement is not a delimiter.
		if i := strings.LastIndex(word, redacted); i >= 0 {
			end = max(end, from+i+len(redacted))
		}
	}
	if v.colon && atStart {
		// A folded scalar goes on in deeper lines.
		_, deeper := indented(text, eol, v.name-lineStart, false)
		end = max(end, deeper)
	}
	val := strings.TrimRight(text[from:end], " \t")
	if val == "" || alreadyMasked.MatchString(val) || !v.all && emptyValue.MatchString(val) {
		return 0, 0, "", false
	}
	return from, end, redacted, true
}

// indent is the depth that a continuation of the value must exceed.
func (v value) indent(lineStart int, atStart bool) int {
	if atStart {
		return v.name - lineStart
	}
	line := v.text[lineStart:v.name]
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// block masks a value written on the lines below its name.
func (v value) block(eol, lineStart int, atStart, scalar bool) (start, end int, repl string, ok bool) {
	start, end = indented(v.text, eol, v.indent(lineStart, atStart), atStart)
	if start >= end {
		return 0, 0, "", false
	}
	block := v.text[start:end]
	body := strings.TrimLeft(block, " \t")
	if body == redacted {
		return 0, 0, "", false
	}
	if !scalar && !holdsSecret(block, v.all) {
		if !strings.Contains(block, "#") {
			return 0, end, "", false
		}
		// Comments are not parsed: their names are looked at one by one,
		// unless the block is too long to go over again.
		if len(block) <= maxBracket {
			return 0, 0, "", false
		}
	}
	return start, end, block[:len(block)-len(body)] + redacted, true
}

// indented is the range of the lines after eol that are indented deeper than
// indent, and, for lists, "- " items at that depth.
func indented(text string, eol, indent int, lists bool) (start, end int) {
	start = min(eol+1, len(text))
	end = eol
	for pos := start; pos < len(text); {
		next := pos + indexOrEnd(text[pos:], "\n")
		line := text[pos:next]
		body := strings.TrimLeft(line, " \t")
		depth := len(line) - len(body)
		switch {
		case body == "":
		case stackFrame.MatchString(body):
			// A trace under an error is not part of its value.
			return start, end
		case depth > indent, lists && depth == indent && strings.HasPrefix(body, "- "):
			end = next
		default:
			return start, end
		}
		pos = next + 1
	}
	return start, end
}

func indexOrEnd(s, chars string) int {
	if i := strings.IndexAny(s, chars); i >= 0 {
		return i
	}
	return len(s)
}

// closingQuote is the index in s of the delimiter closing the quote that s
// opens with, or -1. A quote escaped once more than the opening one is part of
// the string.
func closingQuote(s, q string) int {
	n, c := len(q)-1, q[len(q)-1]
	for i := len(q); i < len(s); i++ {
		if s[i] != c {
			continue
		}
		if c == '\'' && n == 0 && i+1 < len(s) && s[i+1] == '\'' {
			i++
			continue
		}
		slashes := 0
		for slashes < i-len(q) && s[i-1-slashes] == '\\' {
			slashes++
		}
		if slashes%(2*n+2) == n {
			return i - n
		}
	}
	return -1
}

// maxBracket is how far the end of a bracketed value is looked for.
const maxBracket = 4 << 10

// matchBracket is the length of the bracketed value s starts with, or -1.
func matchBracket(s string) int {
	depth, quote := 0, byte(0)
	for i := 0; i < len(s) && i < maxBracket; i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\\':
			i++
		case (c == '"' || c == '\'') && i > 0 && strings.IndexByte("[{,: \n", s[i-1]) >= 0:
			quote = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// userinfo reports whether what stands before an "@" in a URL holds
// credentials: "user", "user:pa/ss", but not "host:port/path".
func userinfo(s string) bool {
	i := strings.IndexAny(s, "/?#")
	if i < 0 {
		return true
	}
	_, password, ok := strings.Cut(s[:i], ":")
	return ok && strings.Trim(password, "0123456789") != ""
}

func replaceGroups(re *regexp.Regexp, text string, replace func(groups []string) string) string {
	return re.ReplaceAllStringFunc(text, func(m string) string {
		return replace(re.FindStringSubmatch(m))
	})
}
