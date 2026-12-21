package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlaybackRangeAndOwnership(t *testing.T) {
	s, _, _, dir := newTestRemoteEnv(t, "")
	if !remoteBlockedMethods["playbackOpen"] || !remoteBlockedMethods["playbackClose"] {
		t.Fatal("not desktop-only")
	}
	pkg := filepath.Join(dir, "album")
	if err := os.Mkdir(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(pkg, "movie.mp4")
	second := filepath.Join(pkg, "sound.m4a")
	outside := filepath.Join(dir, "outside.mp4")
	sub := filepath.Join(pkg, "movie.en.srt")
	for _, p := range []string{media, second, sub, outside, filepath.Join(pkg, "unowned.mp4")} {
		if err := os.WriteFile(p, []byte("0123456789"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(pkg, "link.mp4")
	_ = os.Symlink(outside, link)
	id, err := s.hist.AddRecordWithPackage("example:1", "Example", "Demo", "", "", "", media, pkg, 10, "video", 1, "", "video", media, second, sub, outside, link)
	if err != nil {
		t.Fatal(err)
	}
	defer s.playback.close("")
	if _, err := s.playback.open(s.hist, id+1); err == nil {
		t.Fatal("unknown record")
	}
	meta, err := s.playback.open(s.hist, id)
	if err != nil {
		t.Fatal(err)
	}
	files := meta["files"].([]remoteFileItem)
	if len(files) != 2 || !files[0].IsPrimary || files[1].Kind != "audio" {
		t.Fatal("unexpected file list")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	check := func(method, url string, status int, want string) {
		t.Helper()
		r, err := http.NewRequest(method, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Range", "bytes=3-5")
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || (status == 206 && (string(body) != want || res.Header.Get("Content-Range") != "bytes 3-5/10")) {
			t.Fatalf("status=%d body=%q %v", res.StatusCode, body, err)
		}
	}
	url := files[0].URL
	check("GET", url, 206, "345")
	check("HEAD", url, 206, "")
	check("GET", url[:strings.LastIndex(url, "/")]+"/unowned.mp4", 404, "")
	check("POST", url, 404, "")
	s.playback.close("stale")
	check("GET", url, 206, "345")
	if err := os.Rename(outside, media); err != nil {
		t.Fatal(err)
	}
	check("GET", url, 404, "")
	s.playback.close(meta["session"].(string))
	if res, err := client.Get(url); err == nil {
		res.Body.Close()
		t.Fatal("playback listener still reachable")
	}
}
