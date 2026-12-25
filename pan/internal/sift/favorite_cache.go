package sift

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pandl/internal/fsutil"
)

const (
	favoriteCacheFileName     = "favorite-cache.json"
	favoriteCacheVersion      = 1
	favoriteCacheFreshWindow  = 15 * time.Minute
	favoriteCacheRefreshCycle = 30 * time.Minute
	favoriteCacheMaxAPIDirs   = 8
	favoriteCacheMaxWebDirs   = 2
)

// Ordered so fast pure-HTTP API platforms sync first during startup.
var favoriteCacheSites = []string{
	"bilibili.com",
	"youtube.com",
	"x.com",
	"instagram.com",
	"tiktok.com",
	"xiaohongshu.com",
	"douyin.com",
}

type favoriteCacheFile struct {
	Version int                           `json:"version"`
	Sites   map[string]*favoriteCacheSite `json:"sites"`
}

type favoriteCacheSite struct {
	Site        string                   `json:"site"`
	Owner       string                   `json:"owner"`
	Status      string                   `json:"status"` // idle | syncing | ready | error | logged_out | expired
	Method      string                   `json:"method,omitempty"`
	SyncedAt    int64                    `json:"syncedAt,omitempty"`
	AttemptAt   int64                    `json:"attemptAt,omitempty"`
	Error       string                   `json:"error,omitempty"`
	Sources     []CollectionSource       `json:"sources"`
	Pages       map[string]*FavoritePage `json:"pages"`
	FolderCount int                      `json:"folderCount"`
	ItemCount   int                      `json:"itemCount"`
}

// FavoriteSiteSyncSummary is a lightweight status view shown in the Import Saved Items UI.
type FavoriteSiteSyncSummary struct {
	Site        string             `json:"site"`
	Status      string             `json:"status"` // idle | syncing | ready | error | logged_out | expired
	Method      string             `json:"method,omitempty"`
	SyncedAt    int64              `json:"syncedAt,omitempty"`
	AttemptAt   int64              `json:"attemptAt,omitempty"`
	Error       string             `json:"error,omitempty"`
	FolderCount int                `json:"folderCount"`
	ItemCount   int                `json:"itemCount"`
	HasCache    bool               `json:"hasCache"`
	Sources     []CollectionSource `json:"sources,omitempty"`
}

func cloneFavoritePage(src *FavoritePage) *FavoritePage {
	if src == nil {
		return nil
	}
	cp := *src
	if src.Sources != nil {
		cp.Sources = append([]CollectionSource(nil), src.Sources...)
	}
	if src.Entries != nil {
		cp.Entries = append([]CollectionEntry(nil), src.Entries...)
	}
	return &cp
}

func computeFavoriteCounts(sources []CollectionSource, pages map[string]*FavoritePage) (folders, items int) {
	folders = len(sources)
	seen := map[string]bool{}
	for _, p := range pages {
		if p == nil {
			continue
		}
		for _, e := range p.Entries {
			id := firstNonEmpty(e.ID, e.URL)
			if id != "" {
				seen[id] = true
			}
		}
	}
	items = len(seen)
	srcSum := 0
	for _, s := range sources {
		if s.Count > 0 {
			srcSum += s.Count
		}
	}
	if srcSum > items {
		items = srcSum
	}
	return folders, items
}

func (m *MediaEngine) favoriteCachePath() string {
	if m == nil || strings.TrimSpace(m.dataDir) == "" {
		return ""
	}
	return filepath.Join(m.dataDir, favoriteCacheFileName)
}

func (m *MediaEngine) loadFavoriteCache() {
	p := m.favoriteCachePath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var disk favoriteCacheFile
	if err := json.Unmarshal(raw, &disk); err != nil || disk.Sites == nil {
		return
	}
	m.favCacheMu.Lock()
	defer m.favCacheMu.Unlock()
	if m.favCache == nil {
		m.favCache = map[string]*favoriteCacheSite{}
	}
	for site, entry := range disk.Sites {
		if entry == nil {
			continue
		}
		entry.Site = site
		if entry.Pages == nil {
			entry.Pages = map[string]*FavoritePage{}
		}
		// Never restore a transient "syncing" status from a previous process run.
		if entry.Status == "syncing" {
			if len(entry.Pages) > 0 {
				entry.Status = "ready"
			} else {
				entry.Status = "idle"
			}
		}
		for _, pg := range entry.Pages {
			if pg != nil {
				pg.owner = entry.Owner
			}
		}
		entry.FolderCount, entry.ItemCount = computeFavoriteCounts(entry.Sources, entry.Pages)
		m.favCache[site] = entry
	}
}

func (m *MediaEngine) saveFavoriteCacheLocked() {
	p := m.favoriteCachePath()
	if p == "" {
		return
	}
	disk := favoriteCacheFile{
		Version: favoriteCacheVersion,
		Sites:   m.favCache,
	}
	data, err := json.Marshal(disk)
	if err != nil {
		return
	}
	_ = fsutil.WriteFileAtomicMode(p, data, 0o600)
}

func (m *MediaEngine) emitFavoriteCacheStatus() {
	if m == nil || m.emit == nil {
		return
	}
	m.emit("favoriteCacheUpdated", map[string]any{
		"sites": m.FavoriteCacheStatus(),
	})
}

// FavoriteCacheStatus returns the current local sync status for every supported saved-items platform.
func (m *MediaEngine) FavoriteCacheStatus() []FavoriteSiteSyncSummary {
	if m == nil {
		return []FavoriteSiteSyncSummary{}
	}
	expiredMap := map[string]bool{}
	loggedMap := map[string]bool{}
	if m.bili != nil {
		if m.bili.IsLoggedIn() {
			loggedMap["bilibili.com"] = true
		}
	}
	if m.browser != nil {
		for _, item := range m.browser.SiteLoginList() {
			if item.LoggedIn {
				loggedMap[item.Key] = true
				if item.Expired {
					expiredMap[item.Key] = true
				}
			}
		}
	}
	// Include cookie_file fallback check if a site isn't in siteLogins yet.
	for _, site := range favoriteCacheSites {
		if !loggedMap[site] {
			if _, _, err := m.favoriteSession(site); err == nil {
				loggedMap[site] = true
			}
		}
	}

	m.favCacheMu.RLock()
	defer m.favCacheMu.RUnlock()

	out := make([]FavoriteSiteSyncSummary, 0, len(favoriteCacheSites))
	for _, site := range favoriteCacheSites {
		sum := FavoriteSiteSyncSummary{
			Site:   site,
			Status: "logged_out",
		}
		if expiredMap[site] {
			sum.Status = "expired"
		} else if loggedMap[site] {
			sum.Status = "idle"
		}
		if entry := m.favCache[site]; entry != nil {
			hasCache := len(entry.Pages) > 0
			sum.HasCache = hasCache
			sum.SyncedAt = entry.SyncedAt
			sum.AttemptAt = entry.AttemptAt
			sum.Method = entry.Method
			sum.FolderCount = entry.FolderCount
			sum.ItemCount = entry.ItemCount
			if len(entry.Sources) > 0 {
				sum.Sources = append([]CollectionSource(nil), entry.Sources...)
			}
			if m.favSyncing[site] {
				sum.Status = "syncing"
			} else if expiredMap[site] {
				sum.Status = "expired"
				sum.Error = entry.Error
			} else if !loggedMap[site] {
				sum.Status = "logged_out"
			} else if entry.Status != "" && entry.Status != "logged_out" {
				sum.Status = entry.Status
				sum.Error = entry.Error
			} else if hasCache {
				sum.Status = "ready"
			}
		} else if m.favSyncing[site] {
			sum.Status = "syncing"
		}
		out = append(out, sum)
	}
	return out
}

func (m *MediaEngine) getCachedFavoritePage(site, owner, key string) (*FavoritePage, int64, bool) {
	if m == nil || site == "" || owner == "" {
		return nil, 0, false
	}
	if m.browser != nil && site != "bilibili.com" {
		for _, item := range m.browser.SiteLoginList() {
			if item.Key == site && item.Expired {
				return nil, 0, false
			}
		}
	}
	m.favCacheMu.RLock()
	defer m.favCacheMu.RUnlock()
	entry := m.favCache[site]
	if entry == nil || entry.Owner != owner || len(entry.Pages) == 0 {
		return nil, 0, false
	}
	pg := entry.Pages[key]
	if pg == nil && key == "" {
		// Fall back to the first cached page if root wasn't stored under "".
		for _, candidate := range entry.Pages {
			if candidate != nil {
				pg = candidate
				break
			}
		}
	}
	if pg == nil {
		return nil, 0, false
	}
	cp := cloneFavoritePage(pg)
	// Ensure latest discovered folder list is always attached.
	if len(entry.Sources) > 0 && len(cp.Sources) == 0 {
		cp.Sources = append([]CollectionSource(nil), entry.Sources...)
	}
	cp.owner = owner
	cp.Cached = true
	cp.SyncedAt = entry.SyncedAt
	return cp, entry.SyncedAt, true
}

func (m *MediaEngine) putCachedFavoritePage(site string, page *FavoritePage) {
	if m == nil || page == nil || site == "" || page.owner == "" || strings.HasPrefix(page.owner, "public:") {
		return
	}
	nowUnix := m.now().Unix()
	m.favCacheMu.Lock()
	if m.favCache == nil {
		m.favCache = map[string]*favoriteCacheSite{}
	}
	entry := m.favCache[site]
	if entry == nil || entry.Owner != page.owner {
		entry = &favoriteCacheSite{
			Site:  site,
			Owner: page.owner,
			Pages: map[string]*FavoritePage{},
		}
		m.favCache[site] = entry
	}
	if entry.Pages == nil {
		entry.Pages = map[string]*FavoritePage{}
	}
	cp := cloneFavoritePage(page)
	cp.PreviewID = ""
	cp.Cached = false
	cp.SyncedAt = nowUnix
	cp.owner = page.owner

	if cp.ActiveSource != "" {
		entry.Pages[cp.ActiveSource] = cp
	}
	if cp.ActiveSource == "" || len(cp.Sources) <= 1 || entry.Pages[""] == nil {
		entry.Pages[""] = cloneFavoritePage(cp)
	}
	if len(cp.Sources) > 0 {
		merged := make([]CollectionSource, 0, len(entry.Sources)+len(cp.Sources))
		seen := map[string]int{}
		for _, s := range cp.Sources {
			seen[s.Key] = len(merged)
			merged = append(merged, s)
		}
		for _, s := range entry.Sources {
			if _, ok := seen[s.Key]; !ok {
				merged = append(merged, s)
			}
		}
		entry.Sources = merged
	}
	entry.Method = firstNonEmpty(cp.Method, entry.Method)
	entry.SyncedAt = nowUnix
	entry.AttemptAt = nowUnix
	entry.Status = "ready"
	entry.Error = ""
	entry.FolderCount, entry.ItemCount = computeFavoriteCounts(entry.Sources, entry.Pages)
	m.saveFavoriteCacheLocked()
	m.favCacheMu.Unlock()
	m.emitFavoriteCacheStatus()
}

// ClearFavoriteCache removes locally cached saved items for a platform (e.g. after sign-out).
func (m *MediaEngine) ClearFavoriteCache(site string) {
	if m == nil || strings.TrimSpace(site) == "" {
		return
	}
	m.favCacheMu.Lock()
	if m.favCache != nil {
		delete(m.favCache, site)
		m.saveFavoriteCacheLocked()
	}
	m.favCacheMu.Unlock()
	m.emitFavoriteCacheStatus()
}

// TriggerFavoriteCacheSync starts non-blocking background index sync for one site or all logged-in sites.
func (m *MediaEngine) TriggerFavoriteCacheSync(site string, force bool) []FavoriteSiteSyncSummary {
	if m == nil {
		return []FavoriteSiteSyncSummary{}
	}
	m.mu.RLock()
	closing := m.closing
	m.mu.RUnlock()
	if closing {
		return m.FavoriteCacheStatus()
	}

	targets := favoriteCacheSites
	if s := strings.TrimSpace(site); s != "" {
		targets = []string{s}
	}
	for _, target := range targets {
		tSite := target
		m.workers.Add(1)
		go func() {
			defer m.workers.Done()
			m.syncFavoriteCacheSite(m.baseCtx, tSite, force)
		}()
	}
	return m.FavoriteCacheStatus()
}

// StartFavoriteCacheSync quietly refreshes saved-item folder and link caches after startup
// (and periodically while open) without blocking launch or raising noisy error alerts.
func (m *MediaEngine) StartFavoriteCacheSync() {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	m.workers.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.workers.Done()
		// Wait briefly after launch so cold start & UI paint remain instantaneous.
		timer := time.NewTimer(4 * time.Second)
		select {
		case <-m.baseCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		m.TriggerFavoriteCacheSync("", false)

		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-m.baseCtx.Done():
				return
			case <-ticker.C:
				m.TriggerFavoriteCacheSync("", false)
			}
		}
	}()
}

func (m *MediaEngine) syncFavoriteCacheSite(ctx context.Context, site string, force bool) {
	if m == nil || ctx.Err() != nil {
		return
	}
	_, owner, sessErr := m.favoriteSession(site)
	if sessErr != nil {
		status := "logged_out"
		if isLoginExpiredErr(sessErr) {
			status = "expired"
		}
		m.favCacheMu.Lock()
		if m.favCache == nil {
			m.favCache = map[string]*favoriteCacheSite{}
		}
		entry := m.favCache[site]
		if status == "logged_out" {
			if entry != nil {
				delete(m.favCache, site)
				m.saveFavoriteCacheLocked()
			}
		} else {
			if entry == nil {
				entry = &favoriteCacheSite{Site: site, Pages: map[string]*FavoritePage{}}
				m.favCache[site] = entry
			}
			entry.Status = status
			entry.AttemptAt = m.now().Unix()
			entry.Error = Redact(sessErr.Error())
			m.saveFavoriteCacheLocked()
		}
		m.favCacheMu.Unlock()
		m.emitFavoriteCacheStatus()
		return
	}

	now := m.now()
	m.favCacheMu.Lock()
	if m.favSyncing == nil {
		m.favSyncing = map[string]bool{}
	}
	if m.favSyncing[site] {
		m.favCacheMu.Unlock()
		return
	}
	if !force {
		if entry := m.favCache[site]; entry != nil && entry.Owner == owner && entry.Status == "ready" && entry.SyncedAt > 0 {
			age := now.Sub(time.Unix(entry.SyncedAt, 0))
			if age < favoriteCacheFreshWindow {
				m.favCacheMu.Unlock()
				return
			}
		}
	}
	m.favSyncing[site] = true
	if m.favCache == nil {
		m.favCache = map[string]*favoriteCacheSite{}
	}
	if entry := m.favCache[site]; entry != nil {
		entry.Status = "syncing"
	} else {
		m.favCache[site] = &favoriteCacheSite{Site: site, Owner: owner, Status: "syncing", Pages: map[string]*FavoritePage{}}
	}
	m.favCacheMu.Unlock()
	m.emitFavoriteCacheStatus()

	defer func() {
		m.favCacheMu.Lock()
		delete(m.favSyncing, site)
		m.favCacheMu.Unlock()
		m.emitFavoriteCacheStatus()
	}()

	// Respect bounded concurrency while remaining immediately cancelable on shutdown.
	if m.favSyncSem != nil {
		select {
		case m.favSyncSem <- struct{}{}:
			defer func() { <-m.favSyncSem }()
		case <-ctx.Done():
			return
		}
	}

	siteCtx, cancel := context.WithTimeout(WithBackgroundSync(ctx), 90*time.Second)
	defer cancel()

	rootPage, err := m.readFavorite(siteCtx, site, "", "separate")
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		status := "error"
		if isLoginExpiredErr(err) {
			status = "expired"
		}
		m.favCacheMu.Lock()
		entry := m.favCache[site]
		if entry == nil {
			entry = &favoriteCacheSite{Site: site, Owner: owner, Pages: map[string]*FavoritePage{}}
			m.favCache[site] = entry
		}
		// Keep previously synced folders/items intact if the owner matches so offline/transient failures remain usable.
		if entry.Owner != owner {
			entry.Owner = owner
			entry.Sources = nil
			entry.Pages = map[string]*FavoritePage{}
			entry.SyncedAt = 0
			entry.FolderCount = 0
			entry.ItemCount = 0
		}
		entry.Status = status
		entry.AttemptAt = m.now().Unix()
		entry.Error = Redact(err.Error())
		m.saveFavoriteCacheLocked()
		m.favCacheMu.Unlock()
		return
	}

	pages := map[string]*FavoritePage{}
	rootCopy := cloneFavoritePage(rootPage)
	rootCopy.PreviewID = ""
	rootCopy.owner = owner
	pages[""] = rootCopy
	if rootCopy.ActiveSource != "" {
		pages[rootCopy.ActiveSource] = cloneFavoritePage(rootCopy)
	}

	// Pre-fetch subfolder entries so opening individual folders is also instant.
	maxFolders := favoriteCacheMaxWebDirs
	if rootPage.Method == "api" || site == "bilibili.com" || site == "youtube.com" || site == "x.com" || site == "instagram.com" || site == "tiktok.com" {
		maxFolders = favoriteCacheMaxAPIDirs
	}
	fetched := 0
	for _, src := range rootPage.Sources {
		if siteCtx.Err() != nil || fetched >= maxFolders {
			break
		}
		if src.Key == "" || src.Key == rootPage.ActiveSource {
			continue
		}
		// For browser-scraped platforms that already returned their default "all" items, skip extra headless folder crawls.
		if rootPage.Method == "browser" && rootPage.ActiveSource != "" && len(rootPage.Entries) > 0 {
			break
		}
		fCtx, fCancel := context.WithTimeout(siteCtx, 20*time.Second)
		subPage, serr := m.readFavorite(fCtx, site, src.Key, "separate")
		fCancel()
		if serr == nil && subPage != nil {
			subCopy := cloneFavoritePage(subPage)
			subCopy.PreviewID = ""
			subCopy.owner = owner
			pages[src.Key] = subCopy
			fetched++
		}
	}

	nowUnix := m.now().Unix()
	sources := append([]CollectionSource(nil), rootPage.Sources...)
	for _, pg := range pages {
		pg.SyncedAt = nowUnix
	}
	folders, items := computeFavoriteCounts(sources, pages)

	m.favCacheMu.Lock()
	m.favCache[site] = &favoriteCacheSite{
		Site:        site,
		Owner:       owner,
		Status:      "ready",
		Method:      rootPage.Method,
		SyncedAt:    nowUnix,
		AttemptAt:   nowUnix,
		Error:       "",
		Sources:     sources,
		Pages:       pages,
		FolderCount: folders,
		ItemCount:   items,
	}
	m.saveFavoriteCacheLocked()
	m.favCacheMu.Unlock()
}
