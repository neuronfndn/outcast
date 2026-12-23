package setup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/neuronfndn/outcast/internal/config"
	"github.com/neuronfndn/outcast/internal/update"
)

// updating is a server with 0.1.0 on it, and an npm that offers 0.2.0.
type updating struct {
	*fake
	src     update.Source
	program string // what npm hands out
	signed  string // what was signed
	broken  bool   // the new version does not answer
	says    string // what the new version calls itself
}

func newUpdating(t *testing.T) *updating {
	f := &updating{fake: newFake(t), program: "new program", signed: "new program", says: "cast v0.2.0"}
	for p, s := range map[string]string{programFile: "old program", configFile: "public_url = \"https://cast.example.com\"\n", unitFile: "old unit", update.RequestFile: ""} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(f.path(p)), 0o755), os.WriteFile(f.path(p), []byte(s), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	f.self, f.wait = f.path(programFile), 90*time.Millisecond
	run := f.run
	f.run = func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := run(ctx, name, args...)
		c := strings.Join(append([]string{name}, args...), " ")
		switch c {
		case newFile + " version":
			return f.says + "\n", err
		case "systemctl show -p NRestarts --value cast":
			// Like systemd, this keeps counting after the old version is back.
			if f.broken && strings.Contains(strings.Join(f.ran, "\n"), "units\nsystemctl daemon-reload\nsystemctl show -p NRestarts --value cast\nsystemctl start cast") {
				return "1\n", err
			}
			return "0\n", err
		case programFile + " units":
			return "", errors.Join(err, f.putUnits())
		}
		return out, err
	}
	f.answers = func(context.Context, *config.Config, bool) error {
		if f.broken && f.read(programFile) == "new program" {
			return errors.New("refused")
		}
		return nil
	}

	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	k, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/latest") {
			sum := sha256.Sum256([]byte(f.signed))
			b, _ := json.Marshal(update.Release{Program: "cast", Version: "0.2.0", Files: map[string]update.File{"linux/amd64": {SHA256: hex.EncodeToString(sum[:]), Size: int64(len(f.signed))}}})
			json.NewEncoder(w).Encode(map[string]any{"version": "0.2.0", "outcast": update.Signed{Release: string(b), Signature: sshsig(t, k, b)}})
			return
		}
		zw := gzip.NewWriter(w)
		tw := tar.NewWriter(zw)
		tw.WriteHeader(&tar.Header{Name: "package/cast", Mode: 0o755, Size: int64(len(f.program))})
		tw.Write([]byte(f.program))
		tw.Close()
		zw.Close()
	}))
	t.Cleanup(srv.Close)
	f.src = update.Source{Registry: srv.URL, Key: string(ssh.MarshalAuthorizedKey(k.PublicKey())), System: "linux/amd64", Version: "v0.1.0", Root: f.dir}
	return f
}

func sshsig(t *testing.T, k ssh.Signer, msg []byte) string {
	sum := sha512.Sum512(msg)
	sig, err := k.Sign(rand.Reader, append([]byte("SSHSIG"), ssh.Marshal(struct {
		A, B, C string
		D       []byte
	}{update.Namespace, "", "sha512", sum[:]})...))
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "SSH SIGNATURE", Bytes: append([]byte("SSHSIG"), ssh.Marshal(struct {
		V       uint32
		Pub     []byte
		A, B, C string
		S       []byte
	}{1, k.PublicKey().Marshal(), update.Namespace, "", "sha512", ssh.Marshal(sig)})...)}))
}

func (f *updating) update(t *testing.T) (update.Status, error) {
	t.Helper()
	var out strings.Builder
	err := f.machine.update(context.Background(), newUI(strings.NewReader(""), &out), f.src)
	st, serr := f.src.Status()
	if serr != nil || st == nil {
		t.Fatalf("no status: %v, after %v", serr, err)
	}
	if f.src.Asked() {
		t.Error("the request is still there")
	}
	if _, err := os.Stat(f.path(newFile)); err == nil {
		t.Error("the download is still there")
	}
	return *st, err
}

// order checks that commands ran one after another.
func (f *updating) order(t *testing.T, cmds ...string) {
	t.Helper()
	all := strings.Join(f.ran, "\n")
	rest := all
	for _, c := range cmds {
		_, after, ok := strings.Cut(rest, c)
		if !ok {
			t.Fatalf("no %q in order in\n%s", c, all)
		}
		rest = after
	}
}

func TestUpdate(t *testing.T) {
	f := newUpdating(t)
	st, err := f.update(t)
	if err != nil || st.State != update.Done || st.From != "0.1.0" || st.To != "0.2.0" {
		t.Fatal(st, err)
	}
	if f.read(programFile) != "new program" || f.read(oldFile) != "old program" || !strings.Contains(f.read(unitFile), "RuntimeDirectory=cast") {
		t.Error("not installed")
	}
	if i, _ := os.Stat(f.path(update.StatusFile)); i.Mode().Perm() != 0o644 {
		t.Error("the Cast cannot read the status")
	}
	f.order(t, newFile+" version", "stop cast", "snapshot -config "+configFile+" save", programFile+" units", "daemon-reload", "start cast", "drop")

	f.src.Version = "v0.2.0"
	if st, err := f.update(t); err != nil || st.State != update.Nothing {
		t.Error(st, err)
	}
}

func TestUpdateGoesBack(t *testing.T) {
	f := newUpdating(t)
	f.broken = true
	st, err := f.update(t)
	if err == nil || st.State != update.Failed || st.To != "0.2.0" || !strings.Contains(st.Message, "the one before is back") {
		t.Fatal(st, err)
	}
	if f.read(programFile) != "old program" || f.read(unitFile) != "old unit" {
		t.Error("the old version is not back")
	}
	f.order(t, "save", "start cast", "stop cast", oldFile+" snapshot -config "+configFile+" back", "daemon-reload", "start cast")
}

func TestUpdateChangesNothing(t *testing.T) {
	for name, spoil := range map[string]func(f *updating){
		"another program":    func(f *updating) { f.program = "bad program" },
		"another key":        func(f *updating) { f.src.Key = string(sshKey(t)) },
		"it does not run":    func(f *updating) { f.fail = newFile },
		"the wrong version":  func(f *updating) { f.says = "cast v0.1.9" },
		"npm is away":        func(f *updating) { f.src.Registry = "http://127.0.0.1:1" },
		"broken settings":    func(f *updating) { os.WriteFile(f.path(configFile), []byte("x = ["), 0o600) },
		"it does not stop":   func(f *updating) { f.fail = "systemctl stop" },
		"no room for a copy": func(f *updating) { f.fail = "runuser" },
	} {
		f := newUpdating(t)
		spoil(f)
		st, err := f.update(t)
		if err == nil || st.State != update.Failed || !strings.Contains(st.Message, "Nothing was changed") {
			t.Errorf("%s: %+v %v", name, st, err)
		}
		if f.read(programFile) != "old program" || f.read(unitFile) != "old unit" {
			t.Errorf("%s: changed something", name)
		}
		if ran := strings.Join(f.ran, "\n"); strings.Contains(ran, "stop cast") && !strings.HasSuffix(ran, "start cast") {
			t.Errorf("%s: left the Cast stopped", name)
		}
	}
}

func sshKey(t *testing.T) []byte {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return ssh.MarshalAuthorizedKey(k)
}

func TestUpdateRefuses(t *testing.T) {
	f := newUpdating(t)
	f.root = false
	if f.machine.update(context.Background(), newUI(strings.NewReader(""), &strings.Builder{}), f.src) == nil || f.ran != nil {
		t.Error("runs without root")
	}
	f = newUpdating(t)
	f.self = filepath.Join(f.dir, "download")
	if f.machine.update(context.Background(), newUI(strings.NewReader(""), &strings.Builder{}), f.src) == nil || f.ran != nil {
		t.Error("updates from another place")
	}
	// A folder or a link in place of the request must not stop or mislead it.
	f = newUpdating(t)
	victim := filepath.Join(f.dir, "victim")
	os.WriteFile(victim, []byte("x"), 0o600)
	os.Remove(f.path(update.RequestFile))
	if err := os.Symlink(victim, f.path(update.RequestFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.update(t); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Error("followed a link")
	}
}
