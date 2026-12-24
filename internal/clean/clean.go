// Package clean makes what other servers say fit to show and to put in
// addresses.
package clean

import (
	"io/fs"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// Line makes one line of visible text, cut at n characters.
func Line(s string, n int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsPrint(r) && r != '\u200d' {
			continue
		}
		if n--; n < 0 {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Time reads a date as seconds, or 0.
func Time(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.Unix() < 0 {
		return 0
	}
	return t.Unix()
}

// WebLink is empty unless s leads to a website.
func WebLink(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || len(s) > 500 {
		return ""
	}
	return u.String()
}

// Path tells whether p can be one in a repo.
func Path(p string) bool { return p != "." && len(p) <= 4096 && fs.ValidPath(p) }

// Branch is for names that end up in addresses.
func Branch(s string) bool { return Path(s) && Line(s, 500) == s }
