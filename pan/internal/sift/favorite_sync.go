package sift

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Rules and completed IDs are saved atomically with the encrypted media queue.
// Transient browser data, URLs and in-progress flags are never saved in a rule.
type FavoriteStatus struct {
	ID      string `json:"id"`
	Site    string `json:"site"`
	Key     string `json:"key"`
	Title   string `json:"title"`
	Dir     string `json:"dir"`
	Auto    bool   `json:"auto"`
	Last    int64  `json:"last"`
	Queued  int    `json:"queued"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
	Total   int    `json:"total"`
	Message string `json:"message"`
}

type favoriteRule struct {
	FavoriteStatus
	Owner      string          `json:"owner"`
	Seen       map[string]bool `json:"seen"`
	running    bool
	retryAfter time.Time
}

type FavoriteView struct {
	FavoriteStatus
	Running   bool `json:"running"`
	Completed int  `json:"completed"`
}

func (m *MediaEngine) FavoriteRules() []FavoriteView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]FavoriteView, 0, len(m.favoriteRules))
	for _, r := range m.favoriteRules {
		out = append(out, FavoriteView{r.FavoriteStatus, r.running, len(r.Seen)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *MediaEngine) CloseFavoritePreview() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.previewCancel != nil {
		m.previewCancel()
	}
	m.favoritePreview = nil
	m.previewCancel = nil
	m.previewSeq = 0
}

func (m *MediaEngine) FavoritePreview(ctx context.Context, site, key string, separate ...bool) (*FavoritePage, error) {
	sep := len(separate) > 0 && separate[0]
	return m.FavoritePreviewWithOptions(ctx, site, key, sep, true)
}

func (m *MediaEngine) FavoritePreviewWithOptions(ctx context.Context, site, key string, separate, forceRefresh bool) (*FavoritePage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m.mu.Lock()
	if m.previewCancel != nil {
		m.previewCancel()
	}
	seq := m.seq.Add(1)
	previous := m.favoritePreview
	m.favoritePreview = nil
	m.previewSeq, m.previewCancel = seq, cancel
	m.mu.Unlock()
	route := ""
	if separate {
		route = "separate"
	}
	// Serve instantly from the local synced favorite cache when not explicitly refreshing
	// and not routing through an external SavedBrowser test/extension stub.
	if !forceRefresh && (separate || m.SavedBrowser == nil) {
		if _, owner, sessErr := m.favoriteSession(site); sessErr == nil {
			if cached, _, ok := m.getCachedFavoritePage(site, owner, key); ok {
				m.mu.Lock()
				defer m.mu.Unlock()
				if seq != m.previewSeq {
					return nil, context.Canceled
				}
				m.previewCancel = nil
				cached.PreviewID = fmt.Sprintf("favorites-%d", seq)
				m.favoritePreview = cached
				return cached, nil
			}
		}
	}
	// Picking a folder from an existing preview must not silently resolve a
	// same-named folder in another account. YouTube keys identify playlists.
	if key != "" && site != "youtube.com" && previous != nil && previous.Site == site &&
		previous.Via == "extension" && route == "" {
		route = previous.owner
	}
	page, err := m.readFavorite(ctx, site, key, route)
	m.mu.Lock()
	if seq != m.previewSeq {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	m.previewCancel = nil
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if strings.HasPrefix(route, "extension:") && !strings.HasSuffix(route, ":") && page.owner != route {
		m.mu.Unlock()
		return nil, errors.New("浏览器账号已变更，请返回后重新选择收藏夹")
	}
	page.PreviewID = fmt.Sprintf("favorites-%d", seq)
	page.SyncedAt = m.now().Unix()
	m.favoritePreview = page
	m.mu.Unlock()

	m.putCachedFavoritePage(site, page)
	return page, nil
}

func favoriteID(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))[:32]
}

func (m *MediaEngine) markFavoriteDoneLocked(request string) {
	if !strings.HasPrefix(request, "fav:") {
		return
	}
	parts := strings.Split(request, ":")
	if len(parts) != 3 {
		return
	}
	if r := m.favoriteRules[parts[1]]; r != nil {
		if r.Seen == nil {
			r.Seen = map[string]bool{}
		}
		r.Seen[parts[2]] = true
	}
}

func checkFavoriteDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("请选择本地保存文件夹")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return errors.New("保存目录不可用，请检查文件夹或外接磁盘")
	}
	return nil
}

// Only a preview read by the engine can create a new rule. No client-supplied
// item URLs or arbitrary browser navigation targets are accepted.
func (m *MediaEngine) FavoriteAction(action, id, previewID, dir string, auto bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return errors.New("引擎正在退出")
	}
	var page *FavoritePage
	if action == "create" {
		page = m.favoritePreview
		if page == nil || page.PreviewID != previewID || page.ActiveSource == "" {
			return errors.New("请重新读取并选择收藏夹")
		}
		if page.Unverified {
			return errors.New("无法确认浏览器账号，请刷新后再设置同步")
		}
		dir = filepath.Clean(dir)
		if err := checkFavoriteDir(dir); err != nil {
			return err
		}
		id = favoriteID(page.Site, page.owner, page.ActiveSource, dir)
	}
	r := m.favoriteRules[id]
	if r == nil && action != "create" {
		return errors.New("收藏下载规则不存在")
	}
	if action == "stop" {
		if r.running && m.favoriteCancel != nil {
			m.favoriteCancel()
		}
		return nil
	}
	if r != nil && r.running {
		return errors.New("正在检查下载，请先停止")
	}
	switch action {
	case "remove":
		delete(m.favoriteRules, id)
		if err := m.saveTasksLocked(); err != nil {
			m.favoriteRules[id] = r
			return err
		}
		return nil
	case "auto":
		prev := r.Auto
		r.Auto = auto
		if err := m.saveTasksLocked(); err != nil {
			r.Auto = prev
			return err
		}
		return nil
	case "create", "run":
		if m.favoriteCancel != nil {
			return errors.New("其他收藏下载规则正在运行，请稍后重试")
		}
	default:
		return errors.New("无效的收藏下载操作")
	}
	if page != nil {
		if m.favoriteRules == nil {
			m.favoriteRules = map[string]*favoriteRule{}
		}
		newRule := &favoriteRule{FavoriteStatus: FavoriteStatus{ID: id, Site: page.Site, Key: page.ActiveSource, Title: page.Title, Dir: dir, Auto: auto}, Owner: page.owner}
		if r != nil {
			newRule.Seen = r.Seen
		}
		m.favoriteRules[id] = newRule
		if err := m.saveTasksLocked(); err != nil {
			if r == nil {
				delete(m.favoriteRules, id)
			} else {
				m.favoriteRules[id] = r
			}
			return err
		}
		r = newRule
	}
	m.startFavoriteLocked(r, page)
	return nil
}

func (m *MediaEngine) startFavoriteLocked(r *favoriteRule, page *FavoritePage) {
	m.startFavoriteWithModeLocked(r, page, false)
}

func (m *MediaEngine) startFavoriteWithModeLocked(r *favoriteRule, page *FavoritePage, background bool) {
	ctx, cancel := context.WithCancel(m.baseCtx)
	if background {
		ctx = WithBackgroundSync(ctx)
	}
	m.favoriteCancel = cancel
	r.retryAfter = time.Time{}
	r.running = true
	r.Queued, r.Skipped, r.Failed, r.Total, r.Message = 0, 0, 0, 0, ""
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		defer cancel()
		err := m.syncFavorite(ctx, r, page)
		m.mu.Lock()
		r.running = false
		m.favoriteCancel = nil
		r.Last = time.Now().Unix()
		if err != nil {
			r.Message = Redact(err.Error())
			if errors.Is(err, ErrExtensionOffline) {
				r.retryAfter = time.Now().Add(time.Minute)
			}
		}
		if ctx.Err() != nil {
			r.Message = "已停止检查，已加入的任务可在下载页管理"
		}
		if err := m.saveTasksLocked(); err != nil {
			r.Message = err.Error()
		}
		m.mu.Unlock()
	}()
}

func (m *MediaEngine) syncFavorite(ctx context.Context, r *favoriteRule, page *FavoritePage) error {
	if err := checkFavoriteDir(r.Dir); err != nil {
		return err
	}
	if !strings.HasPrefix(r.Owner, "extension:") && !strings.HasPrefix(r.Owner, "public:") {
		_, owner, err := m.favoriteSession(r.Site)
		if err != nil {
			return err
		}
		if r.Owner != owner {
			return errors.New("登录账号或会话已变更，请重新预览并设置同步")
		}
	}
	if page == nil {
		var err error
		page, err = m.readFavorite(ctx, r.Site, r.Key, r.Owner)
		if err != nil {
			return err
		}
	}
	if page.owner != r.Owner || page.ActiveSource != r.Key || page.Site != r.Site {
		return errors.New("收藏夹已变更，请重新选择")
	}
	m.mu.Lock()
	r.Total = len(page.Entries)
	if page.Partial {
		r.Message = "页面读取达到上限，本次只处理已读取的内容"
	}
	m.mu.Unlock()
	for _, e := range page.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		itemID := favoriteID(e.ID)
		reqID := "fav:" + r.ID + ":" + itemID
		m.mu.Lock()
		if r.Seen[itemID] {
			r.Skipped++
			m.mu.Unlock()
			continue
		}
		if t := m.findTaskByClientRequestIDLocked(reqID); t != nil {
			if t.Status == "failed" || t.Status == "canceled" {
				r.Failed++
				r.Message = "有失败或取消的任务，请在下载页重试或移除"
			} else {
				r.Skipped++
			}
			m.mu.Unlock()
			continue
		}
		m.mu.Unlock()
		err := m.queueFavorite(ctx, e, r.Dir, reqID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		m.mu.Lock()
		if errors.Is(err, errFavoriteExists) {
			r.Skipped++
			m.markFavoriteDoneLocked(reqID)
		} else if err != nil {
			r.Failed++
			r.Message = "未能加入队列：" + Redact(err.Error())
		} else {
			r.Queued++
		}
		m.mu.Unlock()
	}
	return nil
}

var errFavoriteExists = errors.New("保存目录已有相同内容")

func (m *MediaEngine) queueFavorite(ctx context.Context, e CollectionEntry, dir, reqID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case m.parseSem <- struct{}{}:
	}
	defer func() { <-m.parseSem }()
	var video *ParsedVideo
	message := "该链接未返回可下载的单条内容"
	m.parseOne(reqID, e.URL, ParseOptions{ctx: ctx, ReadOnly: true, receive: func(event string, data any) {
		switch event {
		case "parseResult":
			video, _ = data.(*ParsedVideo)
		case "parseError":
			if fields, ok := data.(map[string]any); ok {
				if msg, ok := fields["message"].(string); ok && msg != "" {
					message = msg
				}
			}
		}
	}})
	if err := ctx.Err(); err != nil {
		return err
	}
	if video == nil || len(video.Options) == 0 {
		return errors.New(message)
	}
	if err := checkFavoriteDir(dir); err != nil {
		return err
	}
	// A prior manual download of the same variant in the chosen directory
	// also satisfies this rule. A clip or a copy elsewhere does not.
	for _, file := range video.Downloaded {
		if file.Exists && file.Quality == video.Options[0].Tag {
			if rel, err := filepath.Rel(dir, file.Filepath); err == nil && filepath.IsLocal(rel) {
				return errFavoriteExists
			}
		}
	}
	m.mu.Lock()
	m.videos[video.VideoID] = video
	m.mu.Unlock()
	// Sync is a local-only download. Manual imports retain all quality choices.
	cloud := false
	_, err := m.AddDownload(DownloadRequest{VideoID: video.VideoID, OutDir: dir, ClientRequestID: reqID, CloudUpload: &cloud})
	m.mu.Lock()
	delete(m.videos, video.VideoID)
	m.mu.Unlock()
	return err
}

func (m *MediaEngine) StartFavoriteScheduler() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return
	}
	m.workers.Add(1)
	go func() {
		defer m.workers.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-m.baseCtx.Done():
				return
			case now := <-ticker.C:
				m.mu.Lock()
				if !m.closing && m.favoriteCancel == nil {
					for _, r := range m.favoriteRules {
						if r.Auto && (now.Unix()-r.Last >= 3600 || (!r.retryAfter.IsZero() && !now.Before(r.retryAfter))) {
							m.startFavoriteWithModeLocked(r, nil, true)
							break
						}
					}
				}
				m.mu.Unlock()
			}
		}
	}()
}
