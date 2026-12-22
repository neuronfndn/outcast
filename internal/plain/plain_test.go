package plain

import "testing"

func TestLine(t *testing.T) {
	for in, want := range map[string]string{
		"  a \n b\t": "a b", "x\u202ey\x00\u200b": "xy", "👩‍💻 hi": "👩‍💻 hi", "\xff": "", "abcdefghijk": "!",
	} {
		got, err := Line(in, "This", 10)
		if err != nil {
			got = "!"
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
