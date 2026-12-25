package sift

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeFakeRclone(t *testing.T, dir string, scriptBody string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake rclone script test runs on macOS/Linux")
	}
	p := filepath.Join(dir, "fake-rclone")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+scriptBody+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRcloneValidationAndParsing(t *testing.T) {
	for _, good := range []string{"r2", "my_nas", "s3.prod", "drive-1", "r2:"} {
		if err := ValidateRcloneRemote(good); err != nil {
			t.Fatalf("expected valid remote %q, got %v", good, err)
		}
	}
	for _, bad := range []string{"", "--exec", "-v", "a:b", "../evil", "bad remote", "x/y"} {
		if err := ValidateRcloneRemote(bad); err == nil {
			t.Fatalf("expected invalid remote %q rejected", bad)
		}
	}

	rems := parseRcloneRemotesLong("\n# comment\nr2:          s3\nnas:         webdav\n-bad:        s3\nmy-drive:    drive\n")
	if len(rems) != 3 || rems[0].Name != "r2" || rems[0].Type != "s3" || rems[1].Name != "nas" || rems[2].Name != "my-drive" {
		t.Fatalf("unexpected parsed remotes: %+v", rems)
	}

	segs := SanitizeCloudFolderSegments("/Sift/Archive/", []string{"Sift", "B站", "..", "a:b/c\x00d"})
	if got := strings.Join(segs, "/"); got != "Sift/Archive/B站/ab/cd" {
		t.Fatalf("SanitizeCloudFolderSegments = %q, want Sift/Archive/B站/ab/cd", got)
	}
	segsCustom := SanitizeCloudFolderSegments("MyArchive/Media", []string{"Sift", "YouTube"})
	if got := strings.Join(segsCustom, "/"); got != "MyArchive/Media/YouTube" {
		t.Fatalf("SanitizeCloudFolderSegments custom base = %q, want MyArchive/Media/YouTube", got)
	}
}

func TestRcloneProviderEndToEndProgressFailureCancelAndConcurrency(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fake rclone script test")
	}
	d := t.TempDir()
	argsLog := filepath.Join(d, "args.log")
	activeDir := filepath.Join(d, "active")
	_ = os.MkdirAll(activeDir, 0o755)

	fakeBin := writeFakeRclone(t, d, `
echo "$@" >> "`+argsLog+`"
for a in "$@"; do
  case "$a" in
    version) echo "rclone v1.76.0-fake"; exit 0 ;;
    listremotes) printf "r2: s3\nnas: webdav\n"; exit 0 ;;
    lsf) exit 0 ;;
  esac
done

case "$*" in
  *"fail-me.mp4"*)
    echo '{"level":"error","msg":"access denied token=supersecret123"}' >&2
    exit 1
    ;;
  *"slow-cancel.mp4"*)
    echo '{"level":"notice","msg":"stats","stats":{"bytes":500,"totalBytes":2000,"speed":500}}' >&2
    sleep 15
    exit 0
    ;;
  *"conc-"*)
    marker="`+activeDir+`/$$"
    touch "$marker"
    trap 'rm -f "$marker"' EXIT
    echo '{"level":"notice","msg":"stats","stats":{"bytes":100,"totalBytes":200,"speed":1000}}' >&2
    sleep 0.35
    echo '{"level":"notice","msg":"stats","stats":{"bytes":200,"totalBytes":200,"speed":1000}}' >&2
    exit 0
    ;;
  *)
    echo '{"level":"notice","msg":"stats","stats":{"bytes":1024,"totalBytes":4096,"speed":2048}}' >&2
    echo '{"level":"notice","msg":"stats","stats":{"bytes":4096,"totalBytes":4096,"speed":4096}}' >&2
    exit 0
    ;;
esac
`)

	dlDir := filepath.Join(d, "downloads")
	_ = os.MkdirAll(dlDir, 0o755)
	settings := LoadSettings(d)
	if _, err := settings.Update(map[string]any{
		"download_dir":     dlDir,
		"cloud_provider":   "rclone",
		"rclone_bin":       fakeBin,
		"rclone_remote":    "r2",
		"rclone_base_path": "Sift",
		"speed_limit_kbps": 512,
	}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []string
	rcloneProv := NewRcloneProvider(settings)
	svc := NewCloudSyncService(settings, func(ev string, _ any) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}, rcloneProv)
	defer svc.Shutdown()

	// 1. Status & TestConnection
	st := svc.Status(context.Background(), false)
	if st["ready"] != true || st["activeProvider"] != "rclone" {
		t.Fatalf("expected rclone ready, got %+v", st)
	}
	rcSt := st["rclone"].(map[string]any)
	if rcSt["version"] != "rclone v1.76.0-fake" || rcSt["binPath"] != fakeBin {
		t.Fatalf("unexpected rclone status: %+v", rcSt)
	}
	// Remote status must redact host binPath/configPath
	remSt := svc.Status(context.Background(), true)["rclone"].(map[string]any)
	if _, hasBin := remSt["binPath"]; hasBin {
		t.Fatalf("remote status must hide binPath: %+v", remSt)
	}
	if ok, _, _ := rcloneProv.TestConnection(context.Background()); !ok {
		t.Fatal("expected TestConnection ok")
	}

	waitJob := func(id int64, timeout time.Duration) *CloudJob {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			for _, j := range svc.ListJobs() {
				if j.ID == id && (j.Status == "done" || j.Status == "failed" || j.Status == "canceled") {
					return j
				}
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("job %d timed out", id)
		return nil
	}

	// 2. Single file copyto with keepLocal=true
	f1 := filepath.Join(dlDir, "video.mp4")
	_ = os.WriteFile(f1, make([]byte, 4096), 0o644)
	jid1, err := svc.AddUpload("", f1, []string{"Sift", "YouTube"}, "Test Video", true)
	if err != nil {
		t.Fatal(err)
	}
	done1 := waitJob(jid1, 5*time.Second)
	if done1.Status != "done" || done1.Progress != 1 || done1.RemotePath != "r2:Sift/YouTube/video.mp4" {
		t.Fatalf("unexpected done1: %+v", done1)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("keepLocal=true must keep file: %v", err)
	}

	// Verify --ask-password=false, --bwlimit 512k, and -- were passed to rclone
	logged, _ := os.ReadFile(argsLog)
	logStr := string(logged)
	for _, want := range []string{"--ask-password=false", "--bwlimit 512k", "copyto", "-- " + f1 + " r2:Sift/YouTube/video.mp4"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("expected %q in rclone args:\n%s", want, logStr)
		}
	}

	// 3. PackageDir upload uses `rclone copy` with --exclude *.part
	pkgDir := filepath.Join(dlDir, "[B站-视频] 测试包")
	_ = os.MkdirAll(pkgDir, 0o755)
	_ = os.WriteFile(filepath.Join(pkgDir, "v.mp4"), make([]byte, 500), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "v.srt"), []byte("1\n00:00:00,000 --> 00:00:01,000\nhi\n"), 0o644)
	jidPkg, err := svc.AddUpload("", pkgDir, []string{"Sift", "B站"}, "测试包", true)
	if err != nil {
		t.Fatal(err)
	}
	donePkg := waitJob(jidPkg, 5*time.Second)
	if donePkg.Status != "done" || !donePkg.IsDir || donePkg.RemotePath != "r2:Sift/B站/[B站-视频] 测试包" {
		t.Fatalf("unexpected package job: %+v", donePkg)
	}

	// 4. Failure preserves local file even when keepLocal=false AND redacts secrets
	fFail := filepath.Join(dlDir, "fail-me.mp4")
	_ = os.WriteFile(fFail, []byte("keep-on-fail"), 0o644)
	jidFail, err := svc.AddUpload("", fFail, []string{"Sift"}, "Fail", false)
	if err != nil {
		t.Fatal(err)
	}
	doneFail := waitJob(jidFail, 5*time.Second)
	if doneFail.Status != "failed" || strings.Contains(doneFail.Error, "supersecret123") {
		t.Fatalf("expected failed job with redacted error, got %+v", doneFail)
	}
	if _, err := os.Stat(fFail); err != nil {
		t.Fatalf("failed upload must NEVER delete local file: %v", err)
	}

	// 5. Cancel kills running child cleanly and preserves local file
	fSlow := filepath.Join(dlDir, "slow-cancel.mp4")
	_ = os.WriteFile(fSlow, make([]byte, 2000), 0o644)
	jidSlow, err := svc.AddUpload("", fSlow, []string{"Sift"}, "Slow", false)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(250 * time.Millisecond)
	svc.CancelJob(jidSlow)
	doneSlow := waitJob(jidSlow, 5*time.Second)
	if doneSlow.Status != "canceled" {
		t.Fatalf("expected canceled status, got %+v", doneSlow)
	}
	if _, err := os.Stat(fSlow); err != nil {
		t.Fatalf("canceled upload must NEVER delete local file: %v", err)
	}

	// 6. Bounded concurrency <= 2 across 5 simultaneous jobs
	var maxSeen atomic.Int32
	stopPoll := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopPoll:
				return
			default:
				entries, _ := os.ReadDir(activeDir)
				cur := int32(len(entries))
				for {
					old := maxSeen.Load()
					if cur <= old || maxSeen.CompareAndSwap(old, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
	}()
	var cids []int64
	for i := 0; i < 5; i++ {
		fp := filepath.Join(dlDir, "conc-"+string(rune('a'+i))+".mp4")
		_ = os.WriteFile(fp, make([]byte, 200), 0o644)
		id, err := svc.AddUpload("", fp, []string{"Sift"}, "Conc", true)
		if err != nil {
			t.Fatal(err)
		}
		cids = append(cids, id)
	}
	for _, id := range cids {
		j := waitJob(id, 10*time.Second)
		if j.Status != "done" {
			t.Fatalf("concurrent job %d failed: %+v", id, j)
		}
	}
	close(stopPoll)
	if peak := maxSeen.Load(); peak > cloudMaxConcurrent {
		t.Fatalf("concurrency exceeded cap %d: observed %d", cloudMaxConcurrent, peak)
	}
}
