package pull

import (
	"testing"

	"github.com/neuronfndn/outcast/internal/diff"
)

func TestMark(t *testing.T) {
	mark := func(patch string) string {
		t.Helper()
		files := diff.Parse([]byte(patch))
		if len(files) != 1 {
			t.Fatalf("%d files in %q", len(files), patch)
		}
		return Mark(files[0])
	}
	text := func(index, at, line string) string {
		return "diff --git a/x b/x\nindex " + index + " 100644\n--- a/x\n+++ b/x\n@@ " + at + " @@ func\n-old\n+" + line + "\n"
	}
	one := mark(text("1111111..2222222", "-1 +1", "new"))
	if mark(text("3333333..4444444", "-9 +9", "new")) != one {
		t.Error("a move changes the mark")
	}
	if mark(text("1111111..2222222", "-1 +1", "newer")) == one {
		t.Error("a change keeps the mark")
	}
	image := func(index string) string {
		return "diff --git a/x b/x\nindex " + index + " 100644\nBinary files a/x and b/x differ\n"
	}
	if mark(image("1111111..2222222")) == mark(image("1111111..3333333")) {
		t.Error("another picture keeps the mark")
	}
}
