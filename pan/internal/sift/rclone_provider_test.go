package sift

import (
	"context"
	"errors"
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

type fakeCloudProv struct {
	id          string
	supportsDir bool
	label       string
	mu          sync.Mutex
	fail        bool
	seenPaths   []string
}

func (f *fakeCloudProv) ID() string        { return f.id }
func (f *fakeCloudProv) Ready() bool       { return true }
func (f *fakeCloudProv) SupportsDir() bool { return f.supportsDir }
func (f *fakeCloudProv) TargetLabel(_ []string) string {
	return f.label
}
func (f *fakeCloudProv) Status(_ context.Context) map[string]any {
	return map[string]any{"ready": true}
}
func (f *fakeCloudProv) Upload(_ context.Context, localPath string, _ []string, _ func(CloudProgress)) (CloudUploadResult, error) {
	f.mu.Lock()
	f.seenPaths = append(f.seenPaths, localPath)
	shouldFail := f.fail
	f.mu.Unlock()
	if shouldFail {
		return CloudUploadResult{}, errors.New("simulated network error")
	}
	return CloudUploadResult{RemotePath: f.label + "/" + filepath.Base(localPath)}, nil
}

func TestMultiTargetCloudUploadAndSafeBatchCleanup(t *testing.T) {
	d := t.TempDir()
	dlDir := filepath.Join(d, "downloads")
	pkgDir := filepath.Join(dlDir, "[YouTube-视频] Demo")
	_ = os.MkdirAll(pkgDir, 0o755)
	vidFile := filepath.Join(pkgDir, "demo.mp4")
	subFile := filepath.Join(pkgDir, "demo.srt")
	_ = os.WriteFile(vidFile, []byte("video-bytes"), 0o644)
	_ = os.WriteFile(subFile, []byte("sub-bytes"), 0o644)

	settings := LoadSettings(d)
	if _, err := settings.Update(map[string]any{
		"download_dir":     dlDir,
		"cloud_upload":     true,
		"cloud_keep_local": false,
		"cloud_providers":  []string{"quark", "gdrive"},
	}); err != nil {
		t.Fatal(err)
	}

	quarkMock := &fakeCloudProv{id: "quark", supportsDir: true, label: "夸克网盘 · /Sift"}
	gdriveMock := &fakeCloudProv{id: "gdrive", supportsDir: false, label: "Google Drive", fail: true}

	svc := NewCloudSyncService(settings, func(string, any) {}, quarkMock, gdriveMock)
	defer svc.Shutdown()

	st := svc.Status(context.Background(), false)
	if st["enabled"] != true || st["ready"] != true {
		t.Fatalf("expected cloud enabled & ready, got %+v", st)
	}
	if lbl, _ := st["targetLabel"].(string); !strings.Contains(lbl, "夸克网盘") || !strings.Contains(lbl, "Google Drive") {
		t.Fatalf("expected combined targetLabel, got %q", lbl)
	}

	jids, err := svc.AddMultiUpload(nil, vidFile, pkgDir, []string{"Sift", "YouTube"}, "Demo", false)
	if err != nil {
		t.Fatalf("AddMultiUpload failed: %v", err)
	}
	if len(jids) != 2 {
		t.Fatalf("expected 2 jobs queued, got %d", len(jids))
	}

	waitStatus := func(id int64, want string) *CloudJob {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, j := range svc.ListJobs() {
				if j.ID == id && j.Status == want {
					return j
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("job %d did not reach %q in time", id, want)
		return nil
	}

	jQuark := waitStatus(jids[0], "done")
	jGDrive := waitStatus(jids[1], "failed")
	if !jQuark.IsDir || jQuark.Path != pkgDir {
		t.Fatalf("expected quark job to upload package dir %q, got %+v", pkgDir, jQuark)
	}
	if jGDrive.IsDir || jGDrive.Path != vidFile {
		t.Fatalf("expected gdrive job to upload primary file %q, got %+v", vidFile, jGDrive)
	}

	// Because Google Drive failed, local package dir MUST still exist on disk!
	if _, err := os.Stat(pkgDir); err != nil {
		t.Fatalf("local package dir was prematurely trashed before all targets succeeded: %v", err)
	}
	if _, err := os.Stat(vidFile); err != nil {
		t.Fatalf("local video file was prematurely trashed before all targets succeeded: %v", err)
	}

	// Now let Google Drive succeed on retry -> all targets in batch done -> local dir safely cleaned!
	gdriveMock.mu.Lock()
	gdriveMock.fail = false
	gdriveMock.mu.Unlock()
	svc.RetryJob(jids[1])
	waitStatus(jids[1], "done")

	if _, err := os.Stat(pkgDir); !os.IsNotExist(err) {
		t.Fatalf("expected local package dir trashed after ALL targets succeeded, stat err=%v", err)
	}
}

type blockingCloudProv struct {
	id          string
	supportsDir bool
	label       string
	link        string
	ready       atomic.Bool
	block       atomic.Bool
	started     chan struct{}
	onceStarted sync.Once
}

func (b *blockingCloudProv) ID() string        { return b.id }
func (b *blockingCloudProv) Ready() bool       { return b.ready.Load() }
func (b *blockingCloudProv) SupportsDir() bool { return b.supportsDir }
func (b *blockingCloudProv) TargetLabel(_ []string) string {
	return b.label
}
func (b *blockingCloudProv) Status(_ context.Context) map[string]any {
	return map[string]any{"ready": b.ready.Load()}
}
func (b *blockingCloudProv) Upload(ctx context.Context, localPath string, _ []string, _ func(CloudProgress)) (CloudUploadResult, error) {
	if b.started != nil {
		b.onceStarted.Do(func() { close(b.started) })
	}
	if b.block.Load() {
		<-ctx.Done()
		return CloudUploadResult{}, ctx.Err()
	}
	return CloudUploadResult{
		RemotePath: b.label + "/" + filepath.Base(localPath),
		Link:       b.link,
	}, nil
}

func TestCloudSyncPersistenceRestartRecoveryAndHistoryArchive(t *testing.T) {
	d := t.TempDir()
	dlDir := filepath.Join(d, "downloads")
	pkgDir := filepath.Join(dlDir, "[YouTube-视频] RestartDemo")
	_ = os.MkdirAll(pkgDir, 0o755)
	vidFile := filepath.Join(pkgDir, "restart.mp4")
	_ = os.WriteFile(vidFile, []byte("demo-video-bytes"), 0o644)

	missingFile := filepath.Join(dlDir, "will-vanish.mp4")
	_ = os.WriteFile(missingFile, []byte("gone-after-restart"), 0o644)

	hist, err := OpenHistory(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer hist.Close()

	if _, err := hist.AddRecordWithPackage(
		"yt:restart", "Restart Demo", "YouTube", "Channel",
		"https://www.youtube.com/watch?v=restart", "1080P", vidFile, pkgDir, 16, "video", 1, "", "video",
	); err != nil {
		t.Fatal(err)
	}

	settings := LoadSettings(d)
	if _, err := settings.Update(map[string]any{
		"download_dir":     dlDir,
		"cloud_upload":     true,
		"cloud_keep_local": false,
		"cloud_providers":  []string{"quark", "gdrive"},
	}); err != nil {
		t.Fatal(err)
	}

	quark1 := &blockingCloudProv{
		id: "quark", supportsDir: true, label: "夸克网盘 · /Sift",
		link: "https://pan.quark.cn/list#/list/all/fid_demo-RestartDemo",
	}
	quark1.ready.Store(true)

	gdrive1 := &blockingCloudProv{
		id: "gdrive", supportsDir: false, label: "Google Drive",
		link:    "https://drive.google.com/file/d/abc123/view",
		started: make(chan struct{}),
	}
	gdrive1.ready.Store(true)
	gdrive1.block.Store(true)

	svc1 := NewCloudSyncService(settings, func(string, any) {}, quark1, gdrive1)
	svc1.SetPersistence(d, hist)

	jids, err := svc1.AddMultiUpload(nil, vidFile, pkgDir, []string{"Sift", "YouTube"}, "Restart Demo", false)
	if err != nil || len(jids) != 2 {
		t.Fatalf("AddMultiUpload failed: jids=%v err=%v", jids, err)
	}

	// Wait for quark to finish and gdrive to enter Upload BEFORE queueing a third blocking job
	// (cloudMaxConcurrent=2, so queueing two blocking jobs first could starve quark).
	var quarkDone bool
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range svc1.ListJobs() {
			if j.ID == jids[0] && j.Status == "done" {
				quarkDone = true
			}
		}
		if quarkDone {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !quarkDone {
		t.Fatalf("quark job did not finish in time: %+v", svc1.ListJobs())
	}
	select {
	case <-gdrive1.started:
	case <-time.After(5 * time.Second):
		t.Fatal("gdrive job did not start in time")
	}

	// Now queue a single-provider blocking job whose file will disappear before restart.
	vanishID, err := svc1.AddUpload("gdrive", missingFile, []string{"Sift"}, "Vanish", true)
	if err != nil {
		t.Fatalf("AddUpload vanish failed: %v", err)
	}

	// Verify quark archive was already recorded in SQLite, while local dir is still preserved!
	rows := hist.Recent("", 10, nil, "")
	if len(rows) != 1 || len(rows[0].CloudArchives) != 1 || rows[0].CloudArchives[0].Provider != "quark" || rows[0].CloudArchives[0].Link != quark1.link {
		t.Fatalf("expected quark archive recorded in history, got %+v", rows)
	}
	if _, err := os.Stat(pkgDir); err != nil {
		t.Fatalf("local package dir must remain while second target is still running: %v", err)
	}

	// Simulate app restart: Shutdown preserves running/queued jobs on disk as queued.
	svc1.Shutdown()

	if st, err := os.Stat(filepath.Join(d, cloudJobsFileName)); err != nil {
		t.Fatalf("expected %s written on disk: %v", cloudJobsFileName, err)
	} else if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode on %s, got %o", cloudJobsFileName, st.Mode().Perm())
	}

	// Remove missingFile while engine is stopped to test graceful failure on restart.
	_ = os.Remove(missingFile)

	// Recreate service with unblocked gdrive and recover saved jobs.
	quark2 := &blockingCloudProv{id: "quark", supportsDir: true, label: "夸克网盘 · /Sift", link: quark1.link}
	quark2.ready.Store(true)
	gdrive2 := &blockingCloudProv{id: "gdrive", supportsDir: false, label: "Google Drive", link: gdrive1.link}
	gdrive2.ready.Store(true)

	svc2 := NewCloudSyncService(settings, func(string, any) {}, quark2, gdrive2)
	svc2.SetPersistence(d, hist)
	defer svc2.Shutdown()

	if err := svc2.LoadSavedJobs(); err != nil {
		t.Fatalf("LoadSavedJobs failed: %v", err)
	}
	restored := svc2.ListJobs()
	if len(restored) != 3 {
		t.Fatalf("expected 3 restored jobs, got %d: %+v", len(restored), restored)
	}

	svc2.StartSavedJobs()

	// Wait for resumed gdrive job to finish and vanish job to fail cleanly.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var gDone, vFail bool
		for _, j := range svc2.ListJobs() {
			if j.ID == jids[1] && j.Status == "done" {
				gDone = true
			}
			if j.ID == vanishID && j.Status == "failed" {
				vFail = true
			}
		}
		if gDone && vFail {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	var foundGDrive, foundVanish *CloudJob
	for _, j := range svc2.ListJobs() {
		if j.ID == jids[1] {
			cp := *j
			foundGDrive = &cp
		}
		if j.ID == vanishID {
			cp := *j
			foundVanish = &cp
		}
	}
	if foundGDrive == nil || foundGDrive.Status != "done" {
		t.Fatalf("expected resumed gdrive job done, got %+v", foundGDrive)
	}
	if foundVanish == nil || foundVanish.Status != "failed" || foundVanish.Error == "" {
		t.Fatalf("expected missing-file restored job marked failed with error, got %+v", foundVanish)
	}

	// After ALL batch targets succeeded across restart, local pkgDir must now be trashed!
	if _, err := os.Stat(pkgDir); !os.IsNotExist(err) {
		t.Fatalf("expected local package dir trashed after resumed batch completed, stat err=%v", err)
	}

	// SQLite row now contains BOTH quark and gdrive archive entries!
	rows = hist.Recent("", 10, nil, "")
	if len(rows) != 1 || len(rows[0].CloudArchives) != 2 {
		t.Fatalf("expected 2 cloud archives on history row, got %+v", rows)
	}
	if rows[0].Exists {
		t.Fatalf("expected history row Exists=false after local cleanup")
	}

	// ClearDoneJobs removes done jobs while preserving failed jobs for retry.
	cleared := svc2.ClearDoneJobs()
	if cleared != 2 {
		t.Fatalf("expected 2 done jobs cleared, got %d", cleared)
	}
	if rem := svc2.ListJobs(); len(rem) != 1 || rem[0].ID != vanishID {
		t.Fatalf("expected only failed job remaining after ClearDoneJobs, got %+v", rem)
	}
}
