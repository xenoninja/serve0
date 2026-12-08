package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidVersion(t *testing.T) {
	valid := []string{
		"v0.0.0",
		"v1.0.0",
		"v10.20.30",
		"v1.0.0-alpha",
		"v1.0.0-alpha.1",
		"v1.0.0-0.3.7",
		"v1.0.0-x.7.z.92",
		"v1.0.0-x-y-z.--",
		"v1.0.0-0",
		"v1.0.0-alpha.0",
		"v1.0.0-01a",
		"v1.0.0-0-1",
		"v1.0.0--",
		"v0.0.0-dev.012a179f",
		"v1.2.3-rc.1",
	}
	for _, v := range valid {
		if !validVersion(v) {
			t.Errorf("validVersion(%q) = false, want true", v)
		}
	}

	invalid := []string{
		"",
		"1.0.0",
		"V1.0.0",
		"v",
		"v1",
		"v1.0",
		"v1.0.0.0",
		"v01.0.0",
		"v1.02.0",
		"v1.0.03",
		"v00.0.0",
		"v1.0.0-",
		"v1.0.0-.",
		"v1.0.0-..",
		"v1.0.0-.alpha",
		"v1.0.0-alpha.",
		"v1.0.0-alpha..1",
		"v1.0.0-01",
		"v1.0.0-00",
		"v1.0.0-alpha.01",
		"v1.0.0-01.alpha",
		"v1.0.0+build.1",
		"v1.0.0-alpha+build.1",
		"v1.0.0_1",
		"v1.0.0-alpha_1",
		"v1.0.0\n",
		"v1.0.0-alpha\n",
		"v1.0.0 ",
		" v1.0.0",
		"v1.0.0/../v2.0.0",
		"v1.-0.0",
	}
	for _, v := range invalid {
		if validVersion(v) {
			t.Errorf("validVersion(%q) = true, want false", v)
		}
	}
}

func TestRunRejectsInvalidInputs(t *testing.T) {
	out := filepath.Join(t.TempDir(), "should-not-exist")
	cases := []struct {
		name string
		args []string
	}{
		{name: "missing version", args: []string{"-out", out}},
		{name: "leading zero core", args: []string{"-version", "v01.2.3", "-out", out}},
		{name: "leading zero prerelease", args: []string{"-version", "v1.2.3-rc.01", "-out", out}},
		{name: "empty prerelease identifier", args: []string{"-version", "v1.2.3-rc..1", "-out", out}},
		{name: "build metadata", args: []string{"-version", "v1.2.3+meta", "-out", out}},
		{name: "empty out", args: []string{"-version", "v1.2.3", "-out", ""}},
		{name: "extra arg", args: []string{"-version", "v1.2.3", "-out", out, "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("run(%v) = %d, want 1 (stderr: %s)", tc.args, code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("expected empty stdout, got %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), "usage:") {
				t.Errorf("expected usage on stderr, got %q", stderr.String())
			}
			if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("output directory %s should not have been created", out)
			}
		})
	}
}

func TestPublishSuccessiveVersionsAndPreservesUnrelated(t *testing.T) {
	src := fakeSourceDir(t, "test readme content\n")
	out := t.TempDir()

	// Pre-populate unrelated file and directory in out.
	unrelatedFile := filepath.Join(out, "notes.txt")
	if err := os.WriteFile(unrelatedFile, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	unrelatedDirFile := filepath.Join(out, "other", "data.txt")
	if err := os.MkdirAll(filepath.Dir(unrelatedDirFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unrelatedDirFile, []byte("still here"), 0644); err != nil {
		t.Fatal(err)
	}

	var stdout1 bytes.Buffer
	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    &stdout1,
		compile:   fakeCompiler("release-1"),
	}); err != nil {
		t.Fatalf("build v1.0.0: %v", err)
	}

	v1Dir := filepath.Join(out, "v1.0.0")
	verifyCoherentRelease(t, v1Dir, "v1.0.0", "release-1", "test readme content\n")
	assertPrintedPaths(t, stdout1.String(), v1Dir, "v1.0.0")
	assertNoTempArtifacts(t, out)

	if runtime.GOOS != "windows" {
		info, err := os.Stat(v1Dir)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0755 {
			t.Errorf("published directory mode = %o, want 0755", mode)
		}
	}

	v1SumsBefore, err := os.ReadFile(filepath.Join(v1Dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}

	// Build a second version into the same out directory.
	var stdout2 bytes.Buffer
	if err := build("v1.1.0-rc.1", out, buildOptions{
		sourceDir: src,
		stdout:    &stdout2,
		compile:   fakeCompiler("release-2"),
	}); err != nil {
		t.Fatalf("build v1.1.0-rc.1: %v", err)
	}

	v2Dir := filepath.Join(out, "v1.1.0-rc.1")
	verifyCoherentRelease(t, v2Dir, "v1.1.0-rc.1", "release-2", "test readme content\n")
	assertPrintedPaths(t, stdout2.String(), v2Dir, "v1.1.0-rc.1")
	assertNoTempArtifacts(t, out)

	// Verify previous release and unrelated entries remain intact.
	verifyCoherentRelease(t, v1Dir, "v1.0.0", "release-1", "test readme content\n")
	v1SumsAfter, err := os.ReadFile(filepath.Join(v1Dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v1SumsBefore, v1SumsAfter) {
		t.Errorf("v1.0.0 SHA256SUMS changed after building v1.1.0-rc.1")
	}
	assertFileContent(t, unrelatedFile, "keep me")
	assertFileContent(t, unrelatedDirFile, "still here")
}

func TestRetryReplacesExistingReleaseSafely(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("attempt-1"),
	}); err != nil {
		t.Fatalf("first build: %v", err)
	}
	v1Dir := filepath.Join(out, "v1.0.0")
	sums1, err := os.ReadFile(filepath.Join(v1Dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}

	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("attempt-2"),
	}); err != nil {
		t.Fatalf("retry build: %v", err)
	}
	verifyCoherentRelease(t, v1Dir, "v1.0.0", "attempt-2", "readme\n")
	assertNoTempArtifacts(t, out)

	sums2, err := os.ReadFile(filepath.Join(v1Dir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sums1, sums2) {
		t.Errorf("expected retry build to replace archives and checksums")
	}
}

func TestFailedBuildPreservesExistingReleaseAndCleansStage(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("good-release"),
	}); err != nil {
		t.Fatalf("initial build: %v", err)
	}

	failOnFourth := func(version string, tgt target, output string) error {
		if tgt.goos == "darwin" && tgt.goarch == "arm64" {
			return errors.New("simulated compile error")
		}
		return fakeCompiler("broken-release")(version, tgt, output)
	}

	// Failing retry must leave existing v1.0.0 untouched.
	var stdout bytes.Buffer
	err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    &stdout,
		compile:   failOnFourth,
	})
	if err == nil {
		t.Fatal("expected error from failing build, got nil")
	}
	if stdout.Len() != 0 {
		t.Errorf("expected no published paths printed on failure, got %q", stdout.String())
	}
	verifyCoherentRelease(t, filepath.Join(out, "v1.0.0"), "v1.0.0", "good-release", "readme\n")
	assertNoTempArtifacts(t, out)

	// Failing first-time build for v2.0.0 must not create out/v2.0.0 or leave temp dirs.
	err = build("v2.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   failOnFourth,
	})
	if err == nil {
		t.Fatal("expected error from failing v2.0.0 build, got nil")
	}
	if _, statErr := os.Stat(filepath.Join(out, "v2.0.0")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("v2.0.0 directory should not exist after failed build")
	}
	assertNoTempArtifacts(t, out)
}

func TestPublishRenameFailureRollsBackExistingRelease(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("original"),
	}); err != nil {
		t.Fatalf("initial build: %v", err)
	}

	targetDir := filepath.Join(out, "v1.0.0")
	injected := errors.New("simulated publish rename failure")
	failedOnce := false
	flakyRename := func(oldpath, newpath string) error {
		// Allow moving existing targetDir -> backupDir, fail moving stageDir -> targetDir,
		// then allow rollback backupDir -> targetDir.
		if !failedOnce && newpath == targetDir && strings.Contains(filepath.Base(oldpath), ".serve0-package-stage-") {
			failedOnce = true
			return injected
		}
		return os.Rename(oldpath, newpath)
	}

	err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("replacement"),
		rename:    flakyRename,
	})
	if !errors.Is(err, injected) {
		t.Fatalf("expected injected error, got %v", err)
	}
	verifyCoherentRelease(t, targetDir, "v1.0.0", "original", "readme\n")
	assertNoTempArtifacts(t, out)
}

func TestPublishRefusesNonReleaseTarget(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	// Case 1: regular file at <out>/<version>.
	fileTarget := filepath.Join(out, "v1.0.0")
	if err := os.WriteFile(fileTarget, []byte("precious"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := build("v1.0.0", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("payload"),
	}); err == nil {
		t.Fatal("expected error when target is a regular file")
	}
	assertFileContent(t, fileTarget, "precious")
	assertNoTempArtifacts(t, out)

	// Case 2: directory containing an unrelated file.
	dirTarget := filepath.Join(out, "v1.0.1")
	if err := os.MkdirAll(dirTarget, 0755); err != nil {
		t.Fatal(err)
	}
	// A similarly named archive for a custom target belongs to the user.
	unrelated := filepath.Join(dirTarget, "serve0_v1.0.1_custom.zip")
	if err := os.WriteFile(unrelated, []byte("do not delete"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := build("v1.0.1", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("payload"),
	}); err == nil {
		t.Fatal("expected error when target directory contains unrelated file")
	}
	assertFileContent(t, unrelated, "do not delete")
	assertNoTempArtifacts(t, out)

	// Case 3: directory containing a nested subdirectory.
	nestedTarget := filepath.Join(out, "v1.0.2")
	nestedSub := filepath.Join(nestedTarget, "sub")
	if err := os.MkdirAll(nestedSub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := build("v1.0.2", out, buildOptions{
		sourceDir: src,
		stdout:    io.Discard,
		compile:   fakeCompiler("payload"),
	}); err == nil {
		t.Fatal("expected error when target directory contains subdirectory")
	}
	if _, err := os.Stat(nestedSub); err != nil {
		t.Errorf("subdirectory should have been preserved: %v", err)
	}
	assertNoTempArtifacts(t, out)

	// Case 4: symlink at <out>/<version>.
	realDir := filepath.Join(out, "real-dir")
	if err := os.MkdirAll(realDir, 0755); err != nil {
		t.Fatal(err)
	}
	linkTarget := filepath.Join(out, "v1.0.3")
	if err := os.Symlink(realDir, linkTarget); err == nil {
		if err := build("v1.0.3", out, buildOptions{
			sourceDir: src,
			stdout:    io.Discard,
			compile:   fakeCompiler("payload"),
		}); err == nil {
			t.Fatal("expected error when target is a symlink")
		}
		info, lstatErr := os.Lstat(linkTarget)
		if lstatErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("symlink %s should have been preserved", linkTarget)
		}
		assertNoTempArtifacts(t, out)
	}
}

func TestConcurrentBuildsSameVersion(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		id := fmt.Sprintf("worker-%d", i)
		go func(tag string) {
			defer wg.Done()
			<-start
			errs <- build("v1.0.0", out, buildOptions{
				sourceDir: src,
				stdout:    io.Discard,
				compile:   fakeCompiler(tag),
			})
		}(id)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent build failed: %v", err)
		}
	}

	assertNoTempArtifacts(t, out)

	// Determine which worker won and verify ALL 6 archives and SHA256SUMS belong coherently to that worker.
	v1Dir := filepath.Join(out, "v1.0.0")
	firstZip := filepath.Join(v1Dir, "serve0_v1.0.0_linux_amd64.zip")
	firstPayload := readZipEntry(t, firstZip, "serve0")
	winner, _, ok := strings.Cut(firstPayload, ":")
	if !ok || !strings.HasPrefix(winner, "worker-") {
		t.Fatalf("unexpected payload %q in %s", firstPayload, firstZip)
	}
	verifyCoherentRelease(t, v1Dir, "v1.0.0", winner, "readme\n")
}

func TestConcurrentBuildsDifferentVersions(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	versions := []string{"v1.0.0", "v1.1.0", "v1.2.0-rc.1"}
	var wg sync.WaitGroup
	errs := make(chan error, len(versions))

	for _, v := range versions {
		wg.Add(1)
		go func(ver string) {
			defer wg.Done()
			errs <- build(ver, out, buildOptions{
				sourceDir: src,
				stdout:    io.Discard,
				compile:   fakeCompiler("build-" + ver),
			})
		}(v)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent distinct-version build failed: %v", err)
		}
	}
	assertNoTempArtifacts(t, out)
	for _, v := range versions {
		verifyCoherentRelease(t, filepath.Join(out, v), v, "build-"+v, "readme\n")
	}
}

func TestPublishLockTimeoutCleansStage(t *testing.T) {
	src := fakeSourceDir(t, "readme\n")
	out := t.TempDir()

	lockDir := filepath.Join(out, ".serve0-package-lock-v1.0.0")
	if err := os.Mkdir(lockDir, 0700); err != nil {
		t.Fatal(err)
	}

	err := build("v1.0.0", out, buildOptions{
		sourceDir:   src,
		stdout:      io.Discard,
		compile:     fakeCompiler("blocked"),
		lockTimeout: 40 * time.Millisecond,
	})
	if err == nil || !strings.Contains(err.Error(), "publish lock") {
		t.Fatalf("expected publish lock timeout error, got %v", err)
	}

	// Stage dir must be cleaned up; only the pre-created lock dir should remain.
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != ".serve0-package-lock-v1.0.0" {
		t.Errorf("unexpected entries in %s: %v", out, entryNames(entries))
	}
}

func fakeSourceDir(t *testing.T, readme string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fakeCompiler(tag string) func(version string, tgt target, output string) error {
	return func(version string, tgt target, output string) error {
		payload := fmt.Sprintf("%s:%s:%s:%s", tag, version, tgt.goos, tgt.goarch)
		return os.WriteFile(output, []byte(payload), 0755)
	}
}

func verifyCoherentRelease(t *testing.T, dir, version, tag, wantReadme string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read release dir %s: %v", dir, err)
	}
	if len(entries) != len(targets)+1 {
		t.Fatalf("release dir %s has %d entries (%v), want %d", dir, len(entries), entryNames(entries), len(targets)+1)
	}

	var wantSums strings.Builder
	for _, tgt := range targets {
		name := fmt.Sprintf("serve0_%s_%s_%s.zip", version, tgt.goos, tgt.goarch)
		zipPath := filepath.Join(dir, name)
		data, err := os.ReadFile(zipPath)
		if err != nil {
			t.Fatalf("read archive %s: %v", zipPath, err)
		}
		fmt.Fprintf(&wantSums, "%x  %s\n", sha256.Sum256(data), name)

		wantBinary := fmt.Sprintf("%s:%s:%s:%s", tag, version, tgt.goos, tgt.goarch)
		verifyArchiveEntries(t, zipPath, tgt.executable, wantBinary, wantReadme)
	}

	gotSums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
	}
	if string(gotSums) != wantSums.String() {
		t.Errorf("SHA256SUMS mismatch in %s:\ngot:\n%s\nwant:\n%s", dir, string(gotSums), wantSums.String())
	}
}

func verifyArchiveEntries(t *testing.T, zipPath, executable, wantBinary, wantReadme string) {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip %s: %v", zipPath, err)
	}
	defer zr.Close()
	if len(zr.File) != 2 {
		t.Fatalf("zip %s has %d entries, want 2", zipPath, len(zr.File))
	}
	check := func(f *zip.File, wantName, wantContent string, wantMode os.FileMode) {
		if f.Name != wantName {
			t.Errorf("zip %s entry name = %q, want %q", zipPath, f.Name, wantName)
		}
		if f.Mode().Perm() != wantMode {
			t.Errorf("zip %s entry %s mode = %o, want %o", zipPath, f.Name, f.Mode().Perm(), wantMode)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s in %s: %v", f.Name, zipPath, err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("read %s in %s: %v", f.Name, zipPath, err)
		}
		if string(got) != wantContent {
			t.Errorf("zip %s entry %s content = %q, want %q", zipPath, f.Name, string(got), wantContent)
		}
	}
	check(zr.File[0], executable, wantBinary, 0755)
	check(zr.File[1], "README.md", wantReadme, 0644)
}

func readZipEntry(t *testing.T, zipPath, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip %s: %v", zipPath, err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			b, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
	t.Fatalf("entry %s not found in %s", name, zipPath)
	return ""
}

func assertPrintedPaths(t *testing.T, stdout, dir, version string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != len(targets) {
		t.Fatalf("printed %d paths, want %d: %q", len(lines), len(targets), stdout)
	}
	for i, tgt := range targets {
		want := filepath.Join(dir, fmt.Sprintf("serve0_%s_%s_%s.zip", version, tgt.goos, tgt.goarch))
		if lines[i] != want {
			t.Errorf("stdout line %d = %q, want %q", i, lines[i], want)
		}
	}
}

func assertNoTempArtifacts(t *testing.T, out string) {
	t.Helper()
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".serve0-package-") {
			t.Errorf("unexpected temporary entry left in %s: %s", out, entry.Name())
		}
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s content = %q, want %q", path, string(got), want)
	}
}

func entryNames(entries []os.DirEntry) []string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}
