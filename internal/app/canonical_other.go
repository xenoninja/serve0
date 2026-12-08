//go:build !windows

package app

import (
	"fmt"
	"os"
)

func verifySymlinkComponent(*os.Root, string, os.FileInfo) error {
	return nil
}

func verifyOpenedDir(next *os.Root, expected os.FileInfo) error {
	opened, err := next.Stat(".")
	if err != nil || !os.SameFile(expected, opened) {
		return fmt.Errorf("preview directory changed while opening page")
	}
	return nil
}

func verifyOpenedFile(f *os.File, expected os.FileInfo) error {
	opened, err := f.Stat()
	if err != nil || !os.SameFile(expected, opened) {
		return fmt.Errorf("preview page changed while opening")
	}
	return nil
}
