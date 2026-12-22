// Package plain cleans short texts that people write about themselves.
package plain

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neuronfndn/outcast/internal/fail"
)

// Line makes one line of visible text from s. It drops invisible characters,
// which can reorder or hide the text around them, except the one that joins
// emoji. what names the text in the error when it is longer than max.
func Line(s, what string, max int) (string, error) {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) || r == '\u200d' {
			return r
		}
		return -1
	}, s)
	if utf8.RuneCountInString(s) > max {
		return "", fail.Invalidf("%s can be up to %d characters.", what, max)
	}
	return s, nil
}

// Text cleans a longer text and keeps its lines.
func Text(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n"))
}
