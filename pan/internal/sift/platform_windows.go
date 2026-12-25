//go:build windows

package sift

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func hideCmd(c *exec.Cmd) *exec.Cmd {
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.HideWindow = true
	return c
}

// HideCmd hides the console window for child processes on Windows.
func HideCmd(c *exec.Cmd) *exec.Cmd { return hideCmd(c) }

// OpenPath opens a local file or directory via ShellExecuteW directly (native UTF-16,
// bypassing cmd.exe so paths with &, ^, %, (), spaces, or CJK characters never break).
func OpenPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil
	}
	cleaned := filepath.Clean(stripWindowsExtendedPath(p))
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(cleaned)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}

func RevealInFolder(p string) error {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil
	}
	cleaned := filepath.Clean(stripWindowsExtendedPath(p))
	if info, err := os.Stat(cleaned); err == nil && info.IsDir() {
		return OpenPath(cleaned)
	}
	cmd := hideCmd(exec.Command("explorer.exe"))
	cmd.SysProcAttr.CmdLine = explorerSelectCmdLine(cleaned)
	return cmd.Start()
}

func OpenURL(u string) error {
	u = strings.TrimSpace(u)
	if u == "" {
		return nil
	}
	return hideCmd(exec.Command("rundll32", "url.dll,FileProtocolHandler", u)).Start()
}

func TrashFile(p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	return os.RemoveAll(p)
}

func PlayDoneSound() {}

func detectOSProxy() string {
	out, err := hideCmd(exec.Command("reg", "query",
		`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "/v", "ProxyEnable")).Output()
	if err != nil || !strings.Contains(string(out), "0x1") {
		return ""
	}
	out2, err := hideCmd(exec.Command("reg", "query",
		`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "/v", "ProxyServer")).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out2), "\n") {
		if strings.Contains(line, "ProxyServer") {
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				val := fields[len(fields)-1]
				if !strings.Contains(val, "://") {
					return "http://" + val
				}
				return val
			}
		}
	}
	return ""
}

func detectDefaultBrowserHint() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := hideCmd(exec.CommandContext(ctx, "reg.exe", "query",
		`HKCU\Software\Microsoft\Windows\Shell\Associations\UrlAssociations\https\UserChoice`, "/v", "ProgId")).Output()
	if err != nil {
		return ""
	}
	name := strings.ToLower(string(out))
	switch {
	case strings.Contains(name, "edge"):
		return "edge"
	case strings.Contains(name, "brave"):
		return "brave"
	case strings.Contains(name, "chrome"):
		return "chrome"
	}
	return ""
}

// On Windows closing the browser window exits the process directly, so no separate window polling is needed.
func processHasOpenWindow(_ context.Context, _ int) (bool, bool) { return false, false }

// gracefulQuitPID sends a polite WM_CLOSE via taskkill (without /F) so Chromium flushes Cookies/LocalStorage cleanly.
func gracefulQuitPID(pid int) {
	if pid <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = hideCmd(exec.CommandContext(ctx, "taskkill.exe", "/PID", strconv.Itoa(pid))).Run()
}
