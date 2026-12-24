package sift

import (
	"os"
	"path/filepath"
	"testing"

	"pandl/internal/fsutil"
)

func TestRemoveInterruptedThumbnail(t *testing.T) {
	const stem = "续航实测 [1080P]"
	for _, tc := range []struct {
		name, cover string
		save, embed bool
	}{
		{"embedded", stem + ".jpg", false, true},
		{"embeddedWebP", stem + ".webp", false, true},
		{"savedBeforeMove", stem + ".jpg", true, false},
		{"savedAndEmbedded", stem + ".jpg", true, true},
		{"savedAfterMove", "Cover.jpg", true, true},
		{"disabled", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			me, _, root, _, _ := newSectionTestEngine(t)
			dir := filepath.Join(root, "[B站-视频] 续航实测")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			task := &MediaTask{ID: "vid-1", NumericID: 1, Status: "paused", PackageDir: dir, OutDir: dir,
				Thumbnail: "https://example.test/poster.jpg", SaveCover: tc.save,
				outputSettings: mediaOutputSettings{Stem: stem, ArchiveRoot: root, EmbedCover: tc.embed}}
			me.tasks[1], me.taskOrder = task, []int64{1}
			cover := tc.cover
			if cover == "" {
				cover = stem + ".jpg" // User file when the task did not request a thumbnail.
			}
			for _, name := range []string{cover, stem + ".f137.mp4.part", ".DS_Store"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := me.RemoveTask(task.ID, false, false, nil); err != nil {
				t.Fatal(err)
			}
			if tc.cover == "" {
				if _, err := os.Stat(filepath.Join(dir, cover)); err != nil {
					t.Fatal("unrelated image removed", err)
				}
			} else if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("package survived removal: %v", err)
			}
		})
	}
}

func TestRemoveUnfinishedMedia(t *testing.T) {
	for _, status := range []string{"queued", "paused", "failed", "canceled", "done"} {
		t.Run(status, func(t *testing.T) {
			me, _, root, _, _ := newSectionTestEngine(t)
			dir := filepath.Join(root, "[网页-视频] 课程")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			task := &MediaTask{ID: "vid-1", NumericID: 1, Status: status, PackageDir: dir, OutDir: dir,
				outputSettings: mediaOutputSettings{Stem: "课程", ArchiveRoot: root}}
			me.mu.Lock()
			me.tasks[1] = task
			me.taskOrder = []int64{1}
			me.mu.Unlock()
			files := []string{"课程.mp4.part", "课程.mp4.part-Frag3", "课程.mp4.ytdl", "课程.f137.mp4", "课程.m4a.part.state.json", "Cover.jpg"}
			saved := []string{"其他.mp4.part", "其他.jpg", "课程.笔记.jpg", "课程.family.mp4", "课程.txt", "课程.f140.m4a"}
			for _, name := range append(files, saved...) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			task.OwnedFiles = []string{filepath.Join(dir, "Cover.jpg")}
			refs := func() []fsutil.DownloadReference {
				return []fsutil.DownloadReference{{Files: []string{filepath.Join(dir, "课程.f140.m4a")}}}
			}
			if _, err := me.RemoveTask(task.ID, false, false, refs); err != nil {
				t.Fatal(err)
			}
			if len(me.ListTasks()) != 0 {
				t.Fatal("task remains")
			}
			if err := me.LoadSavedTasks(); err != nil || len(me.ListTasks()) != 0 {
				t.Fatal("removed task restored", err)
			}
			for _, name := range files {
				_, err := os.Stat(filepath.Join(dir, name))
				if (status == "done" && err != nil) || (status != "done" && !os.IsNotExist(err)) {
					t.Errorf("unexpected file state %s %v", name, err)
				}
			}
			for _, name := range saved {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Error(err)
				}
			}
		})
	}
}
