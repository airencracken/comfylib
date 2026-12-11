// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Static serves a finite, immutable tree of public files, such as Assets()
// or an app's embedded static directory. Mount under a GET route with
// http.StripPrefix. It keeps requested files and their gzip variants in
// memory for the life of the handler. Never pass a mutable or private tree.
func Static(files fs.FS) http.Handler {
	var cache sync.Map
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if !fs.ValidPath(name) || name == "." {
			http.NotFound(w, r)
			return
		}
		load, ok := cache.Load(name)
		if !ok {
			// Never allocate cache entries for arbitrary missing paths.
			info, err := fs.Stat(files, name)
			if err != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			load, _ = cache.LoadOrStore(name, sync.OnceValue(func() *staticFile {
				return prepareFile(files, name)
			}))
		}
		file := load.(func() *staticFile)()
		if file == nil {
			http.NotFound(w, r)
			return
		}
		file.serve(w, r, name)
	})
}

type representation struct {
	data []byte
	tag  string
}

func variant(data []byte) representation {
	return representation{data, fmt.Sprintf(`"%x"`, sha256.Sum256(data))}
}

type staticFile struct {
	contentType       string
	plain, compressed representation
}

func prepareFile(files fs.FS, name string) *staticFile {
	data, err := fs.ReadFile(files, name)
	if err != nil {
		return nil
	}
	ext := path.Ext(name)
	f := &staticFile{contentType: mime.TypeByExtension(ext), plain: variant(data)}
	switch ext {
	case ".css", ".js", ".svg", ".json", ".html":
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		_, err = z.Write(data)
		if closeErr := z.Close(); err == nil && closeErr == nil && buf.Len() < len(data) {
			f.compressed = variant(buf.Bytes())
		}
	}
	return f
}

func (f *staticFile) serve(w http.ResponseWriter, r *http.Request, name string) {
	h := w.Header()
	h.Set("Cache-Control", "public, no-cache")
	if f.contentType != "" {
		h.Set("Content-Type", f.contentType)
	}
	body := f.plain
	if f.compressed.data != nil {
		h.Add("Vary", "Accept-Encoding")
		if acceptsGzip(r.Header.Values("Accept-Encoding")) {
			body = f.compressed
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(body.data)))
		}
	}
	h.Set("ETag", body.tag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body.data))
}

// Only explicit support opts in. Treat malformed or zero weights as a veto.
var gzipQuality = regexp.MustCompile(`(?i)^q=(0(\.[0-9]{0,3})?|1(\.0{0,3})?)$`)

func acceptsGzip(headers []string) bool {
	accepted := false
	for _, header := range headers {
		for token := range strings.SplitSeq(header, ",") {
			coding, quality, weighted := strings.Cut(token, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				continue
			}
			if weighted && !positiveQuality(strings.TrimSpace(quality)) {
				return false
			}
			accepted = true
		}
	}
	return accepted
}

func positiveQuality(q string) bool {
	return gzipQuality.MatchString(q) && strings.ContainsAny(q, "123456789")
}
