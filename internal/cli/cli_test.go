package cli

import (
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"cast.example.com": "https://cast.example.com", " HTTPS://Cast.Example.com/amy/kelp ": "https://cast.example.com", "cast.example.com:8443": "https://cast.example.com:8443",
		"https://cast.example.com:443": "https://cast.example.com", "localhost:8080": "http://localhost:8080", "http://x.localhost": "http://x.localhost",
		"http://cast.example.com": "", "ssh://cast.example.com": "", "": "", "-x": "", "a b": "", "https://me@cast.example.com": "", `a"b.com`: "", "a'b.com": "", "https://": "", "localhost.evil.example": "https://localhost.evil.example",
	} {
		if got, err := address(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
}

func TestParse(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name := fs.String("name", "", "")
	plain, rest, err := parse(fs, []string{"a", "--name", "n", "b", "--", "-f", "c"})
	if err != nil || *name != "n" || !slices.Equal(plain, []string{"a", "b"}) || !slices.Equal(rest, []string{"-f", "c"}) {
		t.Error(plain, rest, *name, err)
	}
	if _, _, err := parse(fs, []string{"--nope"}); !errors.Is(err, quiet(2)) {
		t.Error(err)
	}
}

func TestHelperCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	moved, onPath := filepath.Join(dir, `it's "$HOME" here`), filepath.Join(dir, "outcast")
	for p, says := range map[string]string{moved: "own", onPath: "path"} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+says+" $@\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, want := range []string{"own credential get\n", "path credential get\n"} {
		got, err := exec.Command("sh", "-c", strings.TrimPrefix(helperCommand(moved), "!")+" get").CombinedOutput()
		if string(got) != want || err != nil {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
		os.Remove(moved)
	}
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[31mb\u202ec\nd"); got != "a[31mbcd" {
		t.Errorf("%q", got)
	}
}
