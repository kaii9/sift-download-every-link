package sift

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

func youtubePlaylistKey(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}
	if u, err := url.Parse(input); err == nil && u.Scheme == "https" && u.User == nil {
		switch u.Host {
		case "www.youtube.com", "youtube.com", "m.youtube.com", "music.youtube.com", "youtu.be":
			if id := u.Query().Get("list"); id != "" {
				input = id
			}
		}
	}
	if _, err := savedURL("youtube.com", input); err != nil {
		return "", errors.New("请提供 YouTube 播放列表链接或 ID。喜欢、稍后观看和自动混播不在导入范围内")
	}
	return input, nil
}

func youtubeItems(info *ytdlpInfo) []CollectionEntry {
	entries := make([]CollectionEntry, 0, len(info.Entries))
	for _, v := range info.Entries {
		if v.Title == "[Deleted video]" || v.Title == "[Private video]" {
			continue
		}
		link := firstNonEmpty(v.WebpageURL, v.URL)
		if playlistID.MatchString(v.ID) {
			link = "https://www.youtube.com/watch?v=" + v.ID
		}
		entries = append(entries, CollectionEntry{URL: link, Title: v.Title, Duration: v.Duration, Uploader: firstNonEmpty(v.Uploader, v.Channel), Thumbnail: v.Thumbnail})
	}
	return normalizeSavedItems("youtube.com", entries)
}

// A public playlist is identified by its immutable ID. It needs neither a
// browser profile nor a sign-in. Do not let yt-dlp load a user config here.
func (m *MediaEngine) publicPlaylist(ctx context.Context, key string) (*FavoritePage, error) {
	target, err := savedURL("youtube.com", key)
	if err != nil || key == "" {
		return nil, errors.New("无效的播放列表 ID")
	}
	proxy := firstNonEmpty(m.settings.Get().Proxy, SystemProxy())
	args := []string{"--ignore-config", "--flat-playlist", "--dump-single-json", "--no-warnings", "--socket-timeout", "15", "--playlist-end", "10001"}
	if proxy != "" {
		args = append(args, "--proxy", proxy)
	}
	cmd := HideCmd(exec.CommandContext(ctx, m.findYtdlp(), append(args, target)...))
	cmd.Env = buildToolEnv("", proxy)
	raw, err := cmd.Output()
	var info ytdlpInfo
	if err != nil || json.Unmarshal(raw, &info) != nil || info.Type != "playlist" || info.ID != key {
		return nil, errors.New("无法读取此播放列表，请检查网络与链接。私密列表需要先授权 YouTube")
	}
	entries := youtubeItems(&info)
	if len(entries) == 0 && len(info.Entries) > 0 {
		return nil, errors.New("此播放列表中没有可读取的视频")
	}
	return &FavoritePage{Site: "youtube.com", ActiveSource: key, Title: firstNonEmpty(info.Title, key), Sources: []CollectionSource{}, Entries: entries[:min(10000, len(entries))], Partial: len(info.Entries) > 10000, owner: "public:" + key, Method: "api"}, nil
}

// authedPlaylist reads a private or unlisted YouTube playlist via yt-dlp --flat-playlist
// using the user's saved cookies, avoiding any browser launch when Innertube falls back.
func (m *MediaEngine) authedPlaylist(ctx context.Context, key string, cookies []NetscapeCookie) (*FavoritePage, error) {
	target, err := savedURL("youtube.com", key)
	if err != nil || key == "" || len(cookies) == 0 {
		return nil, errors.New("无效的播放列表或缺少登录会话")
	}
	ytdlp := m.findYtdlp()
	if ytdlp == "" {
		return nil, errors.New("未找到 yt-dlp")
	}
	tmp, err := os.CreateTemp("", "sift-yt-pl-*.txt")
	if err != nil {
		return nil, err
	}
	ckPath := tmp.Name()
	_ = os.Chmod(ckPath, 0o600)
	_, _ = tmp.WriteString(DumpNetscapeCookies(cookies))
	_ = tmp.Close()
	defer os.Remove(ckPath)

	proxy := ""
	if m.settings != nil {
		proxy = firstNonEmpty(m.settings.Get().Proxy, SystemProxy())
	}
	args := []string{"--ignore-config", "--flat-playlist", "--dump-single-json", "--no-warnings", "--socket-timeout", "15", "--playlist-end", "10001", "--cookies", ckPath}
	if proxy != "" {
		args = append(args, "--proxy", proxy)
	}
	cmd := HideCmd(exec.CommandContext(ctx, ytdlp, append(args, target)...))
	cmd.Env = buildToolEnv("", proxy)
	raw, err := cmd.Output()
	var info ytdlpInfo
	if err != nil || json.Unmarshal(raw, &info) != nil || info.Type != "playlist" || info.ID != key {
		return nil, errors.New("无法通过认证会话读取播放列表")
	}
	entries := youtubeItems(&info)
	if len(entries) == 0 && len(info.Entries) > 0 {
		return nil, errors.New("此播放列表中没有可读取的视频")
	}
	return &FavoritePage{
		Site:         "youtube.com",
		ActiveSource: key,
		Title:        firstNonEmpty(info.Title, key),
		Sources:      []CollectionSource{},
		Entries:      entries[:min(10000, len(entries))],
		Partial:      len(info.Entries) > 10000,
		Method:       "api",
	}, nil
}
