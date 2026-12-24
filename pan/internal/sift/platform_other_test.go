//go:build !darwin && !windows

package sift

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrashFileLinuxFallbackRemovesFileAndDirectory(t *testing.T) {
	// Force PATH empty so `gio` is not found and os.RemoveAll fallback is exercised deterministically.
	t.Setenv("PATH", "")

	dir := t.TempDir()
	f := filepath.Join(dir, "sample.mp4")
	if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := TrashFile(f); err != nil {
		t.Fatalf("TrashFile(file) err: %v", err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatal("expected file removed")
	}

	sub := filepath.Join(dir, "nested-dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := TrashFile(sub); err != nil {
		t.Fatalf("TrashFile(dir) err: %v", err)
	}
	if _, err := os.Stat(sub); !os.IsNotExist(err) {
		t.Fatal("expected directory removed")
	}

	// Non-existent path should be a no-op
	if err := TrashFile(filepath.Join(dir, "does-not-exist")); err != nil {
		t.Fatalf("TrashFile(missing) err: %v", err)
	}
}

func TestLinuxRevealInFolderHandlesDirectoryAndFile(t *testing.T) {
	binDir := t.TempDir()
	outLog := filepath.Join(binDir, "xdg-open.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$1\" >> " + outLog + "\n"
	xdgPath := filepath.Join(binDir, "xdg-open")
	if err := os.WriteFile(xdgPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	if err := OpenPath("   "); err != nil {
		t.Fatalf("OpenPath(blank) err: %v", err)
	}
	if err := RevealInFolder("   "); err != nil {
		t.Fatalf("RevealInFolder(blank) err: %v", err)
	}
	if err := OpenURL("   "); err != nil {
		t.Fatalf("OpenURL(blank) err: %v", err)
	}

	root := t.TempDir()
	pkgDir := filepath.Join(root, "[B站-视频] 测试目录")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(pkgDir, "视频.mp4")
	if err := os.WriteFile(filePath, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Revealing a directory must open the directory itself (not its parent)
	if err := RevealInFolder(pkgDir); err != nil {
		t.Fatalf("RevealInFolder(dir) err: %v", err)
	}
	// Revealing a file must open its containing directory
	if err := RevealInFolder(filePath); err != nil {
		t.Fatalf("RevealInFolder(file) err: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var lines []string
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(outLog); err == nil {
			lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) >= 2 {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(lines) != 2 || lines[0] != pkgDir || lines[1] != pkgDir {
		t.Fatalf("expected xdg-open called twice with %q, got %v", pkgDir, lines)
	}
}
