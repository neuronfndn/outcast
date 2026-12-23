package main

import (
	"slices"
	"testing"
)

func TestNotes(t *testing.T) {
	const c = "# Changes\n\n## 0.1.10\n\n- Ten\n\n## 0.1.1\n\n- One\n  goes on\n- Two\n\n## 0.1.0\n\n- Zero\n"
	if got := notes(c, "0.1.1"); !slices.Equal(got, []string{"One goes on", "Two"}) {
		t.Errorf("%q", got)
	}
	if notes(c, "0.1") != nil || notes(c, "9.9.9") != nil {
		t.Error("found notes that are not there")
	}
}
