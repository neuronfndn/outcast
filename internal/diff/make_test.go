package diff

import (
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMake lets git apply what Make says, to random files.
func TestMake(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	file := func(n, kinds int) []string {
		var l []string
		for range rng.Intn(n + 1) {
			l = append(l, string(rune('a'+rng.Intn(kinds)))+"\n")
		}
		return l
	}
	for i := range 150 {
		old := file(40, 2+i%9)
		var new []string
		for _, l := range old {
			switch rng.Intn(9) {
			case 0:
			case 1:
				new = append(new, "new\n", l)
			default:
				new = append(new, l)
			}
		}
		if i%7 == 0 {
			new = file(40, 3)
		}
		a, b := strings.Join(old, ""), strings.Join(new, "")
		if i%3 == 0 {
			a = strings.TrimSuffix(a, "\n")
		}
		if i%5 == 0 {
			b = strings.TrimSuffix(b, "\n")
		}
		if a == "" || b == "" || a == b {
			continue
		}
		dir := t.TempDir()
		at := filepath.Join(dir, "my file.txt")
		if err := os.WriteFile(at, []byte(a), 0o600); err != nil {
			t.Fatal(err)
		}
		f := Make(Side{"my file.txt", []byte(a)}, Side{"my file.txt", []byte(b)})
		cmd := exec.Command("git", "apply", "-")
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(f.Patch)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s\n%s", err, out, f.Patch)
		}
		if got, _ := os.ReadFile(at); string(got) != b {
			t.Fatalf("got %q, want %q\n%s", got, b, f.Patch)
		}
		if f.New != "my file.txt" || f.Status != "modified" || strings.Count(f.Patch, "\n+")-1 != f.Added || len(f.Hunks) == 0 {
			t.Fatalf("read back as %+v", f)
		}
	}
}

func TestMakeKinds(t *testing.T) {
	x := []byte("one\ntwo\n")
	for want, sides := range map[string][2]Side{
		"added":    {{}, {"a/b.txt", x}},
		"deleted":  {{"a/b.txt", x}, {}},
		"renamed":  {{"a.txt", x}, {"a/b.txt", x}},
		"modified": {{"a.png", []byte{0, 1}}, {"a.png", []byte{0, 2}}},
	} {
		f := Make(sides[0], sides[1])
		if f.Status != want || f.Binary != (want == "modified") {
			t.Errorf("%s: %+v", want, f)
		}
		if again := Parse([]byte(f.Patch)); len(again) != 1 || again[0].Status != want {
			t.Errorf("%s reads as %+v", want, again)
		}
	}
	var a, b strings.Builder
	for range 5000 {
		a.WriteString("x\ny\n")
		b.WriteString("z\nw\n")
	}
	if f := Make(Side{"big", []byte(a.String())}, Side{"big", []byte(b.String())}); f.Added != 10000 || f.Removed != 10000 {
		t.Errorf("big: +%d -%d", f.Added, f.Removed)
	}
}
