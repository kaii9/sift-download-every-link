package sift

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFavoriteSiteBoundaries(t *testing.T) {
	for _, tc := range []struct{ site, key string }{
		{"youtube.com", "LL"}, {"youtube.com", "WL"}, {"youtube.com", "RDmusic123"}, {"instagram.com", "/foo/saved/../"},
		{"x.com", "https://x.com/home"}, {"douyin.com", "likes"}, {"douyin.com", "collects:123&key=4"}, {"douyin.com", "folder:any"}, {"xiaohongshu.com", "/explore"}, {"tiktok.com", "/following"}, {"other", "all"},
	} {
		if _, err := savedURL(tc.site, tc.key); err == nil {
			t.Errorf("unexpected source %v", tc)
		}
	}
	for _, tc := range []struct{ site, key, path, id string }{
		{"youtube.com", "PL_example", "/watch?v=abcDEF12345&list=PL_example", "abcDEF12345"},
		{"x.com", "/i/bookmarks/11", "/alice/status/12345?s=46", "12345"},
		{"instagram.com", "/alice/saved/all-posts/", "/p/acb-fg_/", "acb-fg_"},
		{"douyin.com", "all", "/video/123", "123"},
		{"xiaohongshu.com", "folder:id", "/user/profile/abc/123?xsec_token=a%2Bb&share=123", "123"},
		{"tiktok.com", "all", "/@user.name/photo/123", "123"},
	} {
		if _, err := savedURL(tc.site, tc.key); err != nil {
			t.Fatal(tc, err)
		}
		raw := "https://" + tc.site + tc.path
		out := normalizeSavedItems(tc.site, []CollectionEntry{{URL: "https://other.test" + tc.path}, {URL: raw}, {URL: raw + "#2"}, {URL: "https://" + tc.site + "/likes"}})
		if len(out) != 1 || out[0].ID != tc.id || out[0].Index != 0 || strings.Contains(out[0].URL, "list=") {
			t.Fatalf("%v: %+v", tc, out)
		}
		if tc.site == "xiaohongshu.com" && !strings.Contains(out[0].URL, "/explore/123?xsec_source=pc_user&xsec_token=a%2Bb") {
			t.Fatal(out)
		}
	}
}

func TestFavoriteBiliPaginationAndScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/web-interface/nav":
			fmt.Fprint(w, `{"data":{"isLogin":true,"mid":99}}`)
		case "/x/v3/fav/folder/created/list-all":
			fmt.Fprint(w, `{"data":{"list":[{"id":81,"title":"test","media_count":2}]}}`)
		case "/x/v3/fav/resource/list":
			if r.URL.Query().Get("media_id") != "81" {
				t.Error("unexpected folder")
			}
			pn := r.URL.Query().Get("pn")
			fmt.Fprintf(w, `{"data":{"has_more":%t,"medias":[{"bvid":"BV%s","title":"item"},{"attr":9,"bvid":"skip"}]}}`, pn == "1", pn)
		default:
			t.Error("unexpected API", r.URL.Path)
		}
	}))
	defer srv.Close()
	d := t.TempDir()
	b := NewBilibiliService(d, NewSecretStore(d), LoadSettings(d))
	b.apiBaseURL = srv.URL
	if err := b.SaveCookies([]NetscapeCookie{{Name: "DedeUserID", Value: "99", Domain: ".bilibili.com"}}); err != nil {
		t.Fatal(err)
	}
	m := &MediaEngine{bili: b, settings: b.settings}
	for _, key := range []string{"watchlater", "fav:100"} {
		if _, err := m.FavoritePreview(t.Context(), "bilibili.com", key); err == nil {
			t.Error("unexpected key", key)
		}
	}
	f, err := m.FavoritePreview(t.Context(), "bilibili.com", "fav:81")
	if err != nil || len(f.Sources) != 1 || len(f.Entries) != 2 || f.Entries[1].ID != "BV2" {
		t.Fatalf("%+v %v", f, err)
	}
	m.SavedBrowser = &testSavedBrowser{page: FavoritePage{LoginRequired: true}}
	p, err := m.FavoritePreview(t.Context(), "bilibili.com", "")
	if err != nil || p.Via != "separate" || len(p.Sources) != 1 {
		t.Fatal("initial sign-in fallback", p, err)
	}
	if _, err = m.readFavorite(t.Context(), "bilibili.com", "fav:81", "extension:grant:user"); err == nil {
		t.Fatal("pinned sync changed account on sign-out")
	}
	if _, err = m.FavoritePreview(t.Context(), "bilibili.com", "fav:81"); err == nil {
		t.Fatal("selected folder switched account")
	}
	if p, err = m.FavoritePreview(t.Context(), "bilibili.com", "fav:81", true); err != nil || p.Via != "separate" || len(p.Entries) != 2 {
		t.Fatal("separate folder", p, err)
	}
}

func TestFavoriteSyncQueueAndRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	d, dir := t.TempDir(), t.TempDir()
	store := NewSecretStore(d)
	h, err := OpenHistory(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	settings := LoadSettings(d)
	b := NewBrowserService(d, store, settings, nil)
	if err = store.WriteFile(b.sitePath("youtube.com"), []byte(DumpNetscapeCookies([]NetscapeCookie{{Name: "id", Value: "test", Domain: ".youtube.com"}}))); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(d, "fixture")
	if err = os.WriteFile(script, []byte("#!/bin/sh\necho '{\"id\":\"fixture\",\"title\":\"fixture\",\"extractor_key\":\"Youtube\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	makeEngine := func() *MediaEngine {
		ctx, cancel := context.WithCancel(t.Context())
		m := &MediaEngine{dataDir: d, settings: settings, secrets: store, hist: h, thumbs: NewThumbCache(d), browser: b,
			baseCtx: ctx, stopBase: cancel, limiter: NewDynamicLimiter(1), parseSem: make(chan struct{}, 1), videos: map[string]*ParsedVideo{}, tasks: map[int64]*MediaTask{},
			ytdlpFinder: func() string { return script }, ffmpegFinder: func() string { return "" }, emit: func(event string, _ any) {
				if strings.HasPrefix(event, "parse") {
					t.Errorf("unexpected UI event %s", event)
				}
			}}
		if !m.limiter.Acquire(ctx) {
			t.Fatal("missing limiter")
		}
		return m
	}
	m := makeEngine()
	defer m.Shutdown()
	_, owner, err := m.favoriteSession("youtube.com")
	if err != nil {
		t.Fatal(err)
	}
	preview := &FavoritePage{Site: "youtube.com", owner: owner, PreviewID: "A", Title: "Private playlist", ActiveSource: "PLfixture", Entries: []CollectionEntry{
		{ID: "first", URL: "https://www.youtube.com/watch?v=abcDEF12345"},
	}}
	m.favoritePreview = preview
	run := func(m *MediaEngine) FavoriteView {
		t.Helper()
		if err := m.FavoriteAction("create", "", "A", dir, true); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
			if rules := m.FavoriteRules(); len(rules) == 1 && !rules[0].Running {
				return rules[0]
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("sync timed out")
		return FavoriteView{}
	}
	if m.FavoriteAction("create", "", "old", dir, true) == nil || m.FavoriteAction("create", "", "A", "relative", true) == nil {
		t.Fatal("accepted bad source or path")
	}
	first := run(m)
	if first.Queued != 1 || first.Completed != 0 || !first.Auto || len(m.ListTasks()) != 1 {
		t.Fatalf("%+v", first)
	}
	task := m.ListTasks()[0]
	if !strings.HasPrefix(task.OutDir, dir+string(os.PathSeparator)) || task.cloudUpload {
		t.Fatal("wrong output", task)
	}
	if second := run(m); second.Skipped != 1 || len(m.ListTasks()) != 1 {
		t.Fatalf("duplicate %+v", second)
	}
	m.Shutdown()
	// Simulate a completed task followed by clearing the transfer queue.
	m.mu.Lock()
	m.markFavoriteDoneLocked(task.ClientRequestID)
	m.taskOrder = nil
	m.tasks = nil
	err = m.saveTasksLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(m.taskStorePath())
	if err != nil || bytes.Contains(raw, []byte(preview.Title)) {
		t.Fatal("unencrypted rule", err)
	}
	recovered := makeEngine()
	defer recovered.Shutdown()
	if err := recovered.LoadSavedTasks(); err != nil {
		t.Fatal(err)
	}
	if list := recovered.FavoriteRules(); len(list) != 1 || list[0].Completed != 1 || !list[0].Auto {
		t.Fatal(list)
	}
	preview.Entries = append(preview.Entries, CollectionEntry{ID: "second", URL: "https://www.youtube.com/watch?v=defABC12345"})
	recovered.favoritePreview = preview
	if next := run(recovered); next.Skipped != 1 || next.Queued != 1 || next.Completed != 1 {
		t.Fatalf("wrong delta %+v", next)
	}
	if err := recovered.FavoriteAction("auto", first.ID, "", "", false); err != nil || recovered.FavoriteRules()[0].Auto {
		t.Fatal(err)
	}
	if err := recovered.FavoriteAction("remove", first.ID, "", "", false); err != nil || len(recovered.FavoriteRules()) != 0 || len(recovered.ListTasks()) != 1 {
		t.Fatal(err)
	}
}

// Run against a fresh Chromium profile with synthetic, local DOMs only.
// SIFT_TEST_BROWSER=1 go test ./internal/sift -run TestFavoriteBrowser
func TestFavoriteBrowser(t *testing.T) {
	if os.Getenv("SIFT_TEST_BROWSER") != "1" {
		t.Skip("requires local Chromium")
	}
	b := &BrowserService{}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	err := b.withPage(ctx, "about:blank", nil, nil, func(call pageCall) error {
		// Exercise the dedicated Douyin branch against a local folder list.
		actions := `(()=>{const location=new URL('https://www.douyin.com/user/self');
 document.body.innerHTML='<div role="tab" aria-selected="true">收藏</div><div role="tab" aria-selected="true">收藏夹</div><ul data-e2e="scroll-list"><li><p>other</p></li><li><p onclick="this.dataset.chosen=1">demo</p></li></ul>';
 return ` + dySelectFolders + `==="folders" && ` + dyScroll + ` && ` + dyOpenFolder + `("demo") && !!document.querySelector("li:last-child [data-chosen]")})()`
		result, err := call("Runtime.evaluate", map[string]any{"expression": actions, "returnByValue": true})
		if err != nil || asMap(result["result"])["value"] != true {
			t.Fatalf("Douyin folder navigation: %v %v", result, err)
		}
		for _, tc := range []struct{ html, want string }{
			{`<ytd-multi-page-menu-renderer><div id="header"><ytd-active-account-header-renderer><div id="account-name">My Channel</div><div id="channel-handle">@mychannel</div></ytd-active-account-header-renderer></div></ytd-multi-page-menu-renderer>`, "My Channel · @mychannel"},
			{`<button aria-label="账号菜单" onclick="document.querySelector('section').hidden=false">Menu</button><section hidden><div>频道</div><div>@mychannel</div><a href="/@mychannel">查看你的频道</a></section>`, "频道 · @mychannel"},
			{`<main><div>Author</div><div>@author</div><a href="/@author">View your channel</a></main>`, ""},
			{`<ytd-active-account-header-renderer><div id="account-name">private@example.test</div></ytd-active-account-header-renderer>`, ""},
		} {
			html, _ := json.Marshal(tc.html)
			expr := `(async()=>{ const location=new URL('https://www.youtube.com/feed/playlists'); document.body.innerHTML=` + string(html) + `; const setTimeout=fn=>fn();return (` + profileScript + `)('youtube.com')})()`
			res, err := call("Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true})
			if err != nil || asMap(res["result"])["value"] != tc.want {
				t.Errorf("YouTube profile: want %q, got %v %v", tc.want, res, err)
			}
		}
		for _, tc := range []struct{ site, path, key, html, want string }{
			{"youtube.com", "/feed/playlists", "", `<main><a href="/playlist?list=LL">Liked</a><a href="/playlist?list=WL">Later</a><a href="/playlist?list=PLfixture">Music</a></main>`, "PLfixture"},
			{"youtube.com", "/playlist?list=PLfixture", "PLfixture", `<ytd-playlist-video-renderer><a id="video-title" href="/watch?v=abcdefghijk&list=PLfixture">Track</a></ytd-playlist-video-renderer><a href="/watch?v=unrelated">More</a>`, "abcdefghijk"},
			{"youtube.com", "/playlist?list=PLfixture", "PLfixture", `<ytd-browse><yt-lockup-view-model><h3>Track</h3><a href="/shorts/abcdefghijk?list=PLfixture">short</a></yt-lockup-view-model><yt-lockup-view-model><a href="/watch?v=ignoredlong&list=PLother">unrelated</a></yt-lockup-view-model></ytd-browse>`, "abcdefghijk"},
			{"x.com", "/i/history", "", `<main><a role="tab" aria-selected="true" href="/i/history">Bookmarks</a><a role="tab" href="/i/history/likes">Likes</a><article data-testid="tweet"><a href="/alice/status/100"><time>now</time></a></article></main>`, "100"},
			{"x.com", "/i/history", "", `<main><a role="tab" aria-selected="true" href="/i/history/likes">Likes</a><article data-testid="tweet"><a href="/alice/status/100"><time>now</time></a></article></main>`, "error"},
			{"x.com", "/i/bookmarks", "", `<main><article data-testid="tweet"><a href="/alice/status/100"><time>now</time></a><span data-testid="tweetText">Bookmark</span><a href="/bob/status/200">Quote</a></article></main>`, "100"},
			{"instagram.com", "/bob/saved/", "", `<main><a href="/bob/saved/all-posts/">Saved</a></main>`, "/bob/saved/all-posts/"},
			{"instagram.com", "/bob/saved/all-posts/", "/bob/saved/all-posts/", `<main><a href="/p/test/">post</a></main>`, "test"},
			{"tiktok.com", "/", "", `<a href="/@creator">creator</a><a href="/@bob">主页</a>`, "/@bob"},
			{"tiktok.com", "/@bob", "", `<p data-e2e="favorites-tab" role="tab" aria-selected="true">收藏</p><div data-e2e="user-post-item-list"><a href="/@user/video/123">other</a></div><div data-e2e="favorites-item-list"><a style="display:none" href="/@user/video/789">movie</a></div>`, "789"},
			{"tiktok.com", "/@bob", "", `<p data-e2e="favorites-tab" role="tab" aria-selected="false">收藏</p><div data-e2e="user-post-item-list"><a href="/@user/video/123">posts</a></div>`, "error"},
			{"tiktok.com", "/@bob", "", `<p data-e2e="favorites-tab" role="tab" aria-selected="true">收藏</p><div>还没有作品</div>`, "error"},
			{"tiktok.com", "/@bob", "", `<div role="tab" aria-selected="true">收藏</div><div role="tabpanel"><a href="/@user/video/789">movie</a></div><div role="tabpanel" aria-hidden="true"><a href="/@user/video/123">other</a></div>`, "789"},
			{"tiktok.com", "/@bob", "", `<div data-e2e="favorites-tab" aria-selected="true">Favorites</div><div data-e2e="user-post-item-list"><a href="/@bob/video/456">movie</a></div>`, "456"},
			{"x.com", "/i/jf/onboarding/web", "", `Sign in`, "login"},
			{"xiaohongshu.com", "/explore", "", `<button>登录</button>`, "login"},
			{"douyin.com", "/user/self", "", `<div>未登录</div>`, "login"},
			{"xiaohongshu.com", "/user/profile/abc", "", `<div class="user-page"><div class="reds-tab-item active">收藏</div><div class="feeds-container"><section class="note-item"><a href="/explore/t1?xsec_token=X">saved</a></section></div></div>`, "t1"},
			{"xiaohongshu.com", "/user/profile/abc", "", `<div class="user-page"><div class="xhs-user-page-primary-tabs"><div class="reds-tab-item" onclick="if(this.dataset.clicked){this.classList.add('active');document.querySelector('.feeds-container:not(.static-layout)').innerHTML='&lt;a href=&quot;/explore/t2&quot;&gt;saved&lt;/a&gt;'}this.dataset.clicked='yes'"><span>收藏</span></div></div><div class="feeds-container static-layout"><a href="/explore/no">not saved</a></div><div class="feeds-container"></div></div>`, "t2"},
			{"xiaohongshu.com", "/user/profile/abc", "", `<div class="user-page"><div class="reds-tab-item active">喜欢</div><div class="feeds-container"><a href="/explore/no">Not saved</a></div></div>`, "error"},
		} {
			u := "https://www." + tc.site + tc.path
			args, _ := json.Marshal([]string{tc.site, tc.key, u, tc.html})
			expr := `(async (site,key,href,html)=>{const location=new URL(href); document.head.innerHTML='<base href="'+location.origin+'/">';document.body.innerHTML=html; const setTimeout=fn=>fn();return (` + savedPageScript + `)(site,key)})(...` + string(args) + `)`
			res, err := call("Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true})
			if err != nil {
				return err
			}
			result, _ := res["result"].(map[string]any)
			var page FavoritePage
			raw, _ := json.Marshal(result["value"])
			if err := json.Unmarshal(raw, &page); err != nil {
				t.Fatal(err)
			}
			items := normalizeSavedItems(tc.site, page.Entries)
			switch {
			case tc.want == "login":
				if !page.LoginRequired || page.Error == "" || len(items) > 0 {
					t.Errorf("missing login hint %+v", page)
				}
			case tc.site == "tiktok.com" && tc.path == "/":
				if page.Next != tc.want {
					t.Errorf("wrong profile %+v", page)
				}
			case tc.want == "error":
				if page.Error == "" || len(items) > 0 {
					t.Errorf("likes accepted %+v", page)
				}
			case tc.key == "" && (tc.site == "youtube.com" || tc.site == "instagram.com"):
				if len(page.Sources) != 1 || page.Sources[0].Key != tc.want {
					t.Errorf("folders %s %+v", tc.site, res)
				}
			default:
				if len(items) != 1 || items[0].ID != tc.want {
					t.Errorf("items %s %+v", tc.site, res)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFavoriteStructuredFeed(t *testing.T) {
	for _, tc := range []struct{ site, feed, reply, want string }{
		{"xiaohongshu.com", "/api/sns/web/v2/note/collect/page", `{"data":{"notes":[{"note_id":"v2","xsec_token":"token","display_title":"title"}]}}`, "/explore/v2?xsec_source=pc_user&xsec_token=token"},
		{"xiaohongshu.com", "/api/sns/web/v1/note/collect/page", `{"data":{"notes":[{"note_id":"abc","xsec_token":"a+b","display_title":"title"}]}}`, "/explore/abc?xsec_source=pc_user&xsec_token=a%2Bb"},
		{"douyin.com", "/aweme/v1/web/aweme/listcollection/", `{"aweme_list":[{"aweme_id":7234567891234567891,"images":[{}]}]}`, "/note/7234567891234567891"},
		{"tiktok.com", "/api/user/collect/item_list/", `{"itemList":[{"id":"23456","author":{"uniqueId":"a"},"imagePost":{}}]}`, "/@a/photo/23456"},
	} {
		if !isSavedFeed(tc.site, "https://www."+tc.site+tc.feed) || isSavedFeed(tc.site, "https://www."+tc.site+"/api/likes") || isSavedFeed(tc.site, "https://evil.test"+tc.feed) {
			t.Fatal(tc.site)
		}
		entries, partial := savedFeedEntries(func(method string, args map[string]any) (map[string]any, error) {
			return map[string]any{"body": tc.reply}, nil
		}, tc.site, []string{"1"})
		if partial || len(entries) != 1 || !strings.HasSuffix(entries[0].URL, tc.want) {
			t.Fatal(tc.site, entries, partial)
		}
	}
}

func TestFavoriteCompletionAfterClearingQueue(t *testing.T) {
	d := t.TempDir()
	h, err := OpenHistory(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	ctx, cancel := context.WithCancel(t.Context())
	r := &favoriteRule{FavoriteStatus: FavoriteStatus{ID: "example", Site: "x.com", Key: "all", Dir: d}}
	m := &MediaEngine{dataDir: d, settings: LoadSettings(d), hist: h, secrets: NewSecretStore(d), baseCtx: ctx, stopBase: cancel,
		limiter: NewDynamicLimiter(1), tasks: map[int64]*MediaTask{}, favoriteRules: map[string]*favoriteRule{r.ID: r},
		videos: map[string]*ParsedVideo{"post": {Title: "Fixture post", Options: []QualityOption{{Kind: "gallery", Format: "gallery+md"}}}}, emit: func(string, any) {}}
	defer m.Shutdown()
	if _, err := m.AddDownload(DownloadRequest{VideoID: "post", ClientRequestID: "fav:example:post", OutDir: d}); err != nil {
		t.Fatal(err)
	}
	m.workers.Wait()
	if m.FavoriteRules()[0].Completed != 1 {
		t.Fatalf("completion not recorded %+v", m.ListTasks())
	}
	if n, err := m.ClearDoneTasks(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	restored := &MediaEngine{dataDir: d, secrets: m.secrets}
	if err := restored.LoadSavedTasks(); err != nil {
		t.Fatal(err)
	}
	if rules := restored.FavoriteRules(); len(rules) != 1 || rules[0].Completed != 1 || len(restored.ListTasks()) != 0 {
		t.Fatal(rules)
	}
}

func TestFavoriteStopAndSessionChange(t *testing.T) {
	d := t.TempDir()
	store := NewSecretStore(d)
	b := NewBrowserService(d, store, LoadSettings(d), nil)
	put := func(id string) {
		if err := store.WriteFile(b.sitePath("x.com"), []byte(DumpNetscapeCookies([]NetscapeCookie{{Domain: ".x.com", Name: "twid", Value: id}}))); err != nil {
			t.Fatal(err)
		}
	}
	put("account1")
	ctx, cancel := context.WithCancel(t.Context())
	m := &MediaEngine{dataDir: d, settings: b.settings, secrets: store, browser: b, baseCtx: ctx, stopBase: cancel, parseSem: make(chan struct{})}
	defer m.Shutdown()
	_, owner, err := m.favoriteSession("x.com")
	if err != nil {
		t.Fatal(err)
	}
	m.favoritePreview = &FavoritePage{Site: "x.com", PreviewID: "preview", owner: owner, ActiveSource: "all", Entries: []CollectionEntry{{ID: "123"}}}
	if err := m.FavoriteAction("create", "", "preview", d, false); err != nil {
		t.Fatal(err)
	}
	id := m.FavoriteRules()[0].ID
	if err := m.FavoriteAction("stop", id, "", "", false); err != nil {
		t.Fatal(err)
	}
	m.workers.Wait()
	if rule := m.FavoriteRules()[0]; rule.Running || rule.Queued != 0 || rule.Completed != 0 || !strings.Contains(rule.Message, "停止") {
		t.Fatal(rule)
	}
	put("account2")
	if err := m.FavoriteAction("run", id, "", "", false); err != nil {
		t.Fatal(err)
	}
	m.workers.Wait()
	if rule := m.FavoriteRules()[0]; !strings.Contains(rule.Message, "变更") || rule.Queued != 0 {
		t.Fatal(rule)
	}
}

func TestFavoriteDouyinFolders(t *testing.T) {
	const key = "collects:7234567891234567891"
	target, err := savedURL("douyin.com", key)
	if err != nil || !strings.Contains(target, "showSubTab=favorite_folder") {
		t.Fatal(target, err)
	}
	r := douyinRequests{key: key}
	for id, raw := range map[string]string{
		"folders": "https://www.douyin.com/aweme/v1/web/collects/list/?cursor=0",
		"chosen":  "https://www.douyin.com/aweme/v1/web/collects/video/list/?collects_id=7234567891234567891&cursor=0",
		"other":   "https://www.douyin.com/aweme/v1/web/collects/video/list/?collects_id=123",
		"likes":   "https://www.douyin.com/aweme/v1/web/aweme/favorite/",
		"all":     "https://www.douyin.com/aweme/v1/web/aweme/listcollection/",
		"bad":     "https://www.douyin.com.invalid/aweme/v1/web/collects/video/list/?collects_id=7234567891234567891",
	} {
		r.observe(id, raw)
	}
	if len(r.videos) != 1 || r.videos[0] != "chosen" || len(r.lists) != 1 || r.lists[0] != "folders" {
		t.Fatalf("%+v", r)
	}
	data := savedResponse(func(string, map[string]any) (map[string]any, error) {
		return map[string]any{"body": `{"status_code":0,"collects_list":[{"collects_id":7234567891234567891,"collects_name":"demo","total_number":11},{"collects_id_str":"12","collects_name":"second","total_number":3}]}`}, nil
	}, "id")
	page := &FavoritePage{}
	appendDouyinSources(page, data)
	appendDouyinSources(page, data)
	if len(page.Sources) != 2 || page.Sources[0].Key != key || page.Sources[0].Count != 11 || page.Sources[1].Key != "collects:12" {
		t.Fatal(page.Sources)
	}
}

type testSavedBrowser struct {
	page       FavoritePage
	owner      string
	calls      int
	offline    bool
	incomplete int
	lastOwner  string
}

func (f *testSavedBrowser) ReadSaved(ctx context.Context, site, key, owner string) (*FavoritePage, string, error) {
	f.calls++
	f.lastOwner = owner
	if f.calls <= f.incomplete {
		return &FavoritePage{IncompleteGrid: true, Error: "incomplete"}, f.owner, nil
	}
	if f.offline {
		return nil, "", ErrExtensionOffline
	}
	p := f.page
	return &p, f.owner, nil
}

func TestFavoriteRetryIncompleteGrid(t *testing.T) {
	f := &testSavedBrowser{incomplete: 1, owner: "extension:grant:profile", page: FavoritePage{
		ActiveSource: "all", Entries: []CollectionEntry{{URL: "https://www.tiktok.com/@bob/video/123"}},
	}}
	m := &MediaEngine{SavedBrowser: f}
	p, err := m.FavoritePreview(t.Context(), "tiktok.com", "")
	if err != nil || len(p.Entries) != 1 || f.calls != 2 || f.lastOwner != f.owner {
		t.Fatal("missing scoped retry", err, f.calls)
	}
	f.calls, f.incomplete = 0, 3
	if _, err := m.readFavorite(t.Context(), "tiktok.com", "all", f.owner); err == nil || f.calls != 2 {
		t.Fatal("unbounded retry", err, f.calls)
	}
	f.calls, f.incomplete = 0, 0
	f.page.Entries = nil
	if _, err := m.FavoritePreview(t.Context(), "tiktok.com", ""); err != nil || f.calls != 1 {
		t.Fatal("retried a genuine empty list", err, f.calls)
	}
}

func TestFavoriteFolderUsesOriginalBrowserAccount(t *testing.T) {
	const site = "douyin.com"
	f := &testSavedBrowser{owner: "extension:grant:first", page: FavoritePage{
		Sources: []CollectionSource{{Key: "folder:demo", Label: "demo"}},
	}}
	m := &MediaEngine{SavedBrowser: f}
	if _, err := m.FavoritePreview(t.Context(), site, ""); err != nil {
		t.Fatal(err)
	}
	f.owner = "extension:grant:second"
	f.page.ActiveSource = "folder:demo"
	if _, err := m.FavoritePreview(t.Context(), site, "folder:demo"); err == nil {
		t.Fatal("folder silently moved to a different account")
	}
}

func TestFavoriteExtensionDelta(t *testing.T) {
	const key = "PLfixture"
	const site = "youtube.com"
	const owner = "extension:grant:profile"
	f := &testSavedBrowser{owner: owner, page: FavoritePage{ActiveSource: key, Entries: []CollectionEntry{
		{URL: "https://www.youtube.com/watch?v=abc123def45&list=PLfixture"},
		{URL: "https://www.youtube.com/shorts/abc123def45"},
		{URL: "https://other.test/watch?v=abc123def45"},
	}}}
	m := &MediaEngine{SavedBrowser: f}
	page, err := m.FavoritePreview(t.Context(), site, "https://youtu.be/abc123def45?list=PLfixture")
	if err != nil || page.Via != "extension" || len(page.Entries) != 1 || page.Entries[0].URL != "https://www.youtube.com/watch?v=abc123def45" {
		t.Fatal(page, err)
	}
	r := &favoriteRule{FavoriteStatus: FavoriteStatus{Site: site, Key: key, Dir: t.TempDir()}, Owner: owner, Seen: map[string]bool{favoriteID("abc123def45"): true}}
	if err = m.syncFavorite(t.Context(), r, nil); err != nil || r.Skipped != 1 || f.calls != 2 {
		t.Fatal("repeat sync", err, r.Skipped)
	}
	f.owner = "extension:grant:other"
	if err = m.syncFavorite(t.Context(), r, nil); err == nil || r.Skipped != 1 {
		t.Fatal("different user accepted")
	}
	f.offline = true
	if err = m.syncFavorite(t.Context(), r, nil); err != ErrExtensionOffline {
		t.Fatal("missing grant", err)
	}
}

func TestFavoritePlaylistInputs(t *testing.T) {
	for _, s := range []string{"PLfixture", "https://www.youtube.com/playlist?list=PLfixture&si=test", "https://music.youtube.com/watch?v=a&list=PLfixture", "https://youtu.be/abc?list=PLfixture"} {
		if k, err := youtubePlaylistKey(s); err != nil || k != "PLfixture" {
			t.Fatal(s, k, err)
		}
	}
	for _, s := range []string{"https://youtube.com.evil.test/playlist?list=PLfixture", "RDfixture", "LL", "WL", "https://youtube.com/playlist?list=WL", "https://example.com", "https://youtube.com/watch?v=abc"} {
		if _, err := youtubePlaylistKey(s); err == nil {
			t.Fatal(s)
		}
	}
	info := &ytdlpInfo{Entries: []ytdlpInfo{{ID: "abcDEF12345", Title: "first", WebpageURL: "https://www.youtube.com/watch?v=abcDEF12345&list=PLfixture"}, {ID: "abcDEF12345"}, {ID: "private1234", Title: "[Private video]"}, {URL: "https://www.youtube.com/shorts/123456abcde"}}}
	items := youtubeItems(info)
	if len(items) != 2 || items[1].URL != "https://www.youtube.com/watch?v=123456abcde" || items[0].Title != "first" {
		t.Fatal(items)
	}
}
