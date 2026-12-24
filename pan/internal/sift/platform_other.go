//go:build !darwin && !windows

package sift

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func HideCmd(c *exec.Cmd) *exec.Cmd { return c }

func OpenPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	return exec.Command("xdg-open", p).Start()
}

func RevealInFolder(p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return exec.Command("xdg-open", p).Start()
	}
	return exec.Command("xdg-open", filepath.Dir(p)).Start()
}

func OpenURL(u string) error {
	if strings.TrimSpace(u) == "" {
		return nil
	}
	return exec.Command("xdg-open", u).Start()
}

// TrashFile moves a file or directory to the Freedesktop Trash via `gio trash`
// when available, and falls back to removing the file/directory directly on
// minimal or headless Linux systems.
func TrashFile(p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if _, err := os.Lstat(p); os.IsNotExist(err) {
		return nil
	}
	if gio, err := exec.LookPath("gio"); err == nil {
		if err := exec.Command(gio, "trash", p).Run(); err == nil {
			return nil
		}
	}
	return os.RemoveAll(p)
}

func PlayDoneSound()        {}
func detectOSProxy() string { return "" }

func detectDefaultBrowserHint() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xdg-settings", "get", "default-web-browser").Output()
	if err != nil {
		return ""
	}
	name := strings.ToLower(string(out))
	switch {
	case strings.Contains(name, "edge"):
		return "edge"
	case strings.Contains(name, "brave"):
		return "brave"
	case strings.Contains(name, "chromium"):
		return "chromium"
	case strings.Contains(name, "chrome"):
		return "chrome"
	}
	return ""
}

// On Linux closing the browser window exits the process directly.
func processHasOpenWindow(_ context.Context, _ int) (bool, bool) { return false, false }

func gracefulQuitPID(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}
