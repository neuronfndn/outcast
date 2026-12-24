// Package secret finds passwords and keys in what someone pushes.
package secret

import (
	"bytes"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxFindings = 10
	maxLine     = 64 << 10
)

// Finding says where something was found, and never what it was.
type Finding struct {
	Kind   string
	Path   string
	Line   int
	Commit string
	Sure   bool // it has the form of a real key, and is not only named like one
}

type rule struct {
	kind string
	hint string // every match has this in it, which is quicker to look for
	re   *regexp.Regexp
}

// Keys that say themselves what they are. These hardly ever match by chance.
var rules = []rule{
	{"A private key", "PRIVATE KEY", regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)},
	{"An Outcast token", "outcast_", regexp.MustCompile(`\boutcast_(?:refresh_)?[a-z2-7]{52}\b`)},
	{"The secret of a webhook", "whsec_", regexp.MustCompile(`\bwhsec_[A-Za-z0-9+/]{32,}={0,2}`)},
	{"An AWS key", "A", regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z2-7]{16}\b`)},
	{"A GitHub token", "gh", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`)},
	{"A GitHub token", "github_pat_", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{60,}\b`)},
	{"A GitLab token", "glpat-", regexp.MustCompile(`\bglpat-[\w-]{20,}`)},
	{"A Slack token", "xox", regexp.MustCompile(`\bxox[abeoprs]-[0-9A-Za-z-]{20,}`)},
	{"A Slack webhook", "hooks.slack.com", regexp.MustCompile(`hooks\.slack\.com/services/T\w{6,}/B\w{6,}/\w{16,}`)},
	{"A Discord webhook", "/api/webhooks/", regexp.MustCompile(`discord(?:app)?\.com/api/webhooks/\d{15,}/[\w-]{50,}`)},
	{"A Stripe key", "k_live_", regexp.MustCompile(`\b[sr]k_live_[0-9A-Za-z]{20,}`)},
	{"A Google API key", "AIza", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{"An OpenAI key", "sk-", regexp.MustCompile(`\bsk-(?:(?:proj|svcacct|admin)-[\w-]{40,}|[A-Za-z0-9]{20}T3BlbkFJ[A-Za-z0-9]{20})`)},
	{"An Anthropic key", "sk-ant-", regexp.MustCompile(`\bsk-ant-[a-z]+\d\d-[\w-]{60,}`)},
	{"An npm token", "npm_", regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{"A PyPI token", "pypi-", regexp.MustCompile(`\bpypi-AgE[\w-]{50,}`)},
	{"A Hugging Face token", "hf_", regexp.MustCompile(`\bhf_[A-Za-z]{34}\b`)},
	{"A SendGrid key", "SG.", regexp.MustCompile(`\bSG\.[\w-]{22}\.[\w-]{43}`)},
	{"A DigitalOcean token", "_v1_", regexp.MustCompile(`\bdo[opr]_v1_[a-f0-9]{64}\b`)},
	{"A Shopify token", "shp", regexp.MustCompile(`\bshp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}\b`)},
	{"A Linear key", "lin_api_", regexp.MustCompile(`\blin_api_[A-Za-z0-9]{40}\b`)},
	{"A Telegram bot token", ":AA", regexp.MustCompile(`\b\d{8,10}:AA[\w-]{33}\b`)},
}

var (
	named  = regexp.MustCompile(`(?i)(?:passwo?r?d|passphrase|secret|api_?-?key|access_?-?key|auth_?-?token|access_?-?token)["']?\s*(?::=|=>|[:=])\s*["']([^"'\s]{10,200})["']`)
	inURL  = regexp.MustCompile(`\b[a-z][a-z0-9+.-]{1,20}://[^\s:/@"'<>]{1,60}:([^\s:/@"'<>]{6,100})@[\w.-]+`)
	unreal = regexp.MustCompile(`(?i)example|sample|dummy|placeholder|change.?me|your|xxxx|\*\*\*|\.\.\.|1234|test|fake|localhost|[${}<>()%]`)
)

// find returns what one line has in it, or nothing.
func find(line string) (kind string, sure bool) {
	for _, r := range rules {
		if !strings.Contains(line, r.hint) {
			continue
		}
		if m := r.re.FindString(line); m != "" && !strings.Contains(m, "EXAMPLE") && mixed(m) {
			return r.kind, true
		}
	}
	if m := inURL.FindStringSubmatch(line); m != nil && !unreal.MatchString(m[0]) && !strings.EqualFold(m[1], "password") {
		return "A password in an address", false
	}
	if m := named.FindStringSubmatch(line); m != nil && !unreal.MatchString(m[1]) && random(m[1]) {
		return "What looks like a password or key", false
	}
	return "", false
}

// mixed is false for keys like ghp_xxxxxxxx in documentation.
func mixed(s string) bool {
	seen := map[rune]bool{}
	for _, c := range s {
		seen[c] = true
	}
	return len(seen) >= 10
}

// random tells a made-up password or key from words and names.
func random(s string) bool {
	count := map[rune]float64{}
	digits, letters := false, false
	for _, c := range s {
		count[c]++
		digits = digits || c >= '0' && c <= '9'
		letters = letters || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	n, bits := float64(len(s)), 0.0
	for _, k := range count {
		bits -= k / n * math.Log2(k/n)
	}
	return digits && letters && bits >= 3
}

var errStop = errors.New("nothing more to look for")

// Scanner reads commits as "git log -p -U0" prints them, with a format that
// writes a \x01 and the ID of each. It stops reading, with an error, when it
// has found enough or read more than Max.
type Scanner struct {
	Max   int64
	Found []Finding
	Over  bool // there was more to read than Max

	read       int64
	line       []byte
	commit     string
	path       string
	at         int
	olds, news int // lines left in this part of a file
}

func (s *Scanner) Write(p []byte) (int, error) {
	n := len(p)
	if s.read += int64(n); s.read > s.Max {
		s.Over = true
		return 0, errStop
	}
	for {
		part, rest, end := bytes.Cut(p, []byte("\n"))
		if room := maxLine - len(s.line); len(part) > room {
			part = part[:room]
		}
		s.line = append(s.line, part...)
		if !end {
			return n, nil
		}
		s.next(string(s.line))
		s.line, p = s.line[:0], rest
		if len(s.Found) >= maxFindings {
			return 0, errStop
		}
	}
}

// Close looks at a last line that has no end.
func (s *Scanner) Close() {
	if len(s.line) > 0 && len(s.Found) < maxFindings {
		s.next(string(s.line))
	}
	s.line = nil
}

func (s *Scanner) next(line string) {
	if s.olds > 0 || s.news > 0 {
		switch {
		case strings.HasPrefix(line, "+"):
			s.check(line[1:])
			s.news--
			s.at++
		case strings.HasPrefix(line, "-"):
			s.olds--
		}
		return
	}
	switch {
	case strings.HasPrefix(line, "\x01"):
		s.commit, s.path = line[1:], ""
	case strings.HasPrefix(line, "+++ "):
		s.path = strings.TrimSuffix(strings.TrimPrefix(line[4:], "b/"), "\t")
	case strings.HasPrefix(line, "@@ -"):
		f := strings.Fields(line)
		if len(f) >= 3 {
			_, s.olds = span(f[1])
			s.at, s.news = span(f[2])
		}
	}
}

func (s *Scanner) check(text string) {
	kind, sure := find(text)
	if kind == "" {
		return
	}
	for i, f := range s.Found { // the same line, moved or written again
		if f.Path == s.path && f.Kind == kind && (f.Line == s.at || f.Commit != s.commit) {
			s.Found[i].Sure = f.Sure || sure
			return
		}
	}
	s.Found = append(s.Found, Finding{Kind: kind, Path: s.path, Line: s.at, Commit: s.commit, Sure: sure})
}

// span reads "-1,2" or "+3" of the line above changed lines.
func span(s string) (start, n int) {
	a, b, many := strings.Cut(s[1:], ",")
	start, _ = strconv.Atoi(a)
	if n = 1; many {
		n, _ = strconv.Atoi(b)
	}
	return start, n
}
