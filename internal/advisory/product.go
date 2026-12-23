package advisory

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Product is one thing that a problem is in. Something that is in several
// packages, or in several ranges of versions, has more than one.
type Product struct {
	Ecosystem string `json:"ecosystem"`          // ID of one of Ecosystems
	Package   string `json:"package,omitempty"`  // may be empty for Other
	Affected  string `json:"affected,omitempty"` // empty means every version
	Patched   string `json:"patched,omitempty"`  // empty means none yet
}

// Ecosystem is a place that packages come from. The IDs are those of the Open
// Source Vulnerability format.
type Ecosystem struct {
	ID, Name, Example string
	semver            bool
}

// Other is for everything that scanners do not know. Its versions can be words.
const Other = "Other"

const maxProducts = 20

var Ecosystems = []Ecosystem{
	{"npm", "npm", "left-pad", true},
	{"PyPI", "PyPI (pip)", "requests", false},
	{"Go", "Go", "example.com/kelp", true},
	{"crates.io", "crates.io (Rust)", "serde", true},
	{"Maven", "Maven", "org.example:kelp", false},
	{"NuGet", "NuGet", "Newtonsoft.Json", false},
	{"RubyGems", "RubyGems", "rails", false},
	{"Packagist", "Packagist (Composer)", "vendor/package", false},
	{"Hex", "Hex (Erlang, Elixir)", "phoenix", true},
	{"Pub", "Pub (Dart)", "http", true},
	{"SwiftURL", "Swift", "https://example.com/kelp.git", true},
	{"GitHub Actions", "GitHub Actions", "owner/action", false},
	{Other, "Something else", "The app, a server, a device…", false},
}

func ecosystem(id string) (Ecosystem, bool) {
	for _, e := range Ecosystems {
		if e.ID == id {
			return e, true
		}
	}
	return Ecosystem{}, false
}

// Name is what people call the ecosystem.
func (p Product) Name() string {
	e, _ := ecosystem(p.Ecosystem)
	return e.Name
}

const version = `[0-9A-Za-z][0-9A-Za-z.+_~:!-]*`

var (
	exactly  = regexp.MustCompile(`^= ?(` + version + `)$`)
	between  = regexp.MustCompile(`^(?:>= ?(` + version + `))?(?:, ?)?(?:(<=?) ?(` + version + `))?$`)
	single   = regexp.MustCompile(`^` + version + `$`)
	semantic = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// versions is a range from From, up to and including To, or up to but without
// Before; or else only the version Only.
type versions struct{ Only, From, To, Before string }

func parseVersions(s string) (v versions, ok bool) {
	if m := exactly.FindStringSubmatch(s); m != nil {
		return versions{Only: m[1]}, true
	}
	m := between.FindStringSubmatch(s)
	if m == nil || s != "" && m[1] == "" && m[3] == "" || strings.Contains(s, ",") != (m[1] != "" && m[3] != "") {
		return v, false
	}
	v.From = m[1]
	if m[2] == "<" {
		v.Before = m[3]
	} else {
		v.To = m[3]
	}
	return v, true
}

// String is the one way to write a range.
func (v versions) String() string {
	var parts []string
	for _, p := range [][2]string{{"= ", v.Only}, {">= ", v.From}, {"<= ", v.To}, {"< ", v.Before}} {
		if p[1] != "" {
			parts = append(parts, p[0]+p[1])
		}
	}
	return strings.Join(parts, ", ")
}

func cleanProducts(list []Product) ([]Product, error) {
	out := []Product{}
	for _, p := range list {
		var err error
		if p.Package, err = line(p.Package, 200, "Package names"); err != nil {
			return nil, err
		}
		if p.Affected, err = line(p.Affected, 200, "Affected versions"); err != nil {
			return nil, err
		}
		if p.Patched, err = line(p.Patched, 200, "Patched versions"); err != nil {
			return nil, err
		}
		if p == (Product{}) {
			continue // a row that was left alone
		}
		if _, ok := ecosystem(p.Ecosystem); !ok {
			return nil, fail.Invalid("Choose what kind of thing is affected.")
		}
		if len(out) == maxProducts {
			return nil, fail.Invalidf("An advisory can name up to %d affected things.", maxProducts)
		}
		if p.Ecosystem != Other {
			if p.Package == "" || strings.Contains(p.Package, " ") {
				return nil, fail.Invalidf("Enter the name of the package as it is on %s.", p.Name())
			}
			v, ok := parseVersions(p.Affected)
			if !ok {
				return nil, fail.Invalidf("Write the affected versions of %s like “< 1.4”, “<= 1.3”, “>= 1.2, < 1.4” or “= 1.3”. For several ranges, add it again.", p.Package)
			}
			p.Affected = v.String()
			if p.Patched != "" && !single.MatchString(p.Patched) {
				return nil, fail.Invalidf("Enter the first patched version of %s, such as “1.4”.", p.Package)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// Products reads what an advisory affects.
func Products(x dbq.Advisory) []Product {
	var out []Product
	json.Unmarshal([]byte(x.Products), &out)
	return out
}

func encode(list []Product) string {
	b, _ := json.Marshal(list)
	return string(b)
}

// osv returns the product for scanners, or nil if it is not a package.
func (p Product) osv() *osvAffected {
	e, ok := ecosystem(p.Ecosystem)
	v, valid := parseVersions(p.Affected)
	if !ok || !valid || p.Ecosystem == Other {
		return nil
	}
	o := &osvAffected{Package: &osvPackage{p.Ecosystem, p.Package}}
	if v.Only != "" {
		o.Versions = []string{v.Only}
		return o
	}
	end, last := v.Before, v.To
	if end == "" && last == "" {
		end = p.Patched
	}
	// Go writes versions with a v, and this format without.
	kind := "ECOSYSTEM"
	if e.semver {
		kind = "SEMVER"
		for _, s := range []*string{&v.From, &end, &last} {
			t := strings.TrimPrefix(*s, "v")
			if t != "" && !semantic.MatchString(t) {
				kind = "ECOSYSTEM"
			}
		}
		if kind == "SEMVER" || p.Ecosystem == "Go" {
			for _, s := range []*string{&v.From, &end, &last} {
				*s = strings.TrimPrefix(*s, "v")
			}
		}
	}
	if v.From == "" {
		v.From = "0"
	}
	r := osvRange{Type: kind, Events: []map[string]string{{"introduced": v.From}}}
	if end != "" {
		r.Events = append(r.Events, map[string]string{"fixed": end})
	} else if last != "" {
		r.Events = append(r.Events, map[string]string{"last_affected": last})
	}
	o.Ranges = []osvRange{r}
	return o
}
