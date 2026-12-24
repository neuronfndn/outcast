package diff

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Side is a file before or after a change. A path of "" means that there is
// none.
type Side struct {
	Path string
	Data []byte
}

const (
	around   = 3    // unchanged lines that are shown near a change
	maxEdits = 1500 // more, and the changed part is shown as replaced
)

// Make compares two versions of a file the way git does, for repos that only
// offer the files. Paths must not need quotes.
func Make(old, new Side) File {
	var b strings.Builder
	a, z := old.Path, new.Path
	if a == "" {
		a = z
	}
	if z == "" {
		z = a
	}
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n", a, z)
	from, to := "a/"+a, "b/"+z
	switch {
	case old.Path == "":
		b.WriteString("new file mode 100644\n")
		from = "/dev/null"
	case new.Path == "":
		b.WriteString("deleted file mode 100644\n")
		to = "/dev/null"
	case a != z:
		fmt.Fprintf(&b, "rename from %s\nrename to %s\n", a, z)
	}
	if !text(old.Data) || !text(new.Data) {
		fmt.Fprintf(&b, "Binary files %s and %s differ\n", from, to)
		return parseFile(b.String())
	}
	if bytes.Equal(old.Data, new.Data) {
		return parseFile(b.String())
	}
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", from, to)
	hunks(&b, lines(old.Data), lines(new.Data))
	return parseFile(b.String())
}

func text(b []byte) bool { return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b) }

// lines keeps the line breaks, so that a missing one at the end counts.
func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	l := strings.SplitAfter(string(b), "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

type edit struct {
	op   byte // ' ', '-' or '+'
	line string
}

func hunks(b *strings.Builder, x, y []string) {
	all := edits(x, y)
	oldAt, newAt := 0, 0 // lines before all[i]
	for i := 0; i < len(all); {
		if all[i].op == ' ' {
			i, oldAt, newAt = i+1, oldAt+1, newAt+1
			continue
		}
		start := max(i-around, 0)
		// It goes on until there are more unchanged lines than fit between.
		end, same := i, 0
		for end < len(all) && same <= 2*around {
			if all[end].op == ' ' {
				same++
			} else {
				same = 0
			}
			end++
		}
		end -= max(same-around, 0)
		h := Hunk{OldStart: oldAt - (i - start), NewStart: newAt - (i - start)}
		for _, e := range all[start:end] {
			if e.op != '+' {
				h.OldLines++
			}
			if e.op != '-' {
				h.NewLines++
			}
		}
		oldAt, newAt = h.OldStart+h.OldLines, h.NewStart+h.NewLines
		// Git counts from 1, unless there are no lines.
		if h.OldLines > 0 {
			h.OldStart++
		}
		if h.NewLines > 0 {
			h.NewStart++
		}
		fmt.Fprintf(b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, e := range all[start:end] {
			b.WriteByte(e.op)
			b.WriteString(e.line)
			if !strings.HasSuffix(e.line, "\n") {
				b.WriteString("\n\\ No newline at end of file\n")
			}
		}
		i = end
	}
}

// edits finds the shortest way from x to y (Myers).
func edits(x, y []string) []edit {
	head := 0
	for head < len(x) && head < len(y) && x[head] == y[head] {
		head++
	}
	tail := 0
	for tail < len(x)-head && tail < len(y)-head && x[len(x)-1-tail] == y[len(y)-1-tail] {
		tail++
	}
	out := make([]edit, 0, len(x)+len(y))
	for _, l := range x[:head] {
		out = append(out, edit{' ', l})
	}
	out = append(out, middle(x[head:len(x)-tail], y[head:len(y)-tail])...)
	for _, l := range x[len(x)-tail:] {
		out = append(out, edit{' ', l})
	}
	return out
}

func middle(x, y []string) []edit {
	n, m := len(x), len(y)
	most := min(n+m, maxEdits)
	far := make([]int32, 2*most+3) // how much of x each diagonal reached
	mid := most + 1
	var steps [][]int32
	if n > 0 && m > 0 {
		for d := 0; d <= most; d++ {
			for k := -d; k <= d; k += 2 {
				i := far[mid+k-1] + 1
				if k == -d || k != d && far[mid+k-1] < far[mid+k+1] {
					i = far[mid+k+1]
				}
				j := i - int32(k)
				for i >= 0 && j >= 0 && int(i) < n && int(j) < m && x[i] == y[j] {
					i, j = i+1, j+1
				}
				far[mid+k] = i
				if int(i) >= n && int(j) >= m {
					return back(x, y, append(steps, nil), d)
				}
			}
			steps = append(steps, append([]int32(nil), far[mid-d:mid+d+1]...))
		}
	}
	out := make([]edit, 0, n+m)
	for _, l := range x {
		out = append(out, edit{'-', l})
	}
	for _, l := range y {
		out = append(out, edit{'+', l})
	}
	return out
}

// back walks from the end of both to their start. steps[d] has how far the
// diagonals -d to d were after d edits.
func back(x, y []string, steps [][]int32, d int) []edit {
	i, j := len(x), len(y)
	var out []edit
	for ; d > 0; d-- {
		was := steps[d-1]
		reach := func(k int) int32 {
			if k < -(d-1) || k > d-1 {
				return -1
			}
			return was[k+d-1]
		}
		k := i - j
		before := k - 1
		if k == -d || k != d && reach(k-1) < reach(k+1) {
			before = k + 1
		}
		pi := int(reach(before))
		pj := pi - before
		for i > pi && j > pj && i > 0 && j > 0 && x[i-1] == y[j-1] {
			i, j = i-1, j-1
			out = append(out, edit{' ', x[i]})
		}
		if before == k+1 {
			j--
			out = append(out, edit{'+', y[j]})
		} else {
			i--
			out = append(out, edit{'-', x[i]})
		}
	}
	for i > 0 {
		i--
		out = append(out, edit{' ', x[i]})
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}
