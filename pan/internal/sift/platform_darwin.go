//go:build darwin

package sift

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func HideCmd(c *exec.Cmd) *exec.Cmd { return c }

func OpenPath(p string) error {
	if p == "" {
		return nil
	}
	return exec.Command("open", p).Start()
}

func RevealInFolder(p string) error {
	if p == "" {
		return nil
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return exec.Command("open", p).Start()
	}
	return exec.Command("open", "-R", p).Start()
}

func OpenURL(u string) error {
	if u == "" {
		return nil
	}
	return exec.Command("open", u).Start()
}

func TrashFile(p string) error {
	if _, err := os.Stat("/usr/bin/trash"); err == nil {
		output, err := exec.Command("/usr/bin/trash", "-s", p).CombinedOutput()
		if err != nil {
			return trashCommandError(output, err)
		}
		return nil
	}
	const script = `ObjC.import("Foundation");
function run(argv) {
	const url = $.NSURL.fileURLWithPath(argv[0]);
	const error = Ref();
	if (!$.NSFileManager.defaultManager.trashItemAtURLResultingItemURLError(url, null, error)) {
		throw Error(ObjC.unwrap(error[0].localizedDescription));
	}
}`
	output, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e", script, p).CombinedOutput()
	if err != nil {
		return trashCommandError(output, err)
	}
	return nil
}

func PlayDoneSound() {
	const sound = "/System/Library/Sounds/Glass.aiff"
	if _, err := os.Stat(sound); err == nil {
		_ = exec.Command("afplay", sound).Start()
	}
}

func detectOSProxy() string {
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) == 2 {
			kv[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
		}
	}
	// Prefer HTTP/HTTPS proxy over SOCKS5 when both are enabled (typical for Clash/Surge/Mihomo):
	// HTTP proxies work natively with both yt-dlp and bundled ffmpeg (which cannot use SOCKS5).
	if kv["HTTPSEnable"] == "1" && kv["HTTPSProxy"] != "" && kv["HTTPSPort"] != "" {
		return "http://" + kv["HTTPSProxy"] + ":" + kv["HTTPSPort"]
	}
	if kv["HTTPEnable"] == "1" && kv["HTTPProxy"] != "" && kv["HTTPPort"] != "" {
		return "http://" + kv["HTTPProxy"] + ":" + kv["HTTPPort"]
	}
	if kv["SOCKSEnable"] == "1" && kv["SOCKSProxy"] != "" && kv["SOCKSPort"] != "" {
		return "socks5h://" + kv["SOCKSProxy"] + ":" + kv["SOCKSPort"]
	}
	return ""
}

func detectDefaultBrowserHint() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e",
		`ObjC.import('AppKit'); ObjC.unwrap($.NSWorkspace.sharedWorkspace.URLForApplicationToOpenURL($.NSURL.URLWithString('https://example.com')).lastPathComponent)`,
	).Output()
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

// processHasOpenWindow inspects whether pid owns any standard layer-0 window on macOS
// using CoreGraphics public window metadata (requires neither Accessibility nor Screen Recording).
func processHasOpenWindow(ctx context.Context, pid int) (bool, bool) {
	if pid <= 0 {
		return false, true
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	const script = `ObjC.import("CoreGraphics");
function run(argv) {
	const target = parseInt(argv[0], 10);
	const ref = $.CGWindowListCopyWindowInfo($.kCGWindowListOptionAll | $.kCGWindowListExcludeDesktopElements, 0);
	if (!ref) return "0";
	const list = ObjC.deepUnwrap(ObjC.castRefToObject(ref));
	if (!Array.isArray(list)) return "0";
	for (let i = 0; i < list.length; i++) {
		const w = list[i];
		const b = w.kCGWindowBounds;
		if (w.kCGWindowOwnerPID === target && w.kCGWindowLayer === 0 && b && b.Width > 100 && b.Height > 100) {
			return "1";
		}
	}
	return "0";
}`
	out, err := exec.CommandContext(cctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, strconv.Itoa(pid)).Output()
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) == "1", true
}

// gracefulQuitPID requests a clean AppKit terminate (equivalent to Cmd+Q) for the given PID
// so Chromium flushes Cookies and Local Storage WAL cleanly to disk.
func gracefulQuitPID(pid int) {
	if pid <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const script = `ObjC.import("AppKit");
function run(argv) {
	const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(parseInt(argv[0], 10));
	if (app && !app.isNil()) app.terminate();
}`
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, strconv.Itoa(pid)).Run()
}
