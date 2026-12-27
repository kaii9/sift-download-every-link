package sift

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestFavoriteCachePersistenceInstantReadAndQuietFailure(t *testing.T) {
	dir := t.TempDir()
	settings := LoadSettings(dir)
	secrets := NewSecretStore(dir)
	bili := NewBilibiliService(dir, secrets, settings)
	browser := NewBrowserService(dir, secrets, settings, func(string, any) {})

	var ytCalls atomic.Int32
	var ytFail atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ytCalls.Add(1)
		if ytFail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temp down"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		browseID, _ := body["browseId"].(string)
		w.Header().Set("Content-Type", "application/json")
		if browseID == "FEplaylists" || browseID == "FEplaylist_aggregation" {
			_, _ = w.Write([]byte(`{
				"contents": {
					"twoColumnBrowseResultsRenderer": {
						"tabs": [{
							"tabRenderer": {
								"content": {
									"sectionListRenderer": {
										"contents": [{
											"itemSectionRenderer": {
												"contents": [{
													"gridRenderer": {
														"items": [{
															"gridPlaylistRenderer": {
																"playlistId": "PLTestCache123456",
																"title": {"simpleText": "Watch Later Tech"},
																"videoCountText": {"runs": [{"text": "2"}]}
															}
														}]
													}
												}]
											}
										}]
									}
								}
							}
						}]
					}
				}
			}`))
			return
		}
		// Playlist items for VLPLTestCache123456
		_, _ = w.Write([]byte(`{
			"header": {"playlistHeaderRenderer": {"title": {"simpleText": "Watch Later Tech"}}},
			"contents": {
				"twoColumnBrowseResultsRenderer": {
					"tabs": [{
						"tabRenderer": {
							"content": {
								"sectionListRenderer": {
									"contents": [{
										"itemSectionRenderer": {
											"contents": [{
												"playlistVideoListRenderer": {
													"contents": [
														{
															"playlistVideoRenderer": {
																"videoId": "dQw4w9WgXcQ",
																"title": {"runs": [{"text": "Cached Video One"}]},
																"shortBylineText": {"runs": [{"text": "Channel A"}]}
															}
														},
														{
															"playlistVideoRenderer": {
																"videoId": "mDYqT0_9VR4",
																"title": {"runs": [{"text": "The Call"}]},
																"shortBylineText": {"runs": [{"text": "Riot Games"}]}
															}
														}
													]
												}
											}]
										}
									}]
								}
							}
						}
					}]
				}
			}
		}`))
	}))
	defer ts.Close()

	// Save valid YouTube session cookies so favoriteSession("youtube.com") succeeds.
	ytCookies := []NetscapeCookie{
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "SAPISID", Value: "test_sapisid_value"},
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "__Secure-3PAPISID", Value: "test_3p_value"},
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "SID", Value: "test_sid_value"},
	}
	if err := secrets.WriteFile(browser.sitePath("youtube.com"), []byte(DumpNetscapeCookies(ytCookies))); err != nil {
		t.Fatal(err)
	}

	var cacheEvents atomic.Int32
	eng := NewMediaEngine(dir, settings, secrets, nil, nil, bili, browser, nil, func(ev string, _ any) {
		if ev == "favoriteCacheUpdated" {
			cacheEvents.Add(1)
		}
	})
	eng.favAPIBases.youtube = ts.URL
	defer eng.Shutdown()

	// 1. Background sync populates disk cache for YouTube root + subfolder
	eng.syncFavoriteCacheSite(context.Background(), "youtube.com", true)
	if cacheEvents.Load() == 0 {
		t.Fatal("expected favoriteCacheUpdated events during background sync")
	}

	// Verify favorite-cache.json was persisted to disk
	if _, err := os.Stat(filepath.Join(dir, favoriteCacheFileName)); err != nil {
		t.Fatalf("expected %s persisted on disk: %v", favoriteCacheFileName, err)
	}

	var ytSum *FavoriteSiteSyncSummary
	for _, s := range eng.FavoriteCacheStatus() {
		if s.Site == "youtube.com" {
			cp := s
			ytSum = &cp
		}
	}
	if ytSum == nil || ytSum.Status != "ready" || !ytSum.HasCache || ytSum.FolderCount != 1 || ytSum.ItemCount != 2 {
		t.Fatalf("unexpected youtube cache summary: %+v", ytSum)
	}

	// 2. FavoritePreview hits local cache instantly with ZERO additional HTTP calls
	callsBefore := ytCalls.Load()
	rootPage, err := eng.FavoritePreviewWithOptions(context.Background(), "youtube.com", "", true, false)
	if err != nil {
		t.Fatalf("cached root preview failed: %v", err)
	}
	if !rootPage.Cached || len(rootPage.Sources) != 1 || rootPage.Sources[0].Key != "PLTestCache123456" {
		t.Fatalf("expected cached root page with 1 folder, got %+v", rootPage)
	}
	subPage, err := eng.FavoritePreviewWithOptions(context.Background(), "youtube.com", "PLTestCache123456", true, false)
	if err != nil {
		t.Fatalf("cached subfolder preview failed: %v", err)
	}
	if !subPage.Cached || len(subPage.Entries) != 2 || subPage.Entries[0].Title != "Cached Video One" {
		t.Fatalf("expected cached subfolder with 2 entries, got %+v", subPage)
	}
	if ytCalls.Load() != callsBefore {
		t.Fatalf("expected 0 network calls on cached preview, got %d new calls", ytCalls.Load()-callsBefore)
	}

	// 3. Reloading a fresh MediaEngine restores cache from disk for instant startup reads
	eng2 := NewMediaEngine(dir, settings, secrets, nil, nil, bili, browser, nil, func(string, any) {})
	eng2.favAPIBases.youtube = ts.URL
	defer eng2.Shutdown()
	restored, err := eng2.FavoritePreviewWithOptions(context.Background(), "youtube.com", "PLTestCache123456", true, false)
	if err != nil || !restored.Cached || len(restored.Entries) != 2 {
		t.Fatalf("expected disk-restored cache hit on fresh engine, got err=%v page=%+v", err, restored)
	}
	if ytCalls.Load() != callsBefore {
		t.Fatalf("fresh engine should serve restored cache without network calls")
	}

	// 4. Subsequent background sync failure records quiet error status while preserving existing cached items
	ytFail.Store(true)
	eng2.syncFavoriteCacheSite(context.Background(), "youtube.com", true)
	for _, s := range eng2.FavoriteCacheStatus() {
		if s.Site == "youtube.com" {
			if s.Status != "error" || !s.HasCache || s.ItemCount != 2 {
				t.Fatalf("expected quiet error preserving cache, got %+v", s)
			}
		}
	}
	// Cached entries remain readable even while remote endpoint is temporarily failing!
	stillCached, err := eng2.FavoritePreviewWithOptions(context.Background(), "youtube.com", "PLTestCache123456", true, false)
	if err != nil || len(stillCached.Entries) != 2 {
		t.Fatalf("expected preserved cache still readable after quiet sync failure: err=%v", err)
	}

	// 5. Clearing cache on sign-out removes cached data cleanly
	eng2.ClearFavoriteCache("youtube.com")
	for _, s := range eng2.FavoriteCacheStatus() {
		if s.Site == "youtube.com" && s.HasCache {
			t.Fatalf("expected cache cleared after ClearFavoriteCache, got %+v", s)
		}
	}
	_ = time.Second
}

func TestFavoriteCacheNewItemDiffAndGlobalSearch(t *testing.T) {
	dir := t.TempDir()
	settings := LoadSettings(dir)
	secrets := NewSecretStore(dir)
	bili := NewBilibiliService(dir, secrets, settings)
	browser := NewBrowserService(dir, secrets, settings, func(string, any) {})

	var phase atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		browseID, _ := body["browseId"].(string)
		w.Header().Set("Content-Type", "application/json")
		if browseID == "FEplaylists" || browseID == "FEplaylist_aggregation" {
			_, _ = w.Write([]byte(`{
				"contents": {
					"twoColumnBrowseResultsRenderer": {
						"tabs": [{
							"tabRenderer": {
								"content": {
									"sectionListRenderer": {
										"contents": [{
											"itemSectionRenderer": {
												"contents": [{
													"gridRenderer": {
														"items": [{
															"gridPlaylistRenderer": {
																"playlistId": "PLDiffTest12345",
																"title": {"simpleText": "Tech Archive"},
																"videoCountText": {"runs": [{"text": "3"}]}
															}
														}]
													}
												}]
											}
										}]
									}
								}
							}
						}]
					}
				}
			}`))
			return
		}
		if phase.Load() == 0 {
			_, _ = w.Write([]byte(`{
				"header": {"playlistHeaderRenderer": {"title": {"simpleText": "Tech Archive"}}},
				"contents": {"twoColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {"sectionListRenderer": {"contents": [{"itemSectionRenderer": {"contents": [{"playlistVideoListRenderer": {"contents": [
					{"playlistVideoRenderer": {"videoId": "vidOld1", "title": {"runs": [{"text": "Rust Async Deep Dive"}]}, "shortBylineText": {"runs": [{"text": "SysLab"}]}}},
					{"playlistVideoRenderer": {"videoId": "vidOld2", "title": {"runs": [{"text": "Go Concurrency Patterns"}]}, "shortBylineText": {"runs": [{"text": "GopherCon"}]}}}
				]}}]}}]}}}}]}}
			}`))
			return
		}
		// Phase >= 1: a brand-new 3rd video was added to the playlist
		_, _ = w.Write([]byte(`{
			"header": {"playlistHeaderRenderer": {"title": {"simpleText": "Tech Archive"}}},
			"contents": {"twoColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {"sectionListRenderer": {"contents": [{"itemSectionRenderer": {"contents": [{"playlistVideoListRenderer": {"contents": [
				{"playlistVideoRenderer": {"videoId": "vidNew3", "title": {"runs": [{"text": "Go 1.25 Performance Demo"}]}, "shortBylineText": {"runs": [{"text": "CoreTeam"}]}}},
				{"playlistVideoRenderer": {"videoId": "vidOld1", "title": {"runs": [{"text": "Rust Async Deep Dive"}]}, "shortBylineText": {"runs": [{"text": "SysLab"}]}}},
				{"playlistVideoRenderer": {"videoId": "vidOld2", "title": {"runs": [{"text": "Go Concurrency Patterns"}]}, "shortBylineText": {"runs": [{"text": "GopherCon"}]}}}
			]}}]}}]}}}}]}}
		}`))
	}))
	defer ts.Close()

	ytCookies := []NetscapeCookie{
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "SAPISID", Value: "test_sapisid_value"},
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "__Secure-3PAPISID", Value: "test_3p_value"},
		{Domain: ".youtube.com", Path: "/", Secure: true, Name: "SID", Value: "test_sid_value"},
	}
	if err := secrets.WriteFile(browser.sitePath("youtube.com"), []byte(DumpNetscapeCookies(ytCookies))); err != nil {
		t.Fatal(err)
	}

	eng := NewMediaEngine(dir, settings, secrets, nil, nil, bili, browser, nil, func(string, any) {})
	eng.favAPIBases.youtube = ts.URL
	defer eng.Shutdown()

	// 1. First-ever sync must NOT mark all initial items as new.
	eng.syncFavoriteCacheSite(context.Background(), "youtube.com", true)
	for _, s := range eng.FavoriteCacheStatus() {
		if s.Site == "youtube.com" && s.NewCount != 0 {
			t.Fatalf("first sync should have NewCount=0, got %d", s.NewCount)
		}
	}

	// 2. Second sync discovers 1 brand-new item -> NewCount=1 and IsNew=true on vidNew3 only.
	phase.Store(1)
	eng.syncFavoriteCacheSite(context.Background(), "youtube.com", true)
	var ytSummary *FavoriteSiteSyncSummary
	for _, s := range eng.FavoriteCacheStatus() {
		if s.Site == "youtube.com" {
			cp := s
			ytSummary = &cp
		}
	}
	if ytSummary == nil || ytSummary.NewCount != 1 {
		t.Fatalf("expected NewCount=1 on second sync, got %+v", ytSummary)
	}
	pg, err := eng.FavoritePreviewWithOptions(context.Background(), "youtube.com", "PLDiffTest12345", true, false)
	if err != nil || len(pg.Entries) != 3 {
		t.Fatalf("unexpected cached page: err=%v entries=%d", err, len(pg.Entries))
	}
	if !pg.Entries[0].IsNew || pg.Entries[0].ID != "vidNew3" || pg.Entries[1].IsNew || pg.Entries[2].IsNew {
		t.Fatalf("expected only vidNew3 marked IsNew=true, got %+v", pg.Entries)
	}

	// 3. Also populate a Bilibili cache entry and verify cross-platform FavoriteCacheSearch.
	eng.putCachedFavoritePage("bilibili.com", &FavoritePage{
		Site:         "bilibili.com",
		Title:        "默认收藏夹",
		ActiveSource: "fav:1001",
		Sources:      []CollectionSource{{Key: "fav:1001", Label: "默认收藏夹", Count: 2}},
		Entries: []CollectionEntry{
			{Index: 0, ID: "BV1demo001", Title: "Go 语言实战 Demo 精讲", Uploader: "极客频道", URL: "https://www.bilibili.com/video/BV1demo001"},
			{Index: 1, ID: "BV1other02", Title: "摄影布光基础", Uploader: "影像实验室", URL: "https://www.bilibili.com/video/BV1other02"},
		},
		owner: "bili:42",
	})

	// Cross-platform query "go" matches 2 YouTube items + 1 Bilibili item (3 total, zero dupes),
	// with the new YouTube item prioritized first!
	hits := eng.FavoriteCacheSearch("go", 50)
	if len(hits) != 3 {
		t.Fatalf("expected 3 cross-platform hits for 'go', got %d: %+v", len(hits), hits)
	}
	if !hits[0].IsNew || hits[0].ID != "vidNew3" || hits[0].Site != "youtube.com" || hits[0].SourceLabel != "Tech Archive" {
		t.Fatalf("expected new item prioritized first with source label, got %+v", hits[0])
	}
	foundBili := false
	for _, h := range hits {
		if h.Site == "bilibili.com" && h.ID == "BV1demo001" && h.SourceLabel == "默认收藏夹" {
			foundBili = true
		}
	}
	if !foundBili {
		t.Fatalf("expected Bilibili hit in cross-platform search, got %+v", hits)
	}

	// Multi-token AND query matches across title + uploader
	andHits := eng.FavoriteCacheSearch("demo coreteam", 50)
	if len(andHits) != 1 || andHits[0].ID != "vidNew3" {
		t.Fatalf("expected 1 AND hit for 'demo coreteam', got %+v", andHits)
	}
	if emptyHits := eng.FavoriteCacheSearch("go nonexistenttoken", 50); len(emptyHits) != 0 {
		t.Fatalf("expected 0 hits when one AND token misses, got %+v", emptyHits)
	}

	// 4. Reload fresh engine -> NewCount=1 & IsNew survive restart.
	engReload := NewMediaEngine(dir, settings, secrets, nil, nil, bili, browser, nil, func(string, any) {})
	engReload.favAPIBases.youtube = ts.URL
	defer engReload.Shutdown()
	reloadHits := engReload.FavoriteCacheSearch("performance", 10)
	if len(reloadHits) != 1 || !reloadHits[0].IsNew {
		t.Fatalf("expected IsNew preserved after reload, got %+v", reloadHits)
	}

	// 5. Third sync with no new additions clears NewCount back to 0.
	engReload.syncFavoriteCacheSite(context.Background(), "youtube.com", true)
	for _, s := range engReload.FavoriteCacheStatus() {
		if s.Site == "youtube.com" && s.NewCount != 0 {
			t.Fatalf("expected NewCount reset to 0 when no new items added, got %d", s.NewCount)
		}
	}
}
