package sift

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"pandl/internal/fsutil"
)

type SiteDef struct {
	Key     string
	Name    string
	URL     string
	Domains []string
}

var builtinSites = []SiteDef{
	{"youtube.com", "YouTube", "https://www.youtube.com/", []string{"youtube.com", "google.com"}},
	{"tiktok.com", "TikTok", "https://www.tiktok.com/login", []string{"tiktok.com"}},
	{"x.com", "X", "https://x.com/i/flow/login", []string{"x.com", "twitter.com"}},
	{"instagram.com", "Instagram", "https://www.instagram.com/accounts/login/", []string{"instagram.com"}},
	{"vimeo.com", "Vimeo", "https://vimeo.com/log_in", []string{"vimeo.com"}},
	{"facebook.com", "Facebook", "https://www.facebook.com/login", []string{"facebook.com"}},
	{"twitch.tv", "Twitch", "https://www.twitch.tv/login", []string{"twitch.tv"}},
	{"nicovideo.jp", "niconico", "https://account.nicovideo.jp/login", []string{"nicovideo.jp"}},
	{"weibo.com", "微博", "https://weibo.com/login.php", []string{"weibo.com", "weibo.cn", "sina.com.cn"}},
	{"xiaohongshu.com", "小红书", "https://www.xiaohongshu.com/explore", []string{"xiaohongshu.com"}},
	{"douyin.com", "抖音", "https://www.douyin.com/", []string{"douyin.com"}},
	{"kuaishou.com", "快手", "https://www.kuaishou.com/", []string{"kuaishou.com", "gifshow.com"}},
	{"reddit.com", "Reddit", "https://www.reddit.com/login/", []string{"reddit.com"}},
}

var commonSiteKeys = []string{
	"youtube.com", "x.com", "xiaohongshu.com", "douyin.com", "kuaishou.com",
	"weibo.com", "tiktok.com", "instagram.com", "reddit.com", "facebook.com", "twitch.tv", "vimeo.com",
}

type SiteLoginView struct {
	Key        string  `json:"key"`
	Name       string  `json:"name"`
	URL        string  `json:"url"`
	LoggedIn   bool    `json:"loggedIn"`
	Expired    bool    `json:"expired,omitempty"`
	Count      int     `json:"count"`
	Saved      float64 `json:"saved"`
	Account    string  `json:"account,omitempty"`
	HasProfile bool    `json:"hasProfile,omitempty"`
	Source     string  `json:"source,omitempty"`
}

type siteMetaEntry struct {
	Name    string   `json:"name,omitempty"`
	URL     string   `json:"url,omitempty"`
	Domains []string `json:"domains,omitempty"`
	Count   int      `json:"count"`
	Saved   float64  `json:"saved"`
	Account string   `json:"account,omitempty"`
	Expired bool     `json:"expired,omitempty"`
}

type siteMetaFile struct {
	Sites map[string]siteMetaEntry `json:"sites"`
}

type activeLoginSession struct {
	site       SiteDef
	profileDir string
	portFile   string
	cmd        *exec.Cmd
	exited     chan struct{}
	relogin    bool
	sawWindow  bool
	done       bool
}

var (
	defaultBrowserCacheMu sync.Mutex
	defaultBrowserCached  string
	defaultBrowserAt      time.Time
)

func cachedDefaultBrowserHint() string {
	defaultBrowserCacheMu.Lock()
	if time.Since(defaultBrowserAt) < time.Minute && !defaultBrowserAt.IsZero() {
		v := defaultBrowserCached
		defaultBrowserCacheMu.Unlock()
		return v
	}
	defaultBrowserCacheMu.Unlock()

	hint := detectDefaultBrowserHint()
	defaultBrowserCacheMu.Lock()
	defaultBrowserCached = hint
	defaultBrowserAt = time.Now()
	defaultBrowserCacheMu.Unlock()
	return hint
}

func prioritizeBrowserCandidates[T any](items []T, keyOf func(T) string, preferred string) []T {
	if preferred == "" {
		return items
	}
	out := make([]T, 0, len(items))
	for _, it := range items {
		if keyOf(it) == preferred {
			out = append(out, it)
		}
	}
	for _, it := range items {
		if keyOf(it) != preferred {
			out = append(out, it)
		}
	}
	return out
}

// FindBrowser detects a local Chromium-family browser (Chrome / Edge / Brave / Chromium),
// preferring the user's system default Chromium browser when available.
func FindBrowser() (string, string) {
	pref := cachedDefaultBrowserHint()
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		type macApp struct{ key, name, rel string }
		apps := prioritizeBrowserCandidates([]macApp{
			{"chrome", "Chrome", "Google Chrome.app/Contents/MacOS/Google Chrome"},
			{"edge", "Edge", "Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
			{"brave", "Brave", "Brave Browser.app/Contents/MacOS/Brave Browser"},
			{"chromium", "Chromium", "Chromium.app/Contents/MacOS/Chromium"},
		}, func(a macApp) string { return a.key }, pref)
		for _, a := range apps {
			for _, base := range []string{"/Applications", filepath.Join(home, "Applications")} {
				p := filepath.Join(base, a.rel)
				if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
					return p, a.name
				}
			}
		}
		return "", ""
	}
	if runtime.GOOS == "windows" {
		roots := []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")}
		type winApp struct{ key, name, rel string }
		cands := prioritizeBrowserCandidates([]winApp{
			{"edge", "Edge", `Microsoft\Edge\Application\msedge.exe`},
			{"chrome", "Chrome", `Google\Chrome\Application\chrome.exe`},
			{"brave", "Brave", `BraveSoftware\Brave-Browser\Application\brave.exe`},
		}, func(c winApp) string { return c.key }, pref)
		for _, c := range cands {
			for _, r := range roots {
				if r == "" {
					continue
				}
				p := filepath.Join(r, c.rel)
				if _, err := os.Stat(p); err == nil {
					return p, c.name
				}
			}
		}
	}
	if runtime.GOOS == "linux" {
		type linApp struct{ key, bin string }
		cands := prioritizeBrowserCandidates([]linApp{
			{"chrome", "google-chrome"},
			{"chromium", "chromium"},
			{"chromium", "chromium-browser"},
			{"edge", "microsoft-edge"},
			{"brave", "brave-browser"},
		}, func(c linApp) string { return c.key }, pref)
		for _, c := range cands {
			if p, err := exec.LookPath(c.bin); err == nil {
				return p, c.bin
			}
		}
	}
	return "", ""
}

// BrowserService manages independent Chrome/Edge CDP site login and web media sniffing.
type BrowserService struct {
	dataDir  string
	secrets  *SecretStore
	settings *SettingsStore
	emit     func(event string, data any)

	mu        sync.Mutex
	plainCmd  *exec.Cmd
	loginSess *activeLoginSession
	siteLocks map[string]*sync.Mutex
	seq       atomic.Int64
	sniffers  map[string]*sniffSession
}

func NewBrowserService(dataDir string, secrets *SecretStore, settings *SettingsStore, emit func(string, any)) *BrowserService {
	return &BrowserService{
		dataDir:   dataDir,
		secrets:   secrets,
		settings:  settings,
		emit:      emit,
		siteLocks: map[string]*sync.Mutex{},
		sniffers:  map[string]*sniffSession{},
	}
}

func (b *BrowserService) profileDir() string {
	return filepath.Join(b.dataDir, "browser")
}

func sanitizeSiteProfileKey(key string) string {
	var sb strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(key)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			sb.WriteRune(r)
		}
	}
	out := strings.Trim(sb.String(), ".")
	if out == "" {
		return "default"
	}
	return out
}

func (b *BrowserService) siteProfileDir(key string) string {
	if b == nil || b.dataDir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	return filepath.Join(b.dataDir, "browser_profiles", sanitizeSiteProfileKey(key))
}

// HasSiteProfile reports whether a persistent browser profile exists on disk for key.
func (b *BrowserService) HasSiteProfile(key string) bool {
	dir := b.siteProfileDir(key)
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func (b *BrowserService) siteLock(key string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.siteLocks == nil {
		b.siteLocks = map[string]*sync.Mutex{}
	}
	k := sanitizeSiteProfileKey(key)
	mu := b.siteLocks[k]
	if mu == nil {
		mu = &sync.Mutex{}
		b.siteLocks[k] = mu
	}
	return mu
}

func (b *BrowserService) isLoginActiveFor(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loginSess != nil && !b.loginSess.done && b.loginSess.site.Key == key
}

func (b *BrowserService) cookieDir() string {
	return filepath.Join(b.dataDir, "cookies")
}

func (b *BrowserService) sitePath(key string) string {
	return filepath.Join(b.cookieDir(), "site_"+key+".bin")
}

func (b *BrowserService) metaPath() string {
	return filepath.Join(b.cookieDir(), "sites.json")
}

func (b *BrowserService) loadMeta() siteMetaFile {
	m := siteMetaFile{Sites: map[string]siteMetaEntry{}}
	if raw, err := os.ReadFile(b.metaPath()); err == nil {
		_ = json.Unmarshal(raw, &m)
		if m.Sites == nil {
			m.Sites = map[string]siteMetaEntry{}
		}
	}
	return m
}

func (b *BrowserService) saveMeta(m siteMetaFile) {
	_ = fsutil.WriteJSON(b.metaPath(), m)
}

// CachedSiteAccount returns the persisted account display name for key, if known.
func (b *BrowserService) CachedSiteAccount(key string) string {
	if b == nil || b.dataDir == "" {
		return ""
	}
	meta := b.loadMeta()
	return strings.TrimSpace(meta.Sites[key].Account)
}

// UpdateSiteAccount caches the resolved account display name for an existing saved site.
func (b *BrowserService) UpdateSiteAccount(key, account string) {
	if b == nil || b.dataDir == "" || key == "" {
		return
	}
	account = strings.TrimSpace(account)
	if len(account) > 140 {
		account = account[:140]
	}
	meta := b.loadMeta()
	entry, ok := meta.Sites[key]
	if !ok {
		return
	}
	if entry.Account == account {
		return
	}
	entry.Account = account
	meta.Sites[key] = entry
	b.saveMeta(meta)
}

// MarkSiteExpired updates a saved site's expired status on disk and notifies listeners
// whenever the state changes so status views stay accurate immediately.
func (b *BrowserService) MarkSiteExpired(key string, expired bool) {
	if b == nil || b.dataDir == "" || key == "" {
		return
	}
	meta := b.loadMeta()
	entry, ok := meta.Sites[key]
	if !ok {
		return
	}
	if entry.Expired == expired {
		return
	}
	entry.Expired = expired
	meta.Sites[key] = entry
	b.saveMeta(meta)
	if b.emit != nil {
		b.emit("siteLoginsUpdated", b.SiteLoginList())
	}
}

func mainDomain(host string) string {
	h := strings.Trim(strings.ToLower(host), ".")
	parts := strings.Split(h, ".")
	if len(parts) >= 3 {
		tail := parts[len(parts)-2] + "." + parts[len(parts)-1]
		switch tail {
		case "co.uk", "com.cn", "co.jp", "com.hk", "com.tw", "co.kr", "com.au":
			return strings.Join(parts[len(parts)-3:], ".")
		}
	}
	if len(parts) >= 2 {
		return strings.Join(parts[len(parts)-2:], ".")
	}
	return h
}

func (b *BrowserService) resolveSite(key, rawURL string) *SiteDef {
	if key != "" {
		for i := range builtinSites {
			if builtinSites[i].Key == key {
				s := builtinSites[i]
				return &s
			}
		}
		meta := b.loadMeta()
		if info, ok := meta.Sites[key]; ok {
			doms := info.Domains
			if len(doms) == 0 {
				doms = []string{key}
			}
			return &SiteDef{Key: key, Name: firstNonEmpty(info.Name, key), URL: firstNonEmpty(info.URL, "https://"+key+"/"), Domains: doms}
		}
	}
	txt := strings.TrimSpace(rawURL)
	if txt == "" {
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(txt), "http://") && !strings.HasPrefix(strings.ToLower(txt), "https://") {
		txt = "https://" + txt
	}
	u, err := url.Parse(txt)
	if err != nil || !strings.Contains(u.Hostname(), ".") {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	for i := range builtinSites {
		for _, d := range builtinSites[i].Domains {
			if host == d || strings.HasSuffix(host, "."+d) {
				s := builtinSites[i]
				return &s
			}
		}
	}
	dom := mainDomain(host)
	return &SiteDef{Key: dom, Name: dom, URL: txt, Domains: []string{dom}}
}

func (b *BrowserService) SiteLoginList() []SiteLoginView {
	meta := b.loadMeta()
	keys := append([]string{}, commonSiteKeys...)
	seen := map[string]bool{}
	for _, k := range keys {
		seen[k] = true
	}
	for k := range meta.Sites {
		if !seen[k] {
			if _, err := os.Stat(b.sitePath(k)); err == nil {
				keys = append(keys, k)
				seen[k] = true
			}
		}
	}
	out := make([]SiteLoginView, 0, len(keys))
	for _, k := range keys {
		s := b.resolveSite(k, "")
		if s == nil {
			continue
		}
		info, ok := meta.Sites[k]
		_, ferr := os.Stat(b.sitePath(k))
		logged := ok && ferr == nil
		expired := logged && info.Expired
		if logged && !expired && b.secrets != nil {
			if raw, rerr := b.secrets.ReadFile(b.sitePath(k)); rerr == nil {
				cks := ParseNetscapeCookies(string(raw))
				if !hasUnexpiredAuthCookies(s.Key, cks, time.Now().Unix()) {
					expired = true
				}
			}
		}
		view := SiteLoginView{
			Key:        s.Key,
			Name:       s.Name,
			URL:        s.URL,
			LoggedIn:   logged,
			Expired:    expired,
			Count:      info.Count,
			Saved:      info.Saved,
			Account:    info.Account,
			HasProfile: logged && b.HasSiteProfile(s.Key),
		}
		if !logged || expired {
			if fileCookies := b.CookieFileSiteCookies(s.Key); len(fileCookies) > 0 {
				view.LoggedIn = true
				view.Expired = false
				view.Count = len(fileCookies)
				view.Account = "cookies.txt"
				view.HasProfile = false
				view.Source = "cookie_file"
			}
		}
		out = append(out, view)
	}
	return out
}

func filterSiteCookies(all []NetscapeCookie, domains []string) []NetscapeCookie {
	var matched []NetscapeCookie
	for _, c := range all {
		dom := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
		for _, want := range domains {
			if dom == want || strings.HasSuffix(dom, "."+want) {
				matched = append(matched, c)
				break
			}
		}
	}
	return matched
}

// hasAuthenticatedSiteCookies distinguishes a real signed-in session from anonymous visitor cookies.
func hasAuthenticatedSiteCookies(siteKey string, cookies []NetscapeCookie) (bool, string) {
	vals := map[string]string{}
	for _, c := range cookies {
		if c.Name != "" && strings.TrimSpace(c.Value) != "" {
			vals[c.Name] = strings.TrimSpace(c.Value)
		}
	}
	sigOf := func(keys ...string) string {
		var parts []string
		for _, k := range keys {
			if v := vals[k]; v != "" {
				parts = append(parts, k+"="+v)
			}
		}
		if len(parts) == 0 {
			return ""
		}
		sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
		return fmt.Sprintf("%x", sum[:12])
	}
	switch siteKey {
	case "bilibili.com":
		if vals["SESSDATA"] != "" && vals["DedeUserID"] != "" {
			return true, sigOf("SESSDATA", "DedeUserID")
		}
		return false, ""
	case "youtube.com":
		if vals["SAPISID"] != "" || vals["__Secure-3PAPISID"] != "" || vals["__Secure-1PAPISID"] != "" {
			return true, sigOf("SAPISID", "__Secure-3PAPISID", "__Secure-1PAPISID", "SID")
		}
		return false, ""
	case "x.com":
		if vals["auth_token"] != "" && vals["ct0"] != "" {
			return true, sigOf("auth_token", "twid")
		}
		return false, ""
	case "instagram.com":
		if vals["sessionid"] != "" && vals["ds_user_id"] != "" {
			return true, sigOf("sessionid", "ds_user_id")
		}
		return false, ""
	case "douyin.com", "tiktok.com":
		if vals["sessionid"] != "" || vals["sessionid_ss"] != "" || vals["uid_tt"] != "" {
			return true, sigOf("sessionid", "sessionid_ss", "uid_tt")
		}
		return false, ""
	case "xiaohongshu.com":
		// Xiaohongshu sets a guest web_session before sign-in; callers additionally verify guest==false via API.
		if vals["web_session"] != "" {
			return true, sigOf("web_session", "id_token")
		}
		return false, ""
	case "weibo.com":
		if vals["SUB"] != "" && vals["SUHB"] != "" {
			return true, sigOf("SUB", "SUHB")
		}
		return false, ""
	case "kuaishou.com":
		if vals["userId"] != "" || vals["passToken"] != "" {
			return true, sigOf("userId", "passToken")
		}
		return false, ""
	case "reddit.com":
		if vals["reddit_session"] != "" || vals["token_v2"] != "" {
			return true, sigOf("reddit_session", "token_v2")
		}
		return false, ""
	case "twitch.tv":
		if vals["auth-token"] != "" {
			return true, sigOf("auth-token", "twilight-user")
		}
		return false, ""
	case "facebook.com":
		if vals["c_user"] != "" && vals["xs"] != "" {
			return true, sigOf("c_user", "xs")
		}
		return false, ""
	case "vimeo.com":
		if vals["vimeo"] != "" {
			return true, sigOf("vimeo")
		}
		return false, ""
	default:
		return false, ""
	}
}

func hasUnexpiredAuthCookies(siteKey string, cookies []NetscapeCookie, nowUnix int64) bool {
	if len(cookies) == 0 {
		return false
	}
	isBuiltin := siteKey == "bilibili.com"
	for _, s := range builtinSites {
		if s.Key == siteKey {
			isBuiltin = true
			break
		}
	}
	active := make([]NetscapeCookie, 0, len(cookies))
	for _, c := range cookies {
		if c.Expires > 0 && nowUnix > 0 && c.Expires < nowUnix {
			continue
		}
		active = append(active, c)
	}
	if !isBuiltin {
		return len(active) > 0
	}
	ok, _ := hasAuthenticatedSiteCookies(siteKey, active)
	return ok
}

// CookieFileSiteCookies returns filtered, unexpired authenticated cookies for siteKey
// from the user's configured cookies.txt (when CookieMode == "file"), or nil if unavailable.
func (b *BrowserService) CookieFileSiteCookies(siteKey string) []NetscapeCookie {
	if b == nil || b.settings == nil || strings.TrimSpace(siteKey) == "" {
		return nil
	}
	return cookieFileSiteCookiesFromSettings(b.settings, siteKey)
}

func cookieFileSiteCookiesFromSettings(settings *SettingsStore, siteKey string) []NetscapeCookie {
	all := LoadConfiguredCookieFile(settings)
	if len(all) == 0 {
		return nil
	}
	var domains []string
	if siteKey == "bilibili.com" {
		domains = []string{"bilibili.com"}
	} else {
		for _, s := range builtinSites {
			if s.Key == siteKey {
				domains = s.Domains
				break
			}
		}
	}
	if len(domains) == 0 {
		domains = []string{siteKey}
	}
	matched := filterSiteCookies(all, domains)
	if !hasUnexpiredAuthCookies(siteKey, matched, time.Now().Unix()) {
		return nil
	}
	return matched
}

func (b *BrowserService) persistSiteSession(site SiteDef, matched []NetscapeCookie, account string) error {
	if err := b.secrets.WriteFile(b.sitePath(site.Key), []byte(DumpNetscapeCookies(matched))); err != nil {
		return err
	}
	meta := b.loadMeta()
	prev := meta.Sites[site.Key]
	if account == "" && !prev.Expired {
		account = prev.Account
	}
	meta.Sites[site.Key] = siteMetaEntry{
		Name:    site.Name,
		URL:     site.URL,
		Domains: site.Domains,
		Count:   len(matched),
		Saved:   float64(time.Now().Unix()),
		Account: account,
		Expired: false,
	}
	b.saveMeta(meta)
	if b.emit != nil {
		b.emit("siteLoginsUpdated", b.SiteLoginList())
	}
	return nil
}

func closeBrowserGracefully(cmd *exec.Cmd, portFile string, exited chan struct{}) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// Ask Chromium to exit gracefully over CDP when a debugging port is active (headless mode),
	// otherwise send an OS-native polite quit (AppKit terminate / WM_CLOSE / SIGTERM) so SQLite
	// Cookies and Local Storage WAL flush cleanly to disk on Windows/macOS/Linux.
	if portFile != "" {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if wsURL, err := waitDevToolsWS(cctx, portFile, 1200*time.Millisecond); err == nil {
			dialer := websocket.Dialer{HandshakeTimeout: 2 * time.Second, Proxy: nil}
			if conn, _, derr := dialer.DialContext(cctx, wsURL, nil); derr == nil {
				_ = conn.WriteJSON(map[string]any{"id": 999, "method": "Browser.close", "params": map[string]any{}})
				_ = conn.Close()
			}
		}
		cancel()
	} else {
		gracefulQuitPID(cmd.Process.Pid)
	}
	if exited != nil {
		select {
		case <-exited:
			return
		case <-time.After(3 * time.Second):
		}
	}
	if runtime.GOOS != "windows" {
		_ = cmd.Process.Signal(os.Interrupt)
	}
	if exited != nil {
		select {
		case <-exited:
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
	_ = cmd.Process.Kill()
	if exited != nil {
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
		}
	}
}

func (b *BrowserService) SiteLoginOpen(key, rawURL string) (map[string]any, error) {
	exe, browserName := FindBrowser()
	if exe == "" {
		return nil, errors.New("未找到 Chrome 或 Edge 浏览器")
	}
	site := b.resolveSite(key, rawURL)
	if site == nil {
		return nil, errors.New("请提供有效的网站或网址")
	}
	b.SiteLoginCancel()

	profDir := b.siteProfileDir(site.Key)
	if profDir == "" {
		profDir = b.profileDir()
	}
	_ = os.MkdirAll(profDir, 0o755)
	_ = os.Remove(filepath.Join(profDir, "DevToolsActivePort"))

	_, statErr := os.Stat(b.sitePath(site.Key))
	relogin := statErr == nil

	// Launch a 100% genuine, unmodified browser window WITHOUT --remote-debugging-port
	// or any automation flags so Google Sign-In (YouTube / Continue with Google), Passkeys,
	// 2FA, and strict anti-bot login pages never flag the browser as "may not be secure".
	args := []string{
		"--user-data-dir=" + profDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--new-window",
		"--window-size=960,720",
	}
	if b.settings != nil {
		if customProxy := strings.TrimSpace(b.settings.Get().Proxy); customProxy != "" {
			args = append(args, "--proxy-server="+NormalizeGoProxyURL(customProxy))
		}
	}
	args = append(args, site.URL)

	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(exited)
	}()

	b.mu.Lock()
	b.plainCmd = cmd
	b.loginSess = &activeLoginSession{
		site:       *site,
		profileDir: profDir,
		cmd:        cmd,
		exited:     exited,
		relogin:    relogin,
	}
	b.mu.Unlock()
	return map[string]any{
		"key":         site.Key,
		"name":        site.Name,
		"url":         site.URL,
		"browserName": browserName,
		"relogin":     relogin,
	}, nil
}

func (b *BrowserService) SiteLoginCancel() {
	b.mu.Lock()
	sess := b.loginSess
	cmd := b.plainCmd
	b.loginSess = nil
	b.plainCmd = nil
	b.mu.Unlock()
	if sess != nil {
		sess.done = true
		closeBrowserGracefully(sess.cmd, sess.portFile, sess.exited)
		if sess.portFile != "" {
			_ = os.Remove(sess.portFile)
		}
		return
	}
	if cmd != nil && cmd.Process != nil {
		gracefulQuitPID(cmd.Process.Pid)
		done := make(chan struct{})
		go func() {
			_, _ = cmd.Process.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
}

func (b *BrowserService) resolveSavedAccountQuick(ctx context.Context, siteKey string, matched []NetscapeCookie) string {
	proxy := ""
	if b != nil && b.settings != nil {
		proxy = firstNonEmpty(b.settings.Get().Proxy, SystemProxy())
	}
	if name, expired, ok := b.fastSiteProfileAPI(ctx, siteKey, matched, proxy); ok && !expired && name != "" {
		return name
	}
	return ""
}

// SiteLoginPoll monitors the clean login window without attaching CDP during sign-in.
// Once the user closes the login window (including clicking the macOS red close button),
// it gracefully exits the isolated browser, reads the persisted cookies offline on about:blank,
// caches the account label via pure HTTP, and reports status "success".
func (b *BrowserService) SiteLoginPoll(ctx context.Context, key string, verifyXHS func(context.Context, []NetscapeCookie) (string, bool)) map[string]any {
	b.mu.Lock()
	sess := b.loginSess
	if sess == nil || (key != "" && sess.site.Key != key) {
		b.mu.Unlock()
		return map[string]any{"status": "idle"}
	}
	site := sess.site
	profDir := sess.profileDir
	exited := sess.exited
	cmd := sess.cmd
	sawWindow := sess.sawWindow
	b.mu.Unlock()

	windowClosed := false
	select {
	case <-exited:
		windowClosed = true
	default:
	}

	// On macOS, clicking the red close button closes the Chrome window while keeping the process alive.
	// Detect when the process had a window and now has 0 windows, then politely quit and auto-save.
	if !windowClosed && cmd != nil && cmd.Process != nil {
		if hasWin, supported := processHasOpenWindow(ctx, cmd.Process.Pid); supported {
			if hasWin && !sawWindow {
				b.mu.Lock()
				if b.loginSess == sess {
					sess.sawWindow = true
				}
				b.mu.Unlock()
			} else if !hasWin && sawWindow {
				closeBrowserGracefully(cmd, "", exited)
				windowClosed = true
			}
		}
	}

	if !windowClosed {
		hint := "请在弹出的浏览器窗口完成登录，关闭窗口即可自动保存（也可点右侧「已完成，保存会话」）"
		if site.Key == "youtube.com" {
			hint = "请在弹出的浏览器窗口右上角点击「登录」完成 Google 账号登录，关闭窗口后自动保存"
		}
		return map[string]any{"status": "waiting", "hint": hint}
	}

	b.mu.Lock()
	if b.loginSess == sess {
		sess.done = true
		b.loginSess = nil
		b.plainCmd = nil
	}
	b.mu.Unlock()

	readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	allCookies, err := b.readBrowserCookiesHeadlessFrom(readCtx, profDir)
	if err != nil {
		return map[string]any{"status": "canceled", "message": "登录窗口已关闭"}
	}
	matched := filterSiteCookies(allCookies, site.Domains)
	authed, _ := hasAuthenticatedSiteCookies(site.Key, matched)
	// For custom sites not in the builtin auth table, accept non-empty domain cookies on window close.
	isBuiltinAuth := false
	for _, s := range builtinSites {
		if s.Key == site.Key {
			isBuiltinAuth = true
			break
		}
	}
	if !authed && (isBuiltinAuth || len(matched) == 0) {
		return map[string]any{"status": "canceled", "message": "未检测到登录状态，如需登录请重试"}
	}
	acct := ""
	if site.Key == "xiaohongshu.com" && verifyXHS != nil {
		name, ok := verifyXHS(readCtx, matched)
		if !ok {
			return map[string]any{"status": "canceled", "message": "未检测到小红书登录状态，请重试"}
		}
		acct = name
	} else {
		acct = b.resolveSavedAccountQuick(readCtx, site.Key, matched)
	}
	if err := b.persistSiteSession(site, matched, acct); err != nil {
		return map[string]any{"status": "error", "message": err.Error()}
	}
	return map[string]any{
		"status":  "success",
		"key":     site.Key,
		"name":    site.Name,
		"account": acct,
		"count":   len(matched),
		"sites":   b.SiteLoginList(),
	}
}

func (b *BrowserService) SiteLoginFinish(ctx context.Context, key, rawURL string) (map[string]any, error) {
	site := b.resolveSite(key, rawURL)
	if site == nil {
		return nil, errors.New("未知网站")
	}
	profDir := b.siteProfileDir(site.Key)
	if profDir == "" {
		profDir = b.profileDir()
	}

	// Politely quit the clean login window first so Chromium flushes Cookies & Local Storage to disk.
	b.SiteLoginCancel()
	time.Sleep(350 * time.Millisecond)

	allCookies, err := b.readBrowserCookiesHeadlessFrom(ctx, profDir)
	if err != nil {
		// Backward compatibility: check legacy shared browser profile if per-site dir had nothing.
		if profDir != b.profileDir() {
			allCookies, err = b.readBrowserCookiesHeadlessFrom(ctx, b.profileDir())
		}
		if err != nil {
			return nil, err
		}
	}

	matched := filterSiteCookies(allCookies, site.Domains)
	if len(matched) == 0 {
		return nil, fmt.Errorf("未在登录浏览器中读到 %s 的登录信息，请确认已登录后重试", site.Name)
	}
	acct := b.resolveSavedAccountQuick(ctx, site.Key, matched)
	if err := b.persistSiteSession(*site, matched, acct); err != nil {
		return nil, err
	}
	return map[string]any{"key": site.Key, "name": site.Name, "account": acct, "count": len(matched), "sites": b.SiteLoginList()}, nil
}

func (b *BrowserService) SiteLoginLogout(key string) []SiteLoginView {
	b.mu.Lock()
	if b.loginSess != nil && b.loginSess.site.Key == key {
		b.mu.Unlock()
		b.SiteLoginCancel()
	} else {
		b.mu.Unlock()
	}
	b.secrets.Remove(b.sitePath(key))
	if dir := b.siteProfileDir(key); dir != "" {
		mu := b.siteLock(key)
		mu.Lock()
		_ = os.RemoveAll(dir)
		mu.Unlock()
	}
	meta := b.loadMeta()
	delete(meta.Sites, key)
	b.saveMeta(meta)
	list := b.SiteLoginList()
	if b.emit != nil {
		b.emit("siteLoginsUpdated", list)
	}
	return list
}

func (b *BrowserService) readBrowserCookiesHeadless(ctx context.Context) ([]NetscapeCookie, error) {
	return b.readBrowserCookiesHeadlessFrom(ctx, b.profileDir())
}

func (b *BrowserService) readBrowserCookiesHeadlessFrom(ctx context.Context, profDir string) ([]NetscapeCookie, error) {
	exe, _ := FindBrowser()
	if exe == "" {
		return nil, errors.New("未找到 Chrome 或 Edge 浏览器")
	}
	portFile := filepath.Join(profDir, "DevToolsActivePort")
	_ = os.Remove(portFile)
	cmd := HideCmd(exec.CommandContext(ctx, exe,
		"--user-data-dir="+profDir,
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--headless=new",
		"--disable-gpu",
		"--mute-audio",
		"--no-first-run",
		"--no-default-browser-check",
		"about:blank",
	))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(exited)
	}()
	defer func() {
		closeBrowserGracefully(cmd, portFile, exited)
		_ = os.Remove(portFile)
	}()

	wsURL, err := waitDevToolsWS(ctx, portFile, 15*time.Second)
	if err != nil {
		return nil, err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, Proxy: nil}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	_ = conn.WriteJSON(map[string]any{"id": 1, "method": "Storage.getCookies", "params": map[string]any{}})
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		var msg struct {
			ID     int `json:"id"`
			Result struct {
				Cookies []struct {
					Name     string  `json:"name"`
					Value    string  `json:"value"`
					Domain   string  `json:"domain"`
					Path     string  `json:"path"`
					Expires  float64 `json:"expires"`
					Secure   bool    `json:"secure"`
					HTTPOnly bool    `json:"httpOnly"`
				} `json:"cookies"`
			} `json:"result"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return nil, err
		}
		if msg.ID == 1 {
			out := make([]NetscapeCookie, 0, len(msg.Result.Cookies))
			for _, c := range msg.Result.Cookies {
				exp := int64(0)
				if c.Expires > 0 {
					exp = int64(c.Expires)
				}
				out = append(out, NetscapeCookie{
					Domain: c.Domain, Path: c.Path, Secure: c.Secure, Expires: exp,
					Name: c.Name, Value: c.Value, HTTPOnly: c.HTTPOnly,
				})
			}
			_ = conn.WriteJSON(map[string]any{"id": 2, "method": "Browser.close", "params": map[string]any{}})
			return out, nil
		}
	}
}

func waitDevToolsWS(ctx context.Context, portFile string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
		if raw, err := os.ReadFile(portFile); err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) >= 2 {
				if port, perr := strconv.Atoi(strings.TrimSpace(lines[0])); perr == nil && port > 0 {
					return fmt.Sprintf("ws://127.0.0.1:%d%s", port, strings.TrimSpace(lines[1])), nil
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("内置浏览器调试端口启动超时")
}

// ---------------------------------------------------------------- Page Media Sniffer

type SniffResource struct {
	ResourceID string            `json:"resourceId"`
	Key        string            `json:"key"`
	Kind       string            `json:"kind"`
	URL        string            `json:"url"`
	Label      string            `json:"label"`
	Describe   string            `json:"describe"`
	PageTitle  string            `json:"pageTitle"`
	Mime       string            `json:"mime"`
	Size       int64             `json:"size"`
	Duration   float64           `json:"duration"`
	Heights    []int             `json:"heights"`
	Codec      string            `json:"codec"`
	Live       bool              `json:"live"`
	Protected  bool              `json:"protected"`
	Small      bool              `json:"small"`
	Headers    map[string]string `json:"-"`
}

type sniffSession struct {
	id        string
	url       string
	cancel    context.CancelFunc
	mu        sync.Mutex
	resources map[string]*SniffResource
	byKey     map[string]string
	cookies   []NetscapeCookie
}

var (
	reHTMLMedia = regexp.MustCompile(`(?i)https?://[^\s"'<>\\]+?\.(?:m3u8|mpd|mp4|flv|webm)(?:\?[^\s"'<>\\]*)?`)
	reHTMLTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

func (b *BrowserService) SniffStart(rawURL, mode string) (map[string]any, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return nil, errors.New("缺少嗅探网址")
	}
	if mode == "" {
		mode = "auto"
	}
	ctx, cancel := context.WithCancel(context.Background())
	sid := fmt.Sprintf("sniff-%d", b.seq.Add(1))
	sess := &sniffSession{
		id:        sid,
		url:       u,
		cancel:    cancel,
		resources: map[string]*SniffResource{},
		byKey:     map[string]string{},
	}
	b.mu.Lock()
	b.sniffers[sid] = sess
	b.mu.Unlock()

	go b.runSniff(ctx, sess, mode)
	return map[string]any{"sniffId": sid, "url": u}, nil
}

func (b *BrowserService) SniffStop(sniffID string) bool {
	b.mu.Lock()
	sess := b.sniffers[sniffID]
	b.mu.Unlock()
	if sess == nil {
		return false
	}
	sess.cancel()
	return true
}

func (b *BrowserService) SniffResourceExtra(sniffID, resourceID string) (string, *ParseExtra, error) {
	b.mu.Lock()
	sess := b.sniffers[sniffID]
	b.mu.Unlock()
	if sess == nil {
		return "", nil, errors.New("嗅探会话已失效")
	}
	sess.mu.Lock()
	res := sess.resources[resourceID]
	cookies := append([]NetscapeCookie{}, sess.cookies...)
	sess.mu.Unlock()
	if res == nil {
		return "", nil, errors.New("嗅探资源不存在")
	}
	headers := map[string]string{"Referer": sess.url, "User-Agent": browserUA}
	for k, v := range res.Headers {
		headers[k] = v
	}
	return res.URL, &ParseExtra{
		Headers: headers,
		Cookies: cookies,
		Title:   res.PageTitle,
		Page:    sess.url,
	}, nil
}

func (b *BrowserService) pushSniff(sess *sniffSession, stage string, done bool, errMsg string) {
	sess.mu.Lock()
	list := make([]*SniffResource, 0, len(sess.resources))
	for _, r := range sess.resources {
		cp := *r
		list = append(list, &cp)
	}
	sess.mu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].ResourceID < list[j].ResourceID })
	b.emit("sniffUpdate", map[string]any{
		"sniffId":   sess.id,
		"url":       sess.url,
		"stage":     stage,
		"resources": list,
		"done":      done,
		"error":     errMsg,
	})
}

func (b *BrowserService) addSniffURL(sess *sniffSession, mediaURL, pageTitle, mime string, headers map[string]string) bool {
	low := strings.ToLower(mediaURL)
	kind := "video"
	switch {
	case strings.Contains(low, ".m3u8") || strings.Contains(mime, "mpegurl"):
		kind = "hls"
	case strings.Contains(low, ".mpd") || strings.Contains(mime, "dash+xml"):
		kind = "dash"
	case strings.Contains(low, ".mp4") || strings.Contains(mime, "video/mp4"):
		kind = "mp4"
	case strings.Contains(low, ".webm") || strings.Contains(mime, "video/webm"):
		kind = "webm"
	case strings.Contains(low, ".flv"):
		kind = "flv"
	default:
		return false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if _, exists := sess.byKey[mediaURL]; exists {
		return false
	}
	rid := fmt.Sprintf("res-%d", b.seq.Add(1))
	label := strings.ToUpper(kind) + " 视频流"
	if pageTitle != "" {
		label = pageTitle + " (" + strings.ToUpper(kind) + ")"
	}
	sess.byKey[mediaURL] = rid
	sess.resources[rid] = &SniffResource{
		ResourceID: rid,
		Key:        mediaURL,
		Kind:       kind,
		URL:        mediaURL,
		Label:      label,
		Describe:   strings.ToUpper(kind),
		PageTitle:  pageTitle,
		Mime:       mime,
		Heights:    []int{},
		Headers:    headers,
	}
	return true
}

func (b *BrowserService) runSniff(ctx context.Context, sess *sniffSession, mode string) {
	if mode == "auto" || mode == "static" {
		b.pushSniff(sess, "static", false, "")
		client := NewHTTPClient(b.settings.Get().Proxy, 18*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, sess.url, nil)
		if err == nil {
			req.Header.Set("User-Agent", browserUA)
			if resp, rerr := client.Do(req); rerr == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				_ = resp.Body.Close()
				html := strings.ReplaceAll(string(raw), `\/`, `/`)
				title := ""
				if m := reHTMLTitle.FindStringSubmatch(html); len(m) == 2 {
					title = strings.TrimSpace(m[1])
				}
				found := 0
				for _, hit := range reHTMLMedia.FindAllString(html, 50) {
					if b.addSniffURL(sess, hit, title, "", map[string]string{"Referer": sess.url}) {
						found++
					}
				}
				if found > 0 || mode == "static" {
					b.pushSniff(sess, "done", true, "")
					return
				}
			}
		}
	}

	exe, _ := FindBrowser()
	if exe == "" {
		b.pushSniff(sess, "done", true, "静态嗅探未发现媒体，且本机未检测到 Chrome/Edge 进行动态嗅探")
		return
	}

	headless := mode != "browser"
	stage := "dynamic"
	if !headless {
		stage = "browser"
	}
	b.pushSniff(sess, stage, false, "")

	portFile := filepath.Join(b.profileDir(), "DevToolsActivePort")
	_ = os.Remove(portFile)
	args := []string{
		"--user-data-dir=" + b.profileDir(),
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
	}
	if headless {
		args = append(args, "--headless=new", "--disable-gpu", "--mute-audio")
	}
	args = append(args, sess.url)
	cmd := exec.CommandContext(ctx, exe, args...)
	if headless {
		cmd = HideCmd(cmd)
	}
	if err := cmd.Start(); err != nil {
		b.pushSniff(sess, "error", true, err.Error())
		return
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		_ = os.Remove(portFile)
	}()

	wsURL, err := waitDevToolsWS(ctx, portFile, 15*time.Second)
	if err != nil {
		b.pushSniff(sess, "error", true, err.Error())
		return
	}
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, Proxy: nil}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		b.pushSniff(sess, "error", true, err.Error())
		return
	}
	defer conn.Close()

	_ = conn.WriteJSON(map[string]any{"id": 1, "method": "Target.setDiscoverTargets", "params": map[string]any{"discover": true}})
	_ = conn.WriteJSON(map[string]any{"id": 2, "method": "Target.setAutoAttach", "params": map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true,
	}})

	maxWait := 25 * time.Second
	if !headless {
		maxWait = 5 * time.Minute
	}
	timer := time.NewTimer(maxWait)
	defer timer.Stop()

	msgCh := make(chan map[string]any, 64)
	go func() {
		defer close(msgCh)
		for {
			var m map[string]any
			if err := conn.ReadJSON(&m); err != nil {
				return
			}
			msgCh <- m
		}
	}()

	nextCmdID := 10
	for {
		select {
		case <-ctx.Done():
			b.pushSniff(sess, "done", true, "")
			return
		case <-timer.C:
			b.pushSniff(sess, "done", true, "")
			return
		case m, ok := <-msgCh:
			if !ok {
				b.pushSniff(sess, "done", true, "")
				return
			}
			method, _ := m["method"].(string)
			params, _ := m["params"].(map[string]any)
			if method == "Target.attachedToTarget" {
				if sid, _ := params["sessionId"].(string); sid != "" {
					nextCmdID++
					_ = conn.WriteJSON(map[string]any{"id": nextCmdID, "sessionId": sid, "method": "Network.enable"})
				}
			} else if method == "Network.responseReceived" {
				respObj, _ := params["response"].(map[string]any)
				rURL, _ := respObj["url"].(string)
				rMime, _ := respObj["mimeType"].(string)
				if b.addSniffURL(sess, rURL, "", rMime, map[string]string{"Referer": sess.url}) {
					b.pushSniff(sess, stage, false, "")
				}
			}
		}
	}
}

func (b *BrowserService) Shutdown() {
	b.SiteLoginCancel()
	b.mu.Lock()
	for _, s := range b.sniffers {
		s.cancel()
	}
	b.mu.Unlock()
}

type pageCall func(string, map[string]any) (map[string]any, error)

// withPage runs a single operation in a fresh ephemeral profile, isolated from other logins.
func (b *BrowserService) withPage(ctx context.Context, targetURL string, cookies []NetscapeCookie, onResponse func(id, rawURL string), run func(pageCall) error) error {
	return b.withSitePage(ctx, "", targetURL, cookies, onResponse, run)
}

// withSitePage runs a headless browser operation. When siteKey matches an existing persistent
// per-site profile (`browser_profiles/<site>`), it reuses that full profile (preserving
// localStorage, IndexedDB, msToken/ttwid/webId, and device fingerprint) and writes any rotated
// cookies back to `cookies/site_<site>.bin` on clean exit so yt-dlp stays logged in too.
func (b *BrowserService) withSitePage(ctx context.Context, siteKey, targetURL string, cookies []NetscapeCookie, onResponse func(id, rawURL string), run func(pageCall) error) error {
	exe, _ := FindBrowser()
	if exe == "" {
		return errors.New("未找到 Chrome 或 Edge 浏览器")
	}
	if strings.TrimSpace(targetURL) == "" {
		return errors.New("网页地址为空")
	}

	var (
		userDataDir string
		persistent  bool
		unlockSite  func()
	)
	if siteKey != "" && b != nil && b.HasSiteProfile(siteKey) && !b.isLoginActiveFor(siteKey) {
		mu := b.siteLock(siteKey)
		mu.Lock()
		// Re-check after acquiring lock in case logout/login started concurrently.
		if b.HasSiteProfile(siteKey) && !b.isLoginActiveFor(siteKey) {
			userDataDir = b.siteProfileDir(siteKey)
			persistent = true
			unlockSite = mu.Unlock
		} else {
			mu.Unlock()
		}
	}
	if unlockSite != nil {
		defer unlockSite()
	}
	if !persistent {
		tmpProfile, err := os.MkdirTemp("", "sift-page-*")
		if err != nil {
			return err
		}
		userDataDir = tmpProfile
		defer os.RemoveAll(tmpProfile)
	}

	portFile := filepath.Join(userDataDir, "DevToolsActivePort")
	_ = os.Remove(portFile)
	args := []string{
		"--user-data-dir=" + userDataDir,
		"--remote-debugging-port=0",
		"--remote-debugging-address=127.0.0.1",
		"--headless=new",
		"--disable-gpu",
		"--mute-audio",
		"--hide-scrollbars",
		"--window-size=1280,900",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-blink-features=AutomationControlled",
	}
	if runtime.GOOS == "linux" {
		args = append(args, "--disable-dev-shm-usage")
	}
	if b != nil && b.settings != nil {
		if effProxy := NormalizeGoProxyURL(firstNonEmpty(b.settings.Get().Proxy, SystemProxy())); effProxy != "" {
			args = append(args, "--proxy-server="+effProxy)
		}
	}
	args = append(args, "about:blank")

	cmd := HideCmd(exec.CommandContext(ctx, exe, args...))
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(exited)
	}()
	defer func() {
		if persistent {
			closeBrowserGracefully(cmd, portFile, exited)
			_ = os.Remove(portFile)
		} else {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				select {
				case <-exited:
				case <-time.After(2 * time.Second):
				}
			}
		}
	}()

	wsURL, err := waitDevToolsWS(ctx, portFile, 22*time.Second)
	if err != nil {
		return err
	}

	// Read page target WebSocket URL from /json/list on the exact same port
	pageWS := wsURL
	if rawPort, rerr := os.ReadFile(portFile); rerr == nil {
		lines := strings.Split(strings.TrimSpace(string(rawPort)), "\n")
		if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
			listURL := "http://127.0.0.1:" + strings.TrimSpace(lines[0]) + "/json/list"
			noProxyClient := &http.Client{
				Timeout:   5 * time.Second,
				Transport: &http.Transport{Proxy: nil},
			}
			if resp, gerr := noProxyClient.Get(listURL); gerr == nil {
				var targets []struct {
					Type                 string `json:"type"`
					WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
				}
				if json.NewDecoder(resp.Body).Decode(&targets) == nil {
					for _, t := range targets {
						if t.Type == "page" && t.WebSocketDebuggerURL != "" {
							pageWS = t.WebSocketDebuggerURL
							break
						}
					}
				}
				_ = resp.Body.Close()
			}
		}
	}

	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, Proxy: nil}
	conn, _, err := dialer.DialContext(ctx, pageWS, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	seq := 0
	callCDP := func(method string, params map[string]any) (map[string]any, error) {
		seq++
		id := seq
		if params == nil {
			params = map[string]any{}
		}
		if err := conn.WriteJSON(map[string]any{"id": id, "method": method, "params": params}); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(15 * time.Second)
		if method == "Page.navigate" {
			deadline = time.Now().Add(40 * time.Second)
		}
		if method == "Runtime.evaluate" {
			deadline = time.Now().Add(3 * time.Minute)
		}
		if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
			deadline = dl
		}
		_ = conn.SetReadDeadline(deadline)
		for {
			var msg map[string]any
			if err := conn.ReadJSON(&msg); err != nil {
				return nil, err
			}
			if onResponse != nil && msg["method"] == "Network.responseReceived" {
				params := asMap(msg["params"])
				response := asMap(params["response"])
				if params["type"] != "Preflight" && asInt64(response["status"]) == 200 {
					onResponse(asStr(params["requestId"]), asStr(response["url"]))
				}
			}
			if mid, ok := msg["id"].(float64); ok && int(mid) == id {
				if errObj, hasErr := msg["error"].(map[string]any); hasErr {
					return nil, fmt.Errorf("CDP %s: %v", method, errObj["message"])
				}
				res, _ := msg["result"].(map[string]any)
				return res, nil
			}
		}
	}

	_, _ = callCDP("Page.enable", nil)
	_, _ = callCDP("Network.enable", nil)
	_, _ = callCDP("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": 1280, "height": 900, "deviceScaleFactor": 2, "mobile": false,
	})
	_, _ = callCDP("Network.setUserAgentOverride", map[string]any{
		"userAgent": browserUA,
	})

	// Inject site cookies when using an ephemeral profile, OR when a persistent profile lacks auth cookies.
	needInject := !persistent
	if persistent && len(cookies) > 0 && siteKey != "" {
		if curRes, cerr := callCDP("Storage.getCookies", nil); cerr == nil {
			existing := parseCDPCookies(curRes["cookies"])
			siteDef := b.resolveSite(siteKey, "")
			if siteDef != nil {
				matchedExisting := filterSiteCookies(existing, siteDef.Domains)
				if ok, _ := hasAuthenticatedSiteCookies(siteKey, matchedExisting); !ok {
					needInject = true
				}
			}
		}
	}
	if needInject {
		if u, perr := url.Parse(targetURL); perr == nil && len(cookies) > 0 {
			host := strings.ToLower(u.Hostname())
			cdpCookies := make([]map[string]any, 0, len(cookies))
			for _, c := range cookies {
				dom := strings.ToLower(strings.TrimPrefix(c.Domain, "."))
				if dom == "" || c.Name == "" {
					continue
				}
				if host == dom || strings.HasSuffix(host, "."+dom) {
					ck := map[string]any{
						"name":   c.Name,
						"value":  c.Value,
						"domain": c.Domain,
						"path":   firstNonEmpty(c.Path, "/"),
						"secure": c.Secure,
					}
					if c.Expires > 0 {
						ck["expires"] = float64(c.Expires)
					}
					cdpCookies = append(cdpCookies, ck)
				}
			}
			if len(cdpCookies) > 0 {
				if _, err := callCDP("Network.setCookies", map[string]any{"cookies": cdpCookies}); err != nil {
					return errors.New("载入网站登录状态失败，请重新登录")
				}
			}
		}
	}

	if _, err := callCDP("Page.navigate", map[string]any{"url": targetURL}); err != nil {
		return err
	}

	runErr := run(callCDP)

	// Persist refreshed/rotated cookies back to cookies/site_<key>.bin so yt-dlp and pure HTTP stay fresh.
	if persistent && siteKey != "" && b != nil && b.secrets != nil && ctx.Err() == nil {
		if curRes, cerr := callCDP("Storage.getCookies", nil); cerr == nil {
			if siteDef := b.resolveSite(siteKey, ""); siteDef != nil {
				matched := filterSiteCookies(parseCDPCookies(curRes["cookies"]), siteDef.Domains)
				if ok, _ := hasAuthenticatedSiteCookies(siteKey, matched); ok {
					_ = b.secrets.WriteFile(b.sitePath(siteDef.Key), []byte(DumpNetscapeCookies(matched)))
				}
			}
		}
	}

	return runErr
}

func parseCDPCookies(raw any) []NetscapeCookie {
	items := asSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]NetscapeCookie, 0, len(items))
	for _, item := range items {
		m := asMap(item)
		name := asStr(m["name"])
		dom := asStr(m["domain"])
		if name == "" || dom == "" {
			continue
		}
		var exp int64
		if f, ok := m["expires"].(float64); ok && f > 0 {
			exp = int64(f)
		}
		sec, _ := m["secure"].(bool)
		httpOnly, _ := m["httpOnly"].(bool)
		out = append(out, NetscapeCookie{
			Domain:   dom,
			Path:     firstNonEmpty(asStr(m["path"]), "/"),
			Secure:   sec,
			Expires:  exp,
			Name:     name,
			Value:    asStr(m["value"]),
			HTTPOnly: httpOnly,
		})
	}
	return out
}

func (b *BrowserService) CapturePageScreenshot(ctx context.Context, targetURL, destPath string, cookies []NetscapeCookie) error {
	shotCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	return b.withPage(shotCtx, targetURL, cookies, nil, func(callCDP pageCall) error {
		// Wait briefly for SPA hydration / images to settle
		select {
		case <-shotCtx.Done():
			return shotCtx.Err()
		case <-time.After(2800 * time.Millisecond):
		}

		// Measure page height (capped at 4800px so screenshot stays sharp and compact)
		clipHeight := 900.0
		if res, err := callCDP("Runtime.evaluate", map[string]any{
			"expression":    `Math.min(4800, Math.max(900, document.documentElement.scrollHeight || document.body.scrollHeight || 900))`,
			"returnByValue": true,
		}); err == nil {
			if inner, ok := res["result"].(map[string]any); ok {
				if hv, ok := inner["value"].(float64); ok && hv >= 400 {
					clipHeight = hv
				}
			}
		}

		shotRes, err := callCDP("Page.captureScreenshot", map[string]any{
			"format":                "png",
			"captureBeyondViewport": true,
			"clip": map[string]any{
				"x": 0, "y": 0, "width": 1280, "height": clipHeight, "scale": 1,
			},
		})
		if err != nil {
			return err
		}
		b64, _ := shotRes["data"].(string)
		if b64 == "" {
			return errors.New("截图数据为空")
		}
		pngBytes, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return err
		}
		return fsutil.WriteFileAtomic(destPath, pngBytes)
	})
}
