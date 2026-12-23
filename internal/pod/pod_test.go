package pod

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"errors"
	"io"
	"testing"
)

func make1(t testing.TB, cast string, bundles ...string) ([]byte, ed25519.PrivateKey) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w, p := NewWriter(&out), &Pod{Cast: cast, User: User{Name: "amy"}}
	for _, b := range bundles {
		r := Repo{Name: "kelp"}
		if err := w.Bundle(&r, func(w io.Writer) error { _, err := io.WriteString(w, b); return err }); err != nil {
			t.Fatal(err)
		}
		p.Repos = append(p.Repos, r)
	}
	if err := w.Close(p, key); err != nil {
		t.Fatal(err)
	}
	return out.Bytes(), key
}

func open(b []byte) (*File, error) { return Open(bytes.NewReader(b), int64(len(b))) }

func TestRoundTrip(t *testing.T) {
	b, _ := make1(t, "https://cast.example.com", "first bundle", "second bundle")
	f, err := open(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.User.Name != "amy" || f.Host() != "cast.example.com" || len(f.Repos) != 2 {
		t.Fatalf("%+v", f.Pod)
	}
	r, err := f.Bundle(f.Repos[1])
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "second bundle" {
		t.Fatalf("%q %v", got, err)
	}
	if err := f.Check(); err != nil {
		t.Fatal(err)
	}
}

// Whatever changes in a pod, it is noticed.
func TestChanged(t *testing.T) {
	b, _ := make1(t, "https://cast.example.com", "first bundle")
	for _, c := range [][2]string{{`"name": "amy"`, `"name": "bob"`}, {"cast.example.com", "cast.exomple.com"}, {"first bundle", "worst bundle"}} {
		x := bytes.Replace(b, []byte(c[0]), []byte(c[1]), 1)
		if bytes.Equal(x, b) {
			t.Fatalf("%q is not in the file", c[0])
		}
		f, err := open(x)
		if err == nil {
			err = f.Check()
		}
		if !errors.Is(err, ErrDamaged) {
			t.Errorf("%q changed: %v", c[0], err)
		}
	}
	for n := range len(b) {
		if _, err := open(b[:n]); err == nil {
			t.Fatalf("cut off after %d bytes, and nobody noticed", n)
		}
	}
}

func TestHostile(t *testing.T) {
	// A long list of files must be refused before the zip package reads it.
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for range 60_000 {
		if _, err := z.CreateHeader(&zip.FileHeader{Name: "a name that is there again and again and again"}); err != nil {
			t.Fatal(err)
		}
	}
	z.Close()
	if err := checkDirectory(bytes.NewReader(out.Bytes()), int64(out.Len())); !errors.Is(err, ErrDamaged) {
		t.Errorf("long directory: %v", err)
	}
	for _, cast := range []string{"", "ftp://cast.example.com", "https://amy@cast.example.com", "https://cast.example.com/x", "https://cast.example.com\n", "https://CAST.example.com", "https://a b", "javascript:alert(1)"} {
		b, _ := make1(t, cast)
		if _, err := open(b); !errors.Is(err, ErrDamaged) {
			t.Errorf("address %q: %v", cast, err)
		}
	}
}

func FuzzOpen(f *testing.F) {
	b, _ := make1(f, "https://cast.example.com", "first bundle")
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		if p, err := open(b); err == nil {
			p.Check()
		}
	})
}
