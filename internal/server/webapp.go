package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/acceptencoding"
)

// How long browsers and shared caches may keep a file of the web app.
const (
	// The name changes with the content.
	cacheImmutable = "public, max-age=31536000, immutable"
	// The name stays when the content changes, but that is rare and an old
	// copy does no harm.
	cacheFonts = "public, max-age=86400, stale-while-revalidate=604800"
	// Ask every time; the ETag makes that cheap.
	cacheRevalidate = "no-cache"
)

// hashedAsset matches what web/build.ts names after its content.
var hashedAsset = regexp.MustCompile(`^assets/.+-[0-9a-z]{8}\.[0-9a-z]+$`)

// encodings are the precompressed variants web/build.ts writes next to a
// file, best first.
var encodings = []struct{ name, ext string }{{"br", ".br"}, {"gzip", ".gz"}}

// webFile is one file of the web app.
type webFile struct {
	contentType  string
	cacheControl string
	etag         string // without quotes
	size         int64
	// variants maps a content coding to its size, for those that exist.
	variants map[string]int64
}

// webApp serves the built single-page app from site, whose files must not
// change: they are indexed once.
type webApp struct {
	site  fs.FS
	files map[string]webFile
}

func newWebApp(site fs.FS) *webApp {
	a := &webApp{site: site, files: map[string]webFile{}}
	if site == nil {
		return a
	}
	sizes := map[string]int64{}
	_ = fs.WalkDir(site, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil //nolint:nilerr // an unreadable file is not served
		}
		if info, err := d.Info(); err == nil {
			sizes[name] = info.Size()
		}
		return nil
	})
	for name, size := range sizes {
		if isVariant(name, sizes) {
			continue
		}
		data, err := fs.ReadFile(site, name)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		f := webFile{
			contentType: contentType(name, data), cacheControl: cacheRevalidate,
			etag: hex.EncodeToString(sum[:12]), size: size, variants: map[string]int64{},
		}
		switch {
		case hashedAsset.MatchString(name):
			f.cacheControl = cacheImmutable
		case strings.HasPrefix(name, "fonts/"):
			f.cacheControl = cacheFonts
		}
		for _, e := range encodings {
			if n, ok := sizes[name+e.ext]; ok {
				f.variants[e.name] = n
			}
		}
		a.files[name] = f
	}
	return a
}

// isVariant reports whether name is the compressed form of another file.
func isVariant(name string, sizes map[string]int64) bool {
	for _, e := range encodings {
		if base, ok := strings.CutSuffix(name, e.ext); ok {
			if _, ok := sizes[base]; ok {
				return true
			}
		}
	}
	return false
}

func contentType(name string, data []byte) string {
	ext := path.Ext(name)
	if ext == ".webmanifest" { // not in every system's MIME table
		return "application/manifest+json"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return http.DetectContentType(data)
}

// ServeHTTP serves static files and falls back to index.html for client-side routes.
func (a *webApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if _, ok := a.files[name]; !ok {
		if path.Ext(name) != "" {
			// After an upgrade a tab may ask for a file of the previous
			// release. Nobody may remember that it was missing: a rollback
			// brings it back.
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
			return
		}
		name = "index.html"
	}
	f, ok := a.files[name]
	if !ok {
		http.Error(w, "web app not built: run `make web`", http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	file, size, etag := name, f.size, f.etag
	if len(f.variants) > 0 {
		h.Add("Vary", "Accept-Encoding")
		// Several ranges make a multipart answer, which has no coding of its own.
		if !strings.Contains(r.Header.Get("Range"), ",") {
			if enc, ext := f.pick(r.Header.Values("Accept-Encoding")); enc != "" {
				h.Set("Content-Encoding", enc)
				file, size, etag = name+ext, f.variants[enc], etag+"-"+enc
			}
		}
	}
	content, closeFile, err := a.open(file)
	if err != nil {
		h.Del("Content-Encoding")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer closeFile()
	h.Set("Content-Type", f.contentType)
	h.Set("Cache-Control", f.cacheControl)
	h.Set("ETag", `"`+etag+`"`)
	// ServeContent leaves the length out when there is a content coding, but a
	// client needs it to notice a download that was cut off.
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	http.ServeContent(w, r, name, time.Time{}, content)
}

// open returns a file for ServeContent. Embedded files can seek, so nothing
// is copied; others are read into memory.
func (a *webApp) open(name string) (io.ReadSeeker, func(), error) {
	file, err := a.site.Open(name)
	if err != nil {
		return nil, nil, err
	}
	if s, ok := file.(io.ReadSeeker); ok {
		return s, func() { _ = file.Close() }, nil
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	return bytes.NewReader(data), func() {}, err
}

// pick chooses the coding for a client, and the extension of its file.
// Empty means uncompressed.
func (f webFile) pick(accept []string) (name, ext string) {
	var offers []string
	for _, e := range encodings {
		if _, ok := f.variants[e.name]; ok {
			offers = append(offers, e.name)
		}
	}
	name = acceptencoding.Pick(accept, offers...)
	for _, e := range encodings {
		if e.name == name {
			ext = e.ext
		}
	}
	return name, ext
}
