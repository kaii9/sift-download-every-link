package sift

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cloudMaxConcurrent    = 2
	cloudProgressThrottle = 250 * time.Millisecond
)

// CloudProgress carries live upload progress from a CloudProvider.
type CloudProgress struct {
	Done  int64
	Size  int64
	Speed float64 // bytes/sec
}

// CloudUploadResult is returned by a CloudProvider upon successful completion.
type CloudUploadResult struct {
	RemotePath string
	Link       string
}

// CloudProvider abstracts a cloud archive destination ("gdrive", "quark", "rclone").
type CloudProvider interface {
	ID() string
	Ready() bool
	SupportsDir() bool
	TargetLabel(folder []string) string
	Status(ctx context.Context) map[string]any
	Upload(
		ctx context.Context,
		localPath string,
		folder []string,
		onProgress func(CloudProgress),
	) (CloudUploadResult, error)
}

// CloudJob is a strict superset of legacy GDriveJob so older frontend consumers stay compatible.
type CloudJob struct {
	ID         int64    `json:"id"`
	Provider   string   `json:"provider"`
	Target     string   `json:"target"`
	Title      string   `json:"title"`
	Path       string   `json:"path"`
	Folder     []string `json:"folder"`
	IsDir      bool     `json:"isDir,omitempty"`
	Status     string   `json:"status"` // queued | running | done | failed | canceled
	Progress   float64  `json:"progress"`
	Done       int64    `json:"done"`
	Size       int64    `json:"size"`
	Speed      float64  `json:"speed"`
	Error      string   `json:"error"`
	Link       string   `json:"link"`
	RemotePath string   `json:"remotePath"`

	keepLocal  bool
	cancel     context.CancelFunc
	lastEmitAt time.Time
}

// CloudSyncService coordinates bounded-concurrency cloud archive uploads across
// Google Drive, Quark Drive, and rclone.
type CloudSyncService struct {
	settings  *SettingsStore
	emit      func(event string, data any)
	providers map[string]CloudProvider
	sem       chan struct{}

	mu         sync.Mutex
	seq        atomic.Int64
	jobs       map[int64]*CloudJob
	wg         sync.WaitGroup
	shuttingDn bool
}

func NewCloudSyncService(settings *SettingsStore, emit func(string, any), providers ...CloudProvider) *CloudSyncService {
	pm := make(map[string]CloudProvider, len(providers))
	for _, p := range providers {
		if p != nil && p.ID() != "" {
			pm[p.ID()] = p
		}
	}
	return &CloudSyncService{
		settings:  settings,
		emit:      emit,
		providers: pm,
		sem:       make(chan struct{}, cloudMaxConcurrent),
		jobs:      map[int64]*CloudJob{},
	}
}

func (c *CloudSyncService) Provider(id string) CloudProvider {
	if c == nil {
		return nil
	}
	return c.providers[id]
}

func (c *CloudSyncService) ActiveProviderID() string {
	if c == nil || c.settings == nil {
		return "gdrive"
	}
	id := c.settings.Get().CloudProvider
	if _, ok := c.providers[id]; ok {
		return id
	}
	return "gdrive"
}

func (c *CloudSyncService) ActiveProvider() CloudProvider {
	if c == nil {
		return nil
	}
	return c.providers[c.ActiveProviderID()]
}

func (c *CloudSyncService) Ready() bool {
	p := c.ActiveProvider()
	return p != nil && p.Ready()
}

func (c *CloudSyncService) ActiveSupportsDir() bool {
	p := c.ActiveProvider()
	return p != nil && p.SupportsDir()
}

func (c *CloudSyncService) ActiveTargetLabel() string {
	p := c.ActiveProvider()
	if p == nil {
		return ""
	}
	return p.TargetLabel(nil)
}

func (c *CloudSyncService) ListJobs() []*CloudJob {
	if c == nil {
		return []*CloudJob{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*CloudJob, 0, len(c.jobs))
	for _, j := range c.jobs {
		cp := *j
		cp.Folder = append([]string{}, j.Folder...)
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (c *CloudSyncService) emitJobs() {
	if c == nil || c.emit == nil {
		return
	}
	jobs := c.ListJobs()
	payload := map[string]any{"jobs": jobs}
	c.emit("cloudUpdate", payload)
	c.emit("gdriveUpdate", payload)
}

// Status returns aggregated cloud provider state. When isRemote is true, host-local
// binary and config paths are omitted to preserve host privacy.
func (c *CloudSyncService) Status(ctx context.Context, isRemote bool) map[string]any {
	activeID := c.ActiveProviderID()
	active := c.providers[activeID]
	ready := active != nil && active.Ready()
	out := map[string]any{
		"activeProvider": activeID,
		"ready":          ready,
		"targetLabel":    c.ActiveTargetLabel(),
		"jobs":           c.ListJobs(),
	}
	if p, ok := c.providers["gdrive"]; ok {
		out["gdrive"] = p.Status(ctx)
	}
	if p, ok := c.providers["quark"]; ok {
		out["quark"] = p.Status(ctx)
	}
	if p, ok := c.providers["rclone"]; ok {
		st := p.Status(ctx)
		if isRemote && st != nil {
			cp := make(map[string]any, len(st))
			for k, v := range st {
				if k == "binPath" || k == "customBin" || k == "configPath" {
					continue
				}
				cp[k] = v
			}
			st = cp
		}
		out["rclone"] = st
	}
	return out
}

func measureUploadPath(localPath string, allowDir bool) (size int64, isDir bool, err error) {
	st, err := os.Stat(localPath)
	if err != nil {
		return 0, false, errors.New("找不到要上传的文件或目录")
	}
	if st.IsDir() {
		if !allowDir {
			return 0, true, errors.New("当前云端目标暂不支持整文件夹上传，请切换至 rclone 或夸克网盘")
		}
		var total int64
		var files int
		err = filepath.WalkDir(localPath, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return werr
			}
			info, ierr := d.Info()
			if ierr != nil || !info.Mode().IsRegular() {
				return nil
			}
			low := strings.ToLower(info.Name())
			if strings.HasSuffix(low, ".part") || strings.HasSuffix(low, ".ytdl") || strings.HasSuffix(low, ".state.json") {
				return nil
			}
			total += info.Size()
			files++
			return nil
		})
		if err != nil {
			return 0, true, err
		}
		if files == 0 {
			return 0, true, errors.New("目标文件夹中没有可上传的文件")
		}
		return total, true, nil
	}
	if !st.Mode().IsRegular() {
		return 0, false, errors.New("仅支持上传常规文件或目录")
	}
	return st.Size(), false, nil
}

// AddUpload queues a file or package directory for cloud upload using providerID (or the active provider if empty).
func (c *CloudSyncService) AddUpload(providerID, localPath string, folder []string, title string, keepLocal bool) (int64, error) {
	if c == nil {
		return 0, errors.New("云端归档服务未初始化")
	}
	c.mu.Lock()
	if c.shuttingDn {
		c.mu.Unlock()
		return 0, errors.New("引擎正在关闭")
	}
	c.mu.Unlock()

	if strings.TrimSpace(providerID) == "" {
		providerID = c.ActiveProviderID()
	}
	p := c.providers[providerID]
	if p == nil {
		return 0, errors.New("未知的云端归档目标")
	}
	if !p.Ready() {
		return 0, errors.New("所选云端归档目标尚未就绪，请先在账号中心完成配置")
	}
	size, isDir, err := measureUploadPath(localPath, p.SupportsDir())
	if err != nil {
		return 0, err
	}

	id := c.seq.Add(1)
	job := &CloudJob{
		ID:        id,
		Provider:  providerID,
		Target:    p.TargetLabel(folder),
		Title:     firstNonEmpty(strings.TrimSpace(title), filepath.Base(localPath)),
		Path:      localPath,
		Folder:    append([]string{}, folder...),
		IsDir:     isDir,
		Status:    "queued",
		Size:      size,
		keepLocal: keepLocal,
	}
	c.mu.Lock()
	c.jobs[id] = job
	c.wg.Add(1)
	c.mu.Unlock()

	c.emitJobs()
	go c.runJob(job, p)
	return id, nil
}

func (c *CloudSyncService) CancelJob(id int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	j := c.jobs[id]
	var cancel context.CancelFunc
	if j != nil && (j.Status == "queued" || j.Status == "running") {
		cancel = j.cancel
		j.Status = "canceled"
		j.Speed = 0
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.emitJobs()
}

func (c *CloudSyncService) RetryJob(id int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	j := c.jobs[id]
	if j == nil || (j.Status != "failed" && j.Status != "canceled") || c.shuttingDn {
		c.mu.Unlock()
		return
	}
	p := c.providers[j.Provider]
	if p == nil {
		c.mu.Unlock()
		return
	}
	j.Status = "queued"
	j.Error = ""
	j.Progress = 0
	j.Done = 0
	j.Speed = 0
	j.Target = p.TargetLabel(j.Folder)
	c.wg.Add(1)
	c.mu.Unlock()

	c.emitJobs()
	go c.runJob(j, p)
}

// Shutdown cancels all queued and in-flight uploads and waits briefly for subprocess cleanup.
func (c *CloudSyncService) Shutdown() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.shuttingDn = true
	cancels := make([]context.CancelFunc, 0, len(c.jobs))
	for _, j := range c.jobs {
		if j.cancel != nil && (j.Status == "queued" || j.Status == "running") {
			j.Status = "canceled"
			cancels = append(cancels, j.cancel)
		}
	}
	c.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
}

func (c *CloudSyncService) runJob(j *CloudJob, p CloudProvider) {
	defer c.wg.Done()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c.mu.Lock()
	if j.Status == "canceled" || c.shuttingDn {
		j.Status = "canceled"
		c.mu.Unlock()
		c.emitJobs()
		return
	}
	j.cancel = cancel
	c.mu.Unlock()

	// Wait for concurrency slot while remaining immediately cancelable.
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		c.mu.Lock()
		j.Status = "canceled"
		j.Speed = 0
		c.mu.Unlock()
		c.emitJobs()
		return
	}

	c.mu.Lock()
	if j.Status == "canceled" || ctx.Err() != nil {
		j.Status = "canceled"
		c.mu.Unlock()
		c.emitJobs()
		return
	}
	j.Status = "running"
	j.lastEmitAt = time.Now()
	c.mu.Unlock()
	c.emitJobs()

	res, err := p.Upload(ctx, j.Path, j.Folder, func(pr CloudProgress) {
		now := time.Now()
		c.mu.Lock()
		if j.Status != "running" {
			c.mu.Unlock()
			return
		}
		if pr.Size > j.Size {
			j.Size = pr.Size
		}
		if pr.Done >= 0 {
			j.Done = pr.Done
		}
		if j.Size > 0 {
			pct := float64(j.Done) / float64(j.Size)
			if pct > 1 {
				pct = 1
			}
			j.Progress = pct
		}
		j.Speed = pr.Speed
		shouldEmit := now.Sub(j.lastEmitAt) >= cloudProgressThrottle
		if shouldEmit {
			j.lastEmitAt = now
		}
		c.mu.Unlock()
		if shouldEmit {
			c.emitJobs()
		}
	})

	if err != nil {
		c.mu.Lock()
		if errors.Is(err, context.Canceled) || ctx.Err() != nil || j.Status == "canceled" {
			j.Status = "canceled"
			j.Error = ""
		} else {
			j.Status = "failed"
			j.Error = Redact(err.Error())
		}
		j.Speed = 0
		c.mu.Unlock()
		c.emitJobs()
		return
	}

	// Only clean local files when upload succeeded cleanly and job was not canceled.
	cleanedLocal := false
	if !j.keepLocal && ctx.Err() == nil && c.safeToTrashLocal(j.Path) {
		if TrashFile(j.Path) == nil {
			cleanedLocal = true
		}
	}

	c.mu.Lock()
	j.Status = "done"
	j.Progress = 1.0
	if j.Size > 0 {
		j.Done = j.Size
	}
	j.Speed = 0
	j.Error = ""
	j.RemotePath = res.RemotePath
	j.Link = res.Link
	c.mu.Unlock()
	c.emitJobs()

	if cleanedLocal && c.emit != nil {
		c.emit("historyChanged", map[string]any{"reason": "cloudArchived", "path": j.Path})
	}
}

// safeToTrashLocal prevents ever trashing the DownloadDir root itself or filesystem root.
func (c *CloudSyncService) safeToTrashLocal(target string) bool {
	cleanTarget := filepath.Clean(target)
	if cleanTarget == "" || cleanTarget == "." || cleanTarget == string(os.PathSeparator) || filepath.Dir(cleanTarget) == cleanTarget {
		return false
	}
	if c != nil && c.settings != nil {
		dlDir := strings.TrimSpace(c.settings.Get().DownloadDir)
		if dlDir != "" {
			if samePathOrEqual(cleanTarget, filepath.Clean(dlDir)) {
				return false
			}
		}
	}
	return true
}

func samePathOrEqual(a, b string) bool {
	if a == b {
		return true
	}
	if ra, err := filepath.EvalSymlinks(a); err == nil {
		a = ra
	}
	if rb, err := filepath.EvalSymlinks(b); err == nil {
		b = rb
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// SanitizeCloudFolderSegments normalizes path segments for remote storage (strips leading duplicate basePath,
// control characters, colons, dots, and traversal segments).
func SanitizeCloudFolderSegments(basePath string, folder []string) []string {
	var out []string
	baseParts := splitCleanCloudSegs(basePath)
	out = append(out, baseParts...)

	folderParts := make([]string, 0, len(folder))
	for _, seg := range folder {
		folderParts = append(folderParts, splitCleanCloudSegs(seg)...)
	}
	// Avoid duplicating a leading base segment or the legacy default "Sift" prefix
	// when the provider already has an explicit basePath configured.
	if len(folderParts) > 0 && len(baseParts) > 0 &&
		(strings.EqualFold(folderParts[0], baseParts[0]) || strings.EqualFold(folderParts[0], "Sift")) {
		folderParts = folderParts[1:]
	}
	out = append(out, folderParts...)
	return out
}

func splitCleanCloudSegs(raw string) []string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	var out []string
	for _, part := range strings.Split(s, "/") {
		part = cleanCloudSegment(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func cleanCloudSegment(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f || r == ':' || r == '/' || r == '\\' {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	if clean == "" || clean == "." || clean == ".." {
		return ""
	}
	return clean
}
