// SPDX-License-Identifier: AGPL-3.0-or-later

package ui_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/airencracken/comfylib/ui"
)

func fetchStatic(h http.Handler, method, path, coding, tag string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if coding != "" {
		r.Header.Set("Accept-Encoding", coding)
	}
	if tag != "" {
		r.Header.Set("If-None-Match", tag)
	}
	w := httptest.NewRecorder()
	w.Header().Set("Cache-Control", "no-store")
	h.ServeHTTP(w, r)
	return w
}

func TestStaticRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /static/comfyware/", http.StripPrefix("/static/comfyware/", ui.Static(ui.Assets())))
	var plain, compressed int
	for _, name := range []string{"accounts.css", "palettes.css", "components.css", "suite.js", "timezone.js", "theme.js"} {
		path := "/static/comfyware/" + name
		body := asset(t, name)
		a := fetchStatic(mux, "GET", path, "", "")
		b := fetchStatic(mux, "GET", path, "br, gzip", "")
		if a.Body.String() != body || a.Code != 200 || b.Code != 200 || b.Header().Get("Content-Encoding") != "gzip" || a.Header().Get("Content-Encoding") != "" {
			t.Fatalf("bad representations for %s: %v %v", name, a.Header(), b.Header())
		}
		plain += len(body)
		compressed += b.Body.Len()
		typ := "javascript"
		if strings.HasSuffix(name, ".css") {
			typ = "text/css"
		}
		for _, w := range []*httptest.ResponseRecorder{a, b} {
			h := w.Header()
			if !strings.Contains(h.Get("Content-Type"), typ) || h.Get("Cache-Control") != "public, no-cache" || h.Get("Vary") != "Accept-Encoding" || h.Get("Content-Length") != strconv.Itoa(w.Body.Len()) || h.Get("ETag") == "" {
				t.Fatalf("%s headers: %v", name, h)
			}
			for _, method := range []string{"GET", "HEAD"} {
				validated := fetchStatic(mux, method, path, h.Get("Content-Encoding"), h.Get("ETag"))
				if validated.Code != 304 || validated.Body.Len() != 0 || validated.Header().Get("ETag") != h.Get("ETag") || validated.Header().Get("Vary") != "Accept-Encoding" {
					t.Fatalf("validator failed: %s %d %v", name, validated.Code, validated.Header())
				}
			}
		}
		head := fetchStatic(mux, "HEAD", path, "gzip", a.Header().Get("ETag"))
		if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(b.Body.Len()) || head.Header().Get("ETag") != b.Header().Get("ETag") {
			t.Fatalf("cross-encoding HEAD: %d %v", head.Code, head.Header())
		}
		z, err := gzip.NewReader(b.Body)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(z)
		if closeErr := z.Close(); err != nil || closeErr != nil || string(got) != body {
			t.Fatalf("round trip: %v %v", err, closeErr)
		}
	}
	t.Logf("shared styles and scripts: %d raw bytes, %d gzip bytes", plain, compressed)
	if compressed*2 >= plain {
		t.Fatal("shared transfer budget exceeded")
	}
	for _, path := range []string{"/static/comfyware/", "/static/comfyware/assets.go", "/static/comfyware/x%2f..%2fsuite.js", "/static/comfyware/uitest/controls.mjs", "/static/comfyware/%2e%2e/suite.js", "/static/comfyware/suite.js/"} {
		w := fetchStatic(mux, "GET", path, "gzip", "")
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") != "" {
			t.Errorf("%s: %d %v", path, w.Code, w.Header())
		}
	}
	if w := fetchStatic(mux, "POST", "/static/comfyware/suite.js", "", ""); w.Code != 405 {
		t.Fatal(w.Code)
	}
}

func TestStaticCoding(t *testing.T) {
	h := ui.Static(ui.Assets())
	for _, coding := range []string{"", "br", "xgzip", "gzip;q=0", "gzip;q=0.000, *", "gzip;q=-1", "gzip;q=1.01", "gzip;invalid", "gzip,gzip;q=0", "gzip;q=NaN", "gzip;q=0.0001"} {
		if w := fetchStatic(h, "GET", "/suite.js", coding, ""); w.Header().Get("Content-Encoding") != "" {
			t.Errorf("ignored veto %q", coding)
		}
	}
	for i := range 1000 {
		q := fmt.Sprintf("br, GZIP ; Q=0.%03d", i)
		w := fetchStatic(h, "GET", "/suite.js", q, "")
		if (w.Header().Get("Content-Encoding") == "gzip") != (i > 0) {
			t.Fatalf("quality %q", q)
		}
	}
}

type countedFS struct {
	fs.FS
	reads atomic.Int32
}

func (c *countedFS) ReadFile(name string) ([]byte, error) {
	c.reads.Add(1)
	return fs.ReadFile(c.FS, name)
}

func TestStaticAtomicFirstUse(t *testing.T) {
	files := &countedFS{FS: ui.Assets()}
	h := ui.Static(files)
	want := fetchStatic(ui.Static(ui.Assets()), "GET", "/suite.js", "gzip", "")
	t.Cleanup(func() {
		if n := files.reads.Load(); n != 1 {
			t.Errorf("read file %d times", n)
		}
	})
	for i := range 32 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			w := fetchStatic(h, "GET", fmt.Sprintf("/suite.js?v=%d", i), "gzip", "")
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want.Body.Bytes()) || w.Header().Get("ETag") != want.Header().Get("ETag") {
				t.Fatal("incomplete representation")
			}
		})
	}
}

func TestStaticChangesInvalidate(t *testing.T) {
	var tag string
	for _, text := range []string{"old", "new"} {
		h := ui.Static(fstest.MapFS{"app.js": {Data: []byte(text)}})
		w := fetchStatic(h, "GET", "/app.js", "gzip", tag)
		if w.Code != 200 || w.Body.String() != text || w.Header().Get("ETag") == "" || w.Header().Get("Content-Encoding") != "" {
			t.Fatal("stale or inflated file")
		}
		tag = w.Header().Get("ETag")
	}
}
