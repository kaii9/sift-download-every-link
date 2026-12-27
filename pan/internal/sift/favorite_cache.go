package sift

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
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
	NewItemIDs  map[string]bool          `json:"newItemIds,omitempty"`
	NewCount    int                      `json:"newCount,omitempty"`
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
	NewCount    int                `json:"newCount,omitempty"`
	HasCache    bool               `json:"hasCache"`
	Sources     []CollectionSource `json:"sources,omitempty"`
}

// FavoriteSearchHit is a cross-platform match returned from the local favorite cache.
type FavoriteSearchHit struct {
	Site        string `json:"site"`
	SourceKey   string `json:"sourceKey,omitempty"`
	SourceLabel string `json:"sourceLabel,omitempty"`
	ID          string `json:"id"`
	Title       string `json:"title"`
	Uploader    string `json:"uploader,omitempty"`
	URL         string `json:"url"`
	IsNew       bool   `json:"isNew,omitempty"`
	SyncedAt    int64  `json:"syncedAt,omitempty"`
}

func collectFavoritePageItemIDs(pages map[string]*FavoritePage) map[string]bool {
	ids := map[string]bool{}
	for _, p := range pages {
		if p == nil {
			continue
		}
		for _, e := range p.Entries {
			if id := firstNonEmpty(e.ID, e.URL); id != "" {
				ids[id] = true
			}
		}
	}
	return ids
}

func markFavoriteNewItems(pages map[string]*FavoritePage, prevIDs map[string]bool) map[string]bool {
	newIDs := map[string]bool{}
	hasPrev := len(prevIDs) > 0
	for _, pg := range pages {
		if pg == nil {
			continue
		}
		for i := range pg.Entries {
			id := firstNonEmpty(pg.Entries[i].ID, pg.Entries[i].URL)
			if hasPrev && id != "" && !prevIDs[id] {
				pg.Entries[i].IsNew = true
				newIDs[id] = true
			} else {
				pg.Entries[i].IsNew = false
			}
		}
	}
	return newIDs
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
				for i := range pg.Entries {
					id := firstNonEmpty(pg.Entries[i].ID, pg.Entries[i].URL)
					pg.Entries[i].IsNew = len(entry.NewItemIDs) > 0 && entry.NewItemIDs[id]
				}
			}
		}
		entry.FolderCount, entry.ItemCount = computeFavoriteCounts(entry.Sources, entry.Pages)
		entry.NewCount = len(entry.NewItemIDs)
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
			sum.NewCount = entry.NewCount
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

	targetKey := cp.ActiveSource
	prevPage := entry.Pages[targetKey]
	if prevPage == nil && targetKey != "" {
		if rootPg := entry.Pages[""]; rootPg != nil && rootPg.ActiveSource == targetKey {
			prevPage = rootPg
		}
	}
	hadPrevPage := entry.SyncedAt > 0 && prevPage != nil && len(prevPage.Entries) > 0
	var prevIDs map[string]bool
	if hadPrevPage {
		prevIDs = collectFavoritePageItemIDs(entry.Pages)
	}
	if entry.NewItemIDs == nil {
		entry.NewItemIDs = map[string]bool{}
	}
	for i := range cp.Entries {
		id := firstNonEmpty(cp.Entries[i].ID, cp.Entries[i].URL)
		if hadPrevPage && id != "" && !prevIDs[id] {
			cp.Entries[i].IsNew = true
			entry.NewItemIDs[id] = true
		} else {
			cp.Entries[i].IsNew = entry.NewItemIDs[id]
		}
	}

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
	entry.NewCount = len(entry.NewItemIDs)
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
	var prevIDs map[string]bool
	if prev := m.favCache[site]; prev != nil && prev.Owner == owner && prev.SyncedAt > 0 && len(prev.Pages) > 0 {
		prevIDs = collectFavoritePageItemIDs(prev.Pages)
	}
	newIDs := markFavoriteNewItems(pages, prevIDs)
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
		NewItemIDs:  newIDs,
		NewCount:    len(newIDs),
	}
	m.saveFavoriteCacheLocked()
	m.favCacheMu.Unlock()
}

// FavoriteCacheSearch searches across all locally synced saved-item caches in memory.
// Tokens separated by whitespace are matched with AND semantics against title, uploader, folder label, and site.
func (m *MediaEngine) FavoriteCacheSearch(query string, limit int) []FavoriteSearchHit {
	if m == nil {
		return []FavoriteSearchHit{}
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return []FavoriteSearchHit{}
	}
	tokens := strings.Fields(strings.ToLower(trimmed))
	if len(tokens) == 0 {
		return []FavoriteSearchHit{}
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 300 {
		limit = 300
	}

	m.favCacheMu.RLock()
	defer m.favCacheMu.RUnlock()

	hits := make([]FavoriteSearchHit, 0, 32)
	seen := map[string]bool{}

	for _, site := range favoriteCacheSites {
		entry := m.favCache[site]
		if entry == nil || len(entry.Pages) == 0 {
			continue
		}
		srcLabels := make(map[string]string, len(entry.Sources))
		pageOrder := make([]string, 0, len(entry.Pages))
		orderedSeen := map[string]bool{}
		for _, s := range entry.Sources {
			srcLabels[s.Key] = s.Label
			if _, ok := entry.Pages[s.Key]; ok && !orderedSeen[s.Key] {
				orderedSeen[s.Key] = true
				pageOrder = append(pageOrder, s.Key)
			}
		}
		var extras []string
		for k := range entry.Pages {
			if !orderedSeen[k] {
				extras = append(extras, k)
			}
		}
		sort.Strings(extras)
		// Put specific named folders ahead of the "" fallback page so SourceLabel is preserved.
		for _, k := range extras {
			if k != "" {
				pageOrder = append(pageOrder, k)
			}
		}
		if _, ok := entry.Pages[""]; ok && !orderedSeen[""] {
			pageOrder = append(pageOrder, "")
		}

		for _, pk := range pageOrder {
			pg := entry.Pages[pk]
			if pg == nil {
				continue
			}
			sKey := firstNonEmpty(pg.ActiveSource, pk)
			sLabel := firstNonEmpty(srcLabels[sKey], pg.Title)
			for _, e := range pg.Entries {
				eid := firstNonEmpty(e.ID, e.URL)
				if eid == "" || e.URL == "" {
					continue
				}
				dedupKey := site + "\x00" + eid
				if seen[dedupKey] {
					continue
				}
				haystack := strings.ToLower(e.Title + " " + e.Uploader + " " + sLabel + " " + site)
				matched := true
				for _, tok := range tokens {
					if !strings.Contains(haystack, tok) {
						matched = false
						break
					}
				}
				if !matched {
					continue
				}
				seen[dedupKey] = true
				isNew := e.IsNew || (len(entry.NewItemIDs) > 0 && entry.NewItemIDs[eid])
				hits = append(hits, FavoriteSearchHit{
					Site:        site,
					SourceKey:   sKey,
					SourceLabel: sLabel,
					ID:          eid,
					Title:       e.Title,
					Uploader:    e.Uploader,
					URL:         e.URL,
					IsNew:       isNew,
					SyncedAt:    entry.SyncedAt,
				})
			}
		}
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].IsNew != hits[j].IsNew {
			return hits[i].IsNew
		}
		return false
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
