package app

import (
	"fmt"
	"os"
	"strings"
	"unicode/utf16"
)

const (
	initialFinalPathUTF16 = 260
	maxFinalPathUTF16     = 32768 + 16
	maxFinalPathRetries   = 4
)

func readWindowsFinalPath(query func(buf []uint16) (uint32, error)) (string, error) {
	buf := make([]uint16, initialFinalPathUTF16)
	for attempt := 0; attempt < maxFinalPathRetries; attempt++ {
		n, err := query(buf)
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("canonical preview path is empty")
		}
		if n < uint32(len(buf)) {
			return string(utf16.Decode(buf[:n])), nil
		}
		needed := uint64(n) + 1
		if needed > maxFinalPathUTF16 {
			return "", fmt.Errorf("canonical preview path exceeds limit")
		}
		buf = make([]uint16, int(needed))
	}
	return "", fmt.Errorf("canonical preview path changed while querying")
}

// validateWindowsFinalPath checks only the canonical final component of a
// normalized Windows path (such as one returned by GetFinalPathNameByHandleW
// with FILE_NAME_NORMALIZED|VOLUME_NAME_NONE). Ancestor directories above the
// preview root may legitimately begin with a dot, while each component opened
// beneath the preview directory is verified as openPath descends.
func validateWindowsFinalPath(finalPath string) error {
	base, err := windowsFinalComponent(finalPath)
	if err != nil {
		return err
	}
	if hiddenComponent(base) {
		return fmt.Errorf("hidden preview paths are not served")
	}
	return nil
}

func windowsFinalComponent(finalPath string) (string, error) {
	if strings.IndexByte(finalPath, 0) >= 0 {
		return "", fmt.Errorf("invalid canonical preview path")
	}
	trimmed := strings.TrimRight(finalPath, `\/`)
	if trimmed == "" {
		return "", fmt.Errorf("invalid canonical preview path")
	}
	idx := strings.LastIndexAny(trimmed, `\/`)
	base := trimmed[idx+1:]
	if base == "" || base == "." || base == ".." || strings.ContainsRune(base, ':') {
		return "", fmt.Errorf("invalid canonical preview path")
	}
	return base, nil
}

// validateWindowsDirEntry verifies that a symlink component inside an already
// opened parent directory does not resolve to a canonical dot-prefixed name.
func validateWindowsDirEntry(
	part string,
	expected os.FileInfo,
	entries []os.DirEntry,
	sameFile func(os.FileInfo, os.FileInfo) bool,
) error {
	if hiddenComponent(part) {
		return fmt.Errorf("hidden preview paths are not served")
	}
	var (
		identityMatched        bool
		identityExactNonHidden bool
		identityHidden         bool
		exactNonHiddenSymlink  bool
	)
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		if !hiddenComponent(name) && strings.EqualFold(name, part) && entry.Type()&os.ModeSymlink != 0 {
			exactNonHiddenSymlink = true
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !sameFile(expected, info) {
			continue
		}
		identityMatched = true
		if hiddenComponent(name) {
			identityHidden = true
		} else if strings.EqualFold(name, part) {
			identityExactNonHidden = true
		}
	}
	if identityMatched {
		if identityExactNonHidden {
			return nil
		}
		if identityHidden {
			return fmt.Errorf("hidden preview paths are not served")
		}
		return nil
	}
	if exactNonHiddenSymlink {
		return nil
	}
	return fmt.Errorf("canonical preview path could not be verified")
}
