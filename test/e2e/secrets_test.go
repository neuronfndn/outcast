package e2e

import (
	"strings"
	"testing"
)

func TestSecrets(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy").machine("amy"), root.invite("bob").machine("bob")
	r := amy.project("kelp", "public")
	set := func(mode string) { amy.post("/"+r+"/settings/secrets", "secrets", mode).want(t, 200) }
	push := func(args ...string) (string, error) {
		out, err := amy.try("kelp", append([]string{"push", "origin"}, args...)...)
		return strings.ReplaceAll(out, "remote: ", ""), err
	}
	key := "gh" + "p_a8Kd0Qz7Lm3Xp9Wv2Rt5Yb1Nc6Hf4Jg0Us8I"
	head := func(ref string) string { return amy.git("kelp", "ls-remote", "origin", ref) }

	// It warns at first, and shows the place but not the key.
	amy.git("kelp", "switch", "-q", "-c", "one")
	amy.commit("kelp", "conf", "a\ntoken: "+key+"\n", "conf")
	amy.commit("kelp", "conf", "a\n", "take it out again") // still in the history
	out, err := push("one")
	if err != nil || !strings.Contains(out, "A GitHub token in conf, line 2") || strings.Contains(out, key) {
		t.Errorf("%v\n%s", err, out)
	}
	// What is there already is not new.
	amy.git("kelp", "switch", "-q", "-c", "two")
	amy.commit("kelp", "x", "x\n", "x")
	if out, err := push("two"); err != nil || strings.Contains(out, "GitHub token") {
		t.Errorf("%v\n%s", err, out)
	}

	bob.post("/"+r+"/settings/secrets", "secrets", "off").want(t, 403)
	amy.post("/"+r+"/settings/secrets", "secrets", "maybe").want(t, 422)
	set("block")
	amy.commit("kelp", "y", key+"\n", "y")
	before := head("two")
	if out, err := push("two"); err == nil || !strings.Contains(out, "A GitHub token in y, line 1") || !strings.Contains(out, "allow-secrets") || head("two") != before {
		t.Errorf("%v\n%s", err, out)
	}
	if out, err := push("-o", "allow-secrets", "two"); err != nil || strings.Contains(out, "does not know") {
		t.Errorf("%v\n%s", err, out)
	}
	// Not sure enough to stop anyone.
	amy.commit("kelp", "z", `password = "`+`k3lp-F0rest!9"`+"\n", "z")
	if out, err := push("two"); err != nil || !strings.Contains(out, "looks like a password") {
		t.Errorf("%v\n%s", err, out)
	}
	// Through a tag, too.
	amy.commit("kelp", "t", key+"\n", "t")
	amy.git("kelp", "tag", "v1")
	if out, err := push("v1"); err == nil {
		t.Error(out)
	}
	set("off")
	if out, err := push("two", "v1"); err != nil || strings.Contains(out, "key") {
		t.Errorf("%v\n%s", err, out)
	}
	if out, err := push("--delete", "two"); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
