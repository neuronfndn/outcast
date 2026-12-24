package secret

import (
	"strings"
	"testing"
)

// Real forms with made-up contents, in pieces so that nothing which looks for
// secrets finds them in this file.
var body = "a8Kd0Qz7Lm3Xp9Wv2Rt5Yb1Nc6Hf4Jg0Us8Ie7Od3Pk2"

func TestFind(t *testing.T) {
	hex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for line, want := range map[string]string{
		"-----BEGIN OPENSSH PRIVATE" + " KEY-----":              "A private key",
		"-----BEGIN PRIVATE" + " KEY-----":                      "A private key",
		"x: gh" + "p_" + body[:36]:                              "A GitHub token",
		"AK" + "IAQ7RZT2XWMN4PLKJD":                             "An AWS key",
		"x sk_" + "live_" + body[:24]:                           "A Stripe key",
		"AI" + "za" + body[:35]:                                 "A Google API key",
		"sk-" + "ant-api03-" + body + body:                      "An Anthropic key",
		"whs" + "ec_" + body + "=":                              "The secret of a webhook",
		"dop" + "_v1_" + hex:                                    "A DigitalOcean token",
		`db: "postgres://kelp:` + `s4ltw4ter@db.internal/kelp"`: "A password in an address",
		`password = "` + `k3lp-F0rest!9"`:                       "What looks like a password or key",
		`"api_key": "` + body[:20] + `"`:                        "What looks like a password or key",
		"-----BEGIN PUBLIC KEY-----":                            "",
		"AKIAIOSFODNN7EXAMPLE":                                  "",
		"ghp_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx":          "",
		`password = "your-password-1"`:                          "",
		`password = os.Getenv("PASSWORD")`:                      "",
		`"password": "Forgot your password?"`:                   "",
		`secret: "${{ secrets.DEPLOY_KEY_2 }}"`:                 "",
		"postgres://user:password@localhost/db":                 "",
		"https://example.com:8080/a@b":                          "",
		"https://$USER:$TOKEN@github.com/x":                     "",
		`passwordLabel = "account_password_field"`:              "",
		strings.Repeat("a", 64):                                 "",
		"sha512-" + body + "== integrity":                       "",
	} {
		if got, _ := find(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestScanner(t *testing.T) {
	key := "gh" + "p_" + body[:36]
	log := "\x01aaa\n\ndiff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -1,2 +3,3 @@ f\n-" + key + "\n-old\n+fine\n+++ b/not-a-path\n+" + key + "\n" +
		"@@ -9 +20 @@\n-a\n+b\n\\ No newline at end of file\n" +
		"\x01bbb\n\ndiff --git a/y b/y\n--- /dev/null\n+++ b/y y\t\n@@ -0,0 +1 @@\n+" + `password = "` + `k3lp-F0rest!9"`
	for _, size := range []int{1, 7, len(log)} { // however it arrives
		s := &Scanner{Max: 1 << 20}
		for i := 0; i < len(log); i += size {
			if _, err := s.Write([]byte(log[i:min(i+size, len(log))])); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
		if len(s.Found) != 2 || s.Found[0] != (Finding{"A GitHub token", "x", 5, "aaa", true}) || s.Found[1] != (Finding{"What looks like a password or key", "y y", 1, "bbb", false}) {
			t.Errorf("%+v", s.Found)
		}
	}
	s := &Scanner{Max: 10}
	if _, err := s.Write([]byte(log)); err == nil || !s.Over {
		t.Error("read more than the limit")
	}
	// A very long line does not fill the memory.
	s = &Scanner{Max: 1 << 30}
	s.Write([]byte("\x01a\n+++ b/x\n@@ -0,0 +1,2 @@\n+"))
	for range 100 {
		s.Write([]byte(strings.Repeat("a", 1<<20)))
	}
	s.Write([]byte("\n+" + key + "\n"))
	if len(s.Found) != 1 || s.Found[0].Line != 2 || cap(s.line) > 4*maxLine {
		t.Errorf("%+v, %d bytes", s.Found, cap(s.line))
	}
}
