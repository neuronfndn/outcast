package httpd

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neuronfndn/outcast/internal/httpd/ui"
)

func TestStatic(t *testing.T) {
	m := http.NewServeMux()
	m.HandleFunc("GET /-/static/{file...}", serveStatic)
	get := func(path, encoding string) *http.Response {
		r := httptest.NewRequest("GET", "/-/static/"+path, nil)
		r.Header.Set("Accept-Encoding", encoding)
		w := httptest.NewRecorder()
		m.ServeHTTP(w, r)
		return w.Result()
	}
	for path, forever := range map[string]bool{
		"style.css?v=" + ui.AssetVersion: true, "style.css?v=old": false, "style.css": false, "commit-msg": false,
	} {
		res := get(path, "")
		if res.StatusCode != 200 || strings.Contains(res.Header.Get("Cache-Control"), "immutable") != forever {
			t.Errorf("%s: %d %q", path, res.StatusCode, res.Header.Get("Cache-Control"))
		}
	}
	for _, path := range []string{"", "diff", "diff/", "nope", "..%2fstatic.go", "%2e%2e/httpd.go", "diff/..%2f..%2fstatic.go"} {
		if res := get(path, ""); res.StatusCode == 200 {
			t.Errorf("%q was served", path)
		}
	}
	plain, _ := io.ReadAll(get("diff/diff.js", "").Body)
	res := get("diff/diff.js", "gzip")
	z, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(z); string(got) != string(plain) || len(got) == 0 {
		t.Error("compressed file differs")
	}
	if typ := res.Header.Get("Content-Type"); !strings.HasPrefix(typ, "text/javascript") {
		t.Error(typ)
	}
}
