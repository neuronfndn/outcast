// Package update finds new versions of the program for servers and checks that
// they come from the people who make Outcast. They are on npm, but whoever gets
// hold of the npm account cannot sign them.
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/version"
)

const (
	registry = "https://registry.npmjs.org"

	maxInfo    = 1 << 20
	maxProgram = 500 << 20
)

// The public half of the key that signs releases, as ssh-keygen writes it.
//
//go:embed release.pub
var releaseKey string

// Source is where updates come from, and for which program.
type Source struct {
	Registry string
	Key      string
	System   string // such as linux/amd64
	Version  string // that is running, such as v0.1.0
	Root     string // put before the paths of the helper, in tests
}

// Here is the Source for the program that is running.
func Here() Source {
	return Source{Registry: registry, Key: strings.TrimSpace(releaseKey), System: runtime.GOOS + "/" + runtime.GOARCH, Version: version.String()}
}

// Packages are the npm packages with the program, by system.
var Packages = map[string]string{"linux/amd64": "cast-linux-x64", "linux/arm64": "cast-linux-arm64"}

// Release is what gets signed.
type Release struct {
	Program string          `json:"program"`
	Version string          `json:"version"` // without a v
	Date    time.Time       `json:"date"`
	Notes   []string        `json:"notes"`
	Files   map[string]File `json:"files"` // by system
}

type File struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Signed is a field of package.json. Release is the JSON of a Release, kept as
// text so that the signature stays right.
type Signed struct {
	Release   string `json:"release"`
	Signature string `json:"signature"`
}

// Works reports whether this program can be updated at all: not on a Mac, and
// not if it was built by hand between releases.
func (s Source) Works() bool {
	_, _, ok := parse(s.Version)
	return ok && s.Key != "" && Packages[s.System] != ""
}

// Latest returns the newest release, or nil if that is not newer than the program.
func (s Source) Latest(ctx context.Context) (*Release, error) {
	if !s.Works() {
		return nil, errors.New("this program does not get updates")
	}
	res, err := s.get(ctx, s.Registry+"/@outcasts%2f"+Packages[s.System]+"/latest")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var info struct {
		Version    string
		Deprecated any
		Outcast    Signed
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxInfo)).Decode(&info); err != nil {
		return nil, fmt.Errorf("read what npm says: %w", err)
	}
	if !releaseRE.MatchString(info.Version) {
		return nil, fmt.Errorf("npm offers %.40q, which is not a version", info.Version)
	}
	if !Newer(info.Version, s.Version) {
		return nil, nil
	}
	if why, _ := info.Deprecated.(string); why != "" {
		return nil, nil // withdrawn
	}
	r, err := info.Outcast.Open(s.Key)
	if err != nil {
		return nil, fmt.Errorf("version %s: %w", info.Version, err)
	}
	if r.Version != info.Version {
		return nil, fmt.Errorf("version %s has the signature of %s", info.Version, r.Version)
	}
	if f := r.Files[s.System]; f.Size <= 0 || f.Size > maxProgram || len(f.SHA256) != 2*sha256.Size {
		return nil, fmt.Errorf("version %s is not for %s", r.Version, s.System)
	}
	return r, nil
}

// Open checks the signature and reads the release.
func (g Signed) Open(key string) (*Release, error) {
	if g.Release == "" || g.Signature == "" {
		return nil, errors.New("it is not signed")
	}
	if err := verify(key, []byte(g.Release), g.Signature); err != nil {
		return nil, err
	}
	var r Release
	if err := json.Unmarshal([]byte(g.Release), &r); err != nil {
		return nil, err
	}
	if r.Program != "cast" || !releaseRE.MatchString(r.Version) {
		return nil, errors.New("the signature is for something else")
	}
	return &r, nil
}

// Program writes the program of a release to w. Only when it returns no error
// is what was written the signed one.
func (s Source) Program(ctx context.Context, r *Release, w io.Writer) error {
	pkg, want := Packages[s.System], r.Files[s.System]
	res, err := s.get(ctx, fmt.Sprintf("%s/@outcasts/%s/-/%s-%s.tgz", s.Registry, pkg, pkg, r.Version))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	zr, err := gzip.NewReader(io.LimitReader(res.Body, maxProgram))
	if err != nil {
		return err
	}
	tr := tar.NewReader(io.LimitReader(zr, 2*maxProgram))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("the package has no program in it")
		} else if err != nil {
			return err
		}
		if h.Name != "package/cast" {
			continue
		}
		if h.Typeflag != tar.TypeReg || h.Size != want.Size {
			return errors.New("the program is not the one that was signed")
		}
		sum := sha256.New()
		if _, err := io.Copy(io.MultiWriter(w, sum), tr); err != nil {
			return err
		}
		if hex.EncodeToString(sum.Sum(nil)) != want.SHA256 {
			return errors.New("the program is not the one that was signed")
		}
		return nil
	}
}

var client = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (s Source) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "outcast") // and nothing about this Cast
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("npm answers %s", res.Status)
	}
	return res, nil
}

var (
	releaseRE = regexp.MustCompile(`^(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})$`)
	versionRE = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// parse also takes what Go calls a build between two tags, which is before the
// second one.
func parse(v string) (n [3]int, before, ok bool) {
	m := versionRE.FindStringSubmatch(v)
	if m == nil {
		return n, false, false
	}
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	return n, m[4] != "", true
}

// Newer reports whether release a comes after version b.
func Newer(a, b string) bool {
	x, _, ok1 := parse(a)
	y, before, ok2 := parse(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return before
}
