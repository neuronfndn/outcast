// Package pod reads and writes pods: files with everything a person has on a
// Cast, to take to another one. docs/outport.md describes the format.
package pod

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	Version = 1

	// MaxRepos is how many fit in one pod.
	MaxRepos = 5000

	manifestName = "pod.json"
	sigName      = "pod.sig"
	maxManifest  = 16 << 20
	maxDirectory = 4 << 20 // of the zip file: a hostile one could fill the memory

	domain = "outcast pod 1\n" // what is signed starts with it
)

// ErrDamaged means that a file is no pod, or not the way its Cast made it.
var ErrDamaged = errors.New("this is not a pod, or it is damaged")

// Pod is the manifest. All of it is what the old Cast says, so whoever reads it
// must check each value as if a stranger had typed it in.
type Pod struct {
	Version int    `json:"version"`
	Cast    string `json:"cast"` // address
	Key     []byte `json:"key"`  // public, of the Cast
	Made    int64  `json:"made"`
	User    User   `json:"user"`
	Repos   []Repo `json:"repos"`
}

type User struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Pronouns  string   `json:"pronouns,omitempty"`
	Bio       string   `json:"bio,omitempty"`
	Location  string   `json:"location,omitempty"`
	Links     []string `json:"links,omitempty"`
	Picture   []byte   `json:"picture,omitempty"`
	Showcase  []Card   `json:"showcase,omitempty"`
	Keys      []Key    `json:"keys,omitempty"`
	Bookmarks []string `json:"bookmarks,omitempty"` // addresses
}

// Card is a thing in a showcase. Repo and Pull are IDs on the old Cast.
type Card struct {
	Kind  string `json:"kind"`
	Repo  string `json:"repo,omitempty"`
	Pull  string `json:"pull,omitempty"`
	Title string `json:"title,omitempty"`
	About string `json:"about,omitempty"`
	URL   string `json:"url,omitempty"`
}

// Key is a public SSH key.
type Key struct {
	Name string `json:"name"`
	Line string `json:"line"`
}

type Repo struct {
	ID          string            `json:"id"`
	Owner       string            `json:"owner"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Private     bool              `json:"private,omitempty"`
	Pulls       int               `json:"pulls,omitempty"`
	People      map[string]string `json:"people,omitempty"` // names of users in push requests, by ID
	Hidden      []string          `json:"hidden,omitempty"` // comments that the staff took down

	// A Git bundle, or nothing for a repo without commits.
	File   string `json:"file,omitempty"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// Host is the name of the old Cast, such as cast.example.com, or empty if its
// address makes no sense.
func (p *Pod) Host() string { return HostOf(p.Cast) }

// HostOf also checks the address, because names end up on pages and in Git.
func HostOf(cast string) string {
	u, err := url.Parse(cast)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || len(u.Host) > 255 || cast != u.Scheme+"://"+u.Host {
		return ""
	}
	if u.Host == "" || strings.Trim(u.Host, "abcdefghijklmnopqrstuvwxyz0123456789.-:[]") != "" {
		return ""
	}
	return u.Host
}

// Writer makes a pod without going back, so it can go straight to a browser.
type Writer struct {
	z *zip.Writer
	n int
}

func NewWriter(w io.Writer) *Writer { return &Writer{z: zip.NewWriter(w)} }

// Bundle adds what fill writes and notes it in r.
func (w *Writer) Bundle(r *Repo, fill func(io.Writer) error) error {
	r.File = "repos/" + strconv.Itoa(w.n) + ".bundle"
	w.n++
	f, err := w.z.CreateHeader(&zip.FileHeader{Name: r.File, Method: zip.Store, Modified: time.Now()})
	if err != nil {
		return err
	}
	c := &counter{w: f, sum: sha256.New()}
	if err := fill(c); err != nil {
		return err
	}
	r.Size, r.SHA256 = c.n, hex.EncodeToString(c.sum.Sum(nil))
	return nil
}

type counter struct {
	w   io.Writer
	sum hash.Hash
	n   int64
}

func (c *counter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.sum.Write(b[:n])
	c.n += int64(n)
	return n, err
}

// Close adds the signed manifest.
func (w *Writer) Close(p *Pod, key ed25519.PrivateKey) error {
	p.Version, p.Key = Version, key.Public().(ed25519.PublicKey)
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxManifest {
		return errors.New("the manifest is too large")
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{manifestName, b}, {sigName, ed25519.Sign(key, append([]byte(domain), b...))}} {
		o, err := w.z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Store, Modified: time.Now()})
		if err != nil {
			return err
		}
		if _, err := o.Write(f.data); err != nil {
			return err
		}
	}
	return w.z.Close()
}

// File is a pod whose signature fits its manifest and key. Whether the key is
// really that of the Cast it names is for the caller to find out.
type File struct {
	Pod
	files map[string]*zip.File
}

func Open(r io.ReaderAt, size int64) (*File, error) {
	if err := checkDirectory(r, size); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(r, size)
	if err != nil {
		return nil, ErrDamaged
	}
	f := &File{files: map[string]*zip.File{}}
	for _, e := range z.File {
		if e.Method != zip.Store || f.files[e.Name] != nil {
			return nil, ErrDamaged
		}
		f.files[e.Name] = e
	}
	b, err := f.read(manifestName, maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := f.read(sigName, ed25519.SignatureSize)
	if err != nil {
		return nil, err
	}
	var v struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil, ErrDamaged
	}
	if v.Version != Version {
		return nil, fmt.Errorf("this pod has format %d, which this version of Outcast does not know", v.Version)
	}
	if json.Unmarshal(b, &f.Pod) != nil || len(f.Key) != ed25519.PublicKeySize || !ed25519.Verify(f.Key, append([]byte(domain), b...), sig) {
		return nil, ErrDamaged
	}
	if len(f.Repos) > MaxRepos || f.Host() == "" {
		return nil, ErrDamaged
	}
	for _, r := range f.Repos {
		if e := f.files[r.File]; r.File != "" && (e == nil || r.Size < 0 || e.UncompressedSize64 != uint64(r.Size)) {
			return nil, ErrDamaged
		}
	}
	return f, nil
}

func (f *File) read(name string, max int64) ([]byte, error) {
	e := f.files[name]
	if e == nil || e.UncompressedSize64 > uint64(max) {
		return nil, ErrDamaged
	}
	r, err := e.Open()
	if err != nil {
		return nil, ErrDamaged
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, ErrDamaged
	}
	return b, nil
}

// Bundle returns the bundle of r. Reading to the end fails with ErrDamaged if
// it is not the one that was signed, so nothing may be used before that.
func (f *File) Bundle(r Repo) (io.ReadCloser, error) {
	e := f.files[r.File]
	if e == nil {
		return nil, ErrDamaged
	}
	in, err := e.Open()
	if err != nil {
		return nil, ErrDamaged
	}
	return &checked{in: in, sum: sha256.New(), left: r.Size, want: r.SHA256}, nil
}

type checked struct {
	in   io.ReadCloser
	sum  hash.Hash
	left int64
	want string
}

func (c *checked) Read(b []byte) (int, error) {
	n, err := c.in.Read(b)
	c.sum.Write(b[:n])
	c.left -= int64(n)
	switch {
	case c.left < 0:
		return 0, ErrDamaged
	case err == io.EOF && (c.left != 0 || hex.EncodeToString(c.sum.Sum(nil)) != c.want):
		return n, ErrDamaged
	case err != nil && err != io.EOF:
		return n, ErrDamaged
	}
	return n, err
}

func (c *checked) Close() error { return c.in.Close() }

// Check reads all of a pod.
func (f *File) Check() error {
	for _, r := range f.Repos {
		if r.File == "" {
			continue
		}
		b, err := f.Bundle(r)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, b)
		if err = errors.Join(err, b.Close()); err != nil {
			return err
		}
	}
	return nil
}

// checkDirectory makes sure that the list of files at the end of a zip file is
// small. The zip package keeps all of it in memory, however long it is. The
// list must reach right up to its end record, as in every file that Writer
// makes.
func checkDirectory(r io.ReaderAt, size int64) error {
	const endLen, locLen, end64Len = 22, 20, 56
	if size < endLen {
		return ErrDamaged
	}
	var end [endLen]byte
	if _, err := r.ReadAt(end[:], size-endLen); err != nil && err != io.EOF {
		return err
	}
	le := binary.LittleEndian
	if !bytes.HasPrefix(end[:], []byte("PK\x05\x06")) || le.Uint16(end[20:]) != 0 {
		return ErrDamaged
	}
	length, start, stop := uint64(le.Uint32(end[12:])), uint64(le.Uint32(end[16:])), uint64(size-endLen)
	if le.Uint16(end[10:]) == 0xffff || length == 0xffffffff || start == 0xffffffff {
		// A large file has the real numbers in a record before this one.
		at := size - endLen - locLen - end64Len
		if at < 0 {
			return ErrDamaged
		}
		var b [end64Len + locLen]byte
		if _, err := r.ReadAt(b[:], at); err != nil {
			return err
		}
		if !bytes.HasPrefix(b[:], []byte("PK\x06\x06")) || !bytes.HasPrefix(b[end64Len:], []byte("PK\x06\x07")) || le.Uint64(b[end64Len+8:]) != uint64(at) {
			return ErrDamaged
		}
		length, start, stop = le.Uint64(b[40:]), le.Uint64(b[48:]), uint64(at)
	}
	if length > maxDirectory || start > stop || stop-start != length {
		return ErrDamaged
	}
	return nil
}
