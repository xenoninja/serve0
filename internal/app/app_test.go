package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testPreviewPage(t *testing.T, name string, content []byte) (*previewPage, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0600); err != nil {
		t.Fatal(err)
	}
	page, err := selectPage(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { page.root.Close() })
	return page, dir
}

func TestPreviewServerTimeouts(t *testing.T) {
	page, _ := testPreviewPage(t, "chosen.html", []byte("<h1>chosen</h1>"))
	server := newPreviewServer(page)
	if server.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v, want > 0", server.ReadHeaderTimeout)
	}
	if server.IdleTimeout <= 0 {
		t.Fatalf("IdleTimeout = %v, want > 0", server.IdleTimeout)
	}
	if server.ReadTimeout != 0 {
		t.Fatalf("ReadTimeout = %v, want 0 so large transfers are not cut off", server.ReadTimeout)
	}
	if server.WriteTimeout != 0 {
		t.Fatalf("WriteTimeout = %v, want 0 so large assets can finish streaming", server.WriteTimeout)
	}
}

func TestPreviewHandlerMethods(t *testing.T) {
	body := []byte("<h1>chosen</h1>")
	asset := []byte("body { color: red; }")
	page, dir := testPreviewPage(t, "chosen.html", body)
	if err := os.WriteFile(filepath.Join(dir, "style.css"), asset, 0600); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(newPreviewHandler(page))
	defer ts.Close()
	client := ts.Client()

	for _, tc := range []struct {
		method, path, wantType string
		wantBody               []byte
	}{
		{http.MethodGet, "/", "text/html", body},
		{http.MethodHead, "/", "text/html", nil},
		{http.MethodGet, "/style.css", "text/css", asset},
		{http.MethodHead, "/style.css", "text/css", nil},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, ts.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", res.StatusCode)
			}
			if res.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", res.Header.Get("Cache-Control"))
			}
			if tc.path == "/" {
				if got := res.Header.Get("Content-Type"); got != tc.wantType {
					t.Fatalf("Content-Type = %q, want %q", got, tc.wantType)
				}
			} else if !strings.HasPrefix(res.Header.Get("Content-Type"), tc.wantType) {
				t.Fatalf("Content-Type = %q, want prefix %q", res.Header.Get("Content-Type"), tc.wantType)
			}
			wantLen := len(body)
			if tc.path == "/style.css" {
				wantLen = len(asset)
			}
			if got := res.Header.Get("Content-Length"); got != strconv.Itoa(wantLen) {
				t.Fatalf("Content-Length = %q, want %d", got, wantLen)
			}
			if tc.method == http.MethodHead {
				if len(data) != 0 {
					t.Fatalf("HEAD body = %q, want empty", data)
				}
			} else if string(data) != string(tc.wantBody) {
				t.Fatalf("GET body = %q, want %q", data, tc.wantBody)
			}
		})
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodOptions} {
		for _, path := range []string{"/", "/style.css", "/missing"} {
			t.Run(method+" "+path, func(t *testing.T) {
				req, err := http.NewRequest(method, ts.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				res, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != http.StatusMethodNotAllowed {
					t.Fatalf("status = %d, want 405", res.StatusCode)
				}
				if got := res.Header.Get("Allow"); got != "GET, HEAD" {
					t.Fatalf("Allow = %q, want %q", got, "GET, HEAD")
				}
				if got := res.Header.Get("Cache-Control"); got != "" {
					t.Fatalf("405 Cache-Control = %q, want empty", got)
				}
			})
		}
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method+" /missing", func(t *testing.T) {
			req, err := http.NewRequest(method, ts.URL+"/missing", nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", res.StatusCode)
			}
			if got := res.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("404 Cache-Control = %q, want no-store", got)
			}
			if method == http.MethodHead && len(data) != 0 {
				t.Fatalf("HEAD 404 body = %q, want empty", data)
			}
		})
	}
}

func TestPreviewHandlerRootContentTypePreservesDocumentCharset(t *testing.T) {
	// ISO-8859-1 bytes ("café") with an HTML meta charset declaration.
	latin1 := []byte("<!doctype html><meta charset=\"iso-8859-1\"><p>caf\xe9</p>")
	page, _ := testPreviewPage(t, "latin1.html", latin1)
	ts := httptest.NewServer(newPreviewHandler(page))
	defer ts.Close()

	res, err := ts.Client().Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); got != "text/html" {
		t.Fatalf("Content-Type = %q, want %q", got, "text/html")
	}
	if string(data) != string(latin1) {
		t.Fatalf("body = %x, want %x", data, latin1)
	}
}
