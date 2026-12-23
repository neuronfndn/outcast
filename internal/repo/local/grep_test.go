package local

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseGrep(t *testing.T) {
	const c = "abc:"
	hits, err := parseGrep(c+"a:b\x003\x00x\x00y\n"+c+"d\x0012\x00"+strings.Repeat("z", 400)+"\n", c, false)
	if err != nil || len(hits) != 2 || hits[0].Path != "a:b" || hits[0].Line != 3 || len(hits[1].Text) > 310 {
		t.Errorf("%+v %v", hits, err)
	}
	if hits, err := parseGrep(c+"a\x003\x00x\n"+c+"b\x004\x00cut", c, true); err != nil || len(hits) != 1 {
		t.Errorf("cut: %+v %v", hits, err)
	}
	if _, err := parseGrep("nonsense", c, false); err == nil {
		t.Error("read nonsense")
	}
}

func TestEnough(t *testing.T) {
	stops := 0
	w := &enough{max: 5, stop: func() { stops++ }}
	for _, s := range []string{"abc", "defg", "hi"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Errorf("%d %v", n, err)
		}
	}
	if !w.full || stops == 0 || !bytes.Equal(w.b.Bytes(), []byte("abcde")) {
		t.Errorf("%q %d", w.b.String(), stops)
	}
}
