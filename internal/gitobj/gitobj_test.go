package gitobj

import (
	"strings"
	"testing"
)

const raw = "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\nparent 1111111111111111111111111111111111111111\n" +
	"author A <a@x> 1 +0100\ncommitter B <b@x> 2 +0000\ngpgsig -----BEGIN\n abc\n -----END\nchange-id kkmpptxz\nx-extra 1\n 2\n\nSubject\n\nBody\n"

func TestCommitRoundTripAndRewrite(t *testing.T) {
	o := New("commit", []byte(raw))
	c, err := ParseCommit(o)
	if err != nil || c.Object().OID != o.OID {
		t.Fatalf("round trip changed the commit: %v", err)
	}
	r := c.Rewrite(strings.Repeat("2", 40), strings.Repeat("3", 40), "C <c@x> 3 +0000")
	got := string(r.Object().Data)
	want := "tree " + strings.Repeat("3", 40) + "\nparent " + strings.Repeat("2", 40) +
		"\nauthor A <a@x> 1 +0100\ncommitter C <c@x> 3 +0000\nchange-id kkmpptxz\nx-extra 1\n 2\n\nSubject\n\nBody\n"
	if got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestChangeID(t *testing.T) {
	for msg, want := range map[string]string{
		"s\n\nChange-Id: Iabc\n":                            "Iabc",
		"s\n\nbody\n\nSigned-off-by: x\nchange-id: Iabc":    "Iabc",
		"s\n\nChange-Id: Iold\n\nmore\n\nChange-Id: Inew\n": "error",
		"s\n\nChange-Id: Iold\n\nno trailer at the end\n":   "",
		"Change-Id: Iabc":                                   "",
		"s\n\nChange-Id: a\nChange-Id: b\n":                 "error",
		"s\n\nChange-Id: a\nChange-Id: a\n":                 "a",
		"s\n\nChange-Id: a b\n":                             "error",
		"s\n\nChange-Id: " + strings.Repeat("x", 101):       "error",
	} {
		id, err := Commit{Message: msg}.ChangeID()
		if err != nil {
			id = "error"
		}
		if id != want {
			t.Errorf("%q: got %q, want %q", msg, id, want)
		}
	}
	c, _ := ParseCommit(New("commit", []byte(raw+"\nChange-Id: Iother\n")))
	if id, _ := c.ChangeID(); id != "kkmpptxz" {
		t.Errorf("the header should win, got %q", id)
	}
}
