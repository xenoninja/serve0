// Command package builds deterministic release ZIPs using only the standard library.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type target struct {
	goos       string
	goarch     string
	executable string
}

var targets = []target{
	{goos: "linux", goarch: "amd64", executable: "serve0"},
	{goos: "linux", goarch: "arm64", executable: "serve0"},
	{goos: "darwin", goarch: "amd64", executable: "serve0"},
	{goos: "darwin", goarch: "arm64", executable: "serve0"},
	{goos: "windows", goarch: "amd64", executable: "serve0.exe"},
	{goos: "windows", goarch: "arm64", executable: "serve0.exe"},
}

func (t target) archiveName(version string) string {
	return fmt.Sprintf("serve0_%s_%s_%s.zip", version, t.goos, t.goarch)
}

type buildOptions struct {
	sourceDir   string
	stdout      io.Writer
	compile     func(version string, t target, output string) error
	rename      func(oldpath, newpath string) error
	lockTimeout time.Duration
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("package", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.String("version", "", "release version (vMAJOR.MINOR.PATCH, optionally with a prerelease suffix)")
	out := fs.String("out", "dist", "output directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if !validVersion(*version) || *out == "" || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: go run ./cmd/package -version vMAJOR.MINOR.PATCH [-out dist]")
		return 1
	}
	if err := build(*version, *out, buildOptions{stdout: stdout}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// validVersion checks a complete v-prefixed SemVer release version
// (vMAJOR.MINOR.PATCH with an optional SemVer prerelease suffix and no build metadata).
func validVersion(v string) bool {
	if !strings.HasPrefix(v, "v") {
		return false
	}
	core, prerelease, hasPrerelease := strings.Cut(v[1:], "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if !validNumericIdentifier(part) {
			return false
		}
	}
	if !hasPrerelease {
		return true
	}
	if prerelease == "" {
		return false
	}
	for _, id := range strings.Split(prerelease, ".") {
		if !validPrereleaseIdentifier(id) {
			return false
		}
	}
	return true
}

func validNumericIdentifier(s string) bool {
	if s == "" {
		return false
	}
	if len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validPrereleaseIdentifier(s string) bool {
	if s == "" {
		return false
	}
	allDigits := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-':
			allDigits = false
		default:
			return false
		}
	}
	if allDigits {
		return len(s) == 1 || s[0] != '0'
	}
	return true
}

func build(version, out string, opts buildOptions) error {
	if !validVersion(version) {
		return fmt.Errorf("invalid release version %q", version)
	}
	if out == "" {
		return errors.New("output directory must not be empty")
	}
	if opts.sourceDir == "" {
		opts.sourceDir = "."
	}
	if opts.stdout == nil {
		opts.stdout = os.Stdout
	}
	if opts.compile == nil {
		opts.compile = defaultCompiler(opts.sourceDir)
	}
	if opts.rename == nil {
		opts.rename = os.Rename
	}
	if opts.lockTimeout <= 0 {
		opts.lockTimeout = 10 * time.Second
	}

	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	targetDir := filepath.Join(out, version)
	if err := checkTarget(targetDir, version); err != nil {
		return err
	}

	buildTemp, err := os.MkdirTemp("", "serve0-package-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(buildTemp)

	// Stage release output in out so final publication stays on the same filesystem.
	stageDir, err := os.MkdirTemp(out, ".serve0-package-stage-"+version+"-")
	if err != nil {
		return err
	}
	defer func() {
		if stageDir != "" {
			_ = os.RemoveAll(stageDir)
		}
	}()

	readmePath := filepath.Join(opts.sourceDir, "README.md")
	var sums strings.Builder
	archiveNames := make([]string, 0, len(targets))
	for _, t := range targets {
		binary := filepath.Join(buildTemp, fmt.Sprintf("%s_%s_%s", t.goos, t.goarch, t.executable))
		if err := opts.compile(version, t, binary); err != nil {
			return err
		}
		name := t.archiveName(version)
		stagedArchive := filepath.Join(stageDir, name)
		if err := archive(stagedArchive, binary, readmePath, t.executable); err != nil {
			return err
		}
		data, err := os.ReadFile(stagedArchive)
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
		archiveNames = append(archiveNames, name)
	}
	if err := os.WriteFile(filepath.Join(stageDir, "SHA256SUMS"), []byte(sums.String()), 0644); err != nil {
		return err
	}
	if err := os.Chmod(stageDir, 0755); err != nil {
		return err
	}

	if err := publishDir(out, version, stageDir, targetDir, opts.rename, opts.lockTimeout); err != nil {
		return err
	}
	stageDir = ""

	for _, name := range archiveNames {
		fmt.Fprintln(opts.stdout, filepath.Join(targetDir, name))
	}
	return nil
}

func defaultCompiler(sourceDir string) func(version string, t target, output string) error {
	return func(version string, t target, output string) error {
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid= -X main.version="+version, "-o", output, ".")
		cmd.Dir = sourceDir
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t.goos, "GOARCH="+t.goarch,
			"GOAMD64=v1", "GOARM64=v8.0", "GOFLAGS=", "GOEXPERIMENT=")
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("build %s/%s: %w\n%s", t.goos, t.goarch, err, output)
		}
		return nil
	}
}

func checkTarget(targetDir, version string) error {
	info, err := os.Lstat(targetDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return checkExistingTarget(targetDir, version, info)
}

func checkExistingTarget(targetDir, version string, info os.FileInfo) error {
	if !info.Mode().IsDir() {
		return fmt.Errorf("target path %s exists and is not a directory", targetDir)
	}
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !isReleaseEntry(entry, version) {
			return fmt.Errorf("refusing to replace %s: contains unexpected entry %q", targetDir, entry.Name())
		}
	}
	return nil
}

func isReleaseEntry(entry os.DirEntry, version string) bool {
	if !entry.Type().IsRegular() {
		return false
	}
	name := entry.Name()
	if name == "SHA256SUMS" {
		return true
	}
	for _, t := range targets {
		if name == t.archiveName(version) {
			return true
		}
	}
	return false
}

func acquirePublishLock(lockDir string, timeout time.Duration) (func(), error) {
	deadline := time.Now().Add(timeout)
	backoff := 5 * time.Millisecond
	for {
		err := os.Mkdir(lockDir, 0700)
		if err == nil {
			return func() {
				_ = os.Remove(lockDir)
			}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("acquire publish lock %s: %w", lockDir, err)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for publish lock %s", lockDir)
		}
		time.Sleep(backoff)
		if backoff < 50*time.Millisecond {
			backoff *= 2
		}
	}
}

func publishDir(out, version, stageDir, targetDir string, rename func(string, string) error, lockTimeout time.Duration) error {
	lockDir := filepath.Join(out, ".serve0-package-lock-"+version)
	unlock, err := acquirePublishLock(lockDir, lockTimeout)
	if err != nil {
		return err
	}
	defer unlock()

	info, err := os.Lstat(targetDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := rename(stageDir, targetDir); err != nil {
				return fmt.Errorf("publish %s: %w", targetDir, err)
			}
			return nil
		}
		return err
	}
	if err := checkExistingTarget(targetDir, version, info); err != nil {
		return err
	}

	backupParent, err := os.MkdirTemp(out, ".serve0-package-backup-"+version+"-")
	if err != nil {
		return err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			_ = os.RemoveAll(backupParent)
		}
	}()

	backupDir := filepath.Join(backupParent, version)
	if err := rename(targetDir, backupDir); err != nil {
		return fmt.Errorf("move existing release %s aside: %w", targetDir, err)
	}
	if err := rename(stageDir, targetDir); err != nil {
		if restoreErr := rename(backupDir, targetDir); restoreErr != nil {
			keepBackup = true
			return fmt.Errorf("publish %s: %w (rollback from %s failed: %v)", targetDir, err, backupDir, restoreErr)
		}
		return fmt.Errorf("publish %s: %w", targetDir, err)
	}
	if err := os.RemoveAll(backupParent); err != nil {
		return fmt.Errorf("cleanup previous release backup %s: %w", backupParent, err)
	}
	return nil
}

func archive(path, binary, readme, executable string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := zip.NewWriter(f)
	for _, entry := range []struct {
		source, name string
		mode         os.FileMode
	}{
		{binary, executable, 0755},
		{readme, "README.md", 0644},
	} {
		data, err := os.ReadFile(entry.source)
		if err != nil {
			return err
		}
		// Fixed ordering, zero timestamps and stored bytes avoid host metadata
		// and compression differences in the package.
		h := &zip.FileHeader{Name: entry.name, Method: zip.Store}
		h.SetMode(entry.mode)
		dst, err := w.CreateHeader(h)
		if err != nil {
			return err
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return f.Close()
}
