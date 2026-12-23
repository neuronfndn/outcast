package pull

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOwnerPatterns(t *testing.T) {
	for _, x := range []struct{ pattern, yes, no string }{
		{"*", "a a/b a/b/c.go", ""},
		{"*.js", "a.js x/y/a.js", "a.jsx js"},
		{"/build/logs/", "build/logs/a build/logs/b/c", "x/build/logs/a build/logs"},
		{"docs/*", "docs/a.md", "docs/x/a.md x/docs/a.md"},
		{"apps/", "apps/a x/apps/b", "apps"},
		{"/docs/", "docs/a docs/b/c", "x/docs/a"},
		{"/scripts", "scripts scripts/a", "x/scripts scripts2"},
		{"**/logs", "logs logs/a x/logs/a x/y/logs", "xlogs"},
		{"a/**/b", "a/b a/x/b a/x/y/b", "a/xb"},
		{"src/**", "src/a src/b/c", "src x/src/a"},
		{"a.c", "a.c x/a.c", "abc"},
		{"f?o", "foo", "f/o fo"},
	} {
		re := ownerPattern(x.pattern)
		for _, f := range strings.Fields(x.yes) {
			if !re.MatchString(f) {
				t.Errorf("%s does not match %s (%s)", x.pattern, f, re)
			}
		}
		for _, f := range strings.Fields(x.no) {
			if re.MatchString(f) {
				t.Errorf("%s matches %s (%s)", x.pattern, f, re)
			}
		}
	}
	rules := parseOwners("# all\n*  @Amy bob@example.com @org/team # main\n\n/docs/ @bob @eve\nmy\\ file @dan\n/docs/free\n!x @no\n")
	for files, want := range map[string]string{"a": "amy", "docs/a": "bob eve", "docs/free": "", "my file": "dan", "a,docs/x": "amy bob eve"} {
		if got := strings.Join(ownersOf(t.Context(), rules, strings.Split(files, ",")), " "); got != want {
			t.Errorf("owners of %s: %q, want %q", files, got, want)
		}
	}
	if got := changed([]byte("M\x00a\x00R100\x00b\x00c\x00D\x00d\x00")); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Error(got)
	}
	if got := changed(nil); got != nil {
		t.Error(got)
	}
	// The worst file someone could write.
	bad := strings.Repeat(strings.Repeat("**/a*", 15)+" @x\n", 5000)
	var files []string
	for range maxOwnedFiles {
		files = append(files, strings.Repeat("a/", 100))
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ownersOf(ctx, parseOwners(bad), files)
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %s", d)
	}
}
