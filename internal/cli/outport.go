package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/pod"
)

const outportUsage = `Usage: outcast outport <command>

Takes everything you have on a Cast with you, in one file called a pod: your
repos with their push requests, your profile and your public SSH keys. To move
in elsewhere, upload the pod to the other Cast, under Settings, Outport.

Commands:
  pack [address]           Save a pod in this folder
  auto on|off [address]    Save a fresh one every day that you use Git
  check <file>             See what is in a pod, and whether it is whole

Leave out the address if you are signed in to one Cast only. A pod contains
your private repos, so keep it where nobody else can read it.
`

const (
	autoEvery = 24 * time.Hour
	autoRetry = time.Hour
	packWait  = 6 * time.Hour
	idle      = 5 * time.Minute // for the Cast to send something
)

// autoState is what is known of the pods of one Cast.
type autoState struct {
	On   bool      `json:"on"`
	Next time.Time `json:"next,omitzero"`
	Mark string    `json:"mark,omitempty"` // of the last one saved
}

func (p *program) outport(ctx context.Context, args []string) error {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "pack":
		return p.pack(ctx, args)
	case "auto":
		return p.auto(ctx, args)
	case "check":
		return p.checkPod(args)
	case "run": // started by this program itself
		if len(args) == 1 {
			return p.runAuto(ctx, args[0])
		}
	case "", "help", "-h", "--help":
		fmt.Fprint(p.out, outportUsage)
		return nil
	}
	return fmt.Errorf("there is no command %q\n\n%s", "outport "+cmd, outportUsage)
}

// theCast is the one that args name, or the only one.
func (p *program) theCast(args []string) (cast, error) {
	if len(args) > 0 {
		base, err := address(args[0])
		if err != nil {
			return cast{}, err
		}
		c, ok, err := p.store.find(base)
		if err == nil && !ok {
			err = fmt.Errorf("this machine is not signed in to %s. Sign in with: outcast login %s", short(base), short(base))
		}
		return c, err
	}
	list, err := p.store.list()
	switch {
	case err != nil:
		return cast{}, err
	case len(list) == 0:
		return cast{}, errors.New("this machine is not signed in anywhere. Start with: outcast login <address>")
	case len(list) > 1:
		return cast{}, errors.New("you are signed in to several Casts, so say which one, such as " + short(list[0].URL))
	}
	return list[0], nil
}

func (p *program) pack(ctx context.Context, args []string) error {
	fl := p.flags("outport pack", "outport pack [options] [address]", "Saves everything you have on a Cast in one file.")
	to := fl.String("o", "", "file to write (default: named after the Cast and you, in this folder)")
	plain, _, err := parse(fl, args)
	if err != nil {
		return err
	}
	if len(plain) > 1 {
		fl.Usage()
		return quiet(2)
	}
	c, err := p.theCast(plain)
	if err != nil {
		return err
	}
	if *to == "" {
		*to = podName(c)
	}
	fmt.Fprintf(p.err, "Packing. This can take a while.\n")
	f, _, err := p.fetchPod(ctx, c, *to, "")
	if err != nil {
		return err
	}
	st, err := os.Stat(*to)
	if err != nil {
		return err
	}
	fmt.Fprintf(p.out, "Saved %s with %s, %s.\n", *to, count(len(f.Repos), "repo"), mb(st.Size()))
	fmt.Fprintln(p.out, "Your private repos are in it too, so keep it safe.")
	return nil
}

func podName(c cast) string {
	_, host, _ := strings.Cut(c.URL, "://")
	return fileSafe(host) + "-" + fileSafe(c.Username) + ".pod"
}

func fileSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '-'
	}, s)
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

func mb(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+1023)>>10)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// fetchPod saves a pod at to once it is complete and checked. It returns
// neither an error nor a pod if nothing changed since the one with mark.
func (p *program) fetchPod(ctx context.Context, c cast, to, mark string) (*pod.File, string, error) {
	x, err := p.access(ctx, c)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, packWait)
	defer cancel()
	stalled := time.AfterFunc(idle, cancel)
	defer stalled.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/-/outport/pod", nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+x.Access)
	req.Header.Set("User-Agent", "outcast")
	if mark != "" {
		req.Header.Set("If-None-Match", mark)
	}
	res, err := (&http.Client{CheckRedirect: client.CheckRedirect}).Do(req) // without the time limit of other calls
	if err != nil {
		return nil, "", fmt.Errorf("could not reach %s: %w", short(c.URL), err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil, mark, nil
	case http.StatusUnauthorized:
		return nil, "", errSignedOut
	case http.StatusNotFound:
		return nil, "", fmt.Errorf("%s runs a version of Outcast without pods", short(c.URL))
	default:
		var e struct{ Error string }
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e) == nil && e.Error != "" {
			return nil, "", oauthError(e.Error)
		}
		return nil, "", fmt.Errorf("the Cast answered %s", clean(res.Status))
	}
	f, err := os.CreateTemp(filepath.Dir(to), ".pod-*") // mode 0600
	if err != nil {
		return nil, "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, &ticking{res.Body, stalled})
	if err != nil {
		return nil, "", fmt.Errorf("the pod did not arrive completely: %w", err)
	}
	got, err := pod.Open(f, n)
	if err == nil {
		stalled.Stop()
		err = got.Check()
	}
	if err == nil && got.Cast != c.URL {
		err = fmt.Errorf("it says that it is from %s", clean(got.Cast))
	}
	if err != nil {
		return nil, "", fmt.Errorf("the pod is not good, so it was not kept: %w", err)
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return nil, "", err
	}
	if err := keepBetter(got, n, to); err != nil {
		return nil, "", err
	}
	return got, res.Header.Get("ETag"), os.Rename(f.Name(), to)
}

type ticking struct {
	r io.Reader
	t *time.Timer
}

func (t *ticking) Read(b []byte) (int, error) {
	n, err := t.r.Read(b)
	t.t.Reset(idle)
	return n, err
}

// keepBetter moves the last pod aside if the new one lacks some of its repos
// or is much smaller. A Cast that lost data must not take the copy with it.
func keepBetter(got *pod.File, size int64, to string) error {
	f, err := os.Open(to)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	old, err := pod.Open(f, st.Size())
	if err != nil {
		if !strings.HasSuffix(to, ".pod") {
			return fmt.Errorf("%s is there already and is not a pod", to)
		}
		return nil
	}
	have := map[string]bool{}
	for _, r := range got.Repos {
		have[r.ID] = true
	}
	worse := size < st.Size()/2
	for _, r := range old.Repos {
		worse = worse || !have[r.ID]
	}
	if !worse {
		return nil
	}
	f.Close() // Windows cannot rename an open file
	return os.Rename(to, strings.TrimSuffix(to, ".pod")+time.Unix(old.Made, 0).UTC().Format("-20060102-150405")+".pod")
}

func (p *program) checkPod(args []string) error {
	if len(args) != 1 {
		return errors.New("say which file, such as: outcast outport check my.pod")
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	g, err := pod.Open(f, st.Size())
	if err == nil {
		err = g.Check()
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(p.out, "%s from %s, packed on %s. The pod is whole.\n", clean(g.User.Name), clean(g.Host()), time.Unix(g.Made, 0).Format("2 January 2006"))
	for _, r := range g.Repos {
		fmt.Fprintf(p.out, "  %s/%s  %s\n", clean(r.Owner), clean(r.Name), mb(r.Size))
	}
	return nil
}

func (s *store) autoFile() string { return filepath.Join(s.dir, "pods.json") }

func (s *store) autos() (map[string]autoState, error) {
	m := map[string]autoState{}
	return m, readJSON(s.autoFile(), &m)
}

// setAuto changes the state of one Cast under the lock.
func (s *store) setAuto(url string, fn func(a *autoState)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	m, err := s.autos()
	if err != nil {
		return err
	}
	a := m[url]
	fn(&a)
	m[url] = a
	return writeJSON(s.autoFile(), m)
}

// podDir is where automatic pods go: somewhere people find it without this
// program, since they may need it years later.
func podDir() (string, error) {
	if d := os.Getenv("OUTCAST_PODS_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, "Outcast pods"), err
}

func (p *program) auto(ctx context.Context, args []string) error {
	fl := p.flags("outport auto", "outport auto on|off [address]", "Saves a fresh pod in the background, once a day at most, when you use Git with\nthat Cast. It is only downloaded again if something changed.")
	plain, _, err := parse(fl, args)
	if err != nil {
		return err
	}
	if len(plain) == 0 || len(plain) > 2 || plain[0] != "on" && plain[0] != "off" {
		fl.Usage()
		return quiet(2)
	}
	c, err := p.theCast(plain[1:])
	if err != nil {
		return err
	}
	dir, err := podDir()
	if err != nil {
		return err
	}
	if plain[0] == "off" {
		if err := p.store.setAuto(c.URL, func(a *autoState) { *a = autoState{} }); err != nil {
			return err
		}
		fmt.Fprintf(p.out, "No more automatic pods of %s. The ones in %s stay.\n", short(c.URL), dir)
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fmt.Fprintln(p.err, "Packing the first one. This can take a while.")
	to := filepath.Join(dir, podName(c))
	_, mark, err := p.fetchPod(ctx, c, to, "")
	if err != nil {
		return err
	}
	if err := p.store.setAuto(c.URL, func(a *autoState) { *a = autoState{On: true, Next: time.Now().Add(autoEvery).UTC(), Mark: mark} }); err != nil {
		return err
	}
	fmt.Fprintf(p.out, "Saved %s.\nFrom now on it is renewed every day that you use Git with %s.\n", to, short(c.URL))
	return nil
}

// startAuto packs in the background if it is time. Git waits for this program,
// so nothing here may take long or fail loudly.
func (p *program) startAuto(c cast) {
	m, err := p.store.autos()
	if a := m[c.URL]; err != nil || !a.On || time.Now().Before(a.Next) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	// Set the time first, so that two Git commands do not both start it.
	if p.store.setAuto(c.URL, func(a *autoState) { a.Next = time.Now().Add(autoRetry).UTC() }) != nil {
		return
	}
	cmd := exec.Command(self, "outport", "run", c.URL)
	detach(cmd)
	if cmd.Start() == nil {
		cmd.Process.Release()
	}
}

func (p *program) runAuto(ctx context.Context, url string) error {
	c, ok, err := p.store.find(url)
	if err != nil || !ok {
		return err
	}
	m, err := p.store.autos()
	if err != nil || !m[url].On {
		return err
	}
	dir, err := podDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	to, mark := filepath.Join(dir, podName(c)), m[url].Mark
	if _, err := os.Stat(to); err != nil {
		mark = "" // someone moved it away
	}
	_, mark, err = p.fetchPod(ctx, c, to, mark)
	if err != nil {
		return err
	}
	return p.store.setAuto(url, func(a *autoState) {
		if a.On {
			a.Next, a.Mark = time.Now().Add(autoEvery).UTC(), mark
		}
	})
}
