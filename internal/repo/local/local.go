// Package local stores repositories on this machine's disk. It is the only
// package that knows their paths.
package local

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/neuronfndn/outcast/internal/gitproc"
	"github.com/neuronfndn/outcast/internal/hook"
	"github.com/neuronfndn/outcast/internal/id"
	"github.com/neuronfndn/outcast/internal/netsafe"
	"github.com/neuronfndn/outcast/internal/repo"
)

type Store struct {
	root   string
	run    *gitproc.Runner
	log    *slog.Logger
	binary string

	socket    string
	socketTmp string // directory to remove on Close, if any
	ln        net.Listener

	// Where imports may connect to, and more environment for them. Only tests
	// change these.
	reach     func(netip.AddrPort) bool
	importEnv []string
	networks  []netip.Prefix // where other Casts can be besides the internet

	upkeep sync.Mutex // held while packs are replaced, or must not be

	mu     sync.Mutex
	pushes map[string]*push // by hook token
}

var _ repo.Store = (*Store)(nil)

// Pull request data lives here. Pushes cannot touch it and clones do not see
// it unless they ask.
const serverRefs = "refs/outcast"

const gitconfig = `# Written by Outcast at every start. Changes are lost.
[safe]
	directory = *
[init]
	defaultBranch = main
[core]
	quotePath = false
	hooksPath = %s
	packedGitLimit = 256m
	deltaBaseCacheLimit = 32m
	bigFileThreshold = 32m
[transfer]
	hideRefs = %s
	fsckObjects = true
[fsck]
	zeroPaddedFilemode = ignore
	missingSpaceBeforeDate = ignore
	badTimezone = ignore
[receive]
	autogc = false
	advertisePushOptions = true
[receive "fsck"]
	zeroPaddedFilemode = ignore
	missingSpaceBeforeDate = ignore
	badTimezone = ignore
[uploadpack]
	allowFilter = true
[diff]
	renameLimit = 400
[merge]
	renameLimit = 400
[gc]
	auto = 0
[maintenance]
	auto = false
[pack]
	threads = 1
	windowMemory = 64m
[protocol]
	version = 2
`

// Open prepares the directories under dataDir and starts the hook listener.
//
// Other Casts can be in networks besides the public internet.
func Open(dataDir, gitPath, binary string, networks []netip.Prefix, limits func() gitproc.Limits, log *slog.Logger) (*Store, error) {
	s := &Store{root: filepath.Join(dataDir, "repos"), log: log, binary: binary, networks: networks, reach: netsafe.Public, pushes: map[string]*push{}}
	sup := filepath.Join(dataDir, "git")
	hooks, tmpl, home := filepath.Join(sup, "hooks"), filepath.Join(sup, "template"), filepath.Join(sup, "home")
	for _, d := range []string{s.root, hooks, tmpl, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	// Git reports real paths, so compare with those.
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return nil, err
	}
	s.root = root
	for _, name := range []string{hook.Pre, hook.Post} {
		if err := writeFile(filepath.Join(hooks, name), hook.Script(name), 0o700); err != nil {
			return nil, err
		}
	}
	cfg := filepath.Join(sup, "gitconfig")
	if err := writeFile(cfg, fmt.Sprintf(gitconfig, quoteConfig(hooks), serverRefs), 0o600); err != nil {
		return nil, err
	}
	s.run = gitproc.NewRunner(gitPath, []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + cfg,
		"GIT_TEMPLATE_DIR=" + tmpl,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_ADVICE=0",
	}, limits, log)
	if err := s.listen(filepath.Join(dataDir, "run")); err != nil {
		return nil, fmt.Errorf("hook socket: %w", err)
	}
	return s, nil
}

func (s *Store) GitStats() gitproc.Stats { return s.run.Stats() }

func writeFile(path, body string, mode fs.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func quoteConfig(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

// path maps an ID to its directory. IDs are checked, so nothing else in the
// server can make this point elsewhere.
func (s *Store) path(rid string) (string, error) {
	if !id.Valid(rid) {
		return "", fmt.Errorf("invalid repo id %q", rid)
	}
	return filepath.Join(s.root, rid[:2], rid+".git"), nil
}

func (s *Store) Create(ctx context.Context, rid string) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Args: []string{"init", "--quiet", "--bare", dir}})
}

func (s *Store) Delete(ctx context.Context, rid string) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	// Move it away first, so a half-deleted repo is never served.
	gone := dir + ".deleted"
	if err := os.Rename(dir, gone); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(gone)
}

var protocolRE = regexp.MustCompile(`^[a-z0-9=:.-]{1,100}$`)

func protocolEnv(p string) []string {
	if !protocolRE.MatchString(p) {
		return nil
	}
	return []string{"GIT_PROTOCOL=" + p}
}

func (s *Store) AdvertiseRefs(ctx context.Context, rid string, svc repo.Service, st repo.Stream) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	return s.run.Run(ctx, gitproc.Cmd{
		Repo: rid, Class: gitproc.Light, Env: protocolEnv(st.Protocol), Stdout: st.Out,
		Args: []string{strings.TrimPrefix(string(svc), "git-"), "--stateless-rpc", "--advertise-refs", dir},
	})
}

func (s *Store) UploadPack(ctx context.Context, rid string, st repo.Stream) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	args := []string{"upload-pack", "--strict"}
	if st.Stateless {
		args = append(args, "--stateless-rpc")
	}
	class := gitproc.Heavy
	if st.Light {
		class = gitproc.Light
	}
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: class, Env: protocolEnv(st.Protocol), Stdin: st.In, Stdout: st.Out, Args: append(args, dir)})
}

func (s *Store) ReceivePack(ctx context.Context, rid string, p repo.Push, st repo.Stream) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	token := id.Secret()
	s.mu.Lock()
	s.pushes[token] = &push{ctx: ctx, dir: dir, Push: p}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pushes, token)
		s.mu.Unlock()
		s.dropQuarantine(dir)
	}()
	args := []string{"-c", "receive.maxInputSize=" + strconv.FormatInt(p.MaxBytes, 10), "receive-pack"}
	if st.Stateless {
		args = append(args, "--stateless-rpc")
	}
	env := append(protocolEnv(st.Protocol), hook.EnvBinary+"="+s.binary, hook.EnvSocket+"="+s.socket, hook.EnvToken+"="+token)
	return s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Heavy, Env: env, Stdin: st.In, Stdout: st.Out, Args: append(args, dir)})
}

const maxRefList = 64 << 20

func (s *Store) Refs(ctx context.Context, rid, prefix string) ([]repo.Ref, error) {
	dir, err := s.path(rid)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(prefix, "refs/") {
		return nil, fmt.Errorf("invalid ref prefix %q", prefix)
	}
	out, err := s.run.Output(ctx, maxRefList, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Args: []string{"for-each-ref", "--format=%(objectname) %(refname)"}})
	if err != nil {
		return nil, err
	}
	var refs []repo.Ref
	for line := range strings.Lines(string(out)) {
		oid, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if ok && strings.HasPrefix(name, prefix) {
			refs = append(refs, repo.Ref{Name: name, OID: oid})
		}
	}
	return refs, nil
}

var oidRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

func (s *Store) UpdateRefs(ctx context.Context, rid string, updates []repo.RefUpdate) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	var in strings.Builder
	for _, u := range updates {
		if !oidRE.MatchString(u.Old) || !oidRE.MatchString(u.New) || !strings.HasPrefix(u.Ref, "refs/") || strings.ContainsRune(u.Ref, 0) {
			return fmt.Errorf("invalid ref update %+v", u)
		}
		// -z framing, so no ref name can be read as another command.
		fmt.Fprintf(&in, "update %s\x00%s\x00%s\x00", u.Ref, u.New, u.Old)
	}
	err = s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Light, Dir: dir, Stdin: strings.NewReader(in.String()), Args: []string{"update-ref", "-z", "--stdin"}})
	var ee *gitproc.ExitError
	if errors.As(err, &ee) && strings.Contains(ee.Stderr, "cannot lock ref") {
		return fmt.Errorf("%w: %s", repo.ErrStale, ee.Stderr)
	}
	return err
}

func (s *Store) Size(ctx context.Context, rid string) (int64, error) {
	dir, err := s.path(rid)
	if err != nil {
		return 0, err
	}
	return dirSize(ctx, dir)
}

// dirSize ignores files that vanish meanwhile, as Git replaces packs.
func dirSize(ctx context.Context, dir string) (n int64, err error) {
	err = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n, err
}

// Maintain keeps few, indexed packs. `git maintenance` has no task that writes
// a multi-pack bitmap, which is what makes clones cheap, so repack does that.
func (s *Store) Maintain(ctx context.Context, rid string, full bool) error {
	dir, err := s.path(rid)
	if err != nil {
		return err
	}
	s.upkeep.Lock()
	defer s.upkeep.Unlock()
	repack := []string{"repack", "-q", "-d", "--geometric=2", "--write-midx", "--write-bitmap-index"}
	if full { // one pack, with unreachable objects set aside and dropped after two weeks
		repack = []string{"repack", "-q", "-d", "-a", "--cruft", "--cruft-expiration=2.weeks.ago", "--write-midx", "--write-bitmap-index"}
	}
	for _, args := range [][]string{repack, {"maintenance", "run", "--quiet", "--task=commit-graph", "--task=pack-refs"}} {
		if err := s.run.Run(ctx, gitproc.Cmd{Repo: rid, Class: gitproc.Background, Dir: dir, Args: args}); err != nil {
			return err
		}
	}
	return nil
}
