package sift

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"pandl/internal/fsutil"
)

func TestNamingPreviewAndValidation(t *testing.T) {
	dir := t.TempDir()
	store := LoadSettings(dir)
	root := filepath.Join(t.TempDir(), "preview")
	s, err := store.Update(map[string]any{"download_dir": root, "filename_template": "custom", "subfolder": "custom"})
	if err != nil {
		t.Fatal(err)
	}
	v := &ParsedVideo{Title: "夜景测试", Platform: "B站", Uploader: "光影实验室", VKey: "Bilibili:BV1Example"}
	day := time.Date(2026, 12, 19, 23, 59, 59, 0, time.Local)
	n, err := planMediaName(s, v, "视频", "1080p", day)
	if err != nil || filepath.ToSlash(filepath.Join(n.Folder, n.Package, n.Stem+".mp4")) != "B站/光影实验室/2026-12-19/[B站-视频] 夜景测试/光影实验室 - 夜景测试 [1080p].mp4" {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := s.PreviewName(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("preview created a directory")
	}
	for _, bad := range []string{"{unknown}", "{title", "title}", "../x", `C:\x`, "", "a//b", "a/b/c/d", "/etc", "..", "a/../b"} {
		for _, k := range []string{"custom_filename", "custom_subfolder"} {
			if _, err := store.Update(map[string]any{k: bad}); err == nil {
				t.Errorf("accepted %s=%q", k, bad)
			}
		}
	}
	if got := LoadSettings(dir).Get(); got.CustomFilename != s.CustomFilename || got.CustomSubfolder != s.CustomSubfolder {
		t.Fatal("invalid patch changed settings")
	}
	s.CustomFilename = "{uploader} - {title} [{id}] ({quality})"
	v.Uploader = ""
	v.VKey = "web:https://example.test/?v=1"
	n, err = planMediaName(s, v, "音频", "", day.Add(time.Second))
	if err != nil || n.Stem != "夜景测试" || filepath.ToSlash(n.Folder) != "B站/2026-12-20" {
		t.Fatalf("%+v %v", n, err)
	}
	for _, title := range []string{"NUL", "COM1.mp4.txt", "AUX. ", `../../a\b:c<>|`, "100% 😃 " + strings.Repeat("中文", 120)} {
		v.Title = title
		n, err = planMediaName(s, v, "视频", "", day)
		if err != nil || !utf8.ValidString(n.Stem) || len(n.Stem) > 200 || !filepath.IsLocal(n.Stem) || strings.ContainsAny(n.Stem, `/\:<>|`) || strings.TrimRight(n.Stem, ". ") != n.Stem || n.Stem == "COM1.mp4.txt" || n.Stem == "AUX" || n.Stem == "NUL" {
			t.Errorf("unsafe %+v: %v", n, err)
		}
	}
}

func TestNamingConcurrentPackages(t *testing.T) {
	root := t.TempDir()
	n := mediaName{Folder: "same", Package: "pkg"}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if _, err := n.create(root); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if entries, err := os.ReadDir(filepath.Join(root, n.Folder)); err != nil || len(entries) != 8 {
		t.Fatalf("packages=%d err=%v", len(entries), err)
	}
}

func TestNamingPackageBoundaries(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	n := mediaName{Folder: "sub", Package: "pkg"}
	if err := os.Symlink(other, filepath.Join(root, n.Folder)); err != nil {
		t.Skip(err)
	}
	if _, err := n.create(root); err == nil {
		t.Fatal("escaped through symlink")
	}
	if contents, err := os.ReadDir(other); err != nil || len(contents) != 0 {
		t.Fatalf("outside: %v %v", contents, err)
	}
}

func TestNamingDownloadParity(t *testing.T) {
	fx := newWorkshopFixture(t, false)
	if fx.ytdlpBin == "" {
		t.Skip("yt-dlp unavailable")
	}
	me, h, _, _, _ := newSectionTestEngine(t)
	page := fx.server.URL + "/lesson.html"
	for _, tc := range []struct{ mode, expected string }{
		{"title_quality", "夜景测试 [1080p]"}, {"title", "夜景测试"}, {"title_id", "夜景测试 [BV1Example]"}, {"uploader_title", "光影实验室 - 夜景测试"}, {"custom", "光影实验室 - 夜景测试 [1080p]"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "100%")
			s, err := me.settings.Update(map[string]any{"filename_template": tc.mode, "subfolder": "custom", "save_cover": false, "save_subs": true})
			if err != nil {
				t.Fatal(err)
			}
			s.DownloadDir = root
			preview, err := s.PreviewName()
			if err != nil || filepath.Base(preview) != tc.expected+".mp4" {
				t.Fatalf("preview: %s %v", preview, err)
			}
			var tasks []*MediaTask
			for _, native := range []bool{true, false} {
				v := me.buildParsedVideoFromNative(page, &NativeExtractResult{
					VKey: "Bilibili:BV1Example", Platform: "B站", Post: PostMeta{Title: "夜景测试", Author: "光影实验室", WebpageURL: page},
					Streams: []DirectStream{{FormatID: "hd", Tag: "1080p", Kind: "video", Ext: "mp4", URL: fx.server.URL + "/Workshop.mp4"}},
				}, nil)
				v.Options[0].Tag = "1080p"
				if !native {
					v.NativeStreams = nil
					v.Options = []QualityOption{{Kind: "video", Format: "best", Tag: "1080p"}}
				}
				me.mu.Lock()
				me.videos[v.VideoID] = v
				me.mu.Unlock()
				task, err := me.AddDownload(DownloadRequest{VideoID: v.VideoID, OutDir: root})
				if err != nil {
					t.Fatal(err)
				}
				tasks = append(tasks, task)
			}
			var done []MediaTask
			for i, task := range tasks {
				d := waitForMediaTaskTerminal(t, me, task.ID, 30*time.Second)
				expected := preview
				if i == 1 {
					expected = filepath.Join(filepath.Dir(preview)+" (2)", filepath.Base(preview))
				}
				if d.Status != "done" || d.Filepath != expected {
					t.Fatalf("native=%v status=%s err=%s path=%s want=%s", i == 0, d.Status, d.Error, d.Filepath, expected)
				}
				if st, err := os.Stat(expected); err != nil || st.Size() == 0 {
					t.Fatalf("missing output %v", err)
				}
				if i == 1 {
					if _, err := os.Stat(strings.TrimSuffix(expected, ".mp4") + ".en.srt"); err != nil {
						t.Fatal(err)
					}
				}
				done = append(done, d)
			}
			if tc.mode == "custom" {
				keep := filepath.Join(done[0].PackageDir, "keep.txt")
				if err := os.WriteFile(keep, []byte("unrelated"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := h.DeleteDownloadFiles(done[0].HistoryID, root, func(string) []fsutil.DownloadReference { return nil }); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(done[0].Filepath); !os.IsNotExist(err) {
					t.Fatal("owned media still present")
				}
				for _, p := range []string{keep, done[1].Filepath} {
					if _, err := os.Stat(p); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// Recover a previous day's encrypted queue after the user changed both rules.
func TestNamingResumeAudio(t *testing.T) {
	fx := newWorkshopFixture(t, false)
	if fx.ytdlpBin == "" {
		t.Skip("yt-dlp unavailable")
	}
	me, _, root, _, _ := newSectionTestEngine(t)
	s := me.settings.Get()
	s.FilenameTemplate, s.Subfolder = "custom", "custom"
	s.CustomFilename = "{date} {type} {title}"
	n, err := planMediaName(s, &ParsedVideo{Title: "100% %(title)s", Platform: "Demo"}, "音频", "", time.Date(2025, 12, 31, 23, 59, 0, 0, time.Local))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := n.create(root)
	if err != nil {
		t.Fatal(err)
	}
	output := captureOutputSettings(s)
	output.Stem, output.ArchiveRoot = n.Stem, root
	page := fx.server.URL + "/lesson.html"
	q := savedMediaQueue{Version: mediaQueueVersion, Seq: 1, Tasks: []savedMediaTask{{
		Task: MediaTask{ID: "vid-1", NumericID: 1, Status: "paused", Kind: "audio", Title: "100% %(title)s", URL: page, OutDir: dir, PackageDir: dir, SaveSubs: true},
		VKey: "test:audio", Option: QualityOption{Kind: "audio", Format: "best", Convert: "mp3"}, Output: output,
	}}}
	if err := me.secrets.WriteJSON(me.taskStorePath(), q); err != nil {
		t.Fatal(err)
	}
	if err := me.LoadSavedTasks(); err != nil {
		t.Fatal(err)
	}
	if _, err := me.ResumeTask("vid-1"); err != nil {
		t.Fatal(err)
	}
	d := waitForMediaTaskTerminal(t, me, "vid-1", 30*time.Second)
	stem := filepath.Join(dir, "2025-12-31 音频 100% %(title)s")
	if d.Status != "done" || d.Filepath != stem+".mp3" {
		t.Fatalf("recovery: %s %s %s", d.Status, d.Filepath, d.Error)
	}
	for _, ext := range []string{".mp3", ".en.srt"} {
		if st, err := os.Stat(stem + ext); err != nil || st.Size() == 0 {
			t.Fatalf("missing %s %v", ext, err)
		}
	}
}
