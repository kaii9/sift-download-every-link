package main

import (
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"pandl/internal/sift"
)

// A desktop preview has its own short-lived loopback listener. No RPC, directory
// browsing or remote-access credentials are available on this listener.
type playback struct {
	mu     sync.Mutex
	server *http.Server
	key    string
}

func (p *playback) close(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil && (key == "" || key == p.key) {
		p.server.Close()
		p.server = nil
	}
}

func (p *playback) open(hist *sift.History, id int64) (map[string]any, error) {
	row, owned, ok := hist.DownloadRecordForServing(id)
	if !ok {
		return nil, errors.New("记录已移除 / Record removed")
	}
	base := row.PackageDir
	if base == "" {
		base = filepath.Dir(row.Filepath)
		if st, err := os.Stat(row.Filepath); err == nil && st.IsDir() {
			base = row.Filepath
		}
	}
	if st, err := os.Lstat(base); err != nil || !st.IsDir() {
		return nil, errors.New("素材目录不可用 / Media folder unavailable")
	}
	var files []remoteFileItem
	type target struct {
		rel  string
		info os.FileInfo
	}
	targets := make(map[string]target)
	seen := map[string]bool{}
	for _, path := range append([]string{row.Filepath}, owned...) {
		kind := classifyFileKind(path)
		if seen[path] || (kind != "video" && kind != "audio") {
			continue
		}
		seen[path] = true
		rel, err := filepath.Rel(base, path)
		if err != nil || !filepath.IsLocal(rel) || !isWithinResolvedDir(base, path) {
			continue
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		route := "/" + rand.Text()
		targets[route] = target{rel, st}
		files = append(files, remoteFileItem{Name: filepath.Base(path), Rel: filepath.ToSlash(rel), Size: st.Size(), Kind: kind, Mime: detectServeMime(path), IsPrimary: path == row.Filepath, URL: route})
	}
	if len(files) == 0 {
		return nil, errors.New("未找到归属的音视频，请检查原文件 / Check the original media file")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	host := ln.Addr().String()
	for i := range files {
		files[i].URL = "http://" + host + files[i].URL
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		media, ok := targets[r.URL.Path]
		if r.Host != host || !ok || (r.Method != "GET" && r.Method != "HEAD") {
			http.NotFound(w, r)
			return
		}
		file, err := os.OpenInRoot(base, media.rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		st, err := file.Stat()
		if err != nil || !os.SameFile(st, media.info) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", detectServeMime(media.rel))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, filepath.Base(media.rel), st.ModTime(), file)
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil {
		p.server.Close()
	}
	p.key = rand.Text()
	p.server = srv
	go srv.Serve(ln)
	return map[string]any{"id": row.ID, "title": row.Title, "platform": row.Platform, "files": files, "session": p.key}, nil
}
