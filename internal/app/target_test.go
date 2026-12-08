package app

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func readPage(t *testing.T, page *previewPage) string {
	t.Helper()
	f, err := page.open()
	if err != nil {
		t.Fatalf("open selected page: %v", err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read selected page: %v", err)
	}
	return string(data)
}

func readAsset(t *testing.T, page *previewPage, name string) (string, error) {
	t.Helper()
	f, err := page.openPath(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func symlinkTest(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("symlink test requires symlink privileges: %v", err)
	}
}

func TestSplitPagePath(t *testing.T) {
	sep := string(filepath.Separator)
	valid := []struct {
		input   string
		wantDir string
		want    string
	}{
		{"page.html", ".", "page.html"},
		{"." + sep + "page.html", "." + sep, "page.html"},
		{"link" + sep + ".." + sep + "page.html", "link" + sep + ".." + sep, "page.html"},
		{"sub" + sep + "page.html", "sub" + sep, "page.html"},
	}
	if runtime.GOOS == "windows" {
		valid = append(valid,
			struct{ input, wantDir, want string }{`C:page.html`, `C:.`, `page.html`},
			struct{ input, wantDir, want string }{`C:\page.html`, `C:\`, `page.html`},
			struct{ input, wantDir, want string }{`C:/dir/page.html`, `C:/dir/`, `page.html`},
			struct{ input, wantDir, want string }{`\dir\page.html`, `\dir\`, `page.html`},
			struct{ input, wantDir, want string }{`\\server\share\page.html`, `\\server\share\`, `page.html`},
		)
	} else {
		valid = append(valid,
			struct{ input, wantDir, want string }{"/page.html", "/", "page.html"},
			struct{ input, wantDir, want string }{"/dir/link/../page.html", "/dir/link/../", "page.html"},
		)
	}
	for _, tc := range valid {
		dir, name, err := splitPagePath(tc.input)
		if err != nil {
			t.Errorf("splitPagePath(%q) unexpected error: %v", tc.input, err)
			continue
		}
		if dir != tc.wantDir || name != tc.want {
			t.Errorf("splitPagePath(%q) = (%q, %q), want (%q, %q)", tc.input, dir, name, tc.wantDir, tc.want)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"/",
		"//",
		"page.html/",
		"page.html//",
		"sub/page.html/",
		"page.html/.",
		"page.html/..",
		"sub/.",
		"sub/..",
	}
	if runtime.GOOS == "windows" {
		invalid = append(invalid,
			`\`,
			`\\`,
			`page.html\`,
			`sub\page.html\`,
			`page.html\.`,
			`page.html\..`,
			`C:`,
			`C:\`,
			`C:/`,
			`C:.`,
			`C:..`,
			`\\server\share`,
			`\\server\share\`,
		)
	}
	for _, input := range invalid {
		if dir, name, err := splitPagePath(input); err == nil {
			t.Errorf("splitPagePath(%q) = (%q, %q), want error", input, dir, name)
		}
	}
}

func TestSelectPageResolution(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "page.html"), "<h1>top</h1>")
	writeTestFile(t, filepath.Join(dir, "sibling.txt"), "top sibling")
	writeTestFile(t, filepath.Join(dir, "top-only.txt"), "only top")
	writeTestFile(t, filepath.Join(dir, "nested", "page.html"), "<h1>nested</h1>")
	writeTestFile(t, filepath.Join(dir, "nested", "sibling.txt"), "nested sibling")
	writeTestFile(t, filepath.Join(dir, "nested", "nested-only.txt"), "only nested")
	writeTestFile(t, filepath.Join(dir, "nested", "child", "placeholder.txt"), "child")
	writeTestFile(t, filepath.Join(dir, "file.txt"), "not a directory")
	symlinkTest(t, filepath.Join("nested", "child"), filepath.Join(dir, "link"))
	symlinkTest(t, "file.txt", filepath.Join(dir, "file-link"))
	symlinkTest(t, "no-such-dir", filepath.Join(dir, "dangling-link"))

	sep := string(filepath.Separator)
	relLinkParent := "link" + sep + ".." + sep + "page.html"
	absLinkParent := dir + sep + relLinkParent

	for _, tc := range []struct {
		name string
		cwd  string
		arg  string
	}{
		{"relative", dir, relLinkParent},
		{"absolute", t.TempDir(), absLinkParent},
	} {
		t.Run("symlink-parent/"+tc.name, func(t *testing.T) {
			t.Chdir(tc.cwd)
			page, err := selectPage(tc.arg)
			if err != nil {
				t.Fatalf("selectPage(%q): %v", tc.arg, err)
			}
			defer page.root.Close()

			if runtime.GOOS == "windows" {
				if got := readPage(t, page); got != "<h1>top</h1>" {
					t.Fatalf("page = %q, want %q", got, "<h1>top</h1>")
				}
				if got, err := readAsset(t, page, "sibling.txt"); err != nil || got != "top sibling" {
					t.Fatalf("sibling.txt = (%q, %v), want (%q, nil)", got, err, "top sibling")
				}
				if _, err := readAsset(t, page, "nested-only.txt"); err == nil {
					t.Fatal("nested-only.txt unexpectedly accessible from top directory")
				}
				return
			}

			if got := readPage(t, page); got != "<h1>nested</h1>" {
				t.Fatalf("page = %q, want %q", got, "<h1>nested</h1>")
			}
			if got, err := readAsset(t, page, "sibling.txt"); err != nil || got != "nested sibling" {
				t.Fatalf("sibling.txt = (%q, %v), want (%q, nil)", got, err, "nested sibling")
			}
			if got, err := readAsset(t, page, "nested-only.txt"); err != nil || got != "only nested" {
				t.Fatalf("nested-only.txt = (%q, %v), want (%q, nil)", got, err, "only nested")
			}
			if _, err := readAsset(t, page, "top-only.txt"); err == nil {
				t.Fatal("top-only.txt unexpectedly accessible from nested directory")
			}
		})
	}

	t.Run("rejects-trailing-separator-and-invalid-parents", func(t *testing.T) {
		t.Chdir(dir)
		cases := []string{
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
		}
		if runtime.GOOS == "windows" {
			cases = append(cases,
				`page.html\`,
				filepath.Join(dir, "page.html")+`\`,
				`page.html\.`,
				`page.html\..`,
			)
		} else {
			cases = append(cases,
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
		for _, arg := range cases {
			if page, err := selectPage(arg); err == nil {
				page.root.Close()
				t.Errorf("selectPage(%q) succeeded, want error", arg)
			}
		}
	})
}
