package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func newKey(t *testing.T) (ssh.Signer, string) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, string(ssh.MarshalAuthorizedKey(s.PublicKey()))
}

func signWith(t *testing.T, k ssh.Signer, namespace string, msg []byte) string {
	sum := sha512.Sum512(msg)
	text := append([]byte("SSHSIG"), ssh.Marshal(struct {
		A, B, C string
		D       []byte
	}{namespace, "", "sha512", sum[:]})...)
	sig, err := k.Sign(rand.Reader, text)
	if err != nil {
		t.Fatal(err)
	}
	blob := append([]byte("SSHSIG"), ssh.Marshal(struct {
		V        uint32
		Pub      []byte
		NS, R, H string
		S        []byte
	}{1, k.PublicKey().Marshal(), namespace, "", "sha512", ssh.Marshal(sig)})...)
	return string(pem.EncodeToMemory(&pem.Block{Type: "SSH SIGNATURE", Bytes: blob}))
}

// The signatures of the real ssh-keygen are the ones that count.
func TestSSHKeygen(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	key, msg := filepath.Join(dir, "key"), filepath.Join(dir, "msg")
	os.WriteFile(msg, []byte("hello"), 0o600)
	for _, c := range [][]string{{"-q", "-t", "ed25519", "-N", "", "-f", key}, {"-q", "-Y", "sign", "-f", key, "-n", Namespace, msg}} {
		if out, err := exec.Command("ssh-keygen", c...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	pub, _ := os.ReadFile(key + ".pub")
	sig, _ := os.ReadFile(msg + ".sig")
	if err := verify(string(pub), []byte("hello"), string(sig)); err != nil {
		t.Error(err)
	}
	if verify(string(pub), []byte("hello!"), string(sig)) == nil {
		t.Error("another text passes")
	}
}

func TestVerify(t *testing.T) {
	k, pub := newKey(t)
	other, _ := newKey(t)
	msg := []byte("hello")
	good := signWith(t, k, Namespace, msg)
	if err := verify(pub, msg, good); err != nil {
		t.Fatal(err)
	}
	for name, sig := range map[string]string{
		"another key": signWith(t, other, Namespace, msg), "another purpose": signWith(t, k, "file", msg),
		"nothing": "", "junk": "-----BEGIN SSH SIGNATURE-----\nAAAA\n-----END SSH SIGNATURE-----\n", "another kind": strings.ReplaceAll(good, "SSH SIGNATURE", "CERTIFICATE"),
	} {
		if verify(pub, msg, sig) == nil {
			t.Errorf("%s passes", name)
		}
	}
	if verify("", msg, good) == nil {
		t.Error("passes without a key")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.1.1", "v0.1.0", true}, {"0.1.10", "v0.1.9", true}, {"1.0.0", "v0.9.9", true}, {"0.1.0", "v0.1.0", false}, {"0.1.0", "v0.1.1", false},
		{"0.1.1", "v0.1.1-0.20261223000000-abcdef123456", true}, {"0.1.0", "v0.1.1-0.20261223000000-abcdef123456", false}, {"0.1.1", "v0.1.1+dirty", false}, {"9.9.9", "(devel)", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("%s after %s: %v", c.a, c.b, got)
		}
	}
}

func TestSource(t *testing.T) {
	k, pub := newKey(t)
	thief, _ := newKey(t)
	program := []byte("the program")
	sum := sha256.Sum256(program)
	rel := Release{Program: "cast", Version: "0.2.0", Notes: []string{"Better"}, Files: map[string]File{"linux/amd64": {hex.EncodeToString(sum[:]), int64(len(program))}}}
	sign := func(k ssh.Signer, r Release) Signed {
		b, _ := json.Marshal(r)
		return Signed{string(b), signWith(t, k, Namespace, b)}
	}
	var info map[string]any
	var file []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/@outcasts/cast-linux-x64/latest":
			json.NewEncoder(w).Encode(info)
		case "/@outcasts/cast-linux-x64/-/cast-linux-x64-0.2.0.tgz":
			zw := gzip.NewWriter(w)
			tw := tar.NewWriter(zw)
			for _, n := range []string{"package/LICENSE", "package/cast"} {
				tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(file))})
				tw.Write(file)
			}
			tw.Close()
			zw.Close()
		default:
			http.Redirect(w, r, "/@outcasts/cast-linux-x64/latest", http.StatusFound)
		}
	}))
	defer srv.Close()
	s := Source{Registry: srv.URL, Key: pub, System: "linux/amd64", Version: "v0.1.0"}
	ctx := context.Background()

	info = map[string]any{"version": "0.2.0", "outcast": sign(k, rel)}
	got, err := s.Latest(ctx)
	if err != nil || got == nil || got.Version != "0.2.0" || got.Notes[0] != "Better" {
		t.Fatal(got, err)
	}
	file = program
	var b bytes.Buffer
	if err := s.Program(ctx, got, &b); err != nil || b.String() != "the program" {
		t.Error(b.String(), err)
	}
	for _, bad := range []string{"the pr0gram", "short", strings.Repeat("long", 100)} {
		file = []byte(bad)
		if s.Program(ctx, got, io.Discard) == nil {
			t.Errorf("took the program %.20q", bad)
		}
	}

	arm := rel
	arm.Files = map[string]File{"linux/arm64": rel.Files["linux/amd64"]}
	tool := rel
	tool.Program = "outcast"
	edited := sign(k, rel)
	edited.Release = strings.Replace(edited.Release, "Better", "Worse!", 1)
	for name, i := range map[string]map[string]any{
		"unsigned": {"version": "0.2.0"}, "forged": {"version": "0.2.0", "outcast": sign(thief, rel)}, "edited": {"version": "0.2.0", "outcast": edited},
		"an old one as new": {"version": "0.3.0", "outcast": sign(k, rel)}, "another system": {"version": "0.2.0", "outcast": sign(k, arm)},
		"another program": {"version": "0.2.0", "outcast": sign(k, tool)}, "a path": {"version": "../../x", "outcast": sign(k, rel)},
	} {
		info = i
		if got, err := s.Latest(ctx); err == nil || got != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
	// Nothing to do, which is not an error. The first release was not signed.
	for name, i := range map[string]map[string]any{
		"the same": {"version": "0.1.0"}, "older": {"version": "0.0.9"}, "withdrawn": {"version": "0.2.0", "deprecated": "broken", "outcast": sign(k, rel)},
	} {
		info = i
		if got, err := s.Latest(ctx); err != nil || got != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	for _, x := range []Source{{Registry: srv.URL, System: "linux/amd64", Version: "v0.1.0"}, {Registry: srv.URL, Key: pub, System: "darwin/arm64", Version: "v0.1.0"}, {Registry: srv.URL, Key: pub, System: "linux/amd64", Version: "(devel)"}} {
		if _, err := x.Latest(ctx); x.Works() || err == nil {
			t.Errorf("%+v works", x)
		}
	}
}
