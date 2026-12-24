package sift

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// errFavoriteAPIAuthExpired signals that a pure-HTTP site API explicitly rejected
// the saved session as logged out / expired so callers can report it immediately
// instead of falling back to a slow browser scrape that will also hit a login page.
var errFavoriteAPIAuthExpired = errors.New("站点登录状态已过期，请在账号中心重新登录")

// favoriteAPIBases allows unit tests to redirect site API calls to httptest servers.
type favoriteAPIBases struct {
	youtube   string
	x         string
	instagram string
	xhs       string
	tiktok    string
}

func (b favoriteAPIBases) ytBase() string {
	if strings.TrimSpace(b.youtube) != "" {
		return strings.TrimRight(b.youtube, "/")
	}
	return "https://www.youtube.com"
}

func (b favoriteAPIBases) xBase() string {
	if strings.TrimSpace(b.x) != "" {
		return strings.TrimRight(b.x, "/")
	}
	return "https://x.com"
}

func (b favoriteAPIBases) igBase() string {
	if strings.TrimSpace(b.instagram) != "" {
		return strings.TrimRight(b.instagram, "/")
	}
	return "https://www.instagram.com"
}

func (b favoriteAPIBases) xhsBase() string {
	if strings.TrimSpace(b.xhs) != "" {
		return strings.TrimRight(b.xhs, "/")
	}
	return "https://edith.xiaohongshu.com"
}

func (b favoriteAPIBases) tiktokBase() string {
	if strings.TrimSpace(b.tiktok) != "" {
		return strings.TrimRight(b.tiktok, "/")
	}
	return "https://www.tiktok.com"
}

func cookieValue(cookies []NetscapeCookie, names ...string) string {
	for _, want := range names {
		for _, c := range cookies {
			if c.Name == want && strings.TrimSpace(c.Value) != "" {
				return strings.TrimSpace(c.Value)
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- YouTube Innertube Pure-HTTP API

const ytWebClientVersion = "2.20260401.00.00"

func youtubeSAPISIDHash(sapisid, origin string, nowUnix int64) string {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", nowUnix, sapisid, origin)))
	return fmt.Sprintf("SAPISIDHASH %d_%x", nowUnix, sum)
}

func youtubeAuthHeader(cookies []NetscapeCookie, origin string, nowUnix int64) string {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	hashOf := func(scheme, val string) string {
		sum := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", nowUnix, val, origin)))
		return fmt.Sprintf("%s %d_%x", scheme, nowUnix, sum)
	}
	sapisid := cookieValue(cookies, "SAPISID", "__Secure-3PAPISID", "__Secure-1PAPISID")
	p1 := cookieValue(cookies, "__Secure-1PAPISID")
	p3 := cookieValue(cookies, "__Secure-3PAPISID")
	parts := make([]string, 0, 3)
	if sapisid != "" {
		parts = append(parts, hashOf("SAPISIDHASH", sapisid))
	}
	if p1 != "" {
		parts = append(parts, hashOf("SAPISID1PHASH", p1))
	}
	if p3 != "" {
		parts = append(parts, hashOf("SAPISID3PHASH", p3))
	}
	return strings.Join(parts, " ")
}

func (m *MediaEngine) youtubeInnertubePost(
	ctx context.Context,
	endpoint string,
	payload map[string]any,
	cookies []NetscapeCookie,
	proxy string,
) (map[string]any, int, error) {
	authHeader := youtubeAuthHeader(cookies, "https://www.youtube.com", time.Now().Unix())
	ck := CookieHeaderForURL(cookies, "https://www.youtube.com/")
	if authHeader == "" || ck == "" {
		return nil, http.StatusUnauthorized, errFavoriteAPIAuthExpired
	}
	if payload["context"] == nil {
		payload["context"] = map[string]any{
			"client": map[string]any{
				"clientName":    "WEB",
				"clientVersion": ytWebClientVersion,
				"hl":            "zh-CN",
			},
		}
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	base := m.favAPIBases.ytBase()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/youtubei/v1/"+endpoint+"?prettyPrint=false", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, err
	}
	const ytOrigin = "https://www.youtube.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Origin", ytOrigin)
	req.Header.Set("X-Origin", ytOrigin)
	req.Header.Set("Referer", ytOrigin+"/")
	req.Header.Set("X-Goog-AuthUser", "0")
	req.Header.Set("X-Youtube-Client-Name", "1")
	req.Header.Set("X-Youtube-Client-Version", ytWebClientVersion)
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Cookie", ck)

	client := NewHTTPClient(proxy, 25*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, resp.StatusCode, errFavoriteAPIAuthExpired
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("youtube api HTTP %d", resp.StatusCode)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, resp.StatusCode, err
	}
	return root, resp.StatusCode, nil
}

func ytText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case map[string]any:
		if s := asStr(x["simpleText"]); s != "" {
			return strings.TrimSpace(s)
		}
		if s := asStr(x["content"]); s != "" {
			return strings.TrimSpace(s)
		}
		if runs := asSlice(x["runs"]); len(runs) > 0 {
			var b strings.Builder
			for _, r := range runs {
				b.WriteString(asStr(asMap(r)["text"]))
			}
			return strings.TrimSpace(b.String())
		}
	}
	return ""
}

func ytResponseLoggedOut(root map[string]any) bool {
	ctx := asMap(root["responseContext"])
	for _, tp := range asSlice(ctx["serviceTrackingParams"]) {
		m := asMap(tp)
		for _, p := range asSlice(m["params"]) {
			pm := asMap(p)
			if asStr(pm["key"]) == "logged_in" && asStr(pm["value"]) == "0" {
				return true
			}
		}
	}
	return false
}

func walkJSON(v any, fn func(map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		fn(x)
		for _, child := range x {
			walkJSON(child, fn)
		}
	case []any:
		for _, child := range x {
			walkJSON(child, fn)
		}
	}
}

func extractYouTubePlaylistsFromBrowse(root map[string]any) []CollectionSource {
	seen := map[string]bool{}
	var out []CollectionSource
	add := func(id, title string, count int) {
		id = strings.TrimSpace(id)
		id = strings.TrimPrefix(id, "VL")
		if id == "" || seen[id] || !CanReadSaved("youtube.com", id) {
			return
		}
		seen[id] = true
		out = append(out, CollectionSource{
			Key:   id,
			Label: firstNonEmpty(strings.TrimSpace(title), id),
			Count: count,
		})
	}
	parseCount := func(raw any) int {
		s := ytText(raw)
		if s == "" {
			s = asStr(raw)
		}
		var digits strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' {
				digits.WriteRune(r)
			}
		}
		n, _ := strconv.Atoi(digits.String())
		return n
	}

	walkJSON(root, func(obj map[string]any) {
		for _, rKey := range []string{"gridPlaylistRenderer", "playlistRenderer"} {
			if pr := asMap(obj[rKey]); len(pr) > 0 {
				id := asStr(pr["playlistId"])
				title := ytText(pr["title"])
				count := parseCount(pr["videoCountText"])
				if count == 0 {
					count = parseCount(pr["videoCountShortText"])
				}
				add(id, title, count)
			}
		}
		if lv := asMap(obj["lockupViewModel"]); len(lv) > 0 {
			contentType := asStr(lv["contentType"])
			contentID := asStr(lv["contentId"])
			if contentType == "LOCKUP_CONTENT_TYPE_PLAYLIST" || strings.HasPrefix(contentID, "PL") {
				id := contentID
				if id == "" {
					browseID := asStr(asMap(asMap(asMap(asMap(lv["rendererContext"])["commandContext"])["onTap"])["innertubeCommand"])["browseEndpoint"])
					_ = browseID
				}
				meta := asMap(asMap(lv["metadata"])["lockupMetadataViewModel"])
				title := ytText(meta["title"])
				add(id, title, 0)
			}
		}
	})
	return out
}

func extractYouTubePlaylistItems(root map[string]any) (title string, entries []CollectionEntry, contToken string) {
	walkJSON(root, func(obj map[string]any) {
		if title == "" {
			if hdr := asMap(obj["playlistHeaderRenderer"]); len(hdr) > 0 {
				title = ytText(hdr["title"])
			} else if hdr := asMap(obj["pageHeaderViewModel"]); len(hdr) > 0 {
				title = ytText(asMap(hdr["title"])["dynamicTextViewModel"])
				if title == "" {
					title = ytText(asMap(asMap(hdr["title"])["dynamicTextViewModel"])["text"])
				}
			}
		}
		if vr := asMap(obj["playlistVideoRenderer"]); len(vr) > 0 {
			vid := asStr(vr["videoId"])
			if vid == "" || !playlistID.MatchString(vid) {
				return
			}
			t := ytText(vr["title"])
			if t == "[Private video]" || t == "[Deleted video]" || t == "[私人视频]" || t == "[已删除的视频]" {
				return
			}
			uploader := ytText(vr["shortBylineText"])
			dur, _ := strconv.ParseFloat(asStr(vr["lengthSeconds"]), 64)
			thumb := ""
			if thumbs := asSlice(asMap(vr["thumbnail"])["thumbnails"]); len(thumbs) > 0 {
				thumb = asStr(asMap(thumbs[len(thumbs)-1])["url"])
			}
			entries = append(entries, CollectionEntry{
				URL:       "https://www.youtube.com/watch?v=" + vid,
				Title:     firstNonEmpty(t, vid),
				Uploader:  uploader,
				Duration:  dur,
				Thumbnail: thumb,
			})
		}
		if contToken == "" {
			if ci := asMap(obj["continuationItemRenderer"]); len(ci) > 0 {
				tok := asStr(asMap(asMap(ci["continuationEndpoint"])["continuationCommand"])["token"])
				if tok != "" {
					contToken = tok
				}
			}
		}
	})
	return title, entries, contToken
}

func (m *MediaEngine) youtubeAPIFavorites(ctx context.Context, key string, cookies []NetscapeCookie, proxy string) (*FavoritePage, error) {
	if key == "" {
		var sources []CollectionSource
		var loggedOut bool
		for _, browseID := range []string{"FEplaylist_aggregation", "FElibrary"} {
			root, _, err := m.youtubeInnertubePost(ctx, "browse", map[string]any{"browseId": browseID}, cookies, proxy)
			if err != nil {
				if errors.Is(err, errFavoriteAPIAuthExpired) {
					return nil, err
				}
				continue
			}
			if ytResponseLoggedOut(root) {
				loggedOut = true
				continue
			}
			sources = extractYouTubePlaylistsFromBrowse(root)
			if len(sources) > 0 {
				break
			}
		}
		if len(sources) == 0 && loggedOut {
			return nil, errFavoriteAPIAuthExpired
		}
		if len(sources) == 0 && !loggedOut {
			// Empty playlists page is still valid when logged in; verify via account_menu before returning empty.
			if name, err := m.youtubeAPIProfile(ctx, cookies, proxy); err != nil {
				return nil, err
			} else if name == "" {
				return nil, errors.New("youtube innertube returned no playlists")
			}
		}
		return &FavoritePage{
			Site:    "youtube.com",
			Sources: sources,
			Title:   "playlists",
			Entries: []CollectionEntry{},
			Method:  "api",
		}, nil
	}

	root, _, err := m.youtubeInnertubePost(ctx, "browse", map[string]any{"browseId": "VL" + key}, cookies, proxy)
	if err != nil {
		return nil, err
	}
	if ytResponseLoggedOut(root) {
		return nil, errFavoriteAPIAuthExpired
	}
	title, entries, cont := extractYouTubePlaylistItems(root)
	partial := false
	for pageNum := 0; cont != "" && len(entries) < 10000 && pageNum < 50; pageNum++ {
		nextRoot, _, nerr := m.youtubeInnertubePost(ctx, "browse", map[string]any{"continuation": cont}, cookies, proxy)
		if nerr != nil {
			partial = true
			break
		}
		_, moreItems, nextCont := extractYouTubePlaylistItems(nextRoot)
		if len(moreItems) == 0 {
			break
		}
		entries = append(entries, moreItems...)
		if nextCont == cont {
			break
		}
		cont = nextCont
	}
	if cont != "" {
		partial = true
	}
	entries = normalizeSavedItems("youtube.com", entries)
	if len(entries) == 0 && title == "" {
		return nil, errors.New("youtube playlist empty or inaccessible via innertube")
	}
	return &FavoritePage{
		Site:         "youtube.com",
		ActiveSource: key,
		Title:        firstNonEmpty(title, key),
		Sources:      []CollectionSource{},
		Entries:      entries,
		Partial:      partial,
		Method:       "api",
	}, nil
}

func (m *MediaEngine) youtubeAPIProfile(ctx context.Context, cookies []NetscapeCookie, proxy string) (string, error) {
	root, _, err := m.youtubeInnertubePost(ctx, "account/account_menu", map[string]any{"deviceInputType": "UNKNOWN"}, cookies, proxy)
	if err != nil {
		return "", err
	}
	if ytResponseLoggedOut(root) {
		return "", errFavoriteAPIAuthExpired
	}
	var name, handle string
	walkJSON(root, func(obj map[string]any) {
		if hdr := asMap(obj["activeAccountHeaderRenderer"]); len(hdr) > 0 {
			if n := ytText(hdr["accountName"]); n != "" && !strings.Contains(n, "@") {
				name = n
			}
			if h := ytText(hdr["channelHandle"]); strings.HasPrefix(h, "@") {
				handle = h
			}
		}
	})
	parts := make([]string, 0, 2)
	if name != "" {
		parts = append(parts, name)
	}
	if handle != "" && handle != name {
		parts = append(parts, handle)
	}
	return strings.Join(parts, " · "), nil
}

// ---------------------------------------------------------------- X (Twitter) Pure-HTTP GraphQL API

const xWebBearerToken = "AAAAAAAAAAAAAAAAAAAAANRILgAAAAAAnNwIzUejRCOuH5E6I8xnZz4puTs%3D1Zv7ttfk8LF81IUq16cHjhLTvJu4FA33AGWWjCpTnA"

var (
	reXMainBundle = regexp.MustCompile(`https://abs\.twimg\.com/responsive-web/client-web/main\.[A-Za-z0-9._-]+\.js`)
	reXGraphQLOp  = regexp.MustCompile(`queryId:"([A-Za-z0-9_-]+)",operationName:"(Bookmarks|BookmarkFoldersSlice|BookmarkFolderTimeline)"`)
	xQueryIDMu    sync.Mutex
	xQueryIDCache = struct {
		ids       map[string]string
		fetchedAt time.Time
	}{}
)

var xBookmarkFeatures = map[string]any{
	"rweb_tipjar_consumption_enabled":                                         true,
	"responsive_web_graphql_exclude_directive_enabled":                        true,
	"verified_phone_label_enabled":                                            false,
	"creator_subscriptions_tweet_preview_api_enabled":                         true,
	"responsive_web_graphql_timeline_navigation_enabled":                      true,
	"responsive_web_graphql_skip_user_profile_image_extensions_enabled":       false,
	"communities_web_enable_tweet_community_results_fetch":                    true,
	"c9s_tweet_anatomy_moderator_badge_enabled":                               true,
	"articles_preview_enabled":                                                true,
	"responsive_web_edit_tweet_api_enabled":                                   true,
	"graphql_is_translatable_rweb_tweet_is_translatable_enabled":              true,
	"view_counts_everywhere_api_enabled":                                      true,
	"longform_notetweets_consumption_enabled":                                 true,
	"responsive_web_twitter_article_tweet_consumption_enabled":                true,
	"tweet_awards_web_tipping_enabled":                                        false,
	"creator_subscriptions_quote_tweet_preview_api_enabled":                   false,
	"freedom_of_speech_not_reach_fetch_enabled":                               true,
	"standardized_nudges_misinfo":                                             true,
	"tweet_with_visibility_results_prefer_gql_limited_actions_policy_enabled": true,
	"rweb_video_timestamps_enabled":                                           true,
	"longform_notetweets_rich_text_read_enabled":                              true,
	"longform_notetweets_inline_media_enabled":                                true,
	"responsive_web_enhance_cards_enabled":                                    false,
}

func (m *MediaEngine) xHeaders(cookies []NetscapeCookie) (http.Header, error) {
	authToken := cookieValue(cookies, "auth_token")
	ct0 := cookieValue(cookies, "ct0")
	ck := CookieHeaderForURL(cookies, "https://x.com/")
	if authToken == "" || ct0 == "" || ck == "" {
		return nil, errFavoriteAPIAuthExpired
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+xWebBearerToken)
	h.Set("x-csrf-token", ct0)
	h.Set("x-twitter-auth-type", "OAuth2Session")
	h.Set("x-twitter-active-user", "yes")
	h.Set("x-twitter-client-language", "zh-cn")
	h.Set("User-Agent", browserUA)
	h.Set("Referer", "https://x.com/i/bookmarks")
	h.Set("Cookie", ck)
	return h, nil
}

func (m *MediaEngine) discoverXQueryIDs(ctx context.Context, cookies []NetscapeCookie, proxy string) map[string]string {
	xQueryIDMu.Lock()
	if len(xQueryIDCache.ids) > 0 && time.Since(xQueryIDCache.fetchedAt) < 6*time.Hour && strings.TrimSpace(m.favAPIBases.x) == "" {
		cp := make(map[string]string, len(xQueryIDCache.ids))
		for k, v := range xQueryIDCache.ids {
			cp[k] = v
		}
		xQueryIDMu.Unlock()
		return cp
	}
	xQueryIDMu.Unlock()

	found := map[string]string{}
	client := NewHTTPClient(proxy, 15*time.Second)
	base := m.favAPIBases.xBase()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/i/bookmarks", nil)
	if err == nil {
		req.Header.Set("User-Agent", browserUA)
		if ck := CookieHeaderForURL(cookies, "https://x.com/"); ck != "" {
			req.Header.Set("Cookie", ck)
		}
		if resp, derr := client.Do(req); derr == nil {
			htmlRaw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			for _, sub := range reXGraphQLOp.FindAllStringSubmatch(string(htmlRaw), -1) {
				found[sub[2]] = sub[1]
			}
			if bundleURL := reXMainBundle.FindString(string(htmlRaw)); bundleURL != "" && len(found) < 3 {
				if breq, berr := http.NewRequestWithContext(ctx, http.MethodGet, bundleURL, nil); berr == nil {
					breq.Header.Set("User-Agent", browserUA)
					if bresp, bderr := client.Do(breq); bderr == nil {
						jsRaw, _ := io.ReadAll(io.LimitReader(bresp.Body, 12<<20))
						_ = bresp.Body.Close()
						for _, sub := range reXGraphQLOp.FindAllStringSubmatch(string(jsRaw), -1) {
							found[sub[2]] = sub[1]
						}
					}
				}
			}
		}
	}

	if len(found) > 0 && strings.TrimSpace(m.favAPIBases.x) == "" {
		xQueryIDMu.Lock()
		xQueryIDCache.ids = make(map[string]string, len(found))
		for k, v := range found {
			xQueryIDCache.ids[k] = v
		}
		xQueryIDCache.fetchedAt = time.Now()
		xQueryIDMu.Unlock()
	}
	return found
}

func (m *MediaEngine) xGraphQLGet(
	ctx context.Context,
	queryID, operation string,
	variables map[string]any,
	withFeatures bool,
	hdr http.Header,
	proxy string,
) (map[string]any, error) {
	q := url.Values{}
	if len(variables) > 0 {
		vb, _ := json.Marshal(variables)
		q.Set("variables", string(vb))
	}
	if withFeatures {
		fb, _ := json.Marshal(xBookmarkFeatures)
		q.Set("features", string(fb))
	}
	endpoint := fmt.Sprintf("%s/i/api/graphql/%s/%s?%s", m.favAPIBases.xBase(), queryID, operation, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header = hdr.Clone()
	client := NewHTTPClient(proxy, 20*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errFavoriteAPIAuthExpired
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("x graphql %s HTTP %d", operation, resp.StatusCode)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	return root, nil
}

func extractXTweetsAndCursor(root map[string]any) (entries []CollectionEntry, bottomCursor string) {
	walkJSON(root, func(obj map[string]any) {
		if asStr(obj["cursorType"]) == "Bottom" && bottomCursor == "" {
			bottomCursor = asStr(obj["value"])
		}
		if tr := asMap(obj["tweet_results"]); len(tr) > 0 {
			res := asMap(tr["result"])
			if asStr(res["__typename"]) == "TweetWithVisibilityResults" {
				res = asMap(res["tweet"])
			}
			id := asStr(res["rest_id"])
			legacy := asMap(res["legacy"])
			if id == "" {
				id = asStr(legacy["id_str"])
			}
			if id == "" {
				return
			}
			userRes := asMap(asMap(asMap(res["core"])["user_results"])["result"])
			userLegacy := asMap(userRes["legacy"])
			userCore := asMap(userRes["core"])
			screen := firstNonEmpty(asStr(userCore["screen_name"]), asStr(userLegacy["screen_name"]), "i")
			uploader := firstNonEmpty(asStr(userCore["name"]), asStr(userLegacy["name"]), "@"+screen)
			text := strings.TrimSpace(asStr(legacy["full_text"]))
			if nt := asStr(asMap(asMap(asMap(res["note_tweet"])["note_tweet_results"])["result"])["text"]); nt != "" {
				text = strings.TrimSpace(nt)
			}
			entries = append(entries, CollectionEntry{
				URL:      fmt.Sprintf("https://x.com/%s/status/%s", screen, id),
				Title:    firstNonEmpty(text, id),
				Uploader: uploader,
			})
		}
	})
	return entries, bottomCursor
}

func (m *MediaEngine) xAPIFavorites(ctx context.Context, key string, cookies []NetscapeCookie, proxy string) (*FavoritePage, error) {
	hdr, err := m.xHeaders(cookies)
	if err != nil {
		return nil, err
	}
	qids := m.discoverXQueryIDs(ctx, cookies, proxy)
	active := key
	if active == "" {
		active = "all"
	}

	sources := []CollectionSource{{Key: "all", Label: "全部书签"}}
	folderTitle := "全部书签"
	if sliceQID := qids["BookmarkFoldersSlice"]; sliceQID != "" {
		if froot, ferr := m.xGraphQLGet(ctx, sliceQID, "BookmarkFoldersSlice", map[string]any{}, false, hdr, proxy); ferr == nil {
			walkJSON(froot, func(obj map[string]any) {
				fid := asStr(obj["id"])
				fname := asStr(obj["name"])
				if fid != "" && fname != "" {
					fkey := "/i/bookmarks/" + fid
					if CanReadSaved("x.com", fkey) {
						sources = append(sources, CollectionSource{Key: fkey, Label: fname})
						if active == fkey {
							folderTitle = fname
						}
					}
				}
			})
		} else if errors.Is(ferr, errFavoriteAPIAuthExpired) {
			return nil, ferr
		}
	}

	op := "Bookmarks"
	qid := qids["Bookmarks"]
	folderID := ""
	if active != "all" {
		op = "BookmarkFolderTimeline"
		qid = qids["BookmarkFolderTimeline"]
		folderID = strings.Trim(strings.TrimPrefix(active, "/i/bookmarks/"), "/")
	}
	if qid == "" {
		return nil, fmt.Errorf("missing x graphql queryId for %s", op)
	}

	var allEntries []CollectionEntry
	cursor := ""
	partial := false
	for pageNum := 0; pageNum < 40 && len(allEntries) < 10000; pageNum++ {
		vars := map[string]any{
			"count":                  40,
			"includePromotedContent": false,
		}
		if folderID != "" {
			vars["bookmark_collection_id"] = folderID
		}
		if cursor != "" {
			vars["cursor"] = cursor
		}
		root, gerr := m.xGraphQLGet(ctx, qid, op, vars, true, hdr, proxy)
		if gerr != nil {
			if errors.Is(gerr, errFavoriteAPIAuthExpired) {
				return nil, gerr
			}
			if pageNum == 0 {
				return nil, gerr
			}
			partial = true
			break
		}
		pageItems, nextCursor := extractXTweetsAndCursor(root)
		if len(pageItems) == 0 {
			break
		}
		allEntries = append(allEntries, pageItems...)
		if nextCursor == "" || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	normalized := normalizeSavedItems("x.com", allEntries)
	return &FavoritePage{
		Site:         "x.com",
		Sources:      sources,
		ActiveSource: active,
		Title:        folderTitle,
		Entries:      normalized,
		Partial:      partial,
		Method:       "api",
	}, nil
}

func (m *MediaEngine) xAPIProfile(ctx context.Context, cookies []NetscapeCookie, proxy string) (string, error) {
	hdr, err := m.xHeaders(cookies)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.favAPIBases.xBase()+"/i/api/1.1/account/settings.json", nil)
	if err != nil {
		return "", err
	}
	req.Header = hdr
	client := NewHTTPClient(proxy, 12*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", errFavoriteAPIAuthExpired
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("x profile HTTP %d", resp.StatusCode)
	}
	var payload struct {
		ScreenName string `json:"screen_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", err
	}
	if strings.TrimSpace(payload.ScreenName) == "" {
		return "", nil
	}
	return "@" + strings.TrimSpace(payload.ScreenName), nil
}

// ---------------------------------------------------------------- Instagram Pure-HTTP Web API

const instagramWebAppID = "936619743392459"

var (
	reIGCollectionKey  = regexp.MustCompile(`^col:(?:all|[0-9]{1,22})$`)
	reIGSavedPathColID = regexp.MustCompile(`^/[a-zA-Z0-9_.]+/saved/[a-zA-Z0-9_.%-]+/([0-9]{1,22})/?$`)
)

func (m *MediaEngine) igGetJSON(ctx context.Context, pathWithQuery string, cookies []NetscapeCookie, proxy string) (map[string]any, error) {
	sess := cookieValue(cookies, "sessionid")
	csrf := cookieValue(cookies, "csrftoken")
	ck := CookieHeaderForURL(cookies, "https://www.instagram.com/")
	if sess == "" || ck == "" {
		return nil, errFavoriteAPIAuthExpired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.favAPIBases.igBase()+pathWithQuery, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("X-IG-App-ID", instagramWebAppID)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", "https://www.instagram.com/")
	req.Header.Set("Origin", "https://www.instagram.com")
	if csrf != "" {
		req.Header.Set("X-CSRFToken", csrf)
	}
	req.Header.Set("Cookie", ck)

	client := NewHTTPClient(proxy, 20*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errFavoriteAPIAuthExpired
	}
	if resp.StatusCode != http.StatusOK {
		var errObj map[string]any
		if json.Unmarshal(raw, &errObj) == nil && (asStr(errObj["message"]) == "login_required" || errObj["require_login"] == true) {
			return nil, errFavoriteAPIAuthExpired
		}
		return nil, fmt.Errorf("instagram api HTTP %d", resp.StatusCode)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if asStr(root["message"]) == "login_required" || root["require_login"] == true {
		return nil, errFavoriteAPIAuthExpired
	}
	return root, nil
}

func (m *MediaEngine) instagramAPIFavorites(ctx context.Context, key string, cookies []NetscapeCookie, proxy string) (*FavoritePage, error) {
	if key == "" {
		root, err := m.igGetJSON(ctx, "/api/v1/collections/list/?collection_types=%5B%22ALL_MEDIA_AUTO_COLLECTION%22%2C%22MEDIA%22%5D&include_public_only=0&get_cover_media_lists=false", cookies, proxy)
		if err != nil {
			return nil, err
		}
		sources := make([]CollectionSource, 0)
		seen := map[string]bool{}
		for _, raw := range asSlice(root["items"]) {
			it := asMap(raw)
			ctype := asStr(it["collection_type"])
			cid := asStr(it["collection_id"])
			label := strings.TrimSpace(asStr(it["collection_name"]))
			count := int(asInt64(it["collection_media_count"]))
			var skey string
			if ctype == "ALL_MEDIA_AUTO_COLLECTION" || strings.EqualFold(cid, "ALL_MEDIA_AUTO_COLLECTION") {
				skey = "col:all"
				if label == "" || strings.EqualFold(label, "All Posts") {
					label = "全部收藏"
				}
			} else if cid != "" && reIGCollectionKey.MatchString("col:"+cid) {
				skey = "col:" + cid
				if label == "" {
					label = cid
				}
			}
			if skey != "" && !seen[skey] {
				seen[skey] = true
				sources = append(sources, CollectionSource{Key: skey, Label: label, Count: count})
			}
		}
		if len(sources) == 0 {
			sources = append(sources, CollectionSource{Key: "col:all", Label: "全部收藏"})
		}
		return &FavoritePage{
			Site:    "instagram.com",
			Sources: sources,
			Title:   "全部收藏",
			Entries: []CollectionEntry{},
			Method:  "api",
		}, nil
	}

	var basePath, title string
	switch {
	case key == "col:all" || strings.HasSuffix(strings.TrimSuffix(key, "/"), "/saved/all-posts"):
		basePath = "/api/v1/feed/saved/posts/?include_igtv_preview=false"
		title = "全部收藏"
	case strings.HasPrefix(key, "col:"):
		cid := strings.TrimPrefix(key, "col:")
		basePath = "/api/v1/feed/collection/" + cid + "/posts/?"
		title = cid
	default:
		if sub := reIGSavedPathColID.FindStringSubmatch(key); len(sub) == 2 {
			basePath = "/api/v1/feed/collection/" + sub[1] + "/posts/?"
			title = sub[1]
		} else {
			return nil, errors.New("unsupported instagram saved key for direct API")
		}
	}

	var entries []CollectionEntry
	maxID := ""
	partial := false
	for pageNum := 0; pageNum < 40 && len(entries) < 10000; pageNum++ {
		ep := basePath
		if maxID != "" {
			if strings.HasSuffix(ep, "?") {
				ep += "max_id=" + url.QueryEscape(maxID)
			} else {
				ep += "&max_id=" + url.QueryEscape(maxID)
			}
		}
		root, err := m.igGetJSON(ctx, ep, cookies, proxy)
		if err != nil {
			if errors.Is(err, errFavoriteAPIAuthExpired) {
				return nil, err
			}
			if pageNum == 0 {
				return nil, err
			}
			partial = true
			break
		}
		if colName := strings.TrimSpace(asStr(root["collection_name"])); colName != "" {
			title = colName
		}
		items := asSlice(root["items"])
		if len(items) == 0 {
			break
		}
		for _, raw := range items {
			it := asMap(raw)
			media := asMap(it["media"])
			if len(media) == 0 {
				media = it
			}
			code := asStr(media["code"])
			if code == "" {
				continue
			}
			segment := "p"
			if asStr(media["product_type"]) == "clips" {
				segment = "reel"
			}
			caption := strings.TrimSpace(asStr(asMap(media["caption"])["text"]))
			uploader := asStr(asMap(media["user"])["username"])
			entries = append(entries, CollectionEntry{
				URL:      fmt.Sprintf("https://www.instagram.com/%s/%s/", segment, code),
				Title:    firstNonEmpty(caption, code),
				Uploader: uploader,
			})
		}
		more := root["more_available"] == true
		nextMax := asStr(root["next_max_id"])
		if !more || nextMax == "" || nextMax == maxID {
			break
		}
		maxID = nextMax
	}

	return &FavoritePage{
		Site:         "instagram.com",
		ActiveSource: key,
		Title:        firstNonEmpty(title, "全部收藏"),
		Sources:      []CollectionSource{},
		Entries:      normalizeSavedItems("instagram.com", entries),
		Partial:      partial,
		Method:       "api",
	}, nil
}

func (m *MediaEngine) instagramAPIProfile(ctx context.Context, cookies []NetscapeCookie, proxy string) (string, error) {
	root, err := m.igGetJSON(ctx, "/api/v1/accounts/current_user/?edit=true", cookies, proxy)
	if err != nil {
		return "", err
	}
	user := asMap(root["user"])
	uname := strings.TrimSpace(asStr(user["username"]))
	full := strings.TrimSpace(asStr(user["full_name"]))
	if uname == "" {
		return "", nil
	}
	if full != "" && !strings.EqualFold(full, uname) {
		return full + " · @" + uname, nil
	}
	return "@" + uname, nil
}

// ---------------------------------------------------------------- Xiaohongshu Fast Profile Check

func (m *MediaEngine) xhsAPIProfile(ctx context.Context, cookies []NetscapeCookie, proxy string) (string, error) {
	ck := CookieHeaderForURL(cookies, "https://edith.xiaohongshu.com/")
	if ck == "" || cookieValue(cookies, "web_session") == "" {
		return "", errFavoriteAPIAuthExpired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.favAPIBases.xhsBase()+"/api/sns/web/v2/user/me", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Referer", "https://www.xiaohongshu.com/")
	req.Header.Set("Origin", "https://www.xiaohongshu.com")
	req.Header.Set("Cookie", ck)
	client := NewHTTPClient(proxy, 10*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("xhs profile HTTP %d", resp.StatusCode)
	}
	var root struct {
		Success bool `json:"success"`
		Data    struct {
			Guest    bool   `json:"guest"`
			Nickname string `json:"nickname"`
			RedID    string `json:"red_id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&root); err != nil {
		return "", err
	}
	if root.Data.Guest {
		return "", errFavoriteAPIAuthExpired
	}
	parts := make([]string, 0, 2)
	if n := strings.TrimSpace(root.Data.Nickname); n != "" {
		parts = append(parts, n)
	}
	if rid := strings.TrimSpace(root.Data.RedID); rid != "" {
		parts = append(parts, rid)
	}
	return strings.Join(parts, " · "), nil
}

// ---------------------------------------------------------------- TikTok Pure-HTTP Account & Favorites API

type tiktokAccountMeta struct {
	Display  string
	Username string
	SecUID   string
}

func (m *MediaEngine) tiktokAccountInfo(ctx context.Context, cookies []NetscapeCookie, proxy string) (*tiktokAccountMeta, error) {
	if cookieValue(cookies, "sessionid", "sessionid_ss", "sid_tt") == "" {
		return nil, errFavoriteAPIAuthExpired
	}
	ck := CookieHeaderForURL(cookies, "https://www.tiktok.com/")
	if ck == "" {
		return nil, errFavoriteAPIAuthExpired
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.favAPIBases.tiktokBase()+"/passport/web/account/info/", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Referer", "https://www.tiktok.com/")
	req.Header.Set("Origin", "https://www.tiktok.com")
	req.Header.Set("Cookie", ck)
	client := NewHTTPClient(proxy, 12*time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errFavoriteAPIAuthExpired
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tiktok account HTTP %d", resp.StatusCode)
	}
	var root struct {
		Message string `json:"message"`
		Data    struct {
			UserIDStr  string `json:"user_id_str"`
			Username   string `json:"username"`
			ScreenName string `json:"screen_name"`
			SecUserID  string `json:"sec_user_id"`
			ErrorCode  int    `json:"error_code"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&root); err != nil {
		return nil, err
	}
	if strings.EqualFold(root.Message, "error") || (root.Data.UserIDStr == "" && root.Data.Username == "" && root.Data.SecUserID == "") {
		return nil, errFavoriteAPIAuthExpired
	}
	uname := strings.TrimSpace(root.Data.Username)
	screen := strings.TrimSpace(root.Data.ScreenName)
	display := ""
	switch {
	case screen != "" && uname != "" && !strings.EqualFold(screen, uname):
		display = screen + " · @" + uname
	case uname != "":
		display = "@" + uname
	default:
		display = screen
	}
	return &tiktokAccountMeta{
		Display:  display,
		Username: uname,
		SecUID:   strings.TrimSpace(root.Data.SecUserID),
	}, nil
}

func (m *MediaEngine) tiktokAPIProfile(ctx context.Context, cookies []NetscapeCookie, proxy string) (string, error) {
	info, err := m.tiktokAccountInfo(ctx, cookies, proxy)
	if err != nil {
		return "", err
	}
	return info.Display, nil
}

func (m *MediaEngine) tiktokAPIFavorites(ctx context.Context, key string, cookies []NetscapeCookie, proxy string) (*FavoritePage, error) {
	if key != "" && key != "all" {
		return nil, errors.New("tiktok folder requires headless page")
	}
	info, err := m.tiktokAccountInfo(ctx, cookies, proxy)
	if err != nil {
		return nil, err
	}
	if info.SecUID == "" {
		return nil, errors.New("tiktok account missing sec_user_id")
	}
	ck := CookieHeaderForURL(cookies, "https://www.tiktok.com/")
	client := NewHTTPClient(proxy, 18*time.Second)
	var entries []CollectionEntry
	cursor := "0"
	partial := false
	for pageNum := 0; pageNum < 40 && len(entries) < 10000; pageNum++ {
		ep := fmt.Sprintf("%s/api/user/collect/item_list/?aid=1988&count=30&cursor=%s&secUid=%s",
			m.favAPIBases.tiktokBase(), url.QueryEscape(cursor), url.QueryEscape(info.SecUID))
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if rerr != nil {
			return nil, rerr
		}
		req.Header.Set("User-Agent", browserUA)
		req.Header.Set("Referer", "https://www.tiktok.com/")
		req.Header.Set("Cookie", ck)
		resp, derr := client.Do(req)
		if derr != nil {
			if pageNum == 0 {
				return nil, derr
			}
			partial = true
			break
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, errFavoriteAPIAuthExpired
		}
		if resp.StatusCode != http.StatusOK {
			if pageNum == 0 {
				return nil, fmt.Errorf("tiktok collect api HTTP %d", resp.StatusCode)
			}
			partial = true
			break
		}
		var root map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&root) != nil {
			if pageNum == 0 {
				return nil, errors.New("tiktok collect api invalid json")
			}
			partial = true
			break
		}
		if code := asStr(root["statusCode"]); code != "" && code != "0" {
			if pageNum == 0 {
				return nil, fmt.Errorf("tiktok collect api status %s", code)
			}
			partial = true
			break
		}
		items := asSlice(root["itemList"])
		if len(items) == 0 {
			if pageNum == 0 {
				// TikTok often returns empty itemList when X-Bogus/X-Gnarly signature is required;
				// fall back to invisible headless page rather than falsely reporting empty favorites.
				return nil, errors.New("tiktok collect api returned empty list without page signature")
			}
			break
		}
		for _, rawItem := range items {
			it := asMap(rawItem)
			id := asStr(it["id"])
			author := asMap(it["author"])
			uid := asStr(author["uniqueId"])
			if id == "" || uid == "" {
				continue
			}
			kind := "video"
			if it["imagePost"] != nil {
				kind = "photo"
			}
			entries = append(entries, CollectionEntry{
				URL:      fmt.Sprintf("https://www.tiktok.com/@%s/%s/%s", uid, kind, id),
				Title:    firstNonEmpty(asStr(it["desc"]), id),
				Uploader: asStr(author["nickname"]),
			})
		}
		more := root["hasMore"] == true || asStr(root["hasMore"]) == "1" || root["has_more"] == true
		nextCursor := asStr(root["cursor"])
		if !more || nextCursor == "" || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	normalized := normalizeSavedItems("tiktok.com", entries)
	if len(normalized) == 0 {
		return nil, errors.New("tiktok collect api produced no valid entries")
	}
	return &FavoritePage{
		Site:         "tiktok.com",
		Sources:      []CollectionSource{{Key: "all", Label: "全部收藏"}},
		ActiveSource: "all",
		Title:        "全部收藏",
		Entries:      normalized,
		Partial:      partial,
		Method:       "api",
	}, nil
}
