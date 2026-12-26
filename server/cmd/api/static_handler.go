package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
)

// Missing embedded assets must 404; an index.html fallback breaks module MIME checks.
func embeddedPathLooksLikeStaticAsset(relPath string) bool {
	ext := strings.ToLower(filepath.Ext(relPath))
	switch ext {
	case ".js", ".mjs", ".cjs", ".css", ".map",
		".woff", ".woff2", ".ttf", ".otf", ".eot",
		".ico", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif",
		".webmanifest", ".json":
		return true
	default:
		return false
	}
}

func (app *Application) ServeStaticFiles(w http.ResponseWriter, r *http.Request) {
	requestedPath := chi.URLParam(r, "*")

	if strings.Contains(requestedPath, "..") {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	staticDir := app.CurrentSettings().StaticDir
	fullPath := filepath.Join(staticDir, requestedPath)

	if !strings.HasPrefix(fullPath, filepath.Clean(staticDir)) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		// ENOTDIR (a path through a file) is as missing as ENOENT.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			http.Error(w, "Not Found", http.StatusNotFound)
		} else {
			app.Logger.Error("failed to stat static file", "error", err, "path", fullPath)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
		return
	}

	if info.IsDir() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	file, err := os.Open(fullPath)
	if err != nil {
		app.Logger.Error("failed to open static file", "error", err, "path", fullPath)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	ext := filepath.Ext(fullPath)
	contentType := mime.TypeByExtension(ext)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	// A file's URL changes whenever its bytes do, so it never needs revalidating.
	// Private: the route needs a session or device token.
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	removeVaryToken(w.Header(), "Cookie")

	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}

// The route stays inside the session middleware, which adds Vary: Cookie, but
// the bytes are the same for every reader and a cookie-keyed cache dropped every
// image at each sign-in.
func removeVaryToken(header http.Header, token string) {
	var kept []string
	for _, value := range header.Values("Vary") {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" && !strings.EqualFold(part, token) {
				kept = append(kept, part)
			}
		}
	}
	header.Del("Vary")
	if len(kept) > 0 {
		header.Set("Vary", strings.Join(kept, ", "))
	}
}

// One embedded SPA file read and fingerprinted once. gzipped is nil when it would
// not save enough to be worth a second representation; brotli is the .br file
// the web build wrote beside it, nil without one.
type frontendAsset struct {
	content     []byte
	contentType string
	etag        string
	gzipped     []byte
	gzipETag    string
	brotli      []byte
	brotliETag  string
}

const brotliSuffix = ".br"

// webdist is ~4 MB, cheap to hold in memory.
func loadFrontendAssets(fsys fs.FS) map[string]*frontendAsset {
	assets := make(map[string]*frontendAsset)

	// A missing webdist degrades to the same "frontend not found" responses.
	_ = fs.WalkDir(fsys, "webdist", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if strings.HasSuffix(path, brotliSuffix) {
			return nil
		}

		content, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}

		contentType := frontendContentType(path)

		sum := sha256.Sum256(content)
		fingerprint := hex.EncodeToString(sum[:16])
		asset := &frontendAsset{
			content:     content,
			contentType: contentType,
			etag:        `"` + fingerprint + `"`,
		}

		compressible := frontendAssetCompresses(path)
		if compressible {
			gzipped, err := gzipFrontendAsset(content)
			if err != nil {
				return err
			}
			worthIt := len(gzipped) < len(content)*9/10
			if worthIt {
				asset.gzipped = gzipped
				asset.gzipETag = `"` + fingerprint + `-gzip"`
			}

			brotli, err := fs.ReadFile(fsys, path+brotliSuffix)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if len(brotli) > 0 {
				asset.brotli = brotli
				asset.brotliETag = `"` + fingerprint + `-br"`
			}
		}

		assets[path] = asset
		return nil
	})
	return assets
}

func frontendAssetCompresses(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs", ".cjs", ".css", ".map", ".html", ".svg", ".json", ".webmanifest", ".txt", ".ico":
		return true
	default:
		return false
	}
}

func gzipFrontendAsset(content []byte) ([]byte, error) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err := writer.Write(content)
	if err != nil {
		return nil, err
	}
	err = writer.Close()
	if err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func acceptsEncoding(r *http.Request, encoding string) bool {
	for _, header := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(header, ",") {
			coding, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), encoding) {
				continue
			}

			for param := range strings.SplitSeq(params, ";") {
				name, quality, _ := strings.Cut(param, "=")
				if !strings.EqualFold(strings.TrimSpace(name), "q") {
					continue
				}
				weight, err := strconv.ParseFloat(strings.TrimSpace(quality), 64)
				return err == nil && weight > 0
			}
			return true
		}
	}
	return false
}

// The web manifest is pinned: Go's table and the host's mime.types may lack
// it, and nosniff rejects the octet-stream fallback.
func frontendContentType(path string) string {
	ext := filepath.Ext(path)
	if strings.EqualFold(ext, ".webmanifest") {
		return "application/manifest+json"
	}

	if contentType := mime.TypeByExtension(ext); contentType != "" {
		return contentType
	}
	return "application/octet-stream"
}

func (app *Application) frontendAssetFor(fsPath string) (*frontendAsset, bool) {
	app.frontendAssetsOnce.Do(func() {
		app.frontendAssets = loadFrontendAssets(app.FrontendAssets)
	})

	asset, ok := app.frontendAssets[fsPath]
	return asset, ok
}

// Only Vite's content-hashed assets/ output is immutable; HTML is never stored
// so deploys are picked up.
func frontendCacheControl(fsPath string) string {
	switch {
	case strings.HasSuffix(fsPath, ".html"):
		return "no-cache, no-store, must-revalidate"
	case strings.HasPrefix(fsPath, "webdist/assets/"):
		// immutable spares the revalidation Firefox and Safari send on reload.
		return "public, max-age=31536000, immutable"
	default:
		return "no-cache"
	}
}

func serveFrontendAsset(w http.ResponseWriter, r *http.Request, asset *frontendAsset, fsPath string) {
	w.Header().Set("Cache-Control", frontendCacheControl(fsPath))
	w.Header().Set("Content-Type", asset.contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Private server: keep every page and asset out of search indexes.
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	content := asset.content
	etag := asset.etag
	if asset.gzipped != nil || asset.brotli != nil {
		// Every encoding lives at one URL, so a cache has to key on the header.
		w.Header().Add("Vary", "Accept-Encoding")
		encoding := ""
		switch {
		// Browsers offer it only over HTTPS and on localhost.
		case asset.brotli != nil && acceptsEncoding(r, "br"):
			encoding, content, etag = "br", asset.brotli, asset.brotliETag
		case asset.gzipped != nil && acceptsEncoding(r, "gzip"):
			encoding, content, etag = "gzip", asset.gzipped, asset.gzipETag
		}
		if encoding != "" {
			w.Header().Set("Content-Encoding", encoding)
			// ServeContent leaves Content-Length unset once Content-Encoding is set.
			w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		}
	}
	w.Header().Set("ETag", etag)

	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
}

func (app *Application) ServeFrontend(w http.ResponseWriter, r *http.Request) {
	viteURL := viteDevServerURL()
	if viteURL != "" {
		target := viteURL + r.URL.Path
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}

	requestedPath := chi.URLParam(r, "*")
	if requestedPath == "" {
		requestedPath = strings.TrimPrefix(r.URL.Path, "/")
	}
	if requestedPath == "" {
		requestedPath = "index.html"
	}

	if strings.Contains(requestedPath, "..") {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	requestedPath = filepath.Clean(requestedPath)

	fsPath := filepath.Join("webdist", requestedPath)
	fsPath = filepath.ToSlash(fsPath)

	if asset, ok := app.frontendAssetFor(fsPath); ok {
		serveFrontendAsset(w, r, asset, fsPath)
		return
	}

	if asset, ok := app.frontendAssetFor(fsPath + "/index.html"); ok {
		serveFrontendAsset(w, r, asset, fsPath+"/index.html")
		return
	}

	if embeddedPathLooksLikeStaticAsset(requestedPath) {
		app.Logger.Warn(
			"embedded frontend asset missing; rebuild web, copy to cmd/api/webdist, then rebuild the binary",
			"path", fsPath,
		)
		http.Error(
			w,
			"Not Found: embedded static asset missing. From the repo: run make build from server/ to embed the web app.",
			http.StatusNotFound,
		)
		return
	}

	asset, ok := app.frontendAssetFor("webdist/index.html")
	if !ok {
		app.Logger.Error("failed to find index.html in embedded filesystem")
		http.Error(w, "Frontend not found. Please build the web application and rebuild the binary.", http.StatusNotFound)
		return
	}

	serveFrontendAsset(w, r, asset, "webdist/index.html")
}
