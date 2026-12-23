package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckBundle(t *testing.T) {
	dir := t.TempDir()
	pair := []suite{{binary: "room"}, {binary: "render"}}
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("renderroom")))
	write := func(s suite, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, s.executable()), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(pair[0], "room")
	if checkBundle(dir, pair, expected) == nil {
		t.Fatal("accepted missing executable")
	}
	write(pair[1], "render")
	if err := checkBundle(dir, pair, expected); err != nil {
		t.Fatal(err)
	}
	write(pair[0], "older room")
	if checkBundle(dir, pair, expected) == nil {
		t.Fatal("accepted mixed revisions")
	}
}
