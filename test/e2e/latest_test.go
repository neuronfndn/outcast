package e2e

import (
	"regexp"
	"strings"
	"testing"
)

var latestRE = regexp.MustCompile(`(?s)<div class="latest">(.*?)</div>`)

func TestLatestCommit(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	r := amy.project("kelp", "private")
	amy.post("/"+r+"/settings/collaborators", "username", "bob", "access", "write").want(t, 200)
	bob.git("", "clone", "-q", c.sshURL(r), "kelp")

	latest := func() string {
		m := latestRE.FindStringSubmatch(amy.get("/"+r).want(t, 200).body)
		if m == nil {
			t.Fatal("no latest commit")
		}
		return m[1]
	}
	shows := func(who, subject string) {
		t.Helper()
		amy.eventually("the latest commit to be "+subject+" by "+who, func() bool {
			s := latest()
			return strings.Contains(s, `href="/`+who+`"`) && strings.Contains(s, subject+"</a>")
		})
	}
	unknown := func(name, subject string) {
		t.Helper()
		amy.eventually("the latest commit to be "+subject, func() bool { return strings.Contains(latest(), subject+"</a>") })
		if s := latest(); !strings.Contains(s, name+"</span>") || strings.Contains(s, `class="latest-by" href`) {
			t.Errorf("shows an account for %s: %s", name, s)
		}
	}

	amy.commit("kelp", "a.txt", "a\n", "Add <a> file\n\nMore.")
	amy.git("kelp", "push", "-q", "origin", "main")
	shows("amy", "Add &lt;a&gt; file")
	amy.get("/"+r+"/tree/main/a.txt").want(t, 200, `class="latest"`)

	// Another branch has its own.
	amy.git("kelp", "switch", "-q", "-c", "topic")
	amy.commit("kelp", "b.txt", "b\n", "Add b")
	amy.git("kelp", "push", "-q", "origin", "topic")
	amy.get("/"+r+"/tree/topic").want(t, 200, "Add b</a>")
	shows("amy", "Add &lt;a&gt; file")

	// Bob cannot pass as Amy by putting Amy's name and address on a commit.
	bob.git("kelp", "pull", "-q")
	name, mail := amy.git("kelp", "log", "-1", "--format=%an"), amy.git("kelp", "log", "-1", "--format=%ae")
	bob.write("kelp", "c.txt", "c\n")
	bob.git("kelp", "add", "-A")
	bob.git("kelp", "-c", "user.name=<i>"+name, "-c", "user.email="+mail, "commit", "-q", "-m", "Posing")
	bob.git("kelp", "push", "-q", "origin", "main")
	shows("bob", "Posing")

	// Work of somebody else that Bob pushes has only a name.
	bob.write("kelp", "d.txt", "d\n")
	bob.git("kelp", "add", "-A")
	bob.git("kelp", "commit", "-q", "--author", "Cleo & co <"+mail+">", "-m", "Merge push request #1 from topic")
	bob.git("kelp", "push", "-q", "origin", "main")
	unknown("Cleo &amp; co", "Merge push request #1 from topic")

	amy.post("/"+r+"/pulls", "source", "topic", "target", "main", "title", "Add b").want(t, 200, "#1 Add b")
	unknown("Cleo &amp; co", "Merge push request #1 from topic")
	bob.merge(r, 1, "merge").want(t, 200)
	shows("bob", "Merge push request #1 from topic")

	amy.git("kelp", "switch", "-q", "-c", "more", "main")
	amy.commit("kelp", "e.txt", "e\n", "Add e")
	amy.commit("kelp", "f.txt", "f\n", "Add f")
	amy.git("kelp", "push", "-q", "origin", "more")
	amy.post("/"+r+"/pulls", "source", "more", "target", "main", "title", "Add both").want(t, 200)
	bob.merge(r, 2, "squash").want(t, 200)
	shows("amy", "(#2)")
}
