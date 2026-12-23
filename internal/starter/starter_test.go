package starter

import (
	"strings"
	"testing"
	"time"
)

func TestCommit(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, l := range Licenses {
		for _, i := range Ignores {
			id, objs, err := Options{true, i.ID, l.ID}.Commit("kelp", "Holds on tight", "amy", "amy <amy@x> 0 +0000", now)
			if err != nil || len(objs) != 5 || objs[4].OID != id {
				t.Fatalf("%s and %s: %d objects, %v", l.ID, i.ID, len(objs), err)
			}
			if text := string(objs[1].Data); strings.Contains(text, "{year}") || strings.Contains(text, "{name}") || len(text) < 1000 {
				t.Errorf("%s is not filled in", l.ID)
			}
			if got := string(objs[2].Data); got != "# kelp\n\nHolds on tight\n" {
				t.Errorf("README is %q", got)
			}
		}
	}
	_, objs, _ := Options{License: "mit"}.Commit("kelp", "", "amy", "", now)
	if !strings.Contains(string(objs[0].Data), "Copyright (c) 2026 amy\n") {
		t.Error("the MIT license does not name its holder")
	}
	for _, bad := range []Options{{Ignore: "../starter.go"}, {License: "mit/../mit"}, {License: "MIT"}} {
		if _, _, err := bad.Commit("kelp", "", "amy", "", now); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
}
