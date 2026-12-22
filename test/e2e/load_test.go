package e2e

import (
	"bufio"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestLoad runs against a Cast started elsewhere, normally one with a CPU and
// memory limit. See test/load/run.sh.
func TestLoad(t *testing.T) {
	code := os.Getenv("OUTCAST_LOAD_SETUP")
	if code == "" {
		t.Skip("run test/load/run.sh")
	}
	num := func(k string, def int) int {
		if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
			return n
		}
		return def
	}
	clones, mb := num("OUTCAST_LOAD_CLONES", 50), num("OUTCAST_LOAD_MB", 100)
	c := &cast{t: t, url: "http://localhost:8080", env: map[string]string{"OUTCAST_SSH_ADDR": "127.0.0.1:2222"}, log: &syncBuffer{}, console: &syncBuffer{}}
	root := c.browser()
	root.signup("setup", code, "root")
	amy := root.machine("root")
	r := amy.newRepo("big", "private")

	amy.git("", "init", "-q", "--bare", "seed")
	seed(t, amy, mb)
	step := func(name string, f func()) {
		start := time.Now()
		f()
		t.Logf("%-28s %s", name, time.Since(start).Round(10*time.Millisecond))
	}
	step("push", func() { amy.git("seed", "push", "-q", c.sshURL(r), "main") })
	step("maintenance", func() {
		for !strings.Contains(root.get("/-/admin").body, "0 repos due") {
			time.Sleep(time.Second)
		}
	})
	step("one clone", func() { amy.git("", "clone", "-q", "--bare", c.sshURL(r), "one") })

	// Pull requests with two revisions on different bases, so that each has a
	// diff, an interdiff and a merge check to compute.
	const pulls = 20
	step("open push requests", func() {
		amy.git("", "clone", "-q", c.sshURL(r), "work")
		for i := range pulls {
			b := fmt.Sprint("p", i)
			amy.git("work", "switch", "-q", "-c", b, "origin/main~"+strconv.Itoa(i+1))
			amy.commit("work", b, numbered(1, 2000), b)
			amy.git("work", "push", "-q", "origin", b)
			amy.post("/"+r+"/pulls", "source", b, "target", "main", "title", b).want(t, 200)
			amy.git("work", "rebase", "-q", "origin/main")
			amy.commit("work", b, numbered(5, 2100), "more")
			amy.git("work", "push", "-q", "-f", "origin", b)
			head := amy.git("work", "rev-parse", "HEAD")
			c.eventually("the second revision", func() bool {
				return strings.Contains(amy.get(fmt.Sprintf("/%s/pulls/%d", r, i+1)).body, head[:10])
			})
		}
	})
	view := func(when string) {
		var mu sync.Mutex
		var times []time.Duration
		var wg sync.WaitGroup
		work := make(chan string)
		for range 4 { // reviewers
			wg.Go(func() {
				for path := range work {
					start := time.Now()
					p := amy.get(path)
					if p.status != 200 {
						t.Errorf("%s: status %d", path, p.status)
					}
					mu.Lock()
					times = append(times, time.Since(start))
					mu.Unlock()
				}
			})
		}
		for i := range pulls {
			for _, q := range []string{"", "/files", "/files?rev=2&from=1"} {
				work <- fmt.Sprintf("/%s/pulls/%d%s", r, i+1, q)
			}
		}
		close(work)
		wg.Wait()
		slices.Sort(times)
		t.Logf("%-28s median %s, slowest %s", when, times[len(times)/2].Round(time.Millisecond), times[len(times)-1].Round(time.Millisecond))
	}

	var mu sync.Mutex
	var took []time.Duration
	var wg sync.WaitGroup
	step(fmt.Sprintf("%d clones at once", clones), func() {
		for i := range clones {
			remote := c.sshURL(r)
			if i%2 == 0 {
				remote = c.httpURL(r, amy.token)
			}
			wg.Go(func() {
				start, dir := time.Now(), fmt.Sprintf("c%d", i)
				if out, err := amy.try("", "clone", "-q", "--bare", remote, dir); err != nil {
					t.Errorf("clone %d: %v %s", i, err, out)
				}
				os.RemoveAll(amy.home + "/" + dir)
				mu.Lock()
				took = append(took, time.Since(start))
				mu.Unlock()
			})
		}
		wg.Go(func() { view("reviews during clones") })
		// The site must stay usable meanwhile.
		var slowest time.Duration
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		for running := true; running; {
			start := time.Now()
			root.get("/").want(t, 200)
			slowest = max(slowest, time.Since(start))
			select {
			case <-done:
				running = false
			case <-time.After(250 * time.Millisecond):
			}
		}
		t.Logf("slowest page during clones   %s", slowest.Round(time.Millisecond))
	})
	view("reviews afterwards, cached")
	slices.Sort(took)
	t.Logf("clone times: first %s, median %s, last %s", took[0].Round(time.Millisecond), took[len(took)/2].Round(time.Millisecond), took[len(took)-1].Round(time.Millisecond))
}

// seed writes a history of small incompressible files adding up to mb.
func seed(t *testing.T, u *gitUser, mb int) {
	t.Helper()
	cmd := u.cmd(t.Context(), "seed", "fast-import", "--quiet")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(in, 1<<20)
	rnd := rand.NewChaCha8([32]byte{1})
	const perCommit, size = 4, 4 << 10
	buf := make([]byte, size)
	for i := range mb << 20 / (perCommit * size) {
		msg := fmt.Sprintf("commit %d\n", i)
		fmt.Fprintf(w, "commit refs/heads/main\ncommitter x <x@example.com> %d +0000\ndata %d\n%s\n", 1700000000+i, len(msg), msg)
		for j := range perCommit {
			rnd.Read(buf)
			fmt.Fprintf(w, "M 100644 inline d%d/e%d/f%d\ndata %d\n", i%50, i%7, j, size)
			w.Write(buf)
			w.WriteString("\n")
		}
	}
	w.Flush()
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
