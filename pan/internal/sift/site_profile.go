package sift

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

//go:embed profile.js
var profileScript string

// Called only from the local account panel. Never navigate to a custom URL
// supplied by the renderer. Prefers lightweight pure-HTTP profile endpoints
// before falling back to the persistent browser profile, and caches the result.
func (b *BrowserService) SiteProfile(ctx context.Context, site string) string {
	target := map[string]string{
		"youtube.com":     "https://www.youtube.com/account",
		"x.com":           "https://x.com/i/history",
		"xiaohongshu.com": "https://www.xiaohongshu.com/explore",
		"douyin.com":      "https://www.douyin.com/user/self",
		"weibo.com":       "https://weibo.com/",
		"instagram.com":   "https://www.instagram.com/",
		"tiktok.com":      "https://www.tiktok.com/",
		"twitch.tv":       "https://www.twitch.tv/",
		"reddit.com":      "https://www.reddit.com/",
		"facebook.com":    "https://www.facebook.com/",
		"kuaishou.com":    "https://www.kuaishou.com/",
		"vimeo.com":       "https://vimeo.com/",
	}[site]
	if target == "" {
		return ""
	}
	var cookies []NetscapeCookie
	fromCookieFile := false
	if raw, err := b.secrets.ReadFile(b.sitePath(site)); err == nil {
		cookies = ParseNetscapeCookies(string(raw))
	}
	if len(cookies) == 0 || !hasUnexpiredAuthCookies(site, cookies, time.Now().Unix()) {
		if fileCookies := b.CookieFileSiteCookies(site); len(fileCookies) > 0 {
			cookies = fileCookies
			fromCookieFile = true
		}
	}
	if len(cookies) == 0 {
		return ""
	}
	proxy := ""
	if b.settings != nil {
		proxy = firstNonEmpty(b.settings.Get().Proxy, SystemProxy())
	}

	// Fast pure-HTTP path (zero Chromium spawn) for sites with lightweight account endpoints.
	if fastName, expired, handled := b.fastSiteProfileAPI(ctx, site, cookies, proxy); handled {
		if expired {
			if !fromCookieFile {
				b.MarkSiteExpired(site, true)
			}
			return ""
		}
		if fastName != "" {
			if !fromCookieFile {
				b.MarkSiteExpired(site, false)
				b.UpdateSiteAccount(site, fastName)
			}
			return fastName
		}
		if !fromCookieFile {
			if cached := b.CachedSiteAccount(site); cached != "" {
				return cached
			}
		}
	}
	if fromCookieFile {
		return "cookies.txt"
	}

	if cached := b.CachedSiteAccount(site); cached != "" {
		return cached
	}

	ctx, cancel := context.WithTimeout(ctx, 85*time.Second)
	defer cancel()
	arg, _ := json.Marshal(site)
	var display string
	followed := false
	_ = b.withSitePage(ctx, site, target, cookies, nil, func(call pageCall) error {
		for i := 0; i < 10; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
			expr := "(" + profileScript + ")(" + string(arg) + ")"
			result, err := call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true})
			if err != nil {
				if strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), "navigated") {
					continue
				}
				return err
			}
			value, _ := asMap(result["result"])["value"].(string)
			if value != "" {
				display = value
				if !followed && site == "xiaohongshu.com" && profilePath[site].MatchString("/user/profile/"+value) {
					followed = true
					if _, err := call("Page.navigate", map[string]any{"url": "https://www.xiaohongshu.com/user/profile/" + value}); err == nil {
						continue
					}
				}
				return nil
			}
			// Some YouTube sessions render a permanently empty shell on one
			// route. Try the other signed-in surface once before giving up.
			if site == "youtube.com" && i == 0 {
				if _, err := call("Page.navigate", map[string]any{"url": savedSites[site]}); err != nil {
					return err
				}
			}
			if site == "youtube.com" && i >= 2 {
				break
			}
		}
		return nil
	})
	if display != "" {
		b.UpdateSiteAccount(site, display)
	}
	return display
}

func (b *BrowserService) fastSiteProfileAPI(ctx context.Context, site string, cookies []NetscapeCookie, proxy string) (string, bool, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	me := &MediaEngine{}
	var (
		name string
		err  error
	)
	switch site {
	case "youtube.com":
		name, err = me.youtubeAPIProfile(probeCtx, cookies, proxy)
	case "x.com":
		name, err = me.xAPIProfile(probeCtx, cookies, proxy)
	case "instagram.com":
		name, err = me.instagramAPIProfile(probeCtx, cookies, proxy)
	case "xiaohongshu.com":
		name, err = me.xhsAPIProfile(probeCtx, cookies, proxy)
	case "tiktok.com":
		name, err = me.tiktokAPIProfile(probeCtx, cookies, proxy)
	default:
		return "", false, false
	}
	if errors.Is(err, errFavoriteAPIAuthExpired) {
		return "", true, true
	}
	if err == nil && name != "" {
		return name, false, true
	}
	return "", false, false
}

// VerifySiteSessions runs fast, zero-browser session validity checks for all logged-in sites
// (pure-HTTP probes for API-supported platforms, local cookie expiration checks for others)
// so the Accounts status view reflects expired sessions immediately instead of showing stale green status.
func (b *BrowserService) VerifySiteSessions(ctx context.Context) []SiteLoginView {
	if b == nil || b.secrets == nil {
		return b.SiteLoginList()
	}
	list := b.SiteLoginList()
	proxy := ""
	if b.settings != nil {
		proxy = firstNonEmpty(b.settings.Get().Proxy, SystemProxy())
	}
	now := time.Now().Unix()
	var wg sync.WaitGroup
	for _, s := range list {
		if !s.LoggedIn {
			continue
		}
		siteKey := s.Key
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, err := b.secrets.ReadFile(b.sitePath(siteKey))
			if err != nil {
				return
			}
			cookies := ParseNetscapeCookies(string(raw))
			if !hasUnexpiredAuthCookies(siteKey, cookies, now) {
				b.MarkSiteExpired(siteKey, true)
				return
			}
			name, expired, handled := b.fastSiteProfileAPI(ctx, siteKey, cookies, proxy)
			if !handled {
				return
			}
			if expired {
				b.MarkSiteExpired(siteKey, true)
				return
			}
			b.MarkSiteExpired(siteKey, false)
			if name != "" {
				b.UpdateSiteAccount(siteKey, name)
			}
		}()
	}
	wg.Wait()
	return b.SiteLoginList()
}

// VerifyXHSSession checks whether the given Xiaohongshu cookies belong to a logged-in (non-guest) account.
func (b *BrowserService) VerifyXHSSession(ctx context.Context, cookies []NetscapeCookie) (string, bool) {
	proxy := ""
	if b != nil && b.settings != nil {
		proxy = firstNonEmpty(b.settings.Get().Proxy, SystemProxy())
	}
	me := &MediaEngine{}
	name, err := me.xhsAPIProfile(ctx, cookies, proxy)
	if err != nil {
		return "", false
	}
	return name, true
}
