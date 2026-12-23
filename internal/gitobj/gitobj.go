// Package gitobj builds and reads Git objects in memory.
package gitobj

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Object struct {
	OID  string
	Type string // blob, tree or commit
	Data []byte
}

func New(typ string, data []byte) Object {
	h := sha1.New()
	fmt.Fprintf(h, "%s %d\x00", typ, len(data))
	h.Write(data)
	return Object{hex.EncodeToString(h.Sum(nil)), typ, data}
}

// Entry is a line of a tree. Mode is set when reading: "40000" for a folder,
// "120000" for a symbolic link, "160000" for a submodule, or a file.
type Entry struct{ Name, OID, Mode string }

// Tree makes a tree of plain files. Entries must be sorted by name.
func Tree(entries []Entry) (Object, error) {
	var b bytes.Buffer
	for i, e := range entries {
		id, err := hex.DecodeString(e.OID)
		if err != nil || len(id) != sha1.Size || i > 0 && entries[i-1].Name >= e.Name {
			return Object{}, fmt.Errorf("bad tree entry %q", e.Name)
		}
		fmt.Fprintf(&b, "100644 %s\x00%s", e.Name, id)
	}
	return New("tree", b.Bytes()), nil
}

func ParseTree(data []byte) ([]Entry, error) {
	var out []Entry
	for len(data) > 0 {
		head, rest, ok := bytes.Cut(data, []byte{0})
		mode, name, ok2 := strings.Cut(string(head), " ")
		if !ok || !ok2 || len(rest) < sha1.Size {
			return nil, errors.New("malformed tree")
		}
		out = append(out, Entry{name, hex.EncodeToString(rest[:sha1.Size]), mode})
		data = rest[sha1.Size:]
	}
	return out, nil
}

var packTypes = map[string]byte{"commit": 1, "tree": 2, "blob": 3}

// Pack puts objects into a pack without deltas.
func Pack(objs []Object) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("PACK")
	binary.Write(&b, binary.BigEndian, [2]uint32{2, uint32(len(objs))})
	for _, o := range objs {
		t, ok := packTypes[o.Type]
		if !ok {
			return nil, fmt.Errorf("cannot pack a %q", o.Type)
		}
		n := len(o.Data)
		c := t<<4 | byte(n&15)
		for n >>= 4; n > 0; n >>= 7 {
			b.WriteByte(c | 0x80)
			c = byte(n & 0x7f)
		}
		b.WriteByte(c)
		z := zlib.NewWriter(&b)
		z.Write(o.Data)
		z.Close()
	}
	sum := sha1.Sum(b.Bytes())
	b.Write(sum[:])
	return b.Bytes(), nil
}

// Header is a commit header. Continuation lines stay in Value.
type Header struct{ Key, Value string }

// Commit keeps all headers in order, so rewriting one loses nothing.
type Commit struct {
	OID     string
	Headers []Header
	Message string
}

func ParseCommit(o Object) (Commit, error) {
	c := Commit{OID: o.OID}
	if o.Type != "commit" {
		return c, fmt.Errorf("%s is a %s, not a commit", o.OID, o.Type)
	}
	head, msg, _ := strings.Cut(string(o.Data), "\n\n")
	c.Message = msg
	for line := range strings.SplitSeq(strings.TrimSuffix(head, "\n"), "\n") {
		if strings.HasPrefix(line, " ") && len(c.Headers) > 0 {
			c.Headers[len(c.Headers)-1].Value += "\n" + line
			continue
		}
		k, v, _ := strings.Cut(line, " ")
		c.Headers = append(c.Headers, Header{k, v})
	}
	return c, nil
}

func (c Commit) Object() Object {
	var b strings.Builder
	for _, h := range c.Headers {
		b.WriteString(h.Key + " " + h.Value + "\n")
	}
	return New("commit", []byte(b.String()+"\n"+c.Message))
}

// Get returns the first header named key.
func (c Commit) Get(key string) string {
	for _, h := range c.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func (c Commit) Tree() string { return c.Get("tree") }

func (c Commit) Parents() []string {
	var out []string
	for _, h := range c.Headers {
		if h.Key == "parent" {
			out = append(out, h.Value)
		}
	}
	return out
}

// Subject is the first line of the message and Body the rest.
func (c Commit) Subject() string {
	s, _, _ := strings.Cut(strings.TrimLeft(c.Message, "\n"), "\n")
	return strings.TrimSpace(strings.ToValidUTF8(s, "\uFFFD"))
}

func (c Commit) Body() string {
	_, b, _ := strings.Cut(strings.TrimLeft(c.Message, "\n"), "\n")
	return strings.TrimSpace(strings.ToValidUTF8(b, "\uFFFD"))
}

// AuthorName is for display only: anyone can write any name here.
func (c Commit) AuthorName() string { return nameIn(c.Get("author")) }

// Committer is the name of who put the commit where it is, such as in a rebase.
func (c Commit) Committer() string { return nameIn(c.Get("committer")) }

func nameIn(ident string) string {
	n, _, _ := strings.Cut(ident, " <")
	return strings.ToValidUTF8(n, "\uFFFD")
}

// Key stays the same when a commit is rebased or merged.
func (c Commit) Key() string {
	sum := sha256.Sum256([]byte(c.Get("author") + "\n" + c.Subject()))
	return hex.EncodeToString(sum[:12])
}

// When is the commit date, or zero if it makes no sense.
func (c Commit) When() time.Time { return stamp(c.Get("committer")) }

// Authored is when the commit was first written, which rebasing keeps.
func (c Commit) Authored() time.Time { return stamp(c.Get("author")) }

func stamp(v string) time.Time {
	f := strings.Fields(v[strings.LastIndex(v, ">")+1:])
	if len(f) == 0 {
		return time.Time{}
	}
	n, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || n <= 0 || n >= 1<<37 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// Ident formats an author or committer line.
func Ident(name, email string, at time.Time) string {
	return fmt.Sprintf("%s <%s> %d +0000", name, email, at.Unix())
}

// Rewrite copies c onto a new parent and tree. All headers survive, change-id
// included, except signatures, which would no longer be valid.
func (c Commit) Rewrite(parent, tree, committer string) Commit {
	out := Commit{Message: c.Message, Headers: []Header{{"tree", tree}, {"parent", parent}}}
	for _, h := range c.Headers {
		switch h.Key {
		case "tree", "parent", "gpgsig", "gpgsig-sha256", "mergetag":
		case "committer":
			out.Headers = append(out.Headers, Header{"committer", committer})
		default:
			out.Headers = append(out.Headers, h)
		}
	}
	out.OID = out.Object().OID
	return out
}

func validChangeID(s string) bool {
	for _, r := range s {
		if r <= ' ' || r > '~' {
			return false
		}
	}
	return s != "" && len(s) <= 100
}

// ChangeID identifies a change across rewrites: Jujutsu's change-id header, or
// else the Change-Id trailer. It is empty if there is none, and an error if
// the commit names several. That happens when git squashes two commits and keeps
// both messages; guessing one would give it the comments of the wrong change.
func (c Commit) ChangeID() (string, error) {
	seen := ""
	for _, h := range c.Headers {
		if h.Key == "change-id" {
			if seen != "" && seen != h.Value {
				return "", errors.New("several change IDs")
			}
			seen = h.Value
		}
	}
	if seen != "" {
		if !validChangeID(seen) {
			return "", errors.New("an invalid change ID")
		}
		return seen, nil
	}
	msg := strings.TrimRight(strings.ReplaceAll(c.Message, "\r\n", "\n"), " \n\t")
	last := strings.LastIndex(msg, "\n\n") // trailers are in the last paragraph
	trailer, pos := "", 0
	for line := range strings.SplitSeq(msg, "\n") {
		start := pos
		pos += len(line) + 1
		k, v, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(k, "Change-Id") {
			continue
		}
		v = strings.TrimSpace(v)
		if !validChangeID(v) {
			return "", errors.New("an invalid change ID")
		}
		if seen != "" && seen != v {
			return "", errors.New("several change IDs")
		}
		seen = v
		if last >= 0 && start > last {
			trailer = v
		}
	}
	return trailer, nil
}
