package e2e

import (
	"bytes"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Nobody may use a Cast to fill the inbox of someone else.
func TestMailLimits(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy"), root.invite("bob")
	for i := range 3 {
		if p := amy.post("/-/settings/emails", "email", "victim@example.com"); strings.Contains(p.body, "Too many emails") {
			t.Fatalf("try %d was refused", i)
		}
	}
	amy.post("/-/settings/emails", "email", "victim@example.com").want(t, 422, "Too many emails")
	bob.post("/-/settings/emails", "email", " Victim@Example.com ").want(t, 422, "Too many emails")

	// Another address each time does not help either.
	refused := false
	for i := range 12 {
		p := bob.post("/-/settings/emails", "email", fmt.Sprintf("someone%d@example.com", i))
		refused = refused || strings.Contains(p.body, "Too many emails")
	}
	if !refused {
		t.Error("one person could write to any number of addresses")
	}
}

func TestFormLimits(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	amy.post("/-/repos", "name", "x", "visibility", "private", "description", strings.Repeat("x", 300<<10)).want(t, 422, "too much text")
	amy.get("/amy/x").want(t, 404)
	amy.upload(bytes.Repeat([]byte("x"), 11<<20)).want(t, 422, "A picture can be up to")

	busy := false
	for range 80 {
		busy = busy || amy.post("/-/settings/profile", "location", "Kelp Bay").status == 429
	}
	if !busy {
		t.Error("80 forms in a row were all taken")
	}
	root.post("/-/settings/profile", "location", "Kelp Bay").want(t, 200) // others go on
}

// A form that is cut off must not count as one with empty fields.
func TestCutOffForm(t *testing.T) {
	c := startCast(t, nil)
	amy := c.admin().invite("amy")
	amy.post("/-/settings/profile", "location", "Kelp Bay").want(t, 200)
	u, _ := url.Parse(c.url)
	cookies := ""
	for _, k := range amy.http.Jar.Cookies(u) {
		cookies += k.Name + "=" + k.Value + "; "
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /-/settings/profile HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 1000\r\n\r\nlocation=", u.Host, c.url, cookies)
	conn.(*net.TCPConn).CloseWrite()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	b := make([]byte, 64)
	n, _ := conn.Read(b)
	if got := string(b[:n]); strings.Contains(got, " 303 ") {
		t.Errorf("the server took it: %s", got)
	}
	amy.get("/amy").want(t, 200, "Kelp Bay")
}
