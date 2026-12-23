// Package starter makes the first files of a new repo.
package starter

import (
	"embed"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neuronfndn/outcast/internal/fail"
	"github.com/neuronfndn/outcast/internal/gitobj"
)

//go:embed licenses ignore
var files embed.FS

// Choice is a file that someone can pick for a new repo.
type Choice struct{ ID, Name string }

// Licenses go from few conditions to many.
var Licenses = []Choice{
	{"mit", "MIT: do almost anything, keep the notice"},
	{"apache-2.0", "Apache 2.0: like MIT, with patent rights"},
	{"bsd-3-clause", "BSD 3-Clause: like MIT, without using your name"},
	{"mpl-2.0", "MPL 2.0: share changes to these files"},
	{"gpl-3.0", "GPL 3.0: share the source of what is built on it"},
	{"agpl-3.0", "AGPL 3.0: like GPL, for servers too"},
	{"unlicense", "Unlicense: give up all rights"},
}

// Ignores are lists of files that Git should leave out.
var Ignores = []Choice{
	{"c", "C and C++"},
	{"csharp", "C#"},
	{"go", "Go"},
	{"java", "Java and Kotlin"},
	{"node", "Node and TypeScript"},
	{"php", "PHP"},
	{"python", "Python"},
	{"ruby", "Ruby"},
	{"rust", "Rust"},
	{"swift", "Swift"},
}

// Options are what a new repo starts with. Empty ones leave their file out.
type Options struct {
	README  bool
	Ignore  string // an ID from Ignores
	License string // an ID from Licenses
}

func (o Options) Empty() bool { return o == Options{} }

// Check refuses anything that is not one of the choices.
func (o Options) Check() error {
	known := func(list []Choice, id string) bool {
		return id == "" || slices.ContainsFunc(list, func(c Choice) bool { return c.ID == id })
	}
	if !known(Ignores, o.Ignore) || !known(Licenses, o.License) {
		return fail.Invalid("Choose a .gitignore and a license from the lists.")
	}
	return nil
}

// Commit makes the objects of a first commit and returns its ID. ident is who
// makes it, and holder who the license names.
func (o Options) Commit(name, about, holder, ident string, now time.Time) (string, []gitobj.Object, error) {
	if err := o.Check(); err != nil {
		return "", nil, err
	}
	var objs []gitobj.Object
	var entries []gitobj.Entry // sorted by name, as Git wants them
	add := func(name, text string) {
		b := gitobj.New("blob", []byte(text))
		objs = append(objs, b)
		entries = append(entries, gitobj.Entry{Name: name, OID: b.OID, Mode: "100644"})
	}
	if o.Ignore != "" {
		b, err := files.ReadFile("ignore/" + o.Ignore)
		if err != nil {
			return "", nil, err
		}
		add(".gitignore", string(b))
	}
	if o.License != "" {
		b, err := files.ReadFile("licenses/" + o.License)
		if err != nil {
			return "", nil, err
		}
		add("LICENSE", strings.NewReplacer("{year}", strconv.Itoa(now.Year()), "{name}", holder).Replace(string(b)))
	}
	if o.README {
		text := "# " + name + "\n"
		if about != "" {
			text += "\n" + about + "\n"
		}
		add("README.md", text)
	}
	tree, err := gitobj.Tree(entries)
	if err != nil {
		return "", nil, err
	}
	c := gitobj.Commit{
		Headers: []gitobj.Header{{Key: "tree", Value: tree.OID}, {Key: "author", Value: ident}, {Key: "committer", Value: ident}},
		Message: "First commit\n",
	}.Object()
	return c.OID, append(objs, tree, c), nil
}
