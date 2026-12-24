package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

func (s suite) executable() string {
	name := s.binary + ".test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// Match the C-locale glob in bundle.sh. Verify the full set before starting
// the first GPU test, including when a previous extraction was interrupted.
func checkBundle(dir string, suites []suite, expected string) error {
	names := make([]string, 0, len(suites))
	for _, s := range suites {
		names = append(names, s.executable())
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		_, err = io.Copy(h, f)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return errors.New("test executables do not match this launcher, extract the complete bundle together")
	}
	return nil
}
