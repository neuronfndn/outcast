package deps

import (
	"cmp"
	"strings"
)

// Compare orders two versions. It follows Semantic Versioning, and what the
// other places that packages come from agree on: numbers count as numbers,
// missing ones are 0, and words like "beta" come before the version itself.
func Compare(a, b string) int {
	x, y := split(a), split(b)
	for i := range max(len(x), len(y)) {
		if c := part(x, i).compare(part(y, i)); c != 0 {
			return c
		}
	}
	return 0
}

type piece struct {
	num  string // without zeros in front
	word string
	rank int // below 0 before a release, above 0 after it
}

func (p piece) compare(q piece) int {
	if c := cmp.Compare(p.rank, q.rank); c != 0 {
		return c
	}
	if c := strings.Compare(p.word, q.word); c != 0 {
		return c
	}
	if c := cmp.Compare(len(p.num), len(q.num)); c != 0 {
		return c
	}
	return strings.Compare(p.num, q.num)
}

func part(list []piece, i int) piece {
	if i < len(list) {
		return list[i]
	}
	return piece{}
}

var ranks = map[string]int{
	"dev": -6, "snapshot": -6, "a": -5, "alpha": -5, "b": -4, "beta": -4, "milestone": -3, "m": -3, "pre": -2, "preview": -2, "c": -2, "rc": -2, "cr": -2,
	"final": 0, "ga": 0, "release": 0, "post": 1, "patch": 1, "pl": 1, "p": 1, "sp": 1, "r": 1,
}

// split cuts a version where a number meets a word, and at . - _ and ~. What
// comes after a + is about how it was built.
func split(v string) []piece {
	v, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(v)), "+")
	if len(v) > 1 && v[0] == 'v' && digit(v[1]) {
		v = v[1:]
	}
	var out []piece
	for i := 0; i < len(v); {
		j := i
		switch {
		case digit(v[i]):
			for j < len(v) && digit(v[j]) {
				j++
			}
			out = append(out, piece{num: strings.TrimLeft(v[i:j], "0")})
		case letter(v[i]):
			for j < len(v) && letter(v[j]) {
				j++
			}
			word := v[i:j]
			rank, known := ranks[word]
			switch {
			case known && rank == 0:
				i = j
				continue
			case known:
				word = "" // so that a and alpha are the same
			default:
				rank = -7
			}
			out = append(out, piece{word: word, rank: rank})
		default:
			j++
		}
		i = j
	}
	return out
}

func digit(c byte) bool  { return c >= '0' && c <= '9' }
func letter(c byte) bool { return c >= 'a' && c <= 'z' }
