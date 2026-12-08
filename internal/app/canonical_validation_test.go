package app

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestValidateWindowsFinalPath(t *testing.T) {
	allowed := []string{
		`\preview\chosen.html`,
		`\preview\nested`,
		`\preview\nested\`,
		`\preview\space name.txt`,
		`\preview\UPPER.HTML`,
		`\preview\café.html`,
		`\chosen.html`,
		`\server\share\preview\style.css`,
		`\Users\alice\.config\preview\chosen.html`,
		`\Users\alice\.preview\nested`,
		`\\?\C:\Users\alice\.config\preview\chosen.html`,
	}
	for _, path := range allowed {
		t.Run("allow/"+path, func(t *testing.T) {
			if err := validateWindowsFinalPath(path); err != nil {
				t.Fatalf("validateWindowsFinalPath(%q) = %v, want nil", path, err)
			}
		})
	}

	rejected := []string{
		`\preview\.secret.html`,
		`\preview\.env`,
		`\preview\.hidden`,
		`\preview\.hidden\`,
		`\preview\.git`,
		`\preview\...`,
		`\.secret.html`,
		`\Users\alice\.config\preview\nested\.secret.txt`,
		`\\?\C:\Users\alice\preview\.secret.html`,
		``,
		`\`,
		`\\`,
		`/`,
		`C:`,
		`C:\`,
		`\\?\C:\`,
		`\preview\.`,
		`\preview\..`,
		`\preview\chosen.html:$DATA`,
		`\preview\.secret.html:$DATA`,
		"\\preview\\chosen\x00.html",
	}
	for _, path := range rejected {
		t.Run("reject/"+path, func(t *testing.T) {
			if err := validateWindowsFinalPath(path); err == nil {
				t.Fatalf("validateWindowsFinalPath(%q) = nil, want error", path)
			}
		})
	}
}

func TestReadWindowsFinalPath(t *testing.T) {
	t.Run("fits initial buffer", func(t *testing.T) {
		want := `\Users\alice\preview\chosen.html`
		encoded := utf16.Encode([]rune(want))
		calls := 0
		got, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			calls++
			copy(buf, encoded)
			buf[len(encoded)] = 0
			return uint32(len(encoded)), nil
		})
		if err != nil || got != want || calls != 1 {
			t.Fatalf("got (%q, %v) in %d calls, want (%q, nil) in 1 call", got, err, calls, want)
		}
	})

	t.Run("grows for long unicode path", func(t *testing.T) {
		want := `\` + strings.Repeat(`nested\`, 60) + `café-😀.html`
		encoded := utf16.Encode([]rune(want))
		calls := 0
		got, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			calls++
			if len(buf) <= len(encoded) {
				return uint32(len(encoded) + 1), nil
			}
			copy(buf, encoded)
			buf[len(encoded)] = 0
			return uint32(len(encoded)), nil
		})
		if err != nil || got != want || calls != 2 {
			t.Fatalf("got (%q, %v) in %d calls, want (%q, nil) in 2 calls", got, err, calls, want)
		}
	})

	t.Run("retries when return equals buffer length", func(t *testing.T) {
		want := `\` + strings.Repeat("a", initialFinalPathUTF16-1)
		encoded := utf16.Encode([]rune(want))
		calls := 0
		got, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			calls++
			if calls == 1 {
				return uint32(len(buf)), nil
			}
			copy(buf, encoded)
			buf[len(encoded)] = 0
			return uint32(len(encoded)), nil
		})
		if err != nil || got != want || calls != 2 {
			t.Fatalf("got (%q, %v) in %d calls, want (%q, nil) in 2 calls", got, err, calls, want)
		}
	})

	t.Run("propagates query error", func(t *testing.T) {
		wantErr := errors.New("access denied")
		_, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			return 0, wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("got error %v, want %v", err, wantErr)
		}
	})

	t.Run("rejects empty response", func(t *testing.T) {
		if _, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			return 0, nil
		}); err == nil {
			t.Fatal("expected error for empty length")
		}
	})

	t.Run("rejects oversized buffer request", func(t *testing.T) {
		if _, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			return maxFinalPathUTF16, nil
		}); err == nil {
			t.Fatal("expected error for oversized path")
		}
	})

	t.Run("bounds retries", func(t *testing.T) {
		calls := 0
		if _, err := readWindowsFinalPath(func(buf []uint16) (uint32, error) {
			calls++
			return uint32(len(buf) + 10), nil
		}); err == nil || calls != maxFinalPathRetries {
			t.Fatalf("got err=%v calls=%d, want error after %d retries", err, calls, maxFinalPathRetries)
		}
	})
}

type syntheticFileInfo struct {
	name string
	mode fs.FileMode
	id   uint64
}

func (fi syntheticFileInfo) Name() string       { return fi.name }
func (fi syntheticFileInfo) Size() int64        { return 0 }
func (fi syntheticFileInfo) Mode() fs.FileMode  { return fi.mode }
func (fi syntheticFileInfo) ModTime() time.Time { return time.Time{} }
func (fi syntheticFileInfo) IsDir() bool        { return fi.mode.IsDir() }
func (fi syntheticFileInfo) Sys() any           { return fi.id }

type syntheticDirEntry struct {
	info syntheticFileInfo
	err  error
}

func (de syntheticDirEntry) Name() string               { return de.info.name }
func (de syntheticDirEntry) IsDir() bool                { return de.info.IsDir() }
func (de syntheticDirEntry) Type() fs.FileMode          { return de.info.mode.Type() }
func (de syntheticDirEntry) Info() (fs.FileInfo, error) { return de.info, de.err }

func syntheticSameFile(a, b os.FileInfo) bool {
	aid, aok := a.Sys().(uint64)
	bid, bok := b.Sys().(uint64)
	return aok && bok && aid != 0 && aid == bid
}

func TestValidateWindowsDirEntry(t *testing.T) {
	neverSameFile := func(os.FileInfo, os.FileInfo) bool { return false }

	tests := []struct {
		name     string
		part     string
		expected syntheticFileInfo
		entries  []os.DirEntry
		sameFile func(os.FileInfo, os.FileInfo) bool
		wantErr  bool
	}{
		{
			name:     "ordinary symlink exact name",
			part:     "alias.html",
			expected: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 10},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".secret-link.html", mode: os.ModeSymlink, id: 20}},
				syntheticDirEntry{info: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 10}},
			},
			sameFile: syntheticSameFile,
			wantErr:  false,
		},
		{
			name:     "ordinary symlink case-insensitive spelling",
			part:     "ALIAS.HTML",
			expected: syntheticFileInfo{name: "ALIAS.HTML", mode: os.ModeSymlink, id: 10},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 10}},
			},
			sameFile: syntheticSameFile,
			wantErr:  false,
		},
		{
			name:     "ordinary long symlink via short name",
			part:     "MYLONG~1.HTM",
			expected: syntheticFileInfo{name: "MYLONG~1.HTM", mode: os.ModeSymlink, id: 11},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: "my long alias.html", mode: os.ModeSymlink, id: 11}},
			},
			sameFile: syntheticSameFile,
			wantErr:  false,
		},
		{
			name:     "hidden symlink via short name rejected",
			part:     "SECRET~1.HTM",
			expected: syntheticFileInfo{name: "SECRET~1.HTM", mode: os.ModeSymlink, id: 20},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".secret-link.html", mode: os.ModeSymlink, id: 20}},
				syntheticDirEntry{info: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 10}},
			},
			sameFile: syntheticSameFile,
			wantErr:  true,
		},
		{
			name:     "direct hidden spelling rejected",
			part:     ".secret-link.html",
			expected: syntheticFileInfo{name: ".secret-link.html", mode: os.ModeSymlink, id: 20},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".secret-link.html", mode: os.ModeSymlink, id: 20}},
			},
			sameFile: syntheticSameFile,
			wantErr:  true,
		},
		{
			name:     "no file IDs allows exact case-insensitive canonical symlink",
			part:     "ALIAS.HTML",
			expected: syntheticFileInfo{name: "ALIAS.HTML", mode: os.ModeSymlink, id: 10},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 0}},
			},
			sameFile: neverSameFile,
			wantErr:  false,
		},
		{
			name:     "no file IDs fails closed for short-name alias",
			part:     "SECRET~1.HTM",
			expected: syntheticFileInfo{name: "SECRET~1.HTM", mode: os.ModeSymlink, id: 20},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".secret-link.html", mode: os.ModeSymlink, id: 0}},
			},
			sameFile: neverSameFile,
			wantErr:  true,
		},
		{
			name:     "no file IDs rejects non-symlink matching caller spelling",
			part:     "alias.html",
			expected: syntheticFileInfo{name: "alias.html", mode: os.ModeSymlink, id: 10},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: "alias.html", mode: 0, id: 0}},
			},
			sameFile: neverSameFile,
			wantErr:  true,
		},
		{
			name:     "shared identity prefers exact non-hidden spelling",
			part:     "public-link.html",
			expected: syntheticFileInfo{name: "public-link.html", mode: os.ModeSymlink, id: 30},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".hidden-link.html", mode: os.ModeSymlink, id: 30}},
				syntheticDirEntry{info: syntheticFileInfo{name: "public-link.html", mode: os.ModeSymlink, id: 30}},
			},
			sameFile: syntheticSameFile,
			wantErr:  false,
		},
		{
			name:     "shared identity rejects short name when hidden alias exists",
			part:     "HIDDEN~1.HTM",
			expected: syntheticFileInfo{name: "HIDDEN~1.HTM", mode: os.ModeSymlink, id: 30},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".hidden-link.html", mode: os.ModeSymlink, id: 30}},
				syntheticDirEntry{info: syntheticFileInfo{name: "public-link.html", mode: os.ModeSymlink, id: 30}},
			},
			sameFile: syntheticSameFile,
			wantErr:  true,
		},
		{
			name:     "ignores special dot entries and entry info errors",
			part:     "SECRET~1.HTM",
			expected: syntheticFileInfo{name: "SECRET~1.HTM", mode: os.ModeSymlink, id: 40},
			entries: []os.DirEntry{
				syntheticDirEntry{info: syntheticFileInfo{name: ".", mode: os.ModeSymlink, id: 40}},
				syntheticDirEntry{info: syntheticFileInfo{name: "..", mode: os.ModeSymlink, id: 40}},
				syntheticDirEntry{info: syntheticFileInfo{name: "broken", mode: os.ModeSymlink, id: 40}, err: errors.New("stat error")},
			},
			sameFile: syntheticSameFile,
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWindowsDirEntry(tc.part, tc.expected, tc.entries, tc.sameFile)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateWindowsDirEntry(%q) = %v, wantErr=%t", tc.part, err, tc.wantErr)
			}
		})
	}
}
