package diff

import "testing"

const patch = `diff --git a/a b.txt b/a b.txt
index 1..2 100644
--- a/a b.txt	
+++ b/a b.txt	
@@ -1,3 +1,4 @@
 one
+two
--- three
+++ three
 four
diff --git "a/\303\266\t" "b/\303\266\t"
new file mode 100644
index 0..1
--- /dev/null
+++ "b/\303\266\t"
@@ -0,0 +1 @@
+x
\ No newline at end of file
diff --git a/old b/new
similarity index 100%
rename from old
rename to new
diff --git a/img b/img
index 1..2 100644
Binary files a/img and b/img differ
diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`

func TestParse(t *testing.T) {
	fs := Parse([]byte(patch))
	if len(fs) != 5 {
		t.Fatalf("%d files", len(fs))
	}
	if f := fs[0]; f.New != "a b.txt" || f.Added != 2 || f.Removed != 1 || len(f.Hunks) != 1 {
		t.Errorf("%+v", f)
	}
	if f := fs[1]; f.New != "ö\t" || f.Status != "added" {
		t.Errorf("%+v", f)
	}
	if f := fs[2]; f.Old != "old" || f.New != "new" || f.Status != "renamed" {
		t.Errorf("%+v", f)
	}
	if f := fs[3]; !f.Binary || f.New != "img" {
		t.Errorf("%+v", f)
	}
	if f := fs[4]; f.New != "run.sh" || f.Status != "modified" {
		t.Errorf("%+v", f)
	}
}

func TestFollow(t *testing.T) {
	fs := []File{
		{Old: "f", New: "g", Status: "renamed", Hunks: []Hunk{{5, 0, 6, 2}, {10, 2, 13, 1}, {20, 1, 21, 0}}},
		{Old: "gone", New: "gone", Status: "deleted"},
	}
	for _, c := range []struct {
		path     string
		from, to int
		wantPath string
		want     int
		ok       bool
	}{
		{"f", 1, 1, "g", 1, true},
		{"f", 5, 5, "g", 5, true}, // the insertion is after it
		{"f", 6, 6, "g", 8, true},
		{"f", 5, 6, "", 0, false}, // split by the insertion
		{"f", 9, 9, "g", 11, true},
		{"f", 10, 10, "", 0, false},
		{"f", 8, 12, "", 0, false},
		{"f", 12, 13, "g", 13, true},
		{"f", 20, 20, "", 0, false},
		{"f", 21, 21, "g", 21, true},
		{"gone", 1, 1, "", 0, false},
		{"other", 7, 8, "other", 7, true},
	} {
		p, from, _, ok := Follow(fs, c.path, c.from, c.to)
		if p != c.wantPath || from != c.want || ok != c.ok {
			t.Errorf("%+v: got %q %d %v", c, p, from, ok)
		}
	}
}
