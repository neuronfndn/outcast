package gitproc

import "testing"

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]Version{
		"git version 2.54.0 (Apple Git-157)\n": {2, 54},
		"git version 2.43.0":                   {2, 43},
		"git version 3.0.rc1":                  {3, 0},
	} {
		if got, err := parseVersion(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	if _, err := parseVersion("hub 1.0"); err == nil {
		t.Error("accepted junk")
	}
	if !(Version{2, 42}).Less(MinVersion) || (Version{3, 0}).Less(MinVersion) || MinVersion.Less(MinVersion) {
		t.Error("Less is wrong")
	}
}
