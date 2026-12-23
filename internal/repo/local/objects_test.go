package local

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/id"
)

// A repo can be made to conflict in any number of files.
func TestManyConflicts(t *testing.T) {
	s, rid := open(t), id.New()
	if err := s.Create(t.Context(), rid); err != nil {
		t.Fatal(err)
	}
	dir, _ := s.path(rid)
	var in strings.Builder
	for i, b := range []string{"base", "a", "b"} {
		fmt.Fprintf(&in, "commit refs/heads/%s\nmark :%d\ncommitter x <x@example.com> 1700000000 +0000\ndata 1\nx\n", b, i+1)
		if i > 0 {
			in.WriteString("from :1\n")
		}
		for f := range 3000 {
			fmt.Fprintf(&in, "M 100644 inline %s%d\ndata %d\n%s\n", strings.Repeat("n", 200), f, len(b), b)
		}
	}
	imp := exec.Command("git", "-C", dir, "fast-import", "--quiet")
	imp.Stdin = strings.NewReader(in.String())
	if out, err := imp.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	oid := func(b string) string {
		out, err := exec.Command("git", "-C", dir, "rev-parse", "refs/heads/"+b).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	tree, conflicts, err := s.MergeTree(t.Context(), rid, oid("base"), oid("a"), oid("b"))
	if err != nil || len(tree) != 40 {
		t.Fatalf("tree %q: %v", tree, err)
	}
	if n := len(conflicts); n < 1000 || n >= 3000 {
		t.Errorf("%d conflicts", n)
	}
	for _, c := range conflicts {
		if len(c) < 201 {
			t.Fatalf("a name was cut: %q", c)
		}
	}
}
