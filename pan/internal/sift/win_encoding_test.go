package sift

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

func TestBuildToolEnvForcesUTF8(t *testing.T) {
	t.Setenv("PYTHONUTF8", "0")
	t.Setenv("PYTHONIOENCODING", "gbk")

	env := buildToolEnv("", "")
	findVal := func(key string) (string, bool) {
		prefix := key + "="
		for _, kv := range env {
			if len(kv) >= len(prefix) && strings.EqualFold(kv[:len(prefix)], prefix) {
				return kv[len(prefix):], true
			}
		}
		return "", false
	}
	if v, ok := findVal("PYTHONUTF8"); !ok || v != "1" {
		t.Fatalf("expected PYTHONUTF8=1 in tool env, got ok=%v val=%q", ok, v)
	}
	if v, ok := findVal("PYTHONIOENCODING"); !ok || v != "utf-8" {
		t.Fatalf("expected PYTHONIOENCODING=utf-8 in tool env, got ok=%v val=%q", ok, v)
	}
}

func TestParseSiftPathLineJSONAndLegacy(t *testing.T) {
	// Pure-ASCII JSON escaped Chinese Windows path + emoji surrogate pair
	winPath := `C:\Users\测试用户\Downloads\链接解析下载器\[B站-视频] 中文测试 🚀\中文测试 [1080P].mp4`
	encoded, err := json.Marshal(winPath)
	if err != nil {
		t.Fatal(err)
	}
	asciiJSON := string(asciiEscapeJSON(encoded))
	for i := 0; i < len(asciiJSON); i++ {
		if asciiJSON[i] >= 0x80 {
			t.Fatalf("expected pure ASCII JSON payload, found byte 0x%x in %s", asciiJSON[i], asciiJSON)
		}
	}

	got, ok := parseSiftPathLine("SIFTPATHJ|" + asciiJSON)
	if !ok || got != winPath {
		t.Fatalf("parseSiftPathLine(SIFTPATHJ) = (%q, %v), want (%q, true)", got, ok, winPath)
	}

	if got, ok := parseSiftPathLine("SIFTPATHJ|null"); ok || got != "" {
		t.Fatalf("expected null SIFTPATHJ ignored, got (%q, %v)", got, ok)
	}

	legacy, ok := parseSiftPathLine("SIFTPATH|/tmp/demo.mp4")
	if !ok || legacy != "/tmp/demo.mp4" {
		t.Fatalf("parseSiftPathLine(legacy SIFTPATH) = (%q, %v)", legacy, ok)
	}
}

func TestSanitizeInfoJSONPureASCII(t *testing.T) {
	raw := []byte(`{"id":"bv1","title":"中文测试标题 🚀","uploader":"UP主","cookies":"SESS=1"}`)
	clean, ok := sanitizeInfoJSON(raw)
	if !ok {
		t.Fatal("expected sanitizeInfoJSON to succeed")
	}
	for _, b := range clean {
		if b >= 0x80 {
			t.Fatalf("expected sanitized info JSON to be pure ASCII, got non-ASCII byte 0x%x in %s", b, string(clean))
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(clean, &decoded); err != nil {
		t.Fatalf("unmarshal pure-ASCII sanitized JSON: %v", err)
	}
	if decoded["title"] != "中文测试标题 🚀" || decoded["uploader"] != "UP主" {
		t.Fatalf("round-trip Chinese + emoji mismatch: %+v", decoded)
	}
	if _, leaked := decoded["cookies"]; leaked {
		t.Fatal("cookies key must be stripped")
	}
}

func TestResolveDownloadedMediaPathRecoversGarbledAndBlocksEscape(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "链接解析下载器", "[B站-视频] 中文测试")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	realVideo := filepath.Join(pkgDir, "中文测试 [1080P].mp4")
	if err := os.WriteFile(realVideo, []byte("video-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Auxiliary files that must NOT be selected over the real video
	if err := os.WriteFile(filepath.Join(pkgDir, "Cover.jpg"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "中文测试 [1080P].mp4.part"), []byte("part"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Raw CP936/GBK invalid UTF-8 bytes reported by a legacy Windows pipe
	gbkLikeGarbled := filepath.Join(root, string([]byte{0xc1, 0xb4, 0xbd, 0xd3}), "[B\xd5\xbe-\xca\xd3\xc6\xb5]", "video.mp4")
	if got := resolveDownloadedMediaPath(gbkLikeGarbled, pkgDir, "中文测试 [1080P]"); got != realVideo {
		t.Fatalf("expected recovery from GBK garbled path to %q, got %q", realVideo, got)
	}

	// 2. Replacement character U+FFFD reported path
	fffdGarbled := filepath.Join(root, "ӽ", "[Bվ-Ƶ] ", "video.mp4")
	if got := resolveDownloadedMediaPath(fffdGarbled, pkgDir, "中文测试 [1080P]"); got != realVideo {
		t.Fatalf("expected recovery from U+FFFD path to %q, got %q", realVideo, got)
	}

	// 3. Valid UTF-8 file OUTSIDE packageDir must not be accepted; recovers realVideo inside packageDir
	outsideFile := filepath.Join(root, "stray.mp4")
	if err := os.WriteFile(outsideFile, []byte("stray"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveDownloadedMediaPath(outsideFile, pkgDir, "中文测试 [1080P]"); got != realVideo {
		t.Fatalf("expected outside path rejected in favor of %q, got %q", realVideo, got)
	}

	// 4. Empty packageDir + garbled reported path must return "" rather than leaking garbled path
	emptyPkg := filepath.Join(root, "empty-pkg")
	if err := os.MkdirAll(emptyPkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDownloadedMediaPath(fffdGarbled, emptyPkg, "missing"); got != "" {
		t.Fatalf("expected empty string when garbled path cannot be recovered, got %q", got)
	}
}

// buildFakeGarbledPathYtdlp compiles a cross-platform fake yt-dlp that:
//   - in main download mode, writes the real video into the UTF-8 -o directory,
//     then deliberately emits a GBK/garbled SIFTPATH| line pointing to a sibling directory;
//   - in subtitle mode (--skip-download), creates the parent directory of -o just like real yt-dlp does.
func buildFakeGarbledPathYtdlp(t *testing.T, strayParent string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "fake-gbk-ytdlp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	code := `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	strayParent := ` + fmt.Sprintf("%q", strayParent) + `
	args := os.Args[1:]
	skipDownload := false
	outTmpl := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--skip-download" {
			skipDownload = true
		}
		if args[i] == "-o" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "thumbnail:") {
			outTmpl = args[i+1]
		}
	}
	if skipDownload {
		// Mirror real yt-dlp: unconditionally mkdir parent of -o even when 0 subtitles exist
		if outTmpl != "" {
			_ = os.MkdirAll(filepath.Dir(outTmpl), 0o755)
		}
		return
	}
	outPath := strings.ReplaceAll(outTmpl, ".%(ext)s", ".mp4")
	outPath = strings.ReplaceAll(outPath, "%%", "%")
	_ = os.MkdirAll(filepath.Dir(outPath), 0o755)
	_ = os.WriteFile(outPath, []byte("real-video-bytes"), 0o644)
	// Deliberately simulate legacy Chinese Windows CP936 pipe mojibake pointing to a sibling garbled dir
	garbled := filepath.Join(strayParent, "garbled-ӽ", "video.mp4")
	fmt.Printf("SIFTPATH|%s\n", garbled)
}
`
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake-gbk-ytdlp: %v\n%s", err, string(out))
	}
	return bin
}

func TestGarbledYtdlpPathNeverCreatesStrayEmptyFolderOnSubtitlePass(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")

	me, _, dlDir, _, _ := newSectionTestEngine(t)
	cnDownloadRoot := filepath.Join(dlDir, "链接解析下载器")
	if _, err := me.settings.Update(map[string]any{
		"download_dir": cnDownloadRoot,
		"save_subs":    true,
		"save_danmaku": false,
		"notify_sound": false,
	}); err != nil {
		t.Fatal(err)
	}
	fakeBin := buildFakeGarbledPathYtdlp(t, cnDownloadRoot)
	me.ytdlpFinder = func() string { return fakeBin }

	vid := &ParsedVideo{
		VideoID:     "vid-gbk-1",
		URL:         "https://example.com/watch?v=gbk1",
		WebpageURL:  "https://example.com/watch?v=gbk1",
		Title:       "中文测试视频",
		Platform:    "B站",
		ContentType: "video",
		VKey:        "BiliBili:BV1gbk1",
		Options:     []QualityOption{{Index: 0, Tag: "1080P", Format: "137+140", Kind: "video"}},
	}
	me.mu.Lock()
	me.videos[vid.VideoID] = vid
	me.mu.Unlock()

	saveSubs := true
	task, err := me.AddDownload(DownloadRequest{
		VideoID:     vid.VideoID,
		OptionIndex: 0,
		SaveSubs:    &saveSubs,
	})
	if err != nil {
		t.Fatalf("AddDownload: %v", err)
	}
	done := waitForMediaTaskTerminal(t, me, task.ID, 15*time.Second)
	if done.Status != "done" {
		t.Fatalf("expected done, got %+v", done)
	}
	if !isPathWithinPackageDir(done.Filepath, done.PackageDir) {
		t.Fatalf("expected recovered filepath inside packageDir %q, got %q", done.PackageDir, done.Filepath)
	}
	if _, err := os.Stat(done.Filepath); err != nil {
		t.Fatalf("expected recovered filepath to exist on disk: %v", err)
	}
	if done.Total <= 0 {
		t.Fatalf("expected non-zero file size on recovered output, got %d", done.Total)
	}

	// Verify ONLY ONE folder exists under cnDownloadRoot (zero stray garbled empty folders!)
	entries, err := os.ReadDir(cnDownloadRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected exactly 1 folder in %q, got %d: %v", cnDownloadRoot, len(entries), names)
	}
}

func TestRealBundledYtdlpChinesePathSingleFolderWithSubsEnabled(t *testing.T) {
	ff := FindBinary("ffmpeg")
	ytdlp := FindBinary("yt-dlp")
	if ff == "" || ytdlp == "" {
		t.Skip("ffmpeg/yt-dlp not available")
	}

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")

	siteDir := t.TempDir()
	mp4 := filepath.Join(siteDir, "clip.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", mp4).CombinedOutput(); err != nil {
		t.Fatalf("generate clip.mp4: %v (%s)", err, string(out))
	}
	html := `<!doctype html><title>中文路径单目录测试</title><video controls><source src="/clip.mp4" type="video/mp4"></video>`
	if err := os.WriteFile(filepath.Join(siteDir, "page.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(siteDir)))
	defer srv.Close()

	me, _, dlDir, _, _ := newSectionTestEngine(t)
	cnRoot := filepath.Join(dlDir, "链接解析下载器")
	if _, err := me.settings.Update(map[string]any{
		"download_dir": cnRoot,
		"save_subs":    true,
		"save_danmaku": false,
		"notify_sound": false,
	}); err != nil {
		t.Fatal(err)
	}

	vid := &ParsedVideo{
		VideoID:     "vid-real-cn",
		URL:         srv.URL + "/page.html",
		WebpageURL:  srv.URL + "/page.html",
		Title:       "中文路径单目录测试",
		Platform:    "网页",
		ContentType: "video",
		VKey:        "Generic:cn-single-dir",
		Options:     []QualityOption{{Index: 0, Tag: "最佳画质", Format: "best", Kind: "video"}},
	}
	me.mu.Lock()
	me.videos[vid.VideoID] = vid
	me.mu.Unlock()

	saveSubs := true
	task, err := me.AddDownload(DownloadRequest{
		VideoID:     vid.VideoID,
		OptionIndex: 0,
		SaveSubs:    &saveSubs,
	})
	if err != nil {
		t.Fatalf("AddDownload: %v", err)
	}
	done := waitForMediaTaskTerminal(t, me, task.ID, 30*time.Second)
	if done.Status != "done" {
		t.Fatalf("expected done, got %+v", done)
	}
	if !isPathWithinPackageDir(done.Filepath, done.PackageDir) {
		t.Fatalf("expected filepath inside packageDir %q, got %q", done.PackageDir, done.Filepath)
	}
	if st, err := os.Stat(done.Filepath); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty downloaded video at %q: err=%v", done.Filepath, err)
	}

	// Verify buildYtdlpDownloadArgs uses SIFTPATHJ|%(filepath)j
	args := buildYtdlpDownloadArgs(task, me.settings.Get(), filepath.Join(task.PackageDir, "x.%(ext)s"), "", "", "", JSRuntimeInfo{}, "")
	if !slices.Contains(args, "after_move:SIFTPATHJ|%(filepath)j") {
		t.Fatalf("expected after_move:SIFTPATHJ|%%(filepath)j in yt-dlp args, got %v", args)
	}

	// Confirm ONLY ONE directory exists under 链接解析下载器 (and only 链接解析下载器 under dlDir)
	rootEntries, err := os.ReadDir(dlDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(rootEntries) != 1 || rootEntries[0].Name() != "链接解析下载器" {
		t.Fatalf("expected only 链接解析下载器 in %q, got %v", dlDir, rootEntries)
	}
	cnEntries, err := os.ReadDir(cnRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(cnEntries) != 1 {
		t.Fatalf("expected exactly 1 video folder in %q, got %d", cnRoot, len(cnEntries))
	}
}

func TestStripWindowsExtendedPathAndExplorerCmdLine(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`\\?\C:\Users\张三\Downloads\[B站-视频] 测试\video.mp4`, `C:\Users\张三\Downloads\[B站-视频] 测试\video.mp4`},
		{`\\?\UNC\nas\media\中文\clip.mp4`, `\\nas\media\中文\clip.mp4`},
		{`\\?\unc\nas\media\clip.mp4`, `\\nas\media\clip.mp4`},
		{`\\?\Volume{1234-5678}\foo`, `\\?\Volume{1234-5678}\foo`},
		{`C:\Users\test\a.mp4`, `C:\Users\test\a.mp4`},
		{`/Users/kai/Downloads/测试.mp4`, `/Users/kai/Downloads/测试.mp4`},
	}
	for _, tc := range cases {
		if got := stripWindowsExtendedPath(tc.in); got != tc.want {
			t.Fatalf("stripWindowsExtendedPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// JSON-encoded extended-length path from yt-dlp must decode cleanly without \\?\ prefix
	rawJSON, err := json.Marshal(`\\?\C:\Users\张三\Downloads\长路径测试\video.mp4`)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := parseSiftPathLine("SIFTPATHJ|" + string(asciiEscapeJSON(rawJSON)))
	want := `C:\Users\张三\Downloads\长路径测试\video.mp4`
	if !ok || got != want {
		t.Fatalf("parseSiftPathLine(extended path) = (%q, %v), want (%q, true)", got, ok, want)
	}

	// Explorer /select, command line must have no space after /select, and quote special chars safely
	selPath := `C:\Users\测试\Hello, Tom & Jerry (100%).mp4`
	cmdLine := explorerSelectCmdLine(selPath)
	wantCmd := `explorer.exe /select,"C:\Users\测试\Hello, Tom & Jerry (100%).mp4"`
	if cmdLine != wantCmd {
		t.Fatalf("explorerSelectCmdLine = %q, want %q", cmdLine, wantCmd)
	}
}

func TestUnicodeNFDNFCMatchingAcrossSubtitlesRecoveryAndUnfinished(t *testing.T) {
	nfcStem := norm.NFC.String("café ビデオ 테스트 [1080P]")
	nfdStem := norm.NFD.String(nfcStem)
	if nfcStem == nfdStem {
		t.Fatal("expected distinct NFC and NFD byte sequences for test stem")
	}

	root := t.TempDir()
	pkgDir := filepath.Join(root, "[YouTube-视频] "+nfcStem)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate on-disk NFD filenames (e.g. macOS HFS+/Finder/NFD volumes) while Sift holds NFC stem
	nfdVideo := filepath.Join(pkgDir, nfdStem+".mp4")
	nfdSub := filepath.Join(pkgDir, nfdStem+".zh.srt")
	nfdDanmaku := filepath.Join(pkgDir, nfdStem+".ass")
	otherVideo := filepath.Join(pkgDir, "another.mp4")
	otherSub := filepath.Join(pkgDir, "another.en.srt")
	for _, p := range []string{nfdVideo, nfdSub, nfdDanmaku, otherVideo, otherSub} {
		if err := os.WriteFile(p, []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. scanSubtitleFiles must find NFD .zh.srt with NFC basePrefix and still skip NFD .ass danmaku
	subs := scanSubtitleFiles(pkgDir, nfcStem+".")
	if len(subs) != 1 || !equalFilenameFold(filepath.Base(subs[0]), nfcStem+".zh.srt") {
		t.Fatalf("scanSubtitleFiles(NFD disk, NFC prefix) = %v, want 1 .zh.srt", subs)
	}

	// 2. resolveDownloadedMediaPath must prefer NFD video matching NFC expectedStem over otherVideo
	recovered := resolveDownloadedMediaPath(filepath.Join(root, "garbled-ӽ.mp4"), pkgDir, nfcStem)
	if !equalFilenameFold(filepath.Base(recovered), nfcStem+".mp4") {
		t.Fatalf("resolveDownloadedMediaPath(NFD disk, NFC stem) = %q, want %q", recovered, nfdVideo)
	}

	// 3. discoverRecordSubtitles in a multi-media shared folder must match NFD subtitle via NFC primaryPath
	found := discoverRecordSubtitles(filepath.Join(pkgDir, nfcStem+".mp4"), pkgDir, nil)
	if len(found) != 2 {
		// Expect both .zh.srt and .ass for this stem, NOT another.en.srt
		t.Fatalf("discoverRecordSubtitles(NFD disk, NFC primary) = %v, want 2 files for stem only", found)
	}
	for _, fp := range found {
		if filepath.Base(fp) == "another.en.srt" {
			t.Fatalf("discoverRecordSubtitles leaked unrelated subtitle %q", fp)
		}
	}

	// 4. unfinishedMediaFiles must collect NFD .part and thumbnail files for NFC stem
	partPkg := filepath.Join(root, "[YouTube-视频] part-"+nfcStem)
	if err := os.MkdirAll(partPkg, 0o755); err != nil {
		t.Fatal(err)
	}
	nfdPart := filepath.Join(partPkg, nfdStem+".f137.mp4.part")
	nfdThumb := filepath.Join(partPkg, nfdStem+".webp")
	unrelated := filepath.Join(partPkg, "keep.jpg")
	for _, p := range []string{nfdPart, nfdThumb, unrelated} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	task := MediaTask{
		PackageDir:     partPkg,
		Thumbnail:      "https://example.test/t.webp",
		SaveCover:      true,
		outputSettings: mediaOutputSettings{Stem: nfcStem, ArchiveRoot: root},
	}
	collected, err := unfinishedMediaFiles(task, nil)
	if err != nil {
		t.Fatalf("unfinishedMediaFiles err: %v", err)
	}
	if len(collected) != 2 {
		t.Fatalf("unfinishedMediaFiles(NFD disk, NFC stem) = %v, want 2 files (.part + .webp)", collected)
	}
	for _, fp := range collected {
		if filepath.Base(fp) == "keep.jpg" {
			t.Fatalf("unfinishedMediaFiles matched unrelated file %q", fp)
		}
	}
}

func TestRealBundledYtdlpCLocaleChinesePathSingleFolder(t *testing.T) {
	ff := FindBinary("ffmpeg")
	ytdlp := FindBinary("yt-dlp")
	if ff == "" || ytdlp == "" {
		t.Skip("ffmpeg/yt-dlp not available")
	}

	// Simulate minimal Linux Docker/NAS/systemd C locale environment
	t.Setenv("LC_ALL", "C")
	t.Setenv("LANG", "C")
	t.Setenv("LC_CTYPE", "C")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("all_proxy", "")

	siteDir := t.TempDir()
	mp4 := filepath.Join(siteDir, "clip.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", mp4).CombinedOutput(); err != nil {
		t.Fatalf("generate clip.mp4: %v (%s)", err, string(out))
	}
	html := `<!doctype html><title>极简容器中文100%测试</title><video controls><source src="/clip.mp4" type="video/mp4"></video>`
	if err := os.WriteFile(filepath.Join(siteDir, "page.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(siteDir)))
	defer srv.Close()

	me, _, dlDir, _, _ := newSectionTestEngine(t)
	cnRoot := filepath.Join(dlDir, "链接解析下载器")
	if _, err := me.settings.Update(map[string]any{
		"download_dir": cnRoot,
		"save_subs":    true,
		"save_danmaku": false,
		"notify_sound": false,
	}); err != nil {
		t.Fatal(err)
	}

	vid := &ParsedVideo{
		VideoID:     "vid-c-locale",
		URL:         srv.URL + "/page.html",
		WebpageURL:  srv.URL + "/page.html",
		Title:       "极简容器中文 100% café",
		Platform:    "网页",
		ContentType: "video",
		VKey:        "Generic:c-locale-cn",
		Options:     []QualityOption{{Index: 0, Tag: "最佳画质", Format: "best", Kind: "video"}},
	}
	me.mu.Lock()
	me.videos[vid.VideoID] = vid
	me.mu.Unlock()

	saveSubs := true
	task, err := me.AddDownload(DownloadRequest{
		VideoID:     vid.VideoID,
		OptionIndex: 0,
		SaveSubs:    &saveSubs,
	})
	if err != nil {
		t.Fatalf("AddDownload: %v", err)
	}
	done := waitForMediaTaskTerminal(t, me, task.ID, 30*time.Second)
	if done.Status != "done" {
		t.Fatalf("expected done under LC_ALL=C, got %+v", done)
	}
	if !isPathWithinPackageDir(done.Filepath, done.PackageDir) {
		t.Fatalf("expected filepath inside packageDir %q, got %q", done.PackageDir, done.Filepath)
	}
	if st, err := os.Stat(done.Filepath); err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty file at %q: err=%v", done.Filepath, err)
	}
	cnEntries, err := os.ReadDir(cnRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(cnEntries) != 1 {
		t.Fatalf("expected exactly 1 folder under LC_ALL=C in %q, got %d", cnRoot, len(cnEntries))
	}
}
