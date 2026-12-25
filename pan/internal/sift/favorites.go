package sift

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed favorites.js
var savedPageScript string

// Only allow navigation to the platform's own saved pages. Never navigate
// directly to a URL supplied by a page, a sync rule or the renderer.
var savedSites = map[string]string{
	"douyin.com":      "https://www.douyin.com/user/self?showTab=favorite_collection",
	"xiaohongshu.com": "https://www.xiaohongshu.com/explore",
	"youtube.com":     "https://www.youtube.com/feed/playlists",
	"x.com":           "https://x.com/i/bookmarks",
	"instagram.com":   "https://www.instagram.com/",
	"tiktok.com":      "https://www.tiktok.com/",
}

type FavoritePage struct {
	IncompleteGrid bool               `json:"incompleteGrid,omitempty"`
	LoginRequired  bool               `json:"loginRequired,omitempty"`
	Unverified     bool               `json:"unverified,omitempty"`
	Via            string             `json:"via,omitempty"`
	Method         string             `json:"method,omitempty"`
	Cached         bool               `json:"cached,omitempty"`
	SyncedAt       int64              `json:"syncedAt,omitempty"`
	PreviewID      string             `json:"previewId,omitempty"`
	Site           string             `json:"site"`
	Sources        []CollectionSource `json:"sources"`
	ActiveSource   string             `json:"activeSource"`
	Title          string             `json:"title"`
	Entries        []CollectionEntry  `json:"entries"`
	Partial        bool               `json:"partial"`
	Next           string             `json:"next,omitempty"`
	Error          string             `json:"error,omitempty"`
	owner          string
}

type backgroundSyncCtxKey struct{}

// WithBackgroundSync marks ctx as belonging to an automated background sync job
// that must never steal window focus or open foreground popups.
func WithBackgroundSync(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundSyncCtxKey{}, true)
}

// IsBackgroundSync reports whether ctx belongs to an automated background sync job
// that must never steal window focus or open foreground popups.
func IsBackgroundSync(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(backgroundSyncCtxKey{}).(bool)
	return v
}

var (
	biliFolderID   = regexp.MustCompile(`^fav:[0-9]{1,22}$`)
	douyinFolderID = regexp.MustCompile(`^collects:[0-9]{1,22}$`)
	playlistID     = regexp.MustCompile(`^[A-Za-z0-9_-]{6,128}$`)
	bookmarkFolder = regexp.MustCompile(`^/i/bookmarks/[0-9]+/?$`)
	instagramSaved = regexp.MustCompile(`^/[a-zA-Z0-9_.]+/saved/(?:[a-zA-Z0-9_.%-]+/(?:[0-9]+/?)?)?$`)
	profilePath    = map[string]*regexp.Regexp{
		"xiaohongshu.com": regexp.MustCompile(`^/user/profile/[a-zA-Z0-9_-]+/?$`),
		"tiktok.com":      regexp.MustCompile(`^/@[a-zA-Z0-9_.-]+/?$`),
		"instagram.com":   regexp.MustCompile(`^/[a-zA-Z0-9_.]+/saved/$`),
	}
	savedItemPaths = map[string]*regexp.Regexp{
		"bilibili.com":    regexp.MustCompile(`^/video/(BV[a-zA-Z0-9]+)/?$`),
		"youtube.com":     regexp.MustCompile(`^/(?:watch|(?:shorts|live)/([a-zA-Z0-9_-]+)/?)$`),
		"xiaohongshu.com": regexp.MustCompile(`^/(?:explore|discovery/item|user/profile/[\w-]+)/([\w-]+)/?$`),
		"douyin.com":      regexp.MustCompile(`^/(?:video|note|slides)/(\d+)/?$`),
		"x.com":           regexp.MustCompile(`^/\w+/status/(\d+)/?$`),
		"instagram.com":   regexp.MustCompile(`^/(?:[\w.]+/)?(?:p|reel|reels|tv)/([\w-]+)/?$`),
		"tiktok.com":      regexp.MustCompile(`^/@[\w.-]+/(?:photo|video)/(\d+)/?$`),
	}
)

var ErrExtensionOffline = errors.New("浏览器扩展未连接或未授权，请打开已配对的浏览器并检查收藏授权")

type SavedBrowser interface {
	ReadSaved(ctx context.Context, site, key, owner string) (*FavoritePage, string, error)
}

func CanReadSaved(site, key string) bool {
	if site == "bilibili.com" {
		return key == "" || biliFolderID.MatchString(key)
	}
	if site == "douyin.com" && strings.HasPrefix(key, "folder:") {
		return len(key) > 7 && len(key) < 512
	}
	_, err := savedURL(site, key)
	return err == nil
}

func savedURL(site, key string) (string, error) {
	root, ok := savedSites[site]
	if !ok {
		return "", errors.New("不支持此收藏平台")
	}
	if site == "douyin.com" && (key == "" || douyinFolderID.MatchString(key)) {
		return root + "&showSubTab=favorite_folder", nil
	}
	if key == "" || (key == "all" && site != "youtube.com" && site != "instagram.com") {
		return root, nil
	}
	switch site {
	case "youtube.com":
		if playlistID.MatchString(key) && !strings.HasPrefix(key, "LL") && !strings.HasPrefix(key, "WL") && !strings.HasPrefix(key, "RD") {
			return "https://www.youtube.com/playlist?list=" + key, nil
		}
	case "x.com":
		if bookmarkFolder.MatchString(key) {
			return "https://x.com" + key, nil
		}
	case "instagram.com":
		if reIGCollectionKey.MatchString(key) {
			return root, nil
		}
		if instagramSaved.MatchString(key) && !strings.Contains(key, "..") && !strings.Contains(strings.ToLower(key), "%2e") {
			return "https://www.instagram.com" + key, nil
		}
	default:
		if site != "douyin.com" && strings.HasPrefix(key, "folder:") && len(key) > 7 && len(key) < 512 {
			return root, nil
		}
	}
	return "", errors.New("无效的收藏夹或播放列表")
}

// Derive the stable identity from the canonical post link, not its title,
// position or an expiring share token. Discard links to external sites.
func normalizeSavedItems(site string, entries []CollectionEntry) []CollectionEntry {
	out := make([]CollectionEntry, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		u, err := url.Parse(e.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Host != site && u.Host != "www."+site) {
			continue
		}
		m := savedItemPaths[site].FindStringSubmatch(u.Path)
		if m == nil {
			continue
		}
		q := u.Query()
		u.RawQuery, u.Fragment, u.RawPath = "", "", ""
		if site == "youtube.com" {
			e.ID = firstNonEmpty(m[1], q.Get("v"))
			u.Path = "/watch"
			if !playlistID.MatchString(e.ID) {
				continue
			}
			u.RawQuery = "v=" + e.ID
		} else {
			e.ID = m[1]
			if site == "xiaohongshu.com" {
				u.Path = "/explore/" + e.ID
				if token := q.Get("xsec_token"); token != "" {
					u.RawQuery = url.Values{"xsec_token": {token}, "xsec_source": {firstNonEmpty(q.Get("xsec_source"), "pc_user")}}.Encode()
				}
			}
		}
		if seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		e.URL = u.String()
		e.Title = firstNonEmpty(strings.TrimSpace(e.Title), e.ID)
		e.Index = len(out)
		out = append(out, e)
	}
	return out
}

func (b *BrowserService) readSavedPage(ctx context.Context, site, key string, cookies []NetscapeCookie) (*FavoritePage, error) {
	target, err := savedURL(site, key)
	if err != nil {
		return nil, err
	}
	if site == "douyin.com" {
		return b.douyinFolders(ctx, target, key, cookies)
	}
	var page FavoritePage
	args, _ := json.Marshal([]string{site, key})
	expr := "(" + savedPageScript + ")(..." + string(args) + ")"
	var feedIDs []string
	observe := func(id, rawURL string) {
		if (key == "" || key == "all") && len(feedIDs) < 500 && isSavedFeed(site, rawURL) {
			feedIDs = append(feedIDs, id)
		}
	}
	err = b.withSitePage(ctx, site, target, cookies, observe, func(call pageCall) error {
		for step := 0; step < 2; step++ {
			// Page.navigate returns before the new document gets an execution context.
			for attempt := 0; ; attempt++ {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(350 * time.Millisecond):
				}
				res, err := call("Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true})
				if err != nil {
					// SPA redirects can destroy the document between navigation
					// and evaluation. Retry only this transient CDP failure.
					if attempt < 14 && strings.Contains(strings.ToLower(err.Error()), "context") && ctx.Err() == nil {
						continue
					}
					return err
				}
				result, _ := res["result"].(map[string]any)
				value, ok := result["value"].(map[string]any)
				if !ok || value["waiting"] == true || (step > 0 && asStr(value["next"]) != "") {
					if attempt < 14 {
						continue
					}
					return errors.New("未能打开收藏页面，请检查网络与账号登录状态")
				}
				page = FavoritePage{}
				raw, err := json.Marshal(value)
				if err != nil {
					return err
				}
				if err = json.Unmarshal(raw, &page); err != nil {
					return err
				}
				break
			}
			if len(feedIDs) > 0 && page.Next == "" {
				// A virtualized grid can discard cards as it scrolls. Prefer the
				// site's actual saved-feed responses when available.
				items, partial := savedFeedEntries(call, site, feedIDs)
				if len(items) > 0 {
					page.Entries = items
					page.Partial = page.Partial || partial
					page.ActiveSource = "all"
					page.Title = "全部收藏"
					if len(page.Sources) == 0 {
						page.Sources = []CollectionSource{{Key: "all", Label: page.Title}}
					}
					page.Error = ""
				}
			}
			if page.Error != "" {
				return errors.New(page.Error)
			}
			if page.Next == "" {
				return nil
			}
			if step > 0 || profilePath[site] == nil || !profilePath[site].MatchString(page.Next) || strings.Contains(page.Next, "..") {
				return errors.New("无法定位个人收藏页")
			}
			if _, err := call("Page.navigate", map[string]any{"url": "https://www." + site + page.Next}); err != nil {
				return err
			}
		}
		return errors.New("未找到收藏页面")
	})
	if err != nil {
		return nil, err
	}
	return validateSavedPage(site, key, &page)
}

func validateSavedPage(site, key string, page *FavoritePage) (*FavoritePage, error) {
	if page == nil {
		return nil, errors.New("未收到收藏页面")
	}
	if page.LoginRequired {
		return nil, errors.New("当前浏览器未登录此网站，请登录后重试")
	}
	if page.Error != "" {
		return nil, errors.New(page.Error)
	}
	if page.Next != "" || len(page.Sources) > 10000 || len(page.Entries) > 10000 {
		return nil, errors.New("收藏页面返回异常")
	}
	if page.ActiveSource != key && !(key == "" && page.ActiveSource == "all" && CanReadSaved(site, "all")) {
		return nil, errors.New("未能确认当前收藏夹")
	}
	sources := []CollectionSource{}
	for _, src := range page.Sources {
		if CanReadSaved(site, src.Key) && src.Key != "" {
			sources = append(sources, src)
		}
	}
	page.Sources = sources
	original := len(page.Entries)
	page.Entries = normalizeSavedItems(site, page.Entries)
	if original > 0 && len(page.Entries) == 0 {
		return nil, errors.New("未找到有效的收藏链接")
	}
	if site == "youtube.com" && page.ActiveSource == "" && page.Title == "playlists" {
		return page, nil
	}
	if page.ActiveSource == "" && len(sources) == 0 {
		return nil, errors.New("没有找到可读取的收藏夹或播放列表，请检查登录状态")
	}
	return page, nil
}

func (m *MediaEngine) favoriteSession(site string) ([]NetscapeCookie, string, error) {
	var cookies []NetscapeCookie
	if site == "bilibili.com" {
		if m.bili != nil {
			cookies = m.bili.LoadCookies()
		}
		if len(cookies) == 0 {
			cookies = cookieFileSiteCookiesFromSettings(m.settings, site)
		}
	} else if _, ok := savedSites[site]; ok {
		if m.secrets != nil && m.browser != nil {
			if raw, err := m.secrets.ReadFile(m.browser.sitePath(site)); err == nil {
				cookies = ParseNetscapeCookies(string(raw))
			}
		}
		// Fall back to configured cookies.txt (headless / NAS / manual cookie users) when no
		// active per-site session exists or the saved per-site cookies are expired.
		if len(cookies) == 0 || !hasUnexpiredAuthCookies(site, cookies, time.Now().Unix()) {
			if fileCookies := cookieFileSiteCookiesFromSettings(m.settings, site); len(fileCookies) > 0 {
				cookies = fileCookies
			}
		}
	} else {
		return nil, "", errors.New("不支持此收藏平台")
	}
	if len(cookies) == 0 {
		return nil, "", errors.New("请先在账号中心登录该平台")
	}
	// Prefer stable user IDs. For sites without one, tie automatic jobs to
	// this saved session and require a fresh preview after changing accounts.
	id := map[string]string{"bilibili.com": "DedeUserID", "x.com": "twid", "instagram.com": "ds_user_id", "tiktok.com": "uid_tt", "douyin.com": "uid_tt"}[site]
	identity := DumpNetscapeCookies(cookies)
	for _, c := range cookies {
		if c.Name == id && c.Value != "" {
			identity = c.Value
			break
		}
	}
	return cookies, fmt.Sprintf("%x", sha256.Sum256([]byte(site+"\n"+identity))), nil
}

func (m *MediaEngine) readFavorite(ctx context.Context, site, key, expected string) (*FavoritePage, error) {
	timeout := 150 * time.Second
	if site == "x.com" {
		timeout = 215 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if site == "youtube.com" && key != "" {
		var err error
		key, err = youtubePlaylistKey(key)
		if err != nil || key == "" {
			return nil, errors.New("请输入有效的 YouTube 播放列表链接或 ID，暂不支持喜欢、稍后观看和自动混播")
		}
		if expected == "public:"+key {
			return m.publicPlaylist(ctx, key)
		}
	}
	pinned := strings.HasPrefix(expected, "extension:")
	if !CanReadSaved(site, key) {
		return nil, errors.New("无效的收藏夹或播放列表")
	}
	if (expected == "" || pinned) && m.SavedBrowser != nil {
		page, owner, err := m.SavedBrowser.ReadSaved(ctx, site, key, expected)
		// An empty, unfinished TikTok grid may recover in a fresh tab. Retry
		// only once, under the original deadline and the very same grant.
		if site == "tiktok.com" && err == nil && page != nil && page.IncompleteGrid &&
			!page.LoginRequired && len(page.Entries) == 0 && ctx.Err() == nil &&
			strings.HasPrefix(owner, "extension:") && !strings.HasSuffix(owner, ":") &&
			(expected == "" || expected == owner) {
			var retryOwner string
			page, retryOwner, err = m.SavedBrowser.ReadSaved(ctx, site, key, owner)
			if err != nil {
				return nil, err
			}
			if owner != retryOwner {
				return nil, errors.New("浏览器账号已变更，请重新打开收藏")
			}
		}
		// Only an initial preview may fall back after a sign-in/unconfirmed failure.
		// Never switch a selected folder or a scheduled rule to another user.
		initialFallbackOK := expected == "" && key == "" && (err != nil || (page != nil && (page.LoginRequired || page.Error != "")))
		if err == nil {
			page, err = validateSavedPage(site, key, page)
			if err == nil {
				page.Site, page.owner, page.Via, page.Method = site, owner, "extension", "extension"
				page.Unverified = strings.HasSuffix(owner, ":") && page.ActiveSource != ""
				return page, nil
			}
		}
		if !pinned && !errors.Is(err, ErrExtensionOffline) && site == "youtube.com" && key != "" && ctx.Err() == nil {
			if public, e := m.publicPlaylist(ctx, key); e == nil {
				return public, nil
			}
		}
		if !errors.Is(err, ErrExtensionOffline) {
			if !initialFallbackOK || ctx.Err() != nil {
				return nil, err
			}
			if _, _, sessionErr := m.favoriteSession(site); sessionErr != nil {
				return nil, err
			}
		}
	}
	if pinned {
		return nil, ErrExtensionOffline
	}
	cookies, owner, err := m.favoriteSession(site)
	if err != nil && site == "youtube.com" && key != "" && expected == "" {
		return m.publicPlaylist(ctx, key)
	}
	if err != nil {
		return nil, err
	}
	var page *FavoritePage
	proxy := ""
	if m.settings != nil {
		proxy = firstNonEmpty(m.settings.Get().Proxy, SystemProxy())
	}
	switch site {
	case "bilibili.com":
		mid, _ := m.bili.AccountInfo(ctx, true)["mid"].(int64)
		if mid <= 0 {
			return nil, errors.New("B站登录已过期，请重新扫码")
		}
		biliProxy := ""
		if m.settings != nil {
			biliProxy = m.settings.Get().Proxy
		}
		sources, err := m.bili.favoriteFolders(ctx, strconv.FormatInt(mid, 10), biliProxy)
		if err != nil {
			return nil, err
		}
		if len(sources) == 0 {
			return nil, errors.New("没有找到 B站收藏夹")
		}
		page = &FavoritePage{Sources: sources, Entries: []CollectionEntry{}, Method: "api"}
		if key != "" {
			for _, src := range sources {
				if src.Key == key {
					page.ActiveSource = key
					page.Title = src.Label
					break
				}
			}
			if page.ActiveSource == "" {
				return nil, errors.New("未找到该收藏夹")
			}
			_, entries, err := m.bili.fetchFavFolder(ctx, strings.TrimPrefix(key, "fav:"), biliProxy)
			if err != nil {
				return nil, err
			}
			page.Entries = append(page.Entries, entries...)
		}
	case "youtube.com":
		// Tier 1: pure-HTTP Innertube API (zero browser launch, works for private playlists).
		apiPage, apiErr := m.youtubeAPIFavorites(ctx, key, cookies, proxy)
		if apiErr == nil && apiPage != nil {
			page = apiPage
		} else if errors.Is(apiErr, errFavoriteAPIAuthExpired) {
			if m.browser != nil {
				m.browser.MarkSiteExpired(site, true)
			}
			if key != "" && ctx.Err() == nil {
				if public, e := m.publicPlaylist(ctx, key); e == nil {
					if expected != "" {
						public.owner = owner
					}
					return public, nil
				}
			}
			return nil, errors.New("YouTube 登录已过期，请在账号中心重新登录")
		} else {
			// Secondary browser-free fallback for playlists: authenticated yt-dlp --flat-playlist.
			if key != "" && ctx.Err() == nil {
				if authed, aerr := m.authedPlaylist(ctx, key, cookies); aerr == nil && authed != nil {
					page = authed
				}
			}
			if page == nil {
				page, err = m.browser.readSavedPage(ctx, site, key, cookies)
				if err != nil && key != "" && ctx.Err() == nil {
					if public, e := m.publicPlaylist(ctx, key); e == nil {
						if expected != "" {
							public.owner = owner
						}
						return public, nil
					}
				}
				if err != nil {
					if isLoginExpiredErr(err) && m.browser != nil {
						m.browser.MarkSiteExpired(site, true)
					}
					return nil, err
				}
				page.Method = "browser"
			}
		}
	case "x.com":
		// Tier 1: pure-HTTP GraphQL API with automatic queryId discovery; seamless fallback to persistent browser.
		apiPage, apiErr := m.xAPIFavorites(ctx, key, cookies, proxy)
		if apiErr == nil && apiPage != nil {
			page = apiPage
		} else if errors.Is(apiErr, errFavoriteAPIAuthExpired) {
			if m.browser != nil {
				m.browser.MarkSiteExpired(site, true)
			}
			return nil, errors.New("X 登录已过期，请在账号中心重新登录")
		} else {
			page, err = m.browser.readSavedPage(ctx, site, key, cookies)
			if err != nil {
				if isLoginExpiredErr(err) && m.browser != nil {
					m.browser.MarkSiteExpired(site, true)
				}
				return nil, err
			}
			page.Method = "browser"
		}
	case "instagram.com":
		// Tier 1: pure-HTTP Web Private API; seamless fallback to persistent browser on challenge/change.
		apiPage, apiErr := m.instagramAPIFavorites(ctx, key, cookies, proxy)
		if apiErr == nil && apiPage != nil {
			page = apiPage
		} else if errors.Is(apiErr, errFavoriteAPIAuthExpired) {
			if m.browser != nil {
				m.browser.MarkSiteExpired(site, true)
			}
			return nil, errors.New("Instagram 登录已过期，请在账号中心重新登录")
		} else if reIGCollectionKey.MatchString(key) {
			return nil, errors.New("Instagram 收藏接口暂不可用，请刷新重试或检查账号登录状态")
		} else {
			page, err = m.browser.readSavedPage(ctx, site, key, cookies)
			if err != nil {
				if isLoginExpiredErr(err) && m.browser != nil {
					m.browser.MarkSiteExpired(site, true)
				}
				return nil, err
			}
			page.Method = "browser"
		}
	case "tiktok.com":
		// Tier 1: pure-HTTP account check + collect API; seamless fallback to silent headless browser.
		apiPage, apiErr := m.tiktokAPIFavorites(ctx, key, cookies, proxy)
		if apiErr == nil && apiPage != nil {
			page = apiPage
		} else if errors.Is(apiErr, errFavoriteAPIAuthExpired) {
			if m.browser != nil {
				m.browser.MarkSiteExpired(site, true)
			}
			return nil, errors.New("TikTok 登录已过期，请在账号中心重新登录")
		} else {
			page, err = m.browser.readSavedPage(ctx, site, key, cookies)
			if err != nil {
				if isLoginExpiredErr(err) && m.browser != nil {
					m.browser.MarkSiteExpired(site, true)
				}
				return nil, err
			}
			page.Method = "browser"
		}
	default:
		// Tier 2 (Douyin / Xiaohongshu): persistent full browser profile + structured API interception.
		page, err = m.browser.readSavedPage(ctx, site, key, cookies)
		if err != nil {
			if isLoginExpiredErr(err) && m.browser != nil {
				m.browser.MarkSiteExpired(site, true)
			}
			return nil, err
		}
		page.Method = "browser"
	}
	if m.browser != nil && site != "bilibili.com" {
		m.browser.MarkSiteExpired(site, false)
	}
	page.Site = site
	page.owner = owner
	page.Via = "separate"
	return page, nil
}

func isLoginExpiredErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "未登录") ||
		strings.Contains(msg, "登录已过期") ||
		strings.Contains(msg, "重新登录") ||
		strings.Contains(msg, "登录状态已过期")
}
