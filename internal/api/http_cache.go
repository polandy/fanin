package api

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/version"
)

// etagBytes is how many bytes of the build hash the static ETag keeps.
const etagBytes = 8

// matchesETag reports whether the If-None-Match header of r names tag (or is "*").
// headerIfNoneMatch is the conditional request header of a cached read.
const headerIfNoneMatch = "If-None-Match"

func matchesETag(r *http.Request, tag string) bool {
	for _, part := range strings.Split(r.Header.Get(headerIfNoneMatch), ",") {
		part = strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if part == tag || part == "*" {
			return true
		}
	}
	return false
}

// writeNotModified answers 304 with the validator and no body.
func writeNotModified(w http.ResponseWriter, tag string) {
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotModified)
}

// buildETag serves next with an ETag of the build: the commit and a hash of the embedded files, so a rebuild
// with changed files never answers 304 to the old ones.
func buildETag(next http.Handler, files fs.FS) http.Handler {
	var once sync.Once
	var tag string
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { tag = staticTag(files) })
		if matchesETag(r, tag) {
			writeNotModified(w, tag)
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// staticTag hashes the commit and the content of every embedded file, in path order.
func staticTag(files fs.FS) string {
	h := sha256.New()
	h.Write([]byte(version.CommitID()))
	_ = fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := files.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		h.Write([]byte(path))
		_, err = io.Copy(h, f)
		return err
	})
	return `"` + hex.EncodeToString(h.Sum(nil)[:etagBytes]) + `"`
}

// gzipJSON compresses the JSON answers for clients that accept gzip; every other type passes through unchanged.
func gzipJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.close()
		next.ServeHTTP(gw, r)
	})
}

// gzipWriter decides at WriteHeader whether the answer is JSON worth compressing.
type gzipWriter struct {
	http.ResponseWriter
	zw      *gzip.Writer
	decided bool
}

func (g *gzipWriter) WriteHeader(status int) {
	if !g.decided {
		g.decided = true
		h := g.Header()
		if strings.HasPrefix(h.Get("Content-Type"), "application/json") && h.Get("Content-Encoding") == "" &&
			status != http.StatusNotModified && status != http.StatusNoContent {
			h.Set("Content-Encoding", "gzip")
			h.Add("Vary", "Accept-Encoding")
			h.Del("Content-Length")
			g.zw = gzip.NewWriter(g.ResponseWriter)
		}
	}
	g.ResponseWriter.WriteHeader(status)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if g.zw != nil {
		return g.zw.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

// Flush forwards to the connection, so event streams keep streaming.
func (g *gzipWriter) Flush() {
	if g.zw != nil {
		_ = g.zw.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection.
func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipWriter) close() {
	if g.zw != nil {
		_ = g.zw.Close()
	}
}
