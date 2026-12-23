// Package pull implements pull requests and stacks. Their data lives in Git
// objects, as docs/pull-request-storage.md describes; SQLite only indexes it.
package pull

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/gitobj"
)

const (
	refPrefix = "refs/outcast/cobs/"
	kindPull  = "pull"
	kindStack = "stack"
	version   = 1

	maxActions = 10 // in one change, so that names 0 to 9 sort correctly
)

func ref(kind, id string) string { return refPrefix + kind + "/" + id }

// Action is one JSON blob of a change. Which fields are used depends on Type.
type Action struct {
	Type string `json:"type"`

	Number   int64  `json:"number,omitempty"`
	Title    string `json:"title,omitempty"`
	Body     string `json:"body,omitempty"`
	Target   string `json:"target,omitempty"`
	Source   string `json:"source,omitempty"`
	From     string `json:"sourceRepo,omitempty"` // ID of the repo with the source branch, if it is another one
	ChangeID string `json:"changeId,omitempty"`

	Base  string `json:"base,omitempty"`
	Head  string `json:"head,omitempty"`
	Match string `json:"match,omitempty"` // how a revision was found: branch, change-id or restack
	Push  string `json:"push,omitempty"`  // the push that brought it

	Revision string    `json:"revision,omitempty"` // ID of the change with that revision
	Comment  string    `json:"comment,omitempty"`
	ReplyTo  string    `json:"replyTo,omitempty"`
	Location *Location `json:"location,omitempty"`
	Verdict  string    `json:"verdict,omitempty"`

	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
	Method string `json:"method,omitempty"`
	Commit string `json:"commit,omitempty"`

	Users []string `json:"users,omitempty"` // all who are assigned or asked for a review from now on

	Entries []Entry  `json:"entries,omitempty"`
	Dropped []string `json:"dropped,omitempty"`
	Merged  []string `json:"merged,omitempty"`
}

// Location is where a line comment was written. It never changes. Commit is
// the one whose version of the file has the lines: a revision's head for new
// lines, its base for old ones.
type Location struct {
	Commit string `json:"commit"`
	Path   string `json:"path"`
	Side   string `json:"side"` // old or new
	Start  int    `json:"start"`
	End    int    `json:"end"`
}

// Entry is a change in a stack.
type Entry struct {
	ChangeID string `json:"changeId"`
	Pull     string `json:"pull"`
	Commit   string `json:"commit"`
}

// change is one commit of an object's history.
type change struct {
	oid, prev  string
	kind       string
	repo       string
	actor      string
	from       string // the Cast it was made on, if that was another one
	at         time.Time
	actions    []Action
	keep       []string // code commits to keep alive
	size       int
	unreadable bool // written by a newer version
}

type manifest struct {
	Type    string `json:"type"`
	Version int    `json:"version"`
}

// encode returns the objects that make up c and sets its ID.
func (c *change) encode() ([]gitobj.Object, error) {
	if len(c.actions) == 0 || len(c.actions) > maxActions {
		return nil, fmt.Errorf("a change cannot have %d actions", len(c.actions))
	}
	var objs []gitobj.Object
	var entries []gitobj.Entry
	add := func(name string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		o := gitobj.New("blob", b)
		objs, entries = append(objs, o), append(entries, gitobj.Entry{Name: name, OID: o.OID})
		c.size += len(b)
		return nil
	}
	for i, a := range c.actions {
		if err := add(strconv.Itoa(i), a); err != nil {
			return nil, err
		}
	}
	if err := add("manifest", manifest{c.kind, version}); err != nil {
		return nil, err
	}
	tree, err := gitobj.Tree(entries)
	if err != nil {
		return nil, err
	}
	who := gitobj.Ident("Outcast", "outcast@localhost", c.at)
	h := []gitobj.Header{{Key: "tree", Value: tree.OID}}
	parent := map[string]bool{}
	for _, p := range append([]string{c.prev}, c.keep...) {
		if p != "" && !parent[p] {
			parent[p] = true
			h = append(h, gitobj.Header{Key: "parent", Value: p})
		}
	}
	h = append(h, gitobj.Header{Key: "author", Value: who}, gitobj.Header{Key: "committer", Value: who})
	if c.prev != "" {
		h = append(h, gitobj.Header{Key: "outcast-prev", Value: c.prev})
	}
	h = append(h, gitobj.Header{Key: "outcast-actor", Value: c.actor}, gitobj.Header{Key: "outcast-repo", Value: c.repo})
	if c.from != "" {
		h = append(h, gitobj.Header{Key: "outcast-from", Value: c.from})
	}
	commit := gitobj.Commit{Headers: h, Message: c.actions[0].Type + "\n"}.Object()
	c.oid = commit.OID
	return append(objs, tree, commit), nil
}

// decodeHead reads the commit of a change, without its actions.
func decodeHead(o gitobj.Object) (c change, tree string, err error) {
	gc, err := gitobj.ParseCommit(o)
	if err != nil {
		return c, "", err
	}
	c = change{oid: o.OID, prev: gc.Get("outcast-prev"), actor: gc.Get("outcast-actor"), repo: gc.Get("outcast-repo"), from: gc.Get("outcast-from")}
	if c.repo == "" {
		return c, "", fmt.Errorf("%s is not a change", o.OID)
	}
	f := strings.Fields(gc.Get("committer"))
	if len(f) < 2 {
		return c, "", errors.New("change without a time")
	}
	sec, err := strconv.ParseInt(f[len(f)-2], 10, 64)
	c.at = time.Unix(sec, 0)
	return c, gc.Tree(), err
}

// decodeBody reads the files of a change: actions in order, manifest last.
func (c *change) decodeBody(files []gitobj.Object) error {
	if len(files) < 2 {
		return errors.New("change without actions")
	}
	var m manifest
	if err := json.Unmarshal(files[len(files)-1].Data, &m); err != nil {
		return fmt.Errorf("manifest: %w", err)
	}
	c.kind = m.Type
	if m.Version != version {
		c.unreadable = true
		return nil
	}
	for _, f := range files {
		c.size += len(f.Data)
	}
	for _, f := range files[:len(files)-1] {
		var a Action
		if err := json.Unmarshal(f.Data, &a); err != nil {
			return err
		}
		c.actions = append(c.actions, a)
	}
	return nil
}
