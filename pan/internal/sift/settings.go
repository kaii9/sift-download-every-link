package sift

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"pandl/internal/fsutil"
)

const (
	AppName    = "Sift"
	AppCnName  = "析流"
	AppVersion = "2.9.1"
)

// DefaultDataDir returns the persistent user data directory:
//   - VIDEODL_DATA_DIR override if set
//   - macOS:   ~/Library/Application Support/VideoDownloader
//   - Windows: %APPDATA%\VideoDownloader
//   - Linux:   $XDG_DATA_HOME/VideoDownloader or ~/.local/share/VideoDownloader
//     (preserving legacy ~/VideoDownloader if it already exists on disk)
func DefaultDataDir() string {
	home, _ := os.UserHomeDir()
	return defaultDataDirFor(
		runtime.GOOS,
		home,
		os.Getenv("VIDEODL_DATA_DIR"),
		os.Getenv("APPDATA"),
		os.Getenv("XDG_DATA_HOME"),
		func(p string) bool {
			st, err := os.Stat(p)
			return err == nil && st.IsDir()
		},
	)
}

func defaultDataDirFor(goos, home, videodlEnv, appdata, xdgDataHome string, dirExists func(string) bool) string {
	if videodlEnv != "" {
		return filepath.Join(videodlEnv, "VideoDownloader")
	}
	if goos == "windows" {
		if appdata != "" {
			return filepath.Join(appdata, "VideoDownloader")
		}
		return filepath.Join(home, "VideoDownloader")
	}
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "VideoDownloader")
	}
	if xdgDataHome != "" && filepath.IsAbs(xdgDataHome) {
		return filepath.Join(xdgDataHome, "VideoDownloader")
	}
	xdgDefault := filepath.Join(home, ".local", "share", "VideoDownloader")
	legacy := filepath.Join(home, "VideoDownloader")
	if dirExists != nil && !dirExists(xdgDefault) && dirExists(legacy) {
		return legacy
	}
	return xdgDefault
}

// DefaultDownloadDir returns the default download directory.
// Respects SIFT_DOWNLOAD_DIR when set (useful for Docker / NAS containers).
func DefaultDownloadDir() string {
	if env := strings.TrimSpace(os.Getenv("SIFT_DOWNLOAD_DIR")); env != "" {
		return filepath.Clean(env)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads", "链接解析下载器")
}

// Settings mirrors config.json 1:1 for seamless compatibility with existing user preferences.
type Settings struct {
	DownloadDir          string         `json:"download_dir"`
	MaxConcurrent        int            `json:"max_concurrent"`
	FragmentThreads      int            `json:"fragment_threads"`
	Connections          int            `json:"connections"`
	SpeedLimitKBPS       int            `json:"speed_limit_kbps"`
	CustomFilename       string         `json:"custom_filename"`
	CustomSubfolder      string         `json:"custom_subfolder"`
	FilenameTemplate     string         `json:"filename_template"`
	CodecPreference      string         `json:"codec_preference"`
	Proxy                string         `json:"proxy"`
	CookieMode           string         `json:"cookie_mode"`
	CookieBrowser        string         `json:"cookie_browser"`
	CookieFile           string         `json:"cookie_file"`
	AutoParseClipboard   bool           `json:"auto_parse_clipboard"`
	SaveCover            bool           `json:"save_cover"`
	EmbedCover           bool           `json:"embed_cover"`
	Subfolder            string         `json:"subfolder"`
	NotifyDone           bool           `json:"notify_done"`
	NotifySound          bool           `json:"notify_sound"`
	OpenDirWhenDone      bool           `json:"open_dir_when_done"`
	SaveDanmaku          bool           `json:"save_danmaku"`
	BurnDanmaku          bool           `json:"burn_danmaku"`
	DanmakuFPS           int            `json:"danmaku_fps"`
	Danmaku4K60          bool           `json:"danmaku_4k_60"`
	KeepOriginal         bool           `json:"keep_original"`
	CloseToTray          bool           `json:"close_to_tray"`
	TrayHintShown        bool           `json:"tray_hint_shown"`
	Hotkey               string         `json:"hotkey"`
	CheckCoreUpdate      bool           `json:"check_core_update"`
	AutoCoreUpdate       bool           `json:"auto_core_update"`
	CoreChannel          string         `json:"core_channel"`
	ShowHDR              bool           `json:"show_hdr"`
	CloudUpload          bool           `json:"cloud_upload"`
	CloudKeepLocal       bool           `json:"cloud_keep_local"`
	CloudProvider        string         `json:"cloud_provider"`
	CloudProviders       []string       `json:"cloud_providers"`
	RcloneBin            string         `json:"rclone_bin"`
	RcloneConfig         string         `json:"rclone_config"`
	RcloneRemote         string         `json:"rclone_remote"`
	RcloneBasePath       string         `json:"rclone_base_path"`
	QuarkBasePath        string         `json:"quark_base_path"`
	CheckAppUpdate       bool           `json:"check_app_update"`
	SkipAppVersion       string         `json:"skip_app_version"`
	SaveSubs             bool           `json:"save_subs"`
	SubLangs             string         `json:"sub_langs"`
	YtAPIKey             string         `json:"yt_api_key"`
	FontScale            int            `json:"font_scale"`
	DarkOLED             bool           `json:"dark_oled"`
	Theme                string         `json:"theme"`
	Language             string         `json:"language"`
	Preset               string         `json:"preset"`
	RemoteEnabled        bool           `json:"remote_enabled"`
	RemoteBind           string         `json:"remote_bind"`
	RemotePort           int            `json:"remote_port"`
	RemoteTrustTailscale bool           `json:"remote_trust_tailscale"`
	Extra                map[string]any `json:"extra"`
}

func DefaultSettings() Settings {
	hotkey := "Ctrl+Alt+D"
	if runtime.GOOS == "darwin" {
		hotkey = "Ctrl+Option+D"
	}
	return Settings{
		DownloadDir:          DefaultDownloadDir(),
		MaxConcurrent:        3,
		FragmentThreads:      4,
		Connections:          8,
		SpeedLimitKBPS:       0,
		FilenameTemplate:     "title_quality",
		CustomFilename:       "{uploader} - {title} [{quality}]",
		CustomSubfolder:      "{platform}/{uploader}/{date}",
		CodecPreference:      "compat",
		CookieMode:           "none",
		CookieBrowser:        "firefox",
		AutoParseClipboard:   true,
		SaveCover:            false,
		EmbedCover:           true,
		Subfolder:            "none",
		NotifyDone:           true,
		NotifySound:          true,
		OpenDirWhenDone:      false,
		SaveDanmaku:          true,
		BurnDanmaku:          true,
		DanmakuFPS:           60,
		Danmaku4K60:          true,
		KeepOriginal:         false,
		CloseToTray:          true,
		Hotkey:               hotkey,
		CoreChannel:          "stable",
		ShowHDR:              true,
		CloudUpload:          false,
		CloudKeepLocal:       true,
		CloudProvider:        "gdrive",
		RcloneBasePath:       "Sift",
		QuarkBasePath:        "Sift",
		CheckAppUpdate:       true,
		SaveSubs:             true,
		SubLangs:             "zh_orig",
		FontScale:            100,
		DarkOLED:             false,
		Theme:                "system",
		Language:             "system",
		Preset:               "pick",
		RemoteEnabled:        false,
		RemoteBind:           "tailscale",
		RemotePort:           8787,
		RemoteTrustTailscale: false,
		Extra:                map[string]any{},
	}
}

func (s *Settings) normalize() {
	if s.DownloadDir == "" {
		s.DownloadDir = DefaultDownloadDir()
	}
	if s.MaxConcurrent < 1 {
		s.MaxConcurrent = 3
	} else if s.MaxConcurrent > 10 {
		s.MaxConcurrent = 10
	}
	if s.FragmentThreads < 1 {
		s.FragmentThreads = 4
	} else if s.FragmentThreads > 16 {
		s.FragmentThreads = 16
	}
	if s.Connections < 1 {
		s.Connections = 8
	} else if s.Connections > 32 {
		s.Connections = 32
	}
	if s.SpeedLimitKBPS < 0 {
		s.SpeedLimitKBPS = 0
	} else if s.SpeedLimitKBPS > 1048576 {
		s.SpeedLimitKBPS = 1048576
	}
	if s.FontScale == 0 {
		s.FontScale = 100
	}
	if s.FontScale < 85 {
		s.FontScale = 85
	} else if s.FontScale > 130 {
		s.FontScale = 130
	}
	switch s.FilenameTemplate {
	case "custom", "title_quality", "title", "title_id", "uploader_title":
	default:
		s.FilenameTemplate = "title_quality"
	}
	switch s.CodecPreference {
	case "compat", "quality", "best":
	default:
		s.CodecPreference = "compat"
	}
	switch s.CookieMode {
	case "none", "browser", "file":
	default:
		s.CookieMode = "none"
	}
	switch s.Subfolder {
	case "custom", "none", "platform", "platform_uploader":
	default:
		s.Subfolder = "none"
	}
	switch s.SubLangs {
	case "zh_orig", "zh", "all":
	default:
		s.SubLangs = "zh_orig"
	}
	switch s.Theme {
	case "system", "light", "dark":
	default:
		s.Theme = "system"
	}
	switch s.Language {
	case "system", "zh", "en":
	default:
		s.Language = "system"
	}
	if s.Preset == "" {
		s.Preset = "pick"
	}
	switch s.RemoteBind {
	case "tailscale", "lan", "cloudflare", "localhost":
	default:
		s.RemoteBind = "tailscale"
	}
	if s.RemotePort < 1024 || s.RemotePort > 65535 {
		s.RemotePort = 8787
	}
	switch s.CloudProvider {
	case "gdrive", "quark", "rclone":
	default:
		s.CloudProvider = "gdrive"
	}
	if s.CloudProviders == nil {
		s.CloudProviders = []string{s.CloudProvider}
	} else {
		seen := make(map[string]bool, len(s.CloudProviders))
		cleaned := make([]string, 0, len(s.CloudProviders))
		for _, id := range s.CloudProviders {
			id = strings.TrimSpace(id)
			switch id {
			case "gdrive", "quark", "rclone":
				if !seen[id] {
					seen[id] = true
					cleaned = append(cleaned, id)
				}
			}
		}
		s.CloudProviders = cleaned
		if len(cleaned) > 0 {
			s.CloudProvider = cleaned[0]
		}
	}
	s.RcloneBin = strings.TrimSpace(s.RcloneBin)
	s.RcloneConfig = strings.TrimSpace(s.RcloneConfig)
	s.RcloneRemote = strings.TrimRight(strings.TrimSpace(s.RcloneRemote), ":")
	s.RcloneBasePath = normalizeCloudBasePath(s.RcloneBasePath, "Sift")
	s.QuarkBasePath = normalizeCloudBasePath(s.QuarkBasePath, "Sift")
	if s.Extra == nil {
		s.Extra = map[string]any{}
	}
}

func normalizeCloudBasePath(raw, fallback string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	s = strings.Trim(s, "/")
	if s == "" {
		return fallback
	}
	var parts []string
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		parts = append(parts, seg)
	}
	if len(parts) == 0 {
		return fallback
	}
	return strings.Join(parts, "/")
}

// SettingsStore manages thread-safe access and atomic persistence for config.json.
type SettingsStore struct {
	mu   sync.RWMutex
	path string
	cur  Settings
}

func LoadSettings(dataDir string) *SettingsStore {
	_ = os.MkdirAll(dataDir, 0o755)
	p := filepath.Join(dataDir, "config.json")
	s := DefaultSettings()
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	s.normalize()
	return &SettingsStore{path: p, cur: s}
}

func (st *SettingsStore) Get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	cp := st.cur
	if st.cur.CloudProviders != nil {
		cp.CloudProviders = append([]string{}, st.cur.CloudProviders...)
	}
	if st.cur.Extra != nil {
		cp.Extra = make(map[string]any, len(st.cur.Extra))
		for k, v := range st.cur.Extra {
			cp.Extra[k] = v
		}
	}
	return cp
}

// Update merges a JSON patch map into current settings and saves atomically.
func (st *SettingsStore) Update(patch map[string]any) (Settings, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	curBytes, err := json.Marshal(st.cur)
	if err != nil {
		return st.cur, err
	}
	var merged map[string]any
	if err := json.Unmarshal(curBytes, &merged); err != nil {
		return st.cur, err
	}
	_, hasSingleProvider := patch["cloud_provider"]
	_, hasMultiProviders := patch["cloud_providers"]
	for k, v := range patch {
		if _, ok := merged[k]; ok {
			merged[k] = v
		}
	}
	if hasSingleProvider && !hasMultiProviders {
		if single, ok := patch["cloud_provider"].(string); ok {
			single = strings.TrimSpace(single)
			if single != "" {
				merged["cloud_providers"] = []string{single}
			}
		}
	}
	outBytes, err := json.Marshal(merged)
	if err != nil {
		return st.cur, err
	}
	next := DefaultSettings()
	if err := json.Unmarshal(outBytes, &next); err != nil {
		return st.cur, err
	}
	next.normalize()
	if _, _, err := next.namingRules(); err != nil {
		return st.cur, err
	}
	pretty, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return st.cur, err
	}
	if err := fsutil.WriteFileAtomicMode(st.path, pretty, 0o600); err != nil {
		return st.cur, err
	}
	st.cur = next
	return next, nil
}

// OptionLabels returns localized setting choices for the frontend.
func OptionLabels() map[string]any {
	sep := string(os.PathSeparator)
	browsers := []string{"firefox", "edge", "chrome", "brave", "opera", "vivaldi", "chromium"}
	if runtime.GOOS == "darwin" {
		browsers = []string{"safari", "firefox", "chrome", "edge", "brave", "opera", "vivaldi", "chromium"}
	}
	return map[string]any{
		"filenameTemplates": map[string]string{
			"custom":         "自定义文件名",
			"title_quality":  "标题 [清晰度]",
			"title":          "标题",
			"title_id":       "标题 [视频ID]",
			"uploader_title": "作者 - 标题",
		},
		"codecPreferences": map[string]string{
			"compat":  "兼容优先（H.264，任何播放器都能放）",
			"quality": "体积优先（AV1/VP9/H.265，同画质文件更小）",
			"best":    "画质优先（同一清晰度选码率最高的，文件最大）",
		},
		"cookieModes": map[string]string{
			"none":    "不使用",
			"browser": "从浏览器读取",
			"file":    "cookies.txt 文件",
		},
		"subfolderModes": map[string]string{
			"custom":            "自定义子目录",
			"none":              "不分文件夹（全部放在下载目录）",
			"platform":          "按平台（如 Download" + sep + "B站" + sep + "）",
			"platform_uploader": "按平台 + 作者（如 Download" + sep + "B站" + sep + "UP主名" + sep + "）",
		},
		"subLangModes": map[string]string{
			"zh_orig": "中文 + 原语言（推荐，外语视频同时得到中文和原文字幕）",
			"zh":      "只要中文（没有中文时用原语言）",
			"all":     "全部人工字幕",
		},
		"browsers": browsers,
	}
}
