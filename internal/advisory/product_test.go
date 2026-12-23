package advisory

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProducts(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "<1.4": "< 1.4", "<= 1.3": "<= 1.3", ">=1.2,<1.4": ">= 1.2, < 1.4", ">= 1.2, <= 1.4-beta.1+x": ">= 1.2, <= 1.4-beta.1+x", "= 1.3": "= 1.3", ">= v1.0.0": ">= v1.0.0", " <  1.4 ": "< 1.4",
	} {
		l, err := cleanProducts([]Product{{}, {Ecosystem: "npm", Package: "kelp", Affected: in}})
		if err != nil || len(l) != 1 || l[0].Affected != want {
			t.Errorf("%q: %+v %v, want %q", in, l, err, want)
		}
	}
	for _, bad := range []string{"1.4", "up to 1.4", "> 1.2", "< 1.4, >= 1.2", ">= 1, < 2, < 3", ">= 1 < 2", ",", ", < 2", ">= 1,", "<", "< $(id)", "= 1, < 2", "< -1"} {
		if l, err := cleanProducts([]Product{{Ecosystem: "npm", Package: "kelp", Affected: bad}}); err == nil {
			t.Errorf("%q passes as %+v", bad, l)
		}
	}
	if l, err := cleanProducts([]Product{{Ecosystem: Other, Affected: "up to 1.4, on Mondays"}}); err != nil || l[0].Affected != "up to 1.4, on Mondays" {
		t.Error(l, err)
	}
	if _, err := cleanProducts(make([]Product, 1000)); err != nil {
		t.Error("empty rows count")
	}
	if _, err := cleanProducts(many(maxProducts + 1)); err == nil {
		t.Error("no limit")
	}

	for p, want := range map[Product]string{
		{"npm", "a", "< 1.4.0", ""}:                   `{"package":{"ecosystem":"npm","name":"a"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.4.0"}]}]}`,
		{"npm", "a", "< 1.4", ""}:                     `{"package":{"ecosystem":"npm","name":"a"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1.4"}]}]}`,
		{"Go", "x.org/a", ">= v1.0.0, <= v1.3.0", ""}: `{"package":{"ecosystem":"Go","name":"x.org/a"},"ranges":[{"type":"SEMVER","events":[{"introduced":"1.0.0"},{"last_affected":"1.3.0"}]}]}`,
		{"PyPI", "a", ">= 1.0", "2.0"}:                `{"package":{"ecosystem":"PyPI","name":"a"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"1.0"},{"fixed":"2.0"}]}]}`,
		{"PyPI", "a", "", ""}:                         `{"package":{"ecosystem":"PyPI","name":"a"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"}]}]}`,
		{"npm", "a", "= 1.3.0", "1.3.1"}:              `{"package":{"ecosystem":"npm","name":"a"},"versions":["1.3.0"]}`,
		{Other, "a", "< 1", ""}:                       `null`,
	} {
		if b, _ := json.Marshal(p.osv()); string(b) != want {
			t.Errorf("%+v:\n%s, want\n%s", p, b, want)
		}
	}
}

func many(n int) []Product {
	var l []Product
	for range n {
		l = append(l, Product{Ecosystem: Other, Package: strings.Repeat("a", 3)})
	}
	return l
}
