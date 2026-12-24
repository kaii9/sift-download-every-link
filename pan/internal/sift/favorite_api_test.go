package sift

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestYouTubePureHTTPAPIFavoritesAndProfile(t *testing.T) {
	var authHeaderSeen string
	var browseCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeaderSeen = r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeaderSeen, "SAPISIDHASH ") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		switch r.URL.Path {
		case "/youtubei/v1/account/account_menu":
			fmt.Fprint(w, `{"actions":[{"openPopupAction":{"popup":{"multiPageMenuRenderer":{"header":{"activeAccountHeaderRenderer":{"accountName":{"simpleText":"Demo Channel"},"channelHandle":{"simpleText":"@demochannel"}}}}}}}]}`)
		case "/youtubei/v1/browse":
			browseCalls++
			if bid := asStr(req["browseId"]); bid == "FEplaylist_aggregation" {
				fmt.Fprint(w, `{"contents":{"tabs":[{"playlistRenderer":{"playlistId":"LL","title":{"simpleText":"Liked videos"}}},{"playlistRenderer":{"playlistId":"WL","title":{"simpleText":"Watch later"}}},{"gridPlaylistRenderer":{"playlistId":"PLpriv123456","title":{"simpleText":"私密学习列表"},"videoCountText":{"runs":[{"text":"2 个视频"}]}}}]}}`)
				return
			}
			if bid := asStr(req["browseId"]); bid == "VLPLpriv123456" {
				fmt.Fprint(w, `{"header":{"playlistHeaderRenderer":{"title":{"simpleText":"私密学习列表"}}},"contents":{"items":[{"playlistVideoRenderer":{"videoId":"abcDEF12345","title":{"runs":[{"text":"第一课"}]},"shortBylineText":{"runs":[{"text":"讲师A"}]},"lengthSeconds":"120"}},{"playlistVideoRenderer":{"videoId":"privVideo00","title":{"simpleText":"[Private video]"}}},{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"page2tok"}}}}]}}`)
				return
			}
			if tok := asStr(req["continuation"]); tok == "page2tok" {
				fmt.Fprint(w, `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[{"playlistVideoRenderer":{"videoId":"xyz98765432","title":{"simpleText":"第二课"},"shortBylineText":{"simpleText":"讲师B"}}}]}}]}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	ytCookies := []NetscapeCookie{
		{Domain: ".youtube.com", Name: "SAPISID", Value: "test_sapisid_secret", Path: "/", Secure: true},
		{Domain: ".youtube.com", Name: "SID", Value: "test_sid", Path: "/"},
	}
	if err := store.WriteFile(b.sitePath("youtube.com"), []byte(DumpNetscapeCookies(ytCookies))); err != nil {
		t.Fatal(err)
	}
	m := &MediaEngine{
		dataDir:     d,
		settings:    settings,
		secrets:     store,
		browser:     b,
		favAPIBases: favoriteAPIBases{youtube: srv.URL},
	}

	// 1. Account profile lookup via pure HTTP
	profile, err := m.youtubeAPIProfile(t.Context(), ytCookies, "")
	if err != nil || profile != "Demo Channel · @demochannel" {
		t.Fatalf("youtubeAPIProfile = (%q, %v), want Demo Channel · @demochannel", profile, err)
	}

	// 2. List playlists (must exclude LL & WL and return PLpriv123456 via pure HTTP API)
	listPage, err := m.FavoritePreview(t.Context(), "youtube.com", "", true)
	if err != nil {
		t.Fatalf("FavoritePreview playlists err: %v", err)
	}
	if listPage.Method != "api" || listPage.Via != "separate" {
		t.Fatalf("expected api/separate, got method=%q via=%q", listPage.Method, listPage.Via)
	}
	if len(listPage.Sources) != 1 || listPage.Sources[0].Key != "PLpriv123456" || listPage.Sources[0].Count != 2 {
		t.Fatalf("unexpected playlists: %+v", listPage.Sources)
	}

	// 3. Read playlist items with continuation pagination and skip [Private video]
	itemsPage, err := m.FavoritePreview(t.Context(), "youtube.com", "PLpriv123456", true)
	if err != nil {
		t.Fatalf("FavoritePreview playlist items err: %v", err)
	}
	if itemsPage.Method != "api" || itemsPage.Title != "私密学习列表" || len(itemsPage.Entries) != 2 {
		t.Fatalf("unexpected playlist items: %+v", itemsPage)
	}
	if itemsPage.Entries[0].ID != "abcDEF12345" || itemsPage.Entries[1].ID != "xyz98765432" {
		t.Fatalf("unexpected entry IDs: %+v", itemsPage.Entries)
	}
	if browseCalls != 3 {
		t.Fatalf("expected 3 innertube browse calls, got %d", browseCalls)
	}

	// 4. Expired / missing SAPISID returns clear auth-expired error immediately without launching browser
	if err := store.WriteFile(b.sitePath("youtube.com"), []byte(DumpNetscapeCookies([]NetscapeCookie{{Domain: ".youtube.com", Name: "VISITOR_INFO1_LIVE", Value: "anon"}}))); err != nil {
		t.Fatal(err)
	}
	if _, err := m.FavoritePreview(t.Context(), "youtube.com", "", true); err == nil || !strings.Contains(err.Error(), "过期") {
		t.Fatalf("expected immediate auth-expired error, got %v", err)
	}
}

func TestXPureHTTPGraphQLBookmarksAndProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/i/bookmarks":
			fmt.Fprint(w, `<script>var a={queryId:"qidBmAll",operationName:"Bookmarks"},b={queryId:"qidBmFolders",operationName:"BookmarkFoldersSlice"},c={queryId:"qidBmFolder",operationName:"BookmarkFolderTimeline"};</script>`)
		case r.URL.Path == "/i/api/1.1/account/settings.json":
			if r.Header.Get("x-csrf-token") != "csrf123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"screen_name":"alice_dev"}`)
		case r.URL.Path == "/i/api/graphql/qidBmFolders/BookmarkFoldersSlice":
			fmt.Fprint(w, `{"data":{"viewer":{"user_results":{"result":{"bookmark_collections_slice":{"items":[{"id":"998877","name":"AI 收藏"}]}}}}}}`)
		case r.URL.Path == "/i/api/graphql/qidBmAll/Bookmarks":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("x-csrf-token") != "csrf123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			vars := r.URL.Query().Get("variables")
			if strings.Contains(vars, "cursor_p2") {
				fmt.Fprint(w, `{"data":{"bookmark_timeline_v2":{"timeline":{"instructions":[{"entries":[{"content":{"itemContent":{"tweet_results":{"result":{"__typename":"TweetWithVisibilityResults","tweet":{"rest_id":"2002","legacy":{"full_text":"第二条书签"},"core":{"user_results":{"result":{"legacy":{"screen_name":"bob","name":"Bob"}}}}}}}}}}]}]}}}}`)
				return
			}
			fmt.Fprint(w, `{"data":{"bookmark_timeline_v2":{"timeline":{"instructions":[{"entries":[{"content":{"itemContent":{"tweet_results":{"result":{"rest_id":"1001","legacy":{"full_text":"短文本"},"note_tweet":{"note_tweet_results":{"result":{"text":"完整长推文标题"}}},"core":{"user_results":{"result":{"core":{"screen_name":"alice","name":"Alice"}}}}}}}}},{"content":{"cursorType":"Bottom","value":"cursor_p2"}}]}]}}}}`)
		case r.URL.Path == "/i/api/graphql/qidBmFolder/BookmarkFolderTimeline":
			if !strings.Contains(r.URL.Query().Get("variables"), "998877") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, `{"data":{"bookmark_collection_timeline":{"timeline":{"instructions":[{"entries":[{"content":{"itemContent":{"tweet_results":{"result":{"rest_id":"3003","legacy":{"full_text":"文件夹书签"},"core":{"user_results":{"result":{"legacy":{"screen_name":"carol","name":"Carol"}}}}}}}}}]}]}}}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	xCookies := []NetscapeCookie{
		{Domain: ".x.com", Name: "auth_token", Value: "tok_secret"},
		{Domain: ".x.com", Name: "ct0", Value: "csrf123"},
		{Domain: ".x.com", Name: "twid", Value: "u%3D42"},
	}
	if err := store.WriteFile(b.sitePath("x.com"), []byte(DumpNetscapeCookies(xCookies))); err != nil {
		t.Fatal(err)
	}
	m := &MediaEngine{
		dataDir:     d,
		settings:    settings,
		secrets:     store,
		browser:     b,
		favAPIBases: favoriteAPIBases{x: srv.URL},
	}

	if prof, err := m.xAPIProfile(t.Context(), xCookies, ""); err != nil || prof != "@alice_dev" {
		t.Fatalf("xAPIProfile = (%q, %v)", prof, err)
	}

	page, err := m.FavoritePreview(t.Context(), "x.com", "", true)
	if err != nil {
		t.Fatalf("FavoritePreview x.com err: %v", err)
	}
	if page.Method != "api" || page.ActiveSource != "all" || len(page.Sources) != 2 || len(page.Entries) != 2 {
		t.Fatalf("unexpected x bookmarks page: %+v", page)
	}
	if page.Entries[0].Title != "完整长推文标题" || page.Entries[0].URL != "https://x.com/alice/status/1001" {
		t.Fatalf("unexpected first tweet: %+v", page.Entries[0])
	}
	if page.Entries[1].URL != "https://x.com/bob/status/2002" {
		t.Fatalf("unexpected second tweet: %+v", page.Entries[1])
	}

	folderPage, err := m.FavoritePreview(t.Context(), "x.com", "/i/bookmarks/998877", true)
	if err != nil {
		t.Fatalf("FavoritePreview x.com folder err: %v", err)
	}
	if folderPage.Method != "api" || folderPage.Title != "AI 收藏" || len(folderPage.Entries) != 1 || folderPage.Entries[0].ID != "3003" {
		t.Fatalf("unexpected folder page: %+v", folderPage)
	}
}

func TestInstagramPureHTTPAPICollectionsAndProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-IG-App-ID") != instagramWebAppID || r.Header.Get("X-CSRFToken") != "igcsrf" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/accounts/current_user/":
			fmt.Fprint(w, `{"user":{"username":"kai_ig","full_name":"Kai Photo"}}`)
		case "/api/v1/collections/list/":
			fmt.Fprint(w, `{"items":[{"collection_id":"ALL_MEDIA_AUTO_COLLECTION","collection_type":"ALL_MEDIA_AUTO_COLLECTION","collection_name":"All Posts","collection_media_count":2},{"collection_id":"777888","collection_type":"MEDIA","collection_name":"设计灵感","collection_media_count":1}]}`)
		case "/api/v1/feed/saved/posts/":
			if r.URL.Query().Get("max_id") == "m2" {
				fmt.Fprint(w, `{"more_available":false,"items":[{"media":{"code":"ReelCode9","product_type":"clips","caption":{"text":"短视频"},"user":{"username":"creator2"}}}]}`)
				return
			}
			fmt.Fprint(w, `{"more_available":true,"next_max_id":"m2","items":[{"media":{"code":"PostCode1","product_type":"feed","caption":{"text":"图文帖"},"user":{"username":"creator1"}}}]}`)
		case "/api/v1/feed/collection/777888/posts/":
			fmt.Fprint(w, `{"collection_name":"设计灵感","more_available":false,"items":[{"media":{"code":"ColCode7","product_type":"feed","caption":{"text":"收藏夹条目"},"user":{"username":"designer"}}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	igCookies := []NetscapeCookie{
		{Domain: ".instagram.com", Name: "sessionid", Value: "ig_sess"},
		{Domain: ".instagram.com", Name: "csrftoken", Value: "igcsrf"},
		{Domain: ".instagram.com", Name: "ds_user_id", Value: "12345"},
	}
	if err := store.WriteFile(b.sitePath("instagram.com"), []byte(DumpNetscapeCookies(igCookies))); err != nil {
		t.Fatal(err)
	}
	m := &MediaEngine{
		dataDir:     d,
		settings:    settings,
		secrets:     store,
		browser:     b,
		favAPIBases: favoriteAPIBases{instagram: srv.URL},
	}

	if prof, err := m.instagramAPIProfile(t.Context(), igCookies, ""); err != nil || prof != "Kai Photo · @kai_ig" {
		t.Fatalf("instagramAPIProfile = (%q, %v)", prof, err)
	}

	cols, err := m.FavoritePreview(t.Context(), "instagram.com", "", true)
	if err != nil {
		t.Fatalf("FavoritePreview ig collections err: %v", err)
	}
	if cols.Method != "api" || len(cols.Sources) != 2 || cols.Sources[0].Key != "col:all" || cols.Sources[1].Key != "col:777888" {
		t.Fatalf("unexpected ig collections: %+v", cols)
	}

	allSaved, err := m.FavoritePreview(t.Context(), "instagram.com", "col:all", true)
	if err != nil {
		t.Fatalf("FavoritePreview ig col:all err: %v", err)
	}
	if allSaved.Method != "api" || len(allSaved.Entries) != 2 ||
		allSaved.Entries[0].URL != "https://www.instagram.com/p/PostCode1/" ||
		allSaved.Entries[1].URL != "https://www.instagram.com/reel/ReelCode9/" {
		t.Fatalf("unexpected ig all saved: %+v", allSaved)
	}

	colSaved, err := m.FavoritePreview(t.Context(), "instagram.com", "col:777888", true)
	if err != nil || colSaved.Method != "api" || colSaved.Title != "设计灵感" || len(colSaved.Entries) != 1 || colSaved.Entries[0].ID != "ColCode7" {
		t.Fatalf("unexpected ig collection saved: %+v %v", colSaved, err)
	}

	// Legacy /<user>/saved/<slug>/<id>/ sync rule keys must also resolve through pure HTTP API
	legacySaved, err := m.FavoritePreview(t.Context(), "instagram.com", "/kai_ig/saved/design/777888/", true)
	if err != nil || legacySaved.Method != "api" || len(legacySaved.Entries) != 1 || legacySaved.Entries[0].ID != "ColCode7" {
		t.Fatalf("unexpected legacy ig path saved: %+v %v", legacySaved, err)
	}
}

func TestXHSProfileAndAuthCookieDetection(t *testing.T) {
	guestMode := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sns/web/v2/user/me" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if guestMode {
			fmt.Fprint(w, `{"success":true,"data":{"guest":true}}`)
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"guest":false,"nickname":"测试小红薯","red_id":"998811"}}`)
	}))
	defer srv.Close()

	m := &MediaEngine{favAPIBases: favoriteAPIBases{xhs: srv.URL}}
	ck := []NetscapeCookie{{Domain: ".xiaohongshu.com", Name: "web_session", Value: "abc"}}
	if _, err := m.xhsAPIProfile(t.Context(), ck, ""); err == nil {
		t.Fatal("expected guest XHS session rejected")
	}
	guestMode = false
	if name, err := m.xhsAPIProfile(t.Context(), ck, ""); err != nil || name != "测试小红薯 · 998811" {
		t.Fatalf("xhsAPIProfile = (%q, %v)", name, err)
	}

	// Auth cookie detector must reject anonymous visitor cookies and accept real login cookies
	if ok, _ := hasAuthenticatedSiteCookies("youtube.com", []NetscapeCookie{{Name: "VISITOR_INFO1_LIVE", Value: "1"}}); ok {
		t.Fatal("anonymous YouTube cookie wrongly treated as signed in")
	}
	if ok, sig := hasAuthenticatedSiteCookies("youtube.com", []NetscapeCookie{{Name: "SAPISID", Value: "s1"}}); !ok || sig == "" {
		t.Fatal("real YouTube SAPISID not detected")
	}
	if ok, _ := hasAuthenticatedSiteCookies("x.com", []NetscapeCookie{{Name: "ct0", Value: "only_csrf"}}); ok {
		t.Fatal("X cookie without auth_token wrongly treated as signed in")
	}
	if ok, sig := hasAuthenticatedSiteCookies("x.com", []NetscapeCookie{{Name: "auth_token", Value: "a"}, {Name: "ct0", Value: "c"}}); !ok || sig == "" {
		t.Fatal("real X auth_token+ct0 not detected")
	}
	if ok, _ := hasAuthenticatedSiteCookies("douyin.com", []NetscapeCookie{{Name: "ttwid", Value: "guest_only"}}); ok {
		t.Fatal("guest Douyin ttwid wrongly treated as signed in")
	}
	if ok, _ := hasAuthenticatedSiteCookies("douyin.com", []NetscapeCookie{{Name: "sessionid", Value: "real"}}); !ok {
		t.Fatal("real Douyin sessionid not detected")
	}
	if ok, _ := hasAuthenticatedSiteCookies("weibo.com", []NetscapeCookie{{Name: "SUB", Value: "visitor"}}); ok {
		t.Fatal("Weibo visitor SUB without SUHB wrongly treated as signed in")
	}
	if ok, _ := hasAuthenticatedSiteCookies("weibo.com", []NetscapeCookie{{Name: "SUB", Value: "s"}, {Name: "SUHB", Value: "h"}}); !ok {
		t.Fatal("real Weibo SUB+SUHB not detected")
	}
}

func TestPersistentSiteProfileLifecycleAndAccountCaching(t *testing.T) {
	d := t.TempDir()
	store := NewSecretStore(d)
	b := NewBrowserService(d, store, LoadSettings(d), nil)

	profDir := b.siteProfileDir("douyin.com")
	if err := os.MkdirAll(profDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profDir, "Local State"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !b.HasSiteProfile("douyin.com") {
		t.Fatal("expected HasSiteProfile=true")
	}

	site := b.resolveSite("douyin.com", "")
	if err := b.persistSiteSession(*site, []NetscapeCookie{{Domain: ".douyin.com", Name: "sessionid", Value: "abc"}}, "抖音用户 · 123"); err != nil {
		t.Fatal(err)
	}
	if got := b.CachedSiteAccount("douyin.com"); got != "抖音用户 · 123" {
		t.Fatalf("CachedSiteAccount = %q", got)
	}
	var found *SiteLoginView
	for _, item := range b.SiteLoginList() {
		if item.Key == "douyin.com" {
			cp := item
			found = &cp
			break
		}
	}
	if found == nil || !found.LoggedIn || !found.HasProfile || found.Account != "抖音用户 · 123" {
		t.Fatalf("unexpected SiteLoginView: %+v", found)
	}

	b.UpdateSiteAccount("douyin.com", "更新昵称")
	if got := b.CachedSiteAccount("douyin.com"); got != "更新昵称" {
		t.Fatalf("UpdateSiteAccount did not persist: %q", got)
	}

	// Logout must remove both encrypted cookies and persistent browser profile directory
	b.SiteLoginLogout("douyin.com")
	if b.HasSiteProfile("douyin.com") {
		t.Fatal("expected persistent profile directory removed on logout")
	}
	if _, err := os.Stat(b.sitePath("douyin.com")); !os.IsNotExist(err) {
		t.Fatalf("expected site cookie file removed on logout, err=%v", err)
	}
}

func TestExtensionUnconfirmedErrorFallsBackToLocalSessionOnInitialPreview(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/collections/list/":
			fmt.Fprint(w, `{"items":[{"collection_id":"ALL_MEDIA_AUTO_COLLECTION","collection_type":"ALL_MEDIA_AUTO_COLLECTION","collection_name":"All Posts","collection_media_count":1}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	if err := store.WriteFile(b.sitePath("instagram.com"), []byte(DumpNetscapeCookies([]NetscapeCookie{
		{Domain: ".instagram.com", Name: "sessionid", Value: "s"},
		{Domain: ".instagram.com", Name: "csrftoken", Value: "c"},
	}))); err != nil {
		t.Fatal(err)
	}

	m := &MediaEngine{
		dataDir:      d,
		settings:     settings,
		secrets:      store,
		browser:      b,
		favAPIBases:  favoriteAPIBases{instagram: srv.URL},
		SavedBrowser: &testSavedBrowser{page: FavoritePage{Error: "未能确认收藏页，请检查登录状态"}},
	}

	// Initial preview falls back cleanly to local pure-HTTP API instead of falsely reporting relogin!
	p, err := m.FavoritePreview(t.Context(), "instagram.com", "")
	if err != nil || p.Via != "separate" || p.Method != "api" || len(p.Sources) != 1 {
		t.Fatalf("expected fallback to local API on unconfirmed extension page, got %+v err=%v", p, err)
	}

	// Background sync context helper check
	if IsBackgroundSync(t.Context()) {
		t.Fatal("default context must not be background sync")
	}
	if !IsBackgroundSync(WithBackgroundSync(t.Context())) {
		t.Fatal("WithBackgroundSync context must report true")
	}
}

func TestDefaultBrowserPriorityAndYouTubeLandingURL(t *testing.T) {
	items := []string{"chrome", "edge", "brave"}
	got := prioritizeBrowserCandidates(items, func(s string) string { return s }, "edge")
	if len(got) != 3 || got[0] != "edge" || got[1] != "chrome" || got[2] != "brave" {
		t.Fatalf("prioritizeBrowserCandidates = %v, want [edge chrome brave]", got)
	}
	unchanged := prioritizeBrowserCandidates(items, func(s string) string { return s }, "")
	if len(unchanged) != 3 || unchanged[0] != "chrome" {
		t.Fatalf("expected original order when preferred is empty, got %v", unchanged)
	}

	b := NewBrowserService(t.TempDir(), nil, nil, nil)
	yt := b.resolveSite("youtube.com", "")
	if yt == nil || yt.URL != "https://www.youtube.com/" {
		t.Fatalf("expected clean YouTube homepage URL, got %+v", yt)
	}
}

func TestTikTokPureHTTPAPIFavoritesAndExpiry(t *testing.T) {
	expired := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/passport/web/account/info/":
			if expired {
				fmt.Fprint(w, `{"message":"error","data":{"error_code":8}}`)
				return
			}
			fmt.Fprint(w, `{"message":"success","data":{"user_id_str":"12345","username":"kai_tt","screen_name":"Kai TT","sec_user_id":"MS4wLjAB_sec"}}`)
		case "/api/user/collect/item_list/":
			if r.URL.Query().Get("cursor") == "30" {
				fmt.Fprint(w, `{"statusCode":0,"hasMore":false,"cursor":"60","itemList":[{"id":"999002","desc":"第二条图文","author":{"uniqueId":"bob","nickname":"Bob"},"imagePost":{}}]}`)
				return
			}
			fmt.Fprint(w, `{"statusCode":0,"hasMore":true,"cursor":"30","itemList":[{"id":"999001","desc":"第一条视频","author":{"uniqueId":"alice","nickname":"Alice"}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	var emittedEvents int
	b := NewBrowserService(d, store, settings, func(event string, _ any) {
		if event == "siteLoginsUpdated" {
			emittedEvents++
		}
	})
	ttCookies := []NetscapeCookie{
		{Domain: ".tiktok.com", Name: "sessionid", Value: "tt_sess"},
		{Domain: ".tiktok.com", Name: "uid_tt", Value: "12345"},
	}
	if err := b.persistSiteSession(*b.resolveSite("tiktok.com", ""), ttCookies, ""); err != nil {
		t.Fatal(err)
	}
	m := &MediaEngine{
		dataDir:     d,
		settings:    settings,
		secrets:     store,
		browser:     b,
		favAPIBases: favoriteAPIBases{tiktok: srv.URL},
	}

	if prof, err := m.tiktokAPIProfile(t.Context(), ttCookies, ""); err != nil || prof != "Kai TT · @kai_tt" {
		t.Fatalf("tiktokAPIProfile = (%q, %v)", prof, err)
	}
	page, err := m.FavoritePreview(t.Context(), "tiktok.com", "", true)
	if err != nil {
		t.Fatalf("FavoritePreview tiktok.com err: %v", err)
	}
	if page.Method != "api" || page.Via != "separate" || len(page.Entries) != 2 {
		t.Fatalf("unexpected tiktok page: %+v", page)
	}
	if page.Entries[0].URL != "https://www.tiktok.com/@alice/video/999001" || page.Entries[1].URL != "https://www.tiktok.com/@bob/photo/999002" {
		t.Fatalf("unexpected tiktok URLs: %+v", page.Entries)
	}

	// Simulate expired session: FavoritePreview must fail with auth-expired AND flip SiteLoginList().Expired to true
	expired = true
	if _, err := m.FavoritePreview(t.Context(), "tiktok.com", "", true); err == nil || !strings.Contains(err.Error(), "过期") {
		t.Fatalf("expected tiktok auth expired error, got %v", err)
	}
	var found *SiteLoginView
	for _, s := range b.SiteLoginList() {
		if s.Key == "tiktok.com" {
			cp := s
			found = &cp
			break
		}
	}
	if found == nil || !found.LoggedIn || !found.Expired {
		t.Fatalf("expected tiktok.com marked Expired=true in SiteLoginList, got %+v", found)
	}
	if emittedEvents < 2 {
		t.Fatalf("expected siteLoginsUpdated emitted on persist and expiry, got %d", emittedEvents)
	}
}

func TestExpiredCookiesDetectedInSiteLoginList(t *testing.T) {
	d := t.TempDir()
	store := NewSecretStore(d)
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	yt := *b.resolveSite("youtube.com", "")
	// Save a YouTube cookie whose SAPISID already expired in the past
	if err := b.persistSiteSession(yt, []NetscapeCookie{
		{Domain: ".youtube.com", Name: "SAPISID", Value: "old", Expires: 1000},
		{Domain: ".youtube.com", Name: "VISITOR_INFO1_LIVE", Value: "anon", Expires: 9999999999},
	}, "Old Channel"); err != nil {
		t.Fatal(err)
	}
	var got *SiteLoginView
	for _, s := range b.SiteLoginList() {
		if s.Key == "youtube.com" {
			cp := s
			got = &cp
			break
		}
	}
	if got == nil || !got.LoggedIn || !got.Expired {
		t.Fatalf("expected expired YouTube cookie to report Expired=true in SiteLoginList, got %+v", got)
	}

	// Multi-scheme Authorization header check
	hdr := youtubeAuthHeader([]NetscapeCookie{
		{Name: "SAPISID", Value: "s0"},
		{Name: "__Secure-1PAPISID", Value: "s1"},
		{Name: "__Secure-3PAPISID", Value: "s3"},
	}, "https://www.youtube.com", 1700000000)
	if !strings.Contains(hdr, "SAPISIDHASH 1700000000_") ||
		!strings.Contains(hdr, "SAPISID1PHASH 1700000000_") ||
		!strings.Contains(hdr, "SAPISID3PHASH 1700000000_") {
		t.Fatalf("expected all 3 SAPISID hash schemes, got %q", hdr)
	}
}

func TestCookieFileFallbackForFavoritesStatusAndEffectiveCookies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/youtubei/v1/browse":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "SAPISIDHASH ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"contents":{"gridPlaylistRenderer":{"playlistId":"PLfromFile123","title":{"simpleText":"来自 cookies.txt"},"videoCountText":{"simpleText":"4 个视频"}}}}`)
		case "/x/web-interface/nav":
			if !strings.Contains(r.Header.Get("Cookie"), "SESSDATA=file_sess") {
				fmt.Fprint(w, `{"code":0,"data":{"isLogin":false}}`)
				return
			}
			fmt.Fprint(w, `{"code":0,"data":{"isLogin":true,"uname":"FileBili","mid":4242}}`)
		case "/x/v3/fav/folder/created/list-all":
			fmt.Fprint(w, `{"code":0,"data":{"list":[{"id":88,"title":"文件收藏夹","media_count":1}]}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	d := t.TempDir()
	cookieTxt := filepath.Join(d, "cookies.txt")
	rawCookies := DumpNetscapeCookies([]NetscapeCookie{
		{Domain: ".youtube.com", Name: "SAPISID", Value: "yt_file_secret", Path: "/", Secure: true},
		{Domain: ".bilibili.com", Name: "SESSDATA", Value: "file_sess", Path: "/", Secure: true},
		{Domain: ".bilibili.com", Name: "DedeUserID", Value: "4242", Path: "/"},
		{Domain: ".x.com", Name: "ct0", Value: "anon_only", Path: "/"}, // missing auth_token: must NOT be treated as logged in
		{Domain: ".douyin.com", Name: "sessionid", Value: "dy_file_sess", Path: "/"},
	})
	if err := os.WriteFile(cookieTxt, []byte(rawCookies), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewSecretStore(d)
	settings := LoadSettings(d)
	if _, err := settings.Update(map[string]any{"cookie_mode": "file", "cookie_file": cookieTxt}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowserService(d, store, settings, nil)
	bili := NewBilibiliService(d, store, settings)
	bili.apiBaseURL = srv.URL
	m := &MediaEngine{
		dataDir:     d,
		settings:    settings,
		secrets:     store,
		browser:     b,
		bili:        bili,
		favAPIBases: favoriteAPIBases{youtube: srv.URL},
	}

	// 1. SiteLoginList reports YouTube & Douyin ready via cookie_file, while anonymous X stays logged out
	byKey := map[string]SiteLoginView{}
	for _, s := range b.SiteLoginList() {
		byKey[s.Key] = s
	}
	if !byKey["youtube.com"].LoggedIn || byKey["youtube.com"].Source != "cookie_file" || byKey["youtube.com"].Expired {
		t.Fatalf("expected youtube.com ready from cookie_file, got %+v", byKey["youtube.com"])
	}
	if !byKey["douyin.com"].LoggedIn || byKey["douyin.com"].Source != "cookie_file" {
		t.Fatalf("expected douyin.com ready from cookie_file, got %+v", byKey["douyin.com"])
	}
	if byKey["x.com"].LoggedIn {
		t.Fatalf("expected x.com without auth_token to remain logged out, got %+v", byKey["x.com"])
	}

	// 2. YouTube pure-HTTP favorites works directly from cookies.txt with zero site_youtube.com.bin
	ytPage, err := m.FavoritePreview(t.Context(), "youtube.com", "", true)
	if err != nil || ytPage.Method != "api" || len(ytPage.Sources) != 1 || ytPage.Sources[0].Key != "PLfromFile123" {
		t.Fatalf("expected YouTube playlists from cookies.txt, got %+v err=%v", ytPage, err)
	}

	// 3. Bilibili AccountInfo & favorites work directly from cookies.txt with source=cookie_file
	biliInfo := bili.AccountInfo(t.Context(), true)
	if biliInfo["loggedIn"] != true || biliInfo["source"] != "cookie_file" || biliInfo["name"] != "FileBili" {
		t.Fatalf("unexpected bili AccountInfo from cookies.txt: %+v", biliInfo)
	}
	biliPage, err := m.FavoritePreview(t.Context(), "bilibili.com", "", true)
	if err != nil || len(biliPage.Sources) != 1 || biliPage.Sources[0].Key != "fav:88" {
		t.Fatalf("expected Bilibili favorites from cookies.txt, got %+v err=%v", biliPage, err)
	}

	// 4. LoadEffectiveCookies merges Account Center .bin (higher priority) + cookies.txt fallback
	if err := b.persistSiteSession(*b.resolveSite("douyin.com", ""), []NetscapeCookie{
		{Domain: ".douyin.com", Name: "sessionid", Value: "dy_account_center_wins", Path: "/"},
	}, "AccountCenterDY"); err != nil {
		t.Fatal(err)
	}
	eff := LoadEffectiveCookies(store, d, settings, nil)
	if got := cookieValue(eff, "sessionid"); got != "dy_account_center_wins" {
		t.Fatalf("expected Account Center cookie to take precedence over cookies.txt, got %q", got)
	}
	if got := cookieValue(eff, "SAPISID"); got != "yt_file_secret" {
		t.Fatalf("expected cookies.txt YouTube cookie merged for native/yt-dlp use, got %q", got)
	}

	// 5. Turning cookie_mode back to none hides cookie_file fallback immediately
	if _, err := settings.Update(map[string]any{"cookie_mode": "none"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range b.SiteLoginList() {
		if s.Key == "youtube.com" && s.LoggedIn {
			t.Fatalf("expected youtube.com logged out when cookie_mode=none, got %+v", s)
		}
	}
}
