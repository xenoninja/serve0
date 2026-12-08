package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// previewPage retains the preview directory even if its original pathname changes.
type previewPage struct {
	root *os.Root
	name string
}

func selectPage(path string) (*previewPage, error) {
	directory, name, err := splitPagePath(path)
	if err != nil {
		return nil, fmt.Errorf("preview page %q: %w", path, err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("preview page %q: %w", path, err)
	}
	page := &previewPage{root: root, name: name}
	f, err := page.open()
	if err != nil {
		root.Close()
		return nil, fmt.Errorf("preview page %q: %w", path, err)
	}
	f.Close()
	return page, nil
}

// Split without cleaning so the OS resolves parent components natively,
// including symlinks before ".." on Unix, and trailing separators fail.
func splitPagePath(path string) (string, string, error) {
	if path == "" {
		return "", "", fmt.Errorf("page must be a regular file")
	}
	vol := filepath.VolumeName(path)
	directory, name := filepath.Split(path)
	if name == "" || name == "." || name == ".." {
		return "", "", fmt.Errorf("page must be a regular file")
	}
	if len(directory) == len(vol) {
		directory += "."
	}
	return directory, name, nil
}

func (p *previewPage) open() (*os.File, error) {
	return p.openPath(p.name)
}

// Walk one component at a time, retaining directory handles. Identity checks
// prevent a concurrent symlink replacement from changing the validated target.
func (p *previewPage) openPath(path string) (*os.File, error) {
	parts, err := p.pathParts(path)
	if err != nil {
		return nil, err
	}
	directories := []*os.Root{p.root}
	links := 0
	for len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(directories) == 1 {
				return nil, fmt.Errorf("page is outside the preview directory")
			}
			directories = directories[:len(directories)-1]
			continue
		}
		current := directories[len(directories)-1]
		info, err := current.Lstat(part)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > 40 {
				return nil, fmt.Errorf("too many page symlinks")
			}
			if err := verifySymlinkComponent(current, part, info); err != nil {
				return nil, err
			}
			target, err := current.Readlink(part)
			if err != nil {
				return nil, err
			}
			targetParts, err := p.pathParts(target)
			if err != nil {
				return nil, err
			}
			if filepath.IsAbs(target) {
				directories = directories[:1]
			}
			// Resolve the target before processing its remaining parent components.
			parts = append(targetParts, parts...)
			continue
		}
		if len(parts) > 0 {
			if !info.IsDir() {
				return nil, fmt.Errorf("page path component must be a directory")
			}
			next, err := current.OpenRoot(part)
			if err != nil {
				return nil, err
			}
			defer next.Close()
			if err := verifyOpenedDir(next, info); err != nil {
				return nil, err
			}
			directories = append(directories, next)
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("page must be a regular file")
		}
		f, err := current.Open(part)
		if err != nil {
			return nil, err
		}
		if err := verifyOpenedFile(f, info); err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	return nil, fmt.Errorf("page must be a regular file")
}

// Split without cleaning: a symlink before ".." changes which parent it names.
func (p *previewPage) pathParts(path string) ([]string, error) {
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) {
		var err error
		path, err = p.relativeTarget(path)
		if err != nil {
			return nil, err
		}
	} else if filepath.VolumeName(path) != "" || strings.HasPrefix(path, string(filepath.Separator)) {
		return nil, fmt.Errorf("page is outside the preview directory")
	}
	if hiddenPath(path) {
		return nil, fmt.Errorf("hidden preview paths are not served")
	}
	parts := strings.Split(path, string(filepath.Separator))
	for _, part := range parts {
		if part != "" && part != "." && part != ".." && !filepath.IsLocal(part) {
			return nil, fmt.Errorf("page is outside the preview directory")
		}
	}
	return parts, nil
}

// Find the first prefix naming the held preview directory. Directory identity
// handles symlink aliases and Windows short names without cleaning the remaining
// target: hidden components and symlink/.. hops still go through openPath.
func (p *previewPage) relativeTarget(path string) (string, error) {
	rootInfo, err := p.root.Stat(".")
	if err != nil {
		return "", err
	}
	start := len(filepath.VolumeName(path)) + 1
	for end := start; end <= len(path); end++ {
		if end != start && end != len(path) && path[end] != filepath.Separator {
			continue
		}
		info, err := os.Stat(path[:end])
		if err != nil {
			return "", err
		}
		if os.SameFile(rootInfo, info) {
			return strings.TrimPrefix(path[end:], string(filepath.Separator)), nil
		}
	}
	return "", fmt.Errorf("page is outside the preview directory")
}

func hiddenPath(path string) bool {
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if hiddenComponent(part) {
			return true
		}
	}
	return false
}

func hiddenComponent(part string) bool {
	return strings.HasPrefix(part, ".") && part != "." && part != ".."
}
