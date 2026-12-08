package integration_test

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Read the allocated port from startup output and exercise the preview via loopback.
func startSelectionPreview(t *testing.T, dir, page string) string {
	t.Helper()
	p := start(t, dir, page)
	candidate, err := url.Parse(p.urls[0])
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + net.JoinHostPort("127.0.0.1", candidate.Port()) + "/"
}

func TestSelectedCLIPathSymlinkParent(t *testing.T) {
	sep := string(filepath.Separator)

	for _, targetAbsolute := range []bool{false, true} {
		targetKind := "reltarget"
		if targetAbsolute {
			targetKind = "abstarget"
		}
		for _, inputAbsolute := range []bool{false, true} {
			inputKind := "relative"
			if inputAbsolute {
				inputKind = "absolute"
			}
			t.Run(targetKind+"/"+inputKind, func(t *testing.T) {
				dir := t.TempDir()
				writeFile(t, filepath.Join(dir, "page.html"), "<h1>top</h1>")
				writeFile(t, filepath.Join(dir, "sibling.txt"), "top sibling")
				writeFile(t, filepath.Join(dir, "top-only.txt"), "only top")
				writeFile(t, filepath.Join(dir, "nested", "page.html"), "<h1>nested</h1>")
				writeFile(t, filepath.Join(dir, "nested", "sibling.txt"), "nested sibling")
				writeFile(t, filepath.Join(dir, "nested", "nested-only.txt"), "only nested")
				writeFile(t, filepath.Join(dir, "nested", "child", "placeholder.txt"), "child")

				linkTarget := filepath.Join("nested", "child")
				if targetAbsolute {
					linkTarget = filepath.Join(dir, "nested", "child")
				}
				symlink(t, linkTarget, filepath.Join(dir, "link"))

				workDir := dir
				arg := "link" + sep + ".." + sep + "page.html"
				if inputAbsolute {
					workDir = t.TempDir()
					arg = dir + sep + arg
				}

				baseURL := startSelectionPreview(t, workDir, arg)
				if runtime.GOOS == "windows" {
					get(t, baseURL, 200, "<h1>top</h1>")
					get(t, baseURL+"sibling.txt", 200, "top sibling")
					get(t, baseURL+"top-only.txt", 200, "only top")
					get(t, baseURL+"nested-only.txt", 404, "404 page not found\n")
					return
				}

				get(t, baseURL, 200, "<h1>nested</h1>")
				get(t, baseURL+"page.html", 200, "<h1>nested</h1>")
				get(t, baseURL+"sibling.txt", 200, "nested sibling")
				get(t, baseURL+"nested-only.txt", 200, "only nested")
				get(t, baseURL+"top-only.txt", 404, "404 page not found\n")

				// Refresh sees saved edits in the resolved preview directory.
				writeFile(t, filepath.Join(dir, "nested", "page.html"), "<h1>nested edited</h1>")
				writeFile(t, filepath.Join(dir, "nested", "sibling.txt"), "nested sibling edited")
				get(t, baseURL, 200, "<h1>nested edited</h1>")
				get(t, baseURL+"sibling.txt", 200, "nested sibling edited")

				// Retained directory handle survives link removal and directory rename.
				if err := os.Remove(filepath.Join(dir, "link")); err != nil {
					t.Fatal(err)
				}
				moved := filepath.Join(dir, "nested-moved")
				if err := os.Rename(filepath.Join(dir, "nested"), moved); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(dir, "nested", "page.html"), "<h1>replacement</h1>")
				writeFile(t, filepath.Join(dir, "nested", "sibling.txt"), "replacement sibling")
				get(t, baseURL, 200, "<h1>nested edited</h1>")
				get(t, baseURL+"sibling.txt", 200, "nested sibling edited")

				writeFile(t, filepath.Join(moved, "page.html"), "<h1>moved edited</h1>")
				get(t, baseURL, 200, "<h1>moved edited</h1>")
			})
		}
	}
}

func TestSelectedCLIPathValidationThroughSymlinkParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink-before-parent resolution semantics")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), "<h1>top</h1>")
	writeFile(t, filepath.Join(dir, "nested", "page.html"), "<h1>nested</h1>")
	writeFile(t, filepath.Join(dir, "nested", "sibling.txt"), "nested sibling")
	writeFile(t, filepath.Join(dir, "nested", ".hidden.html"), "<h1>hidden</h1>")
	writeFile(t, filepath.Join(dir, "nested", "child", "placeholder.txt"), "child")
	symlink(t, filepath.Join("nested", "child"), filepath.Join(dir, "link"))
	symlink(t, filepath.Join("..", "page.html"), filepath.Join(dir, "nested", "escape.html"))
	symlink(t, "page.html", filepath.Join(dir, "nested", "alias.html"))
	symlink(t, filepath.Join(dir, "nested", "page.html"), filepath.Join(dir, "nested", "abs-alias.html"))

	invoke(t, dir, false, "link/../.hidden.html")
	invoke(t, dir, false, "link/../escape.html")
	invoke(t, dir, false, "link/../child")

	for _, name := range []string{"alias.html", "abs-alias.html"} {
		t.Run(name, func(t *testing.T) {
			baseURL := startSelectionPreview(t, dir, "link/../"+name)
			get(t, baseURL, 200, "<h1>nested</h1>")
			get(t, baseURL+"sibling.txt", 200, "nested sibling")
		})
	}
}

func TestSelectedCLIPathTrailingSeparatorAndParents(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "page.html"), "<h1>top</h1>")
	writeFile(t, filepath.Join(dir, "sibling.txt"), "top sibling")
	writeFile(t, filepath.Join(dir, "file.txt"), "not a directory")
	writeFile(t, filepath.Join(dir, "nested", "child", "page.html"), "<h1>child</h1>")
	symlink(t, "file.txt", filepath.Join(dir, "file-link"))
	symlink(t, "no-such-dir", filepath.Join(dir, "dangling-link"))

	sep := string(filepath.Separator)
	invalid := []string{
		"",
		".",
		"..",
		"page.html/",
		"page.html//",
		filepath.Join(dir, "page.html") + "/",
		"page.html/.",
		"page.html/..",
		"nested/.",
		"nested/..",
		"missing/page.html",
		"file.txt/page.html",
		"file-link/page.html",
		"dangling-link/page.html",
		dir + sep + "missing" + sep + "page.html",
		dir + sep + "file.txt" + sep + "page.html",
		dir + sep + "file-link" + sep + "page.html",
		dir + sep + "dangling-link" + sep + "page.html",
	}
	if runtime.GOOS == "windows" {
		invalid = append(invalid,
			`page.html\`,
			filepath.Join(dir, "page.html")+`\`,
			`page.html\.`,
			`page.html\..`,
		)
	} else {
		invalid = append(invalid,
			"missing/../page.html",
			"file.txt/../page.html",
			"file-link/../page.html",
			"dangling-link/../page.html",
			dir+"/missing/../page.html",
			dir+"/file.txt/../page.html",
			dir+"/file-link/../page.html",
			dir+"/dangling-link/../page.html",
		)
	}
	for _, arg := range invalid {
		t.Run("reject/"+arg, func(t *testing.T) {
			invoke(t, dir, false, arg)
		})
	}

	// Real-directory parent traversal continues to work for relative and absolute paths.
	relValid := "nested" + sep + "child" + sep + ".." + sep + ".." + sep + "page.html"
	for _, tc := range []struct {
		name    string
		workDir string
		arg     string
	}{
		{"relative", dir, relValid},
		{"absolute", t.TempDir(), dir + sep + relValid},
	} {
		t.Run("valid-real-parent/"+tc.name, func(t *testing.T) {
			baseURL := startSelectionPreview(t, tc.workDir, tc.arg)
			get(t, baseURL, 200, "<h1>top</h1>")
			get(t, baseURL+"sibling.txt", 200, "top sibling")
		})
	}
}
