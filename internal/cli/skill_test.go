package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSkill(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, home)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("OUTCAST_CONFIG_DIR", filepath.Join(home, "outcast"))
	t.Setenv("OUTCAST_KEYCHAIN", "off")
	oc := func(want int, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if got := Main(t.Context(), args, strings.NewReader(""), &out, &out); got != want {
			t.Fatalf("%v: exit %d\n%s", args, got, &out)
		}
		return out.String()
	}
	claude, agents := filepath.Join(home, ".claude/skills/outcast/SKILL.md"), filepath.Join(home, ".agents/skills/outcast/SKILL.md")
	is := func(file, want string) {
		t.Helper()
		if b, _ := os.ReadFile(file); string(b) != want {
			t.Errorf("%s has %d bytes, want %d", file, len(b), len(want))
		}
	}
	write := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text := string(skill)
	if oc(0, "skill", "show") != text {
		t.Error("shows something else")
	}
	oc(0, "status")
	is(claude, "") // nothing comes without being asked for
	oc(0, "skill", "install")
	is(claude, text)
	is(agents, text)

	// An old one of ours is renewed; one from someone else stays.
	write(claude, "old\n"+string(skillMark))
	write(agents, "mine")
	oc(0, "status")
	is(claude, text)
	is(agents, "mine")
	oc(1, "skill", "install")
	oc(1, "skill", "remove")
	is(claude, "")
	is(agents, "mine")
	oc(1, "skill", "nope")
}

// The skill must not teach options that do not exist.
func TestSkillText(t *testing.T) {
	s := string(skill)
	if !strings.HasPrefix(s, "---\nname: outcast\ndescription: ") || !bytes.Contains(skill, skillMark) {
		t.Error("the start is wrong")
	}
	about, _, _ := strings.Cut(strings.SplitN(s, "description: ", 2)[1], "\n")
	if len(about) > 1024 || strings.Contains(about, ": ") {
		t.Errorf("the description is not plain YAML, or has more than 1024 characters: %d", len(about))
	}
	var help bytes.Buffer
	Main(t.Context(), []string{"push", "-h"}, strings.NewReader(""), io.Discard, &help)
	for _, m := range regexp.MustCompile(`outcast push[^\n`+"`"+`]*`).FindAllString(s, -1) {
		m, _, _ = strings.Cut(m, " -- ")
		for _, o := range regexp.MustCompile(` --(\w+)`).FindAllStringSubmatch(m, -1) {
			if !strings.Contains(help.String(), "  -"+o[1]) {
				t.Errorf("push has no option %s", o[1])
			}
		}
	}
	for _, m := range regexp.MustCompile(`outcast (\w+)`).FindAllStringSubmatch(s, -1) {
		if !strings.Contains(usage, "\n  "+m[1]+" ") && m[1] != "program" && m[1] != "is" {
			t.Errorf("there is no command %s", m[1])
		}
	}
}
