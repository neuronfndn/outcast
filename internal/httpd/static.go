package httpd

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/neuronfndn/outcast/internal/httpd/ui"
)

//go:embed static
var static embed.FS

// The version in asset addresses changes with any of the files, so browsers
// can keep them for good and still see an upgrade at once.
func init() {
	h := sha256.New()
	fs.WalkDir(static, "static", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := static.ReadFile(p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return err
	})
	ui.AssetVersion = hex.EncodeToString(h.Sum(nil))[:12]
}

var zipped sync.Map // name to compressed contents, filled on first use

func serveStatic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	body, err := static.ReadFile(path.Join("static", path.Clean("/"+name)))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	typ := mime.TypeByExtension(path.Ext(name))
	switch path.Ext(name) {
	case ".js":
		typ = "text/javascript; charset=utf-8"
	case ".css":
		typ = "text/css; charset=utf-8"
	case ".woff2":
		typ = "font/woff2"
	case "", ".txt":
		typ = "text/plain; charset=utf-8"
	}
	h.Set("Content-Type", typ)
	h.Set("Vary", "Accept-Encoding")
	h.Set("Cache-Control", "public, max-age=300")
	// Parts of the diff bundle have a hash in their names. Fonts get a new
	// name when they change.
	if r.URL.Query().Get("v") == ui.AssetVersion || path.Ext(name) == ".woff2" || strings.HasPrefix(name, "diff/") && strings.Contains(name, "-") {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if len(body) > 1024 && path.Ext(name) != ".woff2" && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		z, ok := zipped.Load(name)
		if !ok {
			var b bytes.Buffer
			gz := gzip.NewWriter(&b)
			gz.Write(body)
			gz.Close()
			z, _ = zipped.LoadOrStore(name, b.Bytes())
		}
		h.Set("Content-Encoding", "gzip")
		body = z.([]byte)
	}
	w.Write(body)
}
