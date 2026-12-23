// Package deps reads which packages a project uses from the files that package
// managers keep. The files come from strangers, so nothing here fails: what
// cannot be read is left out.
package deps

import (
	"encoding/json"
	"encoding/xml"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	MaxFiles    = 100
	MaxBytes    = 16 << 20 // of all files together
	MaxPackages = 5000

	maxName = 214
)

// Package is something that a project uses. The ecosystems have the names of
// the Open Source Vulnerability format.
type Package struct{ Ecosystem, Name, Version, File string }

type reader func(data []byte, add func(ecosystem, name, version string))

var files = map[string]reader{
	"go.mod":            goMod,
	"package-lock.json": npmLock,
	"yarn.lock":         yarnLock,
	"pnpm-lock.yaml":    pnpmLock,
	"package.json":      packageJSON,
	"Cargo.lock":        tomlLock("crates.io"),
	"poetry.lock":       tomlLock("PyPI"),
	"uv.lock":           tomlLock("PyPI"),
	"requirements.txt":  requirements,
	"Gemfile.lock":      gemLock,
	"composer.lock":     composerLock,
	"mix.lock":          mixLock,
	"pubspec.lock":      pubLock,
	"pom.xml":           pom,
	"Package.resolved":  swift,
}

var npmLocks = []string{"package-lock.json", "yarn.lock", "pnpm-lock.yaml"}

func readerOf(p string) reader {
	for dir := range strings.SplitSeq(path.Dir(p), "/") {
		if dir == "node_modules" || dir == "vendor" || dir == "testdata" {
			return nil
		}
	}
	if r := files[path.Base(p)]; r != nil {
		return r
	}
	switch ext := path.Ext(p); {
	case ext == ".csproj" || ext == ".fsproj":
		return dotnet
	case strings.HasPrefix(p, ".github/workflows/") && (ext == ".yml" || ext == ".yaml"):
		return actions
	}
	return nil
}

// Wanted picks the files worth reading from all paths of a project. Those near
// the top come first.
func Wanted(paths []string) []string {
	locked := map[string]bool{} // folders where a lock file knows better than package.json
	var out []string
	for _, p := range paths {
		if readerOf(p) != nil && !strings.Contains(p, "\n") {
			out = append(out, p)
			if slices.Contains(npmLocks, path.Base(p)) {
				locked[path.Dir(p)] = true
			}
		}
	}
	out = slices.DeleteFunc(out, func(p string) bool {
		if path.Base(p) != "package.json" {
			return false
		}
		for dir := path.Dir(p); ; dir = path.Dir(dir) {
			if locked[dir] {
				return true
			}
			if dir == "." {
				return false
			}
		}
	})
	slices.SortStableFunc(out, func(a, b string) int { return strings.Count(a, "/") - strings.Count(b, "/") })
	return out[:min(len(out), MaxFiles)]
}

// Read returns what the files name, each package and version once.
func Read(order []string, data map[string][]byte) []Package {
	var out []Package
	type key struct{ ecosystem, name, version string }
	seen := map[key]bool{}
	for _, f := range order {
		r := readerOf(f)
		if r == nil || data[f] == nil {
			continue
		}
		r(data[f], func(ecosystem, name, version string) {
			name, version = Name(ecosystem, name), strings.TrimSpace(version)
			k := key{ecosystem, name, version}
			if name == "" || version == "" || len(name) > maxName || len(version) > 100 || seen[k] || len(out) >= MaxPackages {
				return
			}
			seen[k] = true
			out = append(out, Package{ecosystem, name, version, f})
		})
	}
	return out
}

var dashes = regexp.MustCompile(`[-_.]+`)

// Name brings the ways to write the name of a package together.
func Name(ecosystem, name string) string {
	name = strings.TrimSpace(strings.ToValidUTF8(name, ""))
	switch ecosystem {
	case "PyPI":
		return strings.ToLower(dashes.ReplaceAllString(name, "-"))
	case "npm", "NuGet", "Packagist", "Hex", "Pub":
		return strings.ToLower(name)
	case "GitHub Actions":
		return strings.ToLower(name)
	case "SwiftURL":
		name = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(name), "https://"), "http://")
		return strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	}
	return name
}

func goMod(data []byte, add func(e, n, v string)) {
	block := ""
	replaced := map[string]bool{}
	var all [][2]string
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "//")
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
			continue
		case len(f) == 1 && f[0] == ")":
			block = ""
			continue
		case len(f) == 2 && f[1] == "(":
			block = f[0]
			continue
		}
		verb := block
		if verb == "" {
			verb, f = f[0], f[1:]
		}
		if verb == "require" && len(f) == 2 {
			all = append(all, [2]string{strings.Trim(f[0], `"`), f[1]})
		} else if i := slices.Index(f, "=>"); verb == "replace" && i > 0 {
			replaced[strings.Trim(f[0], `"`)] = true
			if len(f) == i+3 {
				all = append(all, [2]string{f[i+1], f[i+2]})
				delete(replaced, f[i+1])
			}
		}
	}
	for _, x := range all {
		if !replaced[x[0]] {
			add("Go", x[0], x[1])
		}
	}
}

func npmLock(data []byte, add func(e, n, v string)) {
	type old struct {
		Version      string
		Dependencies map[string]json.RawMessage
	}
	var f struct {
		Packages map[string]struct {
			Name, Version string
			Link          bool
		}
		Dependencies map[string]json.RawMessage
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	for p, x := range f.Packages {
		i := strings.LastIndex(p, "node_modules/")
		if i < 0 || x.Link {
			continue
		}
		if x.Name == "" {
			x.Name = p[i+len("node_modules/"):]
		}
		add("npm", x.Name, x.Version)
	}
	if len(f.Packages) > 0 {
		return
	}
	var walk func(m map[string]json.RawMessage, depth int)
	walk = func(m map[string]json.RawMessage, depth int) {
		for name, raw := range m {
			var x old
			if json.Unmarshal(raw, &x) == nil {
				add("npm", name, x.Version)
				if depth < 10 {
					walk(x.Dependencies, depth+1)
				}
			}
		}
	}
	walk(f.Dependencies, 0)
}

var (
	yarnName    = regexp.MustCompile(`^"?((?:@[^/@\s"]+/)?[^@\s"/]+)@(?:npm:)?[^:]`)
	yarnVersion = regexp.MustCompile(`^  version:? "?([^"\s]+)"?\s*$`)
	pnpmName    = regexp.MustCompile(`^  ['"]?/?((?:@[^/@\s]+/)?[^@\s/'"]+)[@/](\d[^\s:('"_]*)`)
	lowest      = regexp.MustCompile(`^(?:npm:)?[\^~=v]*\s*(\d+(?:\.\d+){1,2}(?:-[0-9A-Za-z.-]+)?)$`)
	pinned      = regexp.MustCompile(`^([A-Za-z0-9][\w.-]*)(?:\[[^\]]*\])?\s*={2,3}\s*([0-9A-Za-z.!+_-]+)`)
	gem         = regexp.MustCompile(`^    ([\w.-]+) \(([0-9][^)\s-]*)[^)]*\)\s*$`)
	mix         = regexp.MustCompile(`^\s*"[^"]+":\s*\{:hex,\s*:"?([\w]+)"?,\s*"([^"]+)"`)
	pubName     = regexp.MustCompile(`^  (\w+):\s*$`)
	pubVersion  = regexp.MustCompile(`^    version:\s*"?([^"\s]+)"?\s*$`)
	reference   = regexp.MustCompile(`<PackageReference\s+[^>]*Include="([^"]+)"[^>]*\sVersion="\[?([0-9][^"\],]*)`)
	uses        = regexp.MustCompile(`^\s*(?:-\s*)?uses:\s*['"]?([\w.-]+/[\w.-]+)(?:/[^@\s]*)?@v?(\d+\.\d+\.\d+[\w.-]*)`)
)

func yarnLock(data []byte, add func(e, n, v string)) {
	name := ""
	for line := range strings.Lines(string(data)) {
		if line[0] != ' ' {
			name = ""
			if m := yarnName.FindStringSubmatch(line); m != nil && !strings.Contains(line, "@workspace:") {
				name = m[1]
			}
		} else if m := yarnVersion.FindStringSubmatch(line); m != nil && name != "" {
			add("npm", name, m[1])
		}
	}
}

func pnpmLock(data []byte, add func(e, n, v string)) {
	inside := false
	for line := range strings.Lines(string(data)) {
		if line[0] != ' ' && line[0] != '\n' {
			inside = strings.HasPrefix(line, "packages:")
		} else if m := pnpmName.FindStringSubmatch(line); m != nil && inside {
			add("npm", m[1], m[2])
		}
	}
}

// packageJSON has ranges. The lowest version in one is what counts.
func packageJSON(data []byte, add func(e, n, v string)) {
	var f struct{ Dependencies, DevDependencies, OptionalDependencies map[string]any }
	if json.Unmarshal(data, &f) != nil {
		return
	}
	for _, list := range []map[string]any{f.Dependencies, f.DevDependencies, f.OptionalDependencies} {
		for name, v := range list {
			s, _ := v.(string)
			if m := lowest.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
				add("npm", name, m[1])
			}
		}
	}
}

func tomlLock(ecosystem string) reader {
	return func(data []byte, add func(e, n, v string)) {
		var f struct {
			Package []struct {
				Name    string
				Version string
			}
		}
		if _, err := toml.Decode(string(data), &f); err != nil {
			return
		}
		for _, p := range f.Package {
			add(ecosystem, p.Name, p.Version)
		}
	}
}

func each(ecosystem string, re *regexp.Regexp) reader {
	return func(data []byte, add func(e, n, v string)) {
		for line := range strings.Lines(string(data)) {
			if m := re.FindStringSubmatch(line); m != nil {
				add(ecosystem, m[1], m[2])
			}
		}
	}
}

var (
	requirements = each("PyPI", pinned)
	gemLock      = each("RubyGems", gem)
	mixLock      = each("Hex", mix)
	dotnet       = each("NuGet", reference)
	actions      = each("GitHub Actions", uses)
)

func composerLock(data []byte, add func(e, n, v string)) {
	type list []struct{ Name, Version string }
	var f struct {
		Packages list
		Dev      list `json:"packages-dev"`
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	for _, p := range append(f.Packages, f.Dev...) {
		add("Packagist", p.Name, p.Version)
	}
}

func pubLock(data []byte, add func(e, n, v string)) {
	name := ""
	for line := range strings.Lines(string(data)) {
		if m := pubName.FindStringSubmatch(line); m != nil {
			name = m[1]
		} else if m := pubVersion.FindStringSubmatch(line); m != nil && name != "" {
			add("Pub", name, m[1])
			name = ""
		}
	}
}

func pom(data []byte, add func(e, n, v string)) {
	type list []struct {
		Group    string `xml:"groupId"`
		Artifact string `xml:"artifactId"`
		Version  string `xml:"version"`
	}
	var f struct {
		Direct  list `xml:"dependencies>dependency"`
		Managed list `xml:"dependencyManagement>dependencies>dependency"`
	}
	if xml.Unmarshal(data, &f) != nil {
		return
	}
	for _, d := range append(f.Direct, f.Managed...) {
		if !strings.Contains(d.Group+d.Artifact+d.Version, "${") && d.Version != "" {
			add("Maven", d.Group+":"+d.Artifact, d.Version)
		}
	}
}

func swift(data []byte, add func(e, n, v string)) {
	type pin struct {
		Location, RepositoryURL string
		State                   struct{ Version string }
	}
	var f struct {
		Pins   []pin
		Object struct{ Pins []pin }
	}
	if json.Unmarshal(data, &f) != nil {
		return
	}
	for _, p := range append(f.Pins, f.Object.Pins...) {
		add("SwiftURL", p.Location+p.RepositoryURL, p.State.Version)
	}
}
