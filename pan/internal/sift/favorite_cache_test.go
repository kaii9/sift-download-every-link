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
