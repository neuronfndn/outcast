package sshd

import "testing"

func TestParseCommand(t *testing.T) {
	for _, line := range []string{
		"git-upload-pack 'amy/kelp.git'", "git-upload-pack '/amy/kelp.git'", "git-upload-pack amy/kelp", "git-upload-pack 'amy/kelp.git/'",
	} {
		if _, o, n, ok := parseCommand(line); !ok || o != "amy" || n != "kelp" {
			t.Errorf("%q: %q %q %v", line, o, n, ok)
		}
	}
	for _, line := range []string{
		"", "git-upload-pack", "git-upload-pack ''", "git-upload-pack 'amy'", "git-upload-archive 'amy/kelp'", "git upload-pack 'amy/kelp'",
		"git-upload-pack --help", "git-upload-pack 'amy/kelp' ; id", "git-upload-pack 'amy/kelp'; id'", "git-upload-pack '../../etc/passwd'",
		"git-upload-pack --exec=id 'amy/kelp'", "git-upload-pack --exec=x/kelp", "git-upload-pack 'amy/kelp\n'", "sh", "git-upload-pack 'amy/$(id) x'",
		"git-upload-pack  'amy/kelp'",
	} {
		if svc, o, n, ok := parseCommand(line); ok {
			t.Errorf("%q accepted: %s %q %q", line, svc, o, n)
		}
	}
}
