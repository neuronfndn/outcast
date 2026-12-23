package deps

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, order := range []string{
		"0.9 1.0.0-alpha 1.0.0-alpha.1 1.0.0-beta.2 1.0.0-beta.11 1.0.0-rc.1 1.0.0 1.0.1 1.2 1.10 2",
		"1.0.dev1 1.0a1 1.0b2 1.0rc1 1.0 1.0.post1 1.1",
		"v0.0.0-20200101000000-abcdefabcdef v0.0.0-20210101000000-abcdefabcdef v0.0.1 v1.0.0",
		"5.0-SNAPSHOT 5.0-M1 5.0-RC1 5.0 5.0-SP1 5.1",
	} {
		list := strings.Fields(order)
		for i := range list {
			for j := range list {
				want := 0
				if i < j {
					want = -1
				} else if i > j {
					want = 1
				}
				if got := Compare(list[i], list[j]); got != want {
					t.Errorf("Compare(%s, %s) = %d, want %d", list[i], list[j], got, want)
				}
			}
		}
	}
	for _, same := range []string{"1.0 1", "v1.2.0 1.2", "1.0+x 1.0+y", "1.0.Final 1.0", "1.0a1 1.0-alpha.1", "2.0.0+incompatible v2.0.0", "007 7"} {
		a, b, _ := strings.Cut(same, " ")
		if Compare(a, b) != 0 || Compare(b, a) != 0 {
			t.Errorf("%s and %s differ", a, b)
		}
	}
	Compare("", "-..~"+strings.Repeat("9", 1000))
}

func TestRead(t *testing.T) {
	data := map[string][]byte{}
	for name, text := range map[string]string{
		"go.mod":                   "module x\n\ngo 1.27\n\nrequire example.com/One v1.2.3 // indirect\nrequire (\n\texample.com/two v0.1.0\n\texample.com/old v1.0.0\n)\nreplace example.com/old => example.com/new v2.0.0\nreplace (\n\texample.com/two => ../two\n)\n",
		"web/package-lock.json":    `{"packages":{"":{"version":"1.0.0"},"node_modules/left-pad":{"version":"1.3.0"},"node_modules/a/node_modules/@b/c":{"version":"2.0.0"},"node_modules/w":{"link":true}}}`,
		"web/package.json":         `{"dependencies":{"ignored":"1.0.0"}}`,
		"web/app/package.json":     `{"dependencies":{"ignored":"1.0.0"}}`,
		"old/package-lock.json":    `{"dependencies":{"x":{"version":"1.0.0","dependencies":{"y":{"version":"2.0.0"}}}}}`,
		"tool/package.json":        `{"dependencies":{"Caret":"^1.2.3","star":"*","bad":5},"devDependencies":{"tilde":"~4.0"}}`,
		"y/yarn.lock":              "# yarn\n\n\"@s/p@^1.0.0\", \"@s/p@^1.1.0\":\n  version \"1.1.5\"\n\nplain@^2:\n  version \"2.0.1\"\n",
		"z/yarn.lock":              "__metadata:\n  version: 8\n\n\"berry@npm:^3.0.0\":\n  version: 3.0.4\n  resolution: x\n",
		"p/pnpm-lock.yaml":         "lockfileVersion: 9\nimporters:\n  no@1.0.0:\npackages:\n\n  '@s/q@1.0.0(peer@2.0.0)':\n    x: 1\n  /six@6.0.0:\n",
		"Cargo.lock":               "[[package]]\nname = \"serde\"\nversion = \"1.0.1\"\n",
		"uv.lock":                  "[[package]]\nname = \"Typing_Extensions\"\nversion = \"4.0\"\n",
		"requirements.txt":         "Requests[socks]==2.31.0 ; python_version > '3'\nflask>=2\n# django==1\n",
		"Gemfile.lock":             "GEM\n  specs:\n    rails (7.0.1)\n      rack (>= 2)\n    nokogiri (1.15.0-x86_64-linux)\n",
		"composer.lock":            `{"packages":[{"name":"Vendor/Pkg","version":"v3.1.0"}],"packages-dev":[]}`,
		"mix.lock":                 `  "phoenix": {:hex, :phoenix, "1.7.0", "abc", [:mix]},`,
		"pubspec.lock":             "packages:\n  http:\n    dependency: direct\n    version: \"0.13.0\"\n",
		"pom.xml":                  `<project xmlns="http://maven.apache.org/POM/4.0.0"><dependencies><dependency><groupId>org.x</groupId><artifactId>k</artifactId><version>1.0</version></dependency><dependency><groupId>org.y</groupId><artifactId>k</artifactId><version>${v}</version></dependency></dependencies></project>`,
		"Package.resolved":         `{"pins":[{"location":"https://Example.com/Kelp.git","state":{"version":"1.0.0"}}],"version":2}`,
		"src/A.csproj":             `<ItemGroup><PackageReference Include="Newtonsoft.Json" Version="12.0.1" /></ItemGroup>`,
		".github/workflows/ci.yml": "steps:\n  - uses: Actions/checkout@v4.1.0\n  - uses: actions/cache@v3\n  - uses: a/b/c@1.0.0 # x\n",
		"node_modules/a/go.mod":    "require example.com/no v1.0.0\n",
		"README.md":                "x==1.0",
	} {
		data[name] = []byte(text)
	}
	var paths []string
	for p := range data {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	var got []string
	for _, p := range Read(Wanted(paths), data) {
		got = append(got, fmt.Sprintf("%s %s %s", p.Ecosystem, p.Name, p.Version))
	}
	slices.Sort(got)
	want := []string{
		"GitHub Actions a/b 1.0.0", "GitHub Actions actions/checkout 4.1.0", "Go example.com/One v1.2.3", "Go example.com/new v2.0.0", "Hex phoenix 1.7.0", "Maven org.x:k 1.0",
		"NuGet newtonsoft.json 12.0.1", "Packagist vendor/pkg v3.1.0", "Pub http 0.13.0", "PyPI requests 2.31.0", "PyPI typing-extensions 4.0", "RubyGems nokogiri 1.15.0", "RubyGems rails 7.0.1",
		"SwiftURL example.com/kelp 1.0.0", "crates.io serde 1.0.1", "npm @b/c 2.0.0", "npm @s/p 1.1.5", "npm @s/q 1.0.0", "npm berry 3.0.4", "npm caret 1.2.3", "npm left-pad 1.3.0", "npm plain 2.0.1",
		"npm six 6.0.0", "npm tilde 4.0", "npm x 1.0.0", "npm y 2.0.0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for p := range data { // half a file is no reason to stop
		for i := range data[p] {
			Read([]string{p}, map[string][]byte{p: data[p][:i]})
		}
	}
}
