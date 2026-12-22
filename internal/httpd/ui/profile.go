package ui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/profile"
)

// Dots beside the name of a language. The name always stands next to it.
var languageColors = map[string]string{
	"Go": "#00add8", "Rust": "#c9703f", "C": "#7a7a7a", "C++": "#f34b7d", "C#": "#2b9a2b", "JavaScript": "#e6c91f", "TypeScript": "#3178c6",
	"Python": "#3f7cb0", "Ruby": "#b3261e", "PHP": "#6d78b5", "Java": "#b07219", "Kotlin": "#a97bff", "Swift": "#f05138", "Shell": "#69c93b",
	"HTML": "#e34c26", "CSS": "#7b4fb0", "Zig": "#ec915c", "Elixir": "#8a5a9e", "Haskell": "#7d6ba8", "Lua": "#3c4fc4", "Nix": "#7e7eff",
	"Vue": "#41b883", "Svelte": "#ff3e00", "Dart": "#00b4ab",
}

func languageColor(l string) string { return cmp.Or(languageColors[l], "#8a8a8a") }

func profileURL(name string) string { return "/" + name }

// linkSlots are the links of a user and empty places for more.
func linkSlots(u dbq.User) []string {
	out := make([]string, profile.MaxLinks)
	copy(out, strings.Split(u.Links, "\n"))
	return out
}

func repoCount(n int) string { return strconv.Itoa(n) }

func pinnedTitle(p *profile.Profile) string {
	switch {
	case len(p.Pinned()) > 0:
		return "Pinned"
	case p.Mine:
		return "Suggested repos to pin"
	}
	return "Recent repos"
}

func featured(p *profile.Profile) []dbq.Repo {
	if list := p.Pinned(); len(list) > 0 {
		return list
	}
	return p.Recent()
}

func pushedAt(r dbq.Repo) string {
	if r.PushedAt == nil {
		return "Created " + ago(r.CreatedAt)
	}
	return "Pushed " + ago(*r.PushedAt)
}

// chart is the activity picture. The most of anything is at the top; lines
// follow each kind of work from month to month.
type chart struct {
	W, H    int
	Columns []chartColumn
	Lines   []string
}

type chartColumn struct {
	X, W    int
	Name    string
	Current bool
	Items   []chartItem
}

type chartItem struct {
	X, Y        int
	Icon, Label string
}

const (
	chartHeight = 300
	chartTop    = 34
	chartBottom = 214
	chartGap    = 40 // between two labels
	chartPad    = 18
	chartText   = 28 // from an icon to its label
)

// drawChart gives the last of the months a wider column with words. Hidden work
// gets a line of its own.
func drawChart(months []profile.Month, hidden bool, width, last int) chart {
	c := chart{W: width, H: chartHeight}
	most := int64(1)
	for _, m := range months {
		most = max(most, m.Commits, m.Pulls, m.Repos, m.Hidden)
	}
	col := (width - last) / (len(months) - 1)
	var from [4][2]int // where the line of each kind has got to
	for i, m := range months {
		current := i == len(months)-1
		k := chartColumn{X: i * col, W: col, Name: m.Start.Format("January"), Current: current}
		if current {
			k.W = width - k.X
		} else if col < 110 {
			k.Name = m.Start.Format("Jan")
		}
		values := []int64{m.Pulls, m.Commits, m.Repos}
		if hidden {
			values = append(values, m.Hidden)
		}
		ys := heights(values, most)
		for n, v := range values {
			label := strconv.FormatInt(v, 10)
			if current {
				if n == 3 {
					label += " private"
				} else {
					label = plural(int(v), []string{"push request", "commit", "new repo"}[n])
				}
			}
			y := ys[n]
			x := k.X + chartPad
			c.Lines = append(c.Lines, curve(from[n], [2]int{x - 8, y}, i == 0))
			from[n] = [2]int{x + chartText + textWidth(label) + 10, y}
			if current {
				c.Lines = append(c.Lines, fmt.Sprintf("M%d %dH%d", from[n][0], y, width))
			}
			k.Items = append(k.Items, chartItem{x, y, []string{"push", "commit", "repo", "lock"}[n], label})
		}
		c.Columns = append(c.Columns, k)
	}
	return c
}

func curve(a, b [2]int, first bool) string {
	if first {
		return fmt.Sprintf("M0 %dH%d", b[1], b[0])
	}
	if a[1] == b[1] {
		return fmt.Sprintf("M%d %dH%d", a[0], a[1], b[0])
	}
	mid := (a[0] + b[0]) / 2
	return fmt.Sprintf("M%d %dC%d %d %d %d %d %d", a[0], a[1], mid, a[1], mid, b[1], b[0], b[1])
}

func textWidth(s string) int { return len(s) * 8 }

// heights places values on a scale that keeps small numbers apart from zero,
// and then moves labels that would overlap.
func heights(v []int64, most int64) []int {
	y := make([]int, len(v))
	order := []int{1, 0, 2, 3}[:len(v)] // top to bottom; commits lead when equal, so lines cross less
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(v[b], v[a]) })
	for i, x := range v {
		y[i] = chartBottom - int(math.Log1p(float64(x))/math.Log1p(float64(most))*(chartBottom-chartTop))
	}
	for i := len(order) - 2; i >= 0; i-- {
		y[order[i]] = min(y[order[i]], y[order[i+1]]-chartGap)
	}
	y[order[0]] = max(y[order[0]], chartTop)
	for i := 1; i < len(order); i++ {
		y[order[i]] = max(y[order[i]], y[order[i-1]]+chartGap)
	}
	return y
}

func lastOf(m []profile.Month, n int) []profile.Month { return m[max(0, len(m)-n):] }
