package e2e

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Following someone on the same Cast shows their public work, and only to those
// who follow.
func TestFollow(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy, bob := root.invite("amy"), root.invite("bob").machine("bob")
	bob.project("kelp", "public")
	bob.newRepo("hidden", "private")
	lacks(t, "home", amy.get("/"), "bob/kelp")
	amy.post("/-/follow/bob", "on", "1").want(t, 200)
	amy.get("/bob").want(t, 200, "Following")
	lacks(t, "home", amy.get("/").want(t, 200, "bob/kelp"), "bob/hidden")
	lacks(t, "the profile for others", root.get("/bob").want(t, 200, "Follow"), "Following")
	lacks(t, "the profile for bob", bob.get("/bob"), "amy")
	amy.get("/-/following").want(t, 200, `href="/bob"`)
	amy.post("/-/follow/amy", "on", "1").want(t, 422)
	amy.post("/-/follow/nobody", "on", "1").want(t, 404)
	amy.post("/-/follow/bob").want(t, 200)
	lacks(t, "home", amy.get("/"), "bob/kelp")
}

// Amy and Bob are on a, Sam and Tim on b.
func TestFollowAndVouchElsewhere(t *testing.T) {
	a, b := startCast(t, nearby), startCast(t, nearby)
	rootA, rootB := a.admin(), b.admin()
	rootA.federate("any")
	rootB.federate("any")
	amy, bob := rootA.invite("amy"), rootA.invite("bob")
	sam, tim := rootB.invite("sam").machine("sam"), rootB.invite("tim").machine("tim")
	sam.project("kelp", "public")
	sam.project("secretkelp", "private")
	tim.newRepo("hiding", "private")
	sam.git("kelp", "tag", "v1")
	sam.git("kelp", "push", "-q", "origin", "v1")
	sam.post("/sam/kelp/release/new", "publish", "1", "tag", "v1", "title", "High tide").want(t, 200)
	sams := "/sam@" + b.host()

	// People, and nobody there learns of it.
	amy.post("/-/follow"+sams, "on", "1").want(t, 200)
	amy.get(sams).want(t, 200, "Following", "Vouch")
	a.eventually("news", func() bool { return strings.Contains(amy.get("/").body, "High tide") })
	lacks(t, "home", amy.get("/").want(t, 200, `href="`+sams+`/kelp"`, `href="`+sams+`/kelp/releases/v1"`), "secretkelp")
	lacks(t, "the home of others", bob.get("/"), "High tide")
	lacks(t, "the news", b.browser().get("/-/api/v1/news?about=sam&about=sam/secretkelp&about=tim&about=tim/hiding").want(t, 200, "sam/kelp"), "secretkelp", "hiding", "tim")
	amy.post("/-/follow"+sams).want(t, 200)
	lacks(t, "home", amy.get("/"), "High tide")

	// Repos.
	bob.post(sams+"/kelp/follow", "on", "1").want(t, 200, "Following")
	a.eventually("news", func() bool { return strings.Contains(bob.get("/").body, "High tide") })
	bob.get("/-/following").want(t, 200, `href="`+sams+`/kelp"`)
	bob.post(sams+"/secretkelp/follow", "on", "1").want(t, 404)
	bob.post(sams+"/kelp/follow").want(t, 200)
	lacks(t, "the list", bob.get("/-/following"), "kelp")

	// Vouches show on both, and count on neither.
	amy.post("/-/vouch"+sams, "on", "1").want(t, 200, "Vouched for by 1 person", `href="/amy"`)
	amys := "amy@" + a.host()
	vouched := func() bool { return strings.Contains(tim.get("/sam?tab=vouches").body, amys) }
	b.eventually("vouch", vouched)
	tim.get("/sam?tab=vouches").want(t, 200, "From other Casts", "Nobody vouches for sam yet")
	lacks(t, "the profile for visitors", b.browser().get("/sam?tab=vouches"), "amy@")
	bob.get(sams+"?tab=vouches").want(t, 200, `href="/amy"`)
	amy.post("/-/vouch/tim@"+b.host(), "on", "1").want(t, 404) // nobody outside knows Tim
	if n := b.row("SELECT COUNT(*) FROM guest_vouches"); n != "1" {
		t.Errorf("%s vouches arrived", n)
	}

	// Sam decides what shows on their own profile.
	tim.post("/-/guest-vouch/sam", "by", amys, "hide", "1").want(t, 404)
	sam.post("/-/guest-vouch/sam", "by", amys, "hide", "1").want(t, 200, "Only you see this")
	if vouched() {
		t.Error("a hidden vouch shows")
	}
	sam.post("/-/guest-vouch/sam", "by", amys, "hide", "0").want(t, 200)

	// Blocking hides them until it ends.
	rootB.post("/-/admin/casts/add", "host", a.host(), "state", "blocked").want(t, 200)
	if vouched() {
		t.Error("a vouch from a blocked Cast shows")
	}
	bob.post("/-/vouch"+sams, "on", "1").want(t, 200)
	a.eventually("refusal", func() bool {
		return a.row("SELECT refused FROM cast_vouches v JOIN users u ON u.id = v.user_id WHERE u.username = 'bob'") == "1"
	})
	bob.get(sams+"?tab=vouches").want(t, 200, "did not accept it")
	rootB.post("/-/admin/casts/forget", "host", a.host()).want(t, 200)
	if !vouched() {
		t.Error("the vouch did not come back")
	}

	// It is taken back when the account goes, too.
	id := a.row("SELECT id FROM users WHERE username = 'amy'")
	rootA.post("/-/admin/users/"+id+"/delete", "confirm", "amy").want(t, 200)
	if n := a.row("SELECT COUNT(*) FROM cast_vouches WHERE valid = 1 AND user_id = '" + id + "'"); n != "0" {
		t.Error("a deleted account still vouches")
	}
	bob.post("/-/vouch"+sams, "on", "0").want(t, 200) // it goes out now instead of within a minute
	b.eventually("the end of the vouch", func() bool { return !vouched() })
}

// Only a Cast itself can speak for its people, and nothing old counts.
func TestNotes(t *testing.T) {
	c := startCast(t, nearby)
	root := c.admin()
	root.machine("root").project("kelp", "public")
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	var shown atomic.Value
	shown.Store([]byte(pub))
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/-/outport/key" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"key": shown.Load()})
	}))
	defer srv.Close()
	from := strings.TrimPrefix(srv.URL, "http://")
	now := time.Now().Unix()
	type m = map[string]any
	send := func(key ed25519.PrivateKey, change m) int {
		t.Helper()
		n := m{"type": "vouch", "from": from, "to": c.host(), "sent": now, "by": "eve", "for": "root", "on": true, "changed": now}
		for k, v := range change {
			n[k] = v
		}
		b, _ := json.Marshal(n)
		req, _ := http.NewRequest("POST", c.url+"/-/api/v1/notes", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Outcast-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte("outcast note 1\n"), b...))))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	want := func(what string, got, status int, rows string) {
		t.Helper()
		if n := c.row("SELECT COUNT(*) FROM guest_vouches WHERE valid = 1"); got != status || n != rows {
			t.Errorf("%s: %d with %s vouches, want %d with %s", what, got, n, status, rows)
		}
	}
	want("while it is off", send(key, nil), 404, "0")
	if asked.Load() != 0 {
		t.Error("it asked for a key while it is off")
	}
	root.federate("any")
	want("wrong key", send(other, nil), 422, "0")
	want("for another Cast", send(key, m{"to": "b.example"}), 422, "0")
	want("too old", send(key, m{"sent": now - 3600}), 422, "0")
	want("from the future", send(key, m{"sent": now + 3600}), 422, "0")
	want("in the name of this Cast", send(key, m{"from": c.host()}), 422, "0")
	want("from a private address", send(key, m{"from": "10.0.0.1"}), 422, "0")
	want("bad name", send(key, m{"by": "../eve"}), 422, "0")
	want("unknown person", send(key, m{"for": "nobody"}), 404, "0")
	want("unknown kind", send(key, m{"type": "delete"}), 422, "0")
	want("end of nothing", send(key, m{"on": false}), 200, "0")
	if n := c.row("SELECT COUNT(*) FROM guest_vouches"); n != "0" {
		t.Errorf("%s vouches kept that never were", n)
	}
	want("good", send(key, nil), 200, "1")
	want("again", send(key, nil), 200, "1")
	want("taken back", send(key, m{"on": false, "changed": now + 1}), 200, "0")
	want("replayed", send(key, nil), 200, "0")
	want("vouched again", send(key, m{"changed": now + 2}), 200, "1")

	// A new key needs an admin.
	shown.Store([]byte(other.Public().(ed25519.PublicKey)))
	want("new key", send(other, m{"by": "mallory"}), 422, "1")
	want("old key", send(key, m{"by": "kim"}), 200, "2")
	root.get("/-/admin/casts").want(t, 200, "New keys", from)
	root.post("/-/admin/casts/key", "host", from).want(t, 200)
	want("accepted key", send(other, m{"by": "mallory"}), 200, "3")
	want("old key after that", send(key, m{"by": "lou"}), 422, "3")
	for i := range 3 {
		send(other, m{"by": fmt.Sprint("p", i)})
	}
	want("many", 200, 200, "6")
	c.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION SELECT i + 1 FROM n WHERE i < 194)
		INSERT INTO guest_vouches SELECT (SELECT id FROM users WHERE username = 'root'), ?, 'x' || i, 1, 1, 1, 0 FROM n`, from)
	want("one too many", send(other, m{"by": "ned"}), 422, "200")
	want("one of them again", send(other, m{"by": "x7"}), 200, "200")
	c.exec("DELETE FROM guest_vouches WHERE by_name LIKE 'x%'")
	root.federate("listed")
	want("not listed", send(other, m{"by": "ned"}), 403, "6")
	lacks(t, "the profile", root.get("/root?tab=vouches"), "eve@")
}
