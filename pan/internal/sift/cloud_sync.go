package sift

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pandl/internal/fsutil"
)

const (
	cloudMaxConcurrent    = 2
	cloudProgressThrottle = 250 * time.Millisecond
	cloudJobsFileName     = "cloud-jobs.json"
	cloudJobsVersion      = 1
	cloudJobsMaxTerminal  = 100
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

type cloudCleanupGroup struct {
	id        string
	keepLocal bool
	trashPath string
	jobs      map[int64]string // jobID -> "pending" | "done" | "failed" | "canceled"
	trashed   bool
}

type persistedCloudGroup struct {
	ID        string           `json:"id"`
	KeepLocal bool             `json:"keepLocal"`
	TrashPath string           `json:"trashPath"`
	Jobs      map[int64]string `json:"jobs"`
	Trashed   bool             `json:"trashed"`
}

type persistedCloudJob struct {
	ID         int64    `json:"id"`
	Provider   string   `json:"provider"`
	Target     string   `json:"target"`
	Title      string   `json:"title"`
	Path       string   `json:"path"`
	Folder     []string `json:"folder,omitempty"`
	IsDir      bool     `json:"isDir,omitempty"`
	Status     string   `json:"status"`
	Progress   float64  `json:"progress"`
	Done       int64    `json:"done"`
	Size       int64    `json:"size"`
	Error      string   `json:"error,omitempty"`
	Link       string   `json:"link,omitempty"`
	RemotePath string   `json:"remotePath,omitempty"`
	KeepLocal  bool     `json:"keepLocal"`
	GroupID    string   `json:"groupId,omitempty"`
}

type persistedCloudState struct {
	Version int                             `json:"version"`
	NextSeq int64                           `json:"nextSeq"`
	Groups  map[string]*persistedCloudGroup `json:"groups,omitempty"`
	Jobs    []persistedCloudJob             `json:"jobs"`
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
	group      *cloudCleanupGroup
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
	dataDir    string
	hist       *History
	seq        atomic.Int64
	groupSeq   atomic.Int64
	jobs       map[int64]*CloudJob
	groups     map[string]*cloudCleanupGroup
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
		groups:    map[string]*cloudCleanupGroup{},
	}
}

// SetPersistence configures the data directory for cloud-jobs.json persistence and
// the SQLite history store used to record completed cloud archives.
func (c *CloudSyncService) SetPersistence(dataDir string, hist *History) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.dataDir = strings.TrimSpace(dataDir)
	c.hist = hist
	c.mu.Unlock()
}

func (c *CloudSyncService) jobsFilePathLocked() string {
	if c == nil || c.dataDir == "" {
		return ""
	}
	return filepath.Join(c.dataDir, cloudJobsFileName)
}

func (c *CloudSyncService) saveJobsLocked() {
	p := c.jobsFilePathLocked()
	if p == "" {
		return
	}
	// Keep all active/failed jobs plus the newest cloudJobsMaxTerminal done/canceled jobs.
	all := make([]*CloudJob, 0, len(c.jobs))
	for _, j := range c.jobs {
		all = append(all, j)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })

	keptJobs := make([]persistedCloudJob, 0, len(all))
	keptGroups := map[string]*persistedCloudGroup{}
	terminalCount := 0
	for _, j := range all {
		st := j.Status
		progress := j.Progress
		done := j.Done
		if c.shuttingDn && st == "running" {
			st = "queued"
			progress = 0
			done = 0
		}
		if st == "done" || st == "canceled" {
			terminalCount++
			if terminalCount > cloudJobsMaxTerminal {
				continue
			}
		}
		gid := ""
		if j.group != nil && j.group.id != "" {
			gid = j.group.id
			if _, exists := keptGroups[gid]; !exists {
				jobsCopy := make(map[int64]string, len(j.group.jobs))
				for k, v := range j.group.jobs {
					jobsCopy[k] = v
				}
				keptGroups[gid] = &persistedCloudGroup{
					ID:        gid,
					KeepLocal: j.group.keepLocal,
					TrashPath: j.group.trashPath,
					Jobs:      jobsCopy,
					Trashed:   j.group.trashed,
				}
			}
		}
		keptJobs = append(keptJobs, persistedCloudJob{
			ID:         j.ID,
			Provider:   j.Provider,
			Target:     j.Target,
			Title:      j.Title,
			Path:       j.Path,
			Folder:     append([]string(nil), j.Folder...),
			IsDir:      j.IsDir,
			Status:     st,
			Progress:   progress,
			Done:       done,
			Size:       j.Size,
			Error:      j.Error,
			Link:       j.Link,
			RemotePath: j.RemotePath,
			KeepLocal:  j.keepLocal,
			GroupID:    gid,
		})
	}
	state := persistedCloudState{
		Version: cloudJobsVersion,
		NextSeq: c.seq.Load(),
		Groups:  keptGroups,
		Jobs:    keptJobs,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	_ = fsutil.WriteFileAtomicMode(p, raw, 0o600)
}

// LoadSavedJobs restores previously persisted cloud upload jobs and multi-target cleanup groups.
func (c *CloudSyncService) LoadSavedJobs() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.jobsFilePathLocked()
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var state persistedCloudState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil
	}
	restoredGroups := make(map[string]*cloudCleanupGroup, len(state.Groups))
	for gid, pg := range state.Groups {
		if pg == nil || gid == "" {
			continue
		}
		jobsCopy := make(map[int64]string, len(pg.Jobs))
		for k, v := range pg.Jobs {
			jobsCopy[k] = v
		}
		restoredGroups[gid] = &cloudCleanupGroup{
			id:        gid,
			keepLocal: pg.KeepLocal,
			trashPath: pg.TrashPath,
			jobs:      jobsCopy,
			trashed:   pg.Trashed,
		}
	}
	var maxID int64 = state.NextSeq
	for _, pj := range state.Jobs {
		if pj.ID <= 0 || strings.TrimSpace(pj.Provider) == "" || strings.TrimSpace(pj.Path) == "" {
			continue
		}
		if pj.ID > maxID {
			maxID = pj.ID
		}
		st := pj.Status
		progress := pj.Progress
		done := pj.Done
		if st == "running" {
			st = "queued"
			progress = 0
			done = 0
		}
		j := &CloudJob{
			ID:         pj.ID,
			Provider:   pj.Provider,
			Target:     pj.Target,
			Title:      pj.Title,
			Path:       pj.Path,
			Folder:     append([]string(nil), pj.Folder...),
			IsDir:      pj.IsDir,
			Status:     st,
			Progress:   progress,
			Done:       done,
			Size:       pj.Size,
			Error:      pj.Error,
			Link:       pj.Link,
			RemotePath: pj.RemotePath,
			keepLocal:  pj.KeepLocal,
		}
		if pj.GroupID != "" {
			if g, ok := restoredGroups[pj.GroupID]; ok {
				j.group = g
				c.groups[pj.GroupID] = g
			}
		}
		c.jobs[j.ID] = j
	}
	if maxID > c.seq.Load() {
		c.seq.Store(maxID)
	}
	if int64(len(restoredGroups)) > c.groupSeq.Load() {
		c.groupSeq.Store(int64(len(restoredGroups)))
	}
	return nil
}

// StartSavedJobs resumes any queued/interrupted uploads restored by LoadSavedJobs.
func (c *CloudSyncService) StartSavedJobs() {
	if c == nil {
		return
	}
	type launchItem struct {
		job  *CloudJob
		prov CloudProvider
	}
	var toLaunch []launchItem
	changed := false

	c.mu.Lock()
	if c.shuttingDn {
		c.mu.Unlock()
		return
	}
	queued := make([]*CloudJob, 0)
	for _, j := range c.jobs {
		if j.Status == "queued" {
			queued = append(queued, j)
		}
	}
	sort.Slice(queued, func(i, j int) bool { return queued[i].ID < queued[j].ID })
	for _, j := range queued {
		p := c.providers[j.Provider]
		if p == nil || !p.Ready() {
			j.Status = "failed"
			j.Error = "重启后云端归档目标尚未就绪，请在账号中心检查后重试"
			if j.group != nil {
				j.group.jobs[j.ID] = "failed"
			}
			changed = true
			continue
		}
		size, isDir, err := measureUploadPath(j.Path, p.SupportsDir())
		if err != nil {
			j.Status = "failed"
			j.Error = "重启后找不到原本地文件，无法继续上传"
			if j.group != nil {
				j.group.jobs[j.ID] = "failed"
			}
			changed = true
			continue
		}
		j.Size = size
		j.IsDir = isDir
		if lbl := p.TargetLabel(j.Folder); lbl != "" {
			j.Target = lbl
		}
		if j.group != nil {
			j.group.jobs[j.ID] = "pending"
		}
		c.wg.Add(1)
		toLaunch = append(toLaunch, launchItem{job: j, prov: p})
	}
	if changed {
		c.saveJobsLocked()
	}
	c.mu.Unlock()

	if changed || len(toLaunch) > 0 {
		c.emitJobs()
	}
	for _, item := range toLaunch {
		go c.runJob(item.job, item.prov)
	}
}

// ClearDoneJobs removes completed and canceled cloud jobs from the transfer history list.
func (c *CloudSyncService) ClearDoneJobs() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	removed := 0
	for id, j := range c.jobs {
		if j.Status == "done" || j.Status == "canceled" {
			delete(c.jobs, id)
			removed++
		}
	}
	if removed > 0 {
		activeGroups := map[string]bool{}
		for _, j := range c.jobs {
			if j.group != nil && j.group.id != "" {
				activeGroups[j.group.id] = true
			}
		}
		for gid := range c.groups {
			if !activeGroups[gid] {
				delete(c.groups, gid)
			}
		}
		c.saveJobsLocked()
	}
	c.mu.Unlock()
	if removed > 0 {
		c.emitJobs()
	}
	return removed
}

func (c *CloudSyncService) Provider(id string) CloudProvider {
	if c == nil {
		return nil
	}
	return c.providers[id]
}

func (c *CloudSyncService) SelectedProviderIDs() []string {
	if c == nil || c.settings == nil {
		return []string{"gdrive"}
	}
	s := c.settings.Get()
	raw := s.CloudProviders
	if raw == nil {
		raw = []string{s.CloudProvider}
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, id := range raw {
		if _, ok := c.providers[id]; ok && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (c *CloudSyncService) ReadyProviderIDs() []string {
	selected := c.SelectedProviderIDs()
	out := make([]string, 0, len(selected))
	for _, id := range selected {
		if p := c.providers[id]; p != nil && p.Ready() {
			out = append(out, id)
		}
	}
	return out
}

func (c *CloudSyncService) ActiveProviderID() string {
	if sel := c.SelectedProviderIDs(); len(sel) > 0 {
		return sel[0]
	}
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
	return len(c.ReadyProviderIDs()) > 0
}

func (c *CloudSyncService) ActiveSupportsDir() bool {
	for _, id := range c.ReadyProviderIDs() {
		if p := c.providers[id]; p != nil && p.SupportsDir() {
			return true
		}
	}
	p := c.ActiveProvider()
	return p != nil && p.SupportsDir()
}

func (c *CloudSyncService) ActiveTargetLabel() string {
	readyIDs := c.ReadyProviderIDs()
	if len(readyIDs) > 0 {
		labels := make([]string, 0, len(readyIDs))
		for _, id := range readyIDs {
			if p := c.providers[id]; p != nil {
				if lbl := strings.TrimSpace(p.TargetLabel(nil)); lbl != "" {
					labels = append(labels, lbl)
				}
			}
		}
		if len(labels) > 0 {
			return strings.Join(labels, " + ")
		}
	}
	sel := c.SelectedProviderIDs()
	if len(sel) == 0 {
		return ""
	}
	labels := make([]string, 0, len(sel))
	for _, id := range sel {
		if p := c.providers[id]; p != nil {
			if lbl := strings.TrimSpace(p.TargetLabel(nil)); lbl != "" {
				labels = append(labels, lbl)
			}
		}
	}
	return strings.Join(labels, " + ")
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
	s := DefaultSettings()
	if c != nil && c.settings != nil {
		s = c.settings.Get()
	}
	selectedIDs := c.SelectedProviderIDs()
	readyIDs := c.ReadyProviderIDs()
	activeID := c.ActiveProviderID()
	out := map[string]any{
		"enabled":           s.CloudUpload,
		"keepLocal":         s.CloudKeepLocal,
		"activeProvider":    activeID,
		"selectedProviders": selectedIDs,
		"readyProviders":    readyIDs,
		"ready":             len(readyIDs) > 0,
		"supportsDir":       c.ActiveSupportsDir(),
		"targetLabel":       c.ActiveTargetLabel(),
		"jobs":              c.ListJobs(),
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
	ids := []string{}
	if strings.TrimSpace(providerID) != "" {
		ids = []string{strings.TrimSpace(providerID)}
	}
	jids, err := c.AddMultiUpload(ids, localPath, "", folder, title, keepLocal)
	if err != nil {
		return 0, err
	}
	return jids[0], nil
}

// AddMultiUpload queues upload jobs for one or more cloud targets simultaneously.
// When providerIDs is empty, all currently selected & ready targets are used.
// If dirPath is non-empty, directory-capable targets (rclone / quark) upload dirPath
// while single-file targets (gdrive) fall back to filePath.
// When keepLocal is false, local cleanup runs ONLY after EVERY job in the batch succeeds.
func (c *CloudSyncService) AddMultiUpload(
	providerIDs []string,
	filePath string,
	dirPath string,
	folder []string,
	title string,
	keepLocal bool,
) ([]int64, error) {
	if c == nil {
		return nil, errors.New("云端归档服务未初始化")
	}
	c.mu.Lock()
	if c.shuttingDn {
		c.mu.Unlock()
		return nil, errors.New("引擎正在关闭")
	}
	c.mu.Unlock()

	filePath = strings.TrimSpace(filePath)
	dirPath = strings.TrimSpace(dirPath)

	targets := make([]string, 0, len(providerIDs))
	seen := map[string]bool{}
	if len(providerIDs) == 0 {
		targets = c.ReadyProviderIDs()
		if len(targets) == 0 {
			if len(c.SelectedProviderIDs()) == 0 {
				return nil, errors.New("尚未勾选任何云端归档目标，请先在账号中心选择")
			}
			return nil, errors.New("所选云端归档目标尚未就绪，请先在账号中心完成配置")
		}
	} else {
		for _, id := range providerIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			p := c.providers[id]
			if p == nil {
				return nil, errors.New("未知的云端归档目标")
			}
			if !p.Ready() {
				return nil, errors.New("所选云端归档目标尚未就绪，请先在账号中心完成配置")
			}
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("尚未勾选任何云端归档目标，请先在账号中心选择")
	}

	type plannedJob struct {
		providerID string
		provider   CloudProvider
		localPath  string
		size       int64
		isDir      bool
	}
	planned := make([]plannedJob, 0, len(targets))
	var firstErr error
	for _, id := range targets {
		p := c.providers[id]
		chosen := filePath
		if p.SupportsDir() && dirPath != "" {
			chosen = dirPath
		} else if chosen == "" && dirPath != "" {
			chosen = dirPath
		}
		size, isDir, err := measureUploadPath(chosen, p.SupportsDir())
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		planned = append(planned, plannedJob{
			providerID: id,
			provider:   p,
			localPath:  chosen,
			size:       size,
			isDir:      isDir,
		})
	}
	if len(planned) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("没有可上传的本地文件")
	}

	trashPath := filePath
	if dirPath != "" {
		trashPath = dirPath
	} else if len(planned) > 0 {
		trashPath = planned[0].localPath
	}
	var group *cloudCleanupGroup
	if !keepLocal {
		gid := fmt.Sprintf("g-%d-%d", time.Now().UnixNano(), c.groupSeq.Add(1))
		group = &cloudCleanupGroup{
			id:        gid,
			keepLocal: false,
			trashPath: trashPath,
			jobs:      make(map[int64]string, len(planned)),
		}
	}

	jobs := make([]*CloudJob, 0, len(planned))
	jobIDs := make([]int64, 0, len(planned))

	c.mu.Lock()
	if c.shuttingDn {
		c.mu.Unlock()
		return nil, errors.New("引擎正在关闭")
	}
	if group != nil {
		c.groups[group.id] = group
	}
	for _, item := range planned {
		id := c.seq.Add(1)
		job := &CloudJob{
			ID:        id,
			Provider:  item.providerID,
			Target:    item.provider.TargetLabel(folder),
			Title:     firstNonEmpty(strings.TrimSpace(title), filepath.Base(item.localPath)),
			Path:      item.localPath,
			Folder:    append([]string{}, folder...),
			IsDir:     item.isDir,
			Status:    "queued",
			Size:      item.size,
			keepLocal: keepLocal,
			group:     group,
		}
		if group != nil {
			group.jobs[id] = "pending"
		}
		c.jobs[id] = job
		c.wg.Add(1)
		jobs = append(jobs, job)
		jobIDs = append(jobIDs, id)
	}
	c.saveJobsLocked()
	c.mu.Unlock()

	c.emitJobs()
	for i, job := range jobs {
		go c.runJob(job, planned[i].provider)
	}
	return jobIDs, nil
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
		if j.group != nil {
			j.group.jobs[j.ID] = "canceled"
		}
		c.saveJobsLocked()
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
	if p == nil || !p.Ready() {
		j.Status = "failed"
		j.Error = "所选云端归档目标尚未就绪，请先在账号中心完成配置"
		c.saveJobsLocked()
		c.mu.Unlock()
		c.emitJobs()
		return
	}
	if size, isDir, err := measureUploadPath(j.Path, p.SupportsDir()); err != nil {
		j.Status = "failed"
		j.Error = err.Error()
		c.saveJobsLocked()
		c.mu.Unlock()
		c.emitJobs()
		return
	} else {
		j.Size = size
		j.IsDir = isDir
	}
	j.Status = "queued"
	j.Error = ""
	j.Progress = 0
	j.Done = 0
	j.Speed = 0
	j.Target = p.TargetLabel(j.Folder)
	if j.group != nil {
		j.group.jobs[j.ID] = "pending"
	}
	c.wg.Add(1)
	c.saveJobsLocked()
	c.mu.Unlock()

	c.emitJobs()
	go c.runJob(j, p)
}

// Shutdown cancels all in-flight upload goroutines cleanly while preserving
// interrupted jobs on disk as "queued" so they resume automatically on restart.
func (c *CloudSyncService) Shutdown() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.shuttingDn = true
	c.saveJobsLocked()
	cancels := make([]context.CancelFunc, 0, len(c.jobs))
	for _, j := range c.jobs {
		if j.cancel != nil && (j.Status == "queued" || j.Status == "running") {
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
	c.mu.Lock()
	c.saveJobsLocked()
	c.mu.Unlock()
}

func (c *CloudSyncService) runJob(j *CloudJob, p CloudProvider) {
	defer c.wg.Done()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c.mu.Lock()
	if c.shuttingDn {
		j.Speed = 0
		j.Status = "queued"
		c.mu.Unlock()
		return
	}
	if j.Status == "canceled" {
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
		j.Speed = 0
		if c.shuttingDn {
			j.Status = "queued"
			c.mu.Unlock()
			return
		}
		j.Status = "canceled"
		c.saveJobsLocked()
		c.mu.Unlock()
		c.emitJobs()
		return
	}

	c.mu.Lock()
	if c.shuttingDn {
		j.Speed = 0
		j.Status = "queued"
		c.mu.Unlock()
		return
	}
	if j.Status == "canceled" || ctx.Err() != nil {
		j.Status = "canceled"
		c.saveJobsLocked()
		c.mu.Unlock()
		c.emitJobs()
		return
	}
	j.Status = "running"
	j.lastEmitAt = time.Now()
	c.saveJobsLocked()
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
		j.Speed = 0
		if c.shuttingDn && (errors.Is(err, context.Canceled) || ctx.Err() != nil) {
			j.Status = "queued"
			j.Progress = 0
			j.Done = 0
			if j.group != nil {
				j.group.jobs[j.ID] = "pending"
			}
			c.mu.Unlock()
			return
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil || j.Status == "canceled" {
			j.Status = "canceled"
			j.Error = ""
			if j.group != nil {
				j.group.jobs[j.ID] = "canceled"
			}
		} else {
			j.Status = "failed"
			j.Error = Redact(err.Error())
			if j.group != nil {
				j.group.jobs[j.ID] = "failed"
			}
		}
		c.saveJobsLocked()
		c.mu.Unlock()
		c.emitJobs()
		return
	}

	// Decide safely whether local files can now be trashed before marking job done.
	// For multi-target uploads, trash ONLY when EVERY target in the batch has succeeded.
	var toTrash string
	var archivePaths []string
	var archiveRec CloudArchiveRecord
	var hist *History
	c.mu.Lock()
	hist = c.hist
	archivePaths = append(archivePaths, j.Path)
	if j.group != nil && j.group.trashPath != "" && j.group.trashPath != j.Path {
		archivePaths = append(archivePaths, j.group.trashPath)
	}
	archiveRec = CloudArchiveRecord{
		Provider:   j.Provider,
		Target:     j.Target,
		RemotePath: res.RemotePath,
		Link:       res.Link,
		ArchivedAt: time.Now().Unix(),
	}
	if ctx.Err() == nil && !j.keepLocal {
		if j.group != nil {
			j.group.jobs[j.ID] = "done"
			if !j.group.trashed {
				allDone := true
				for _, st := range j.group.jobs {
					if st != "done" {
						allDone = false
						break
					}
				}
				if allDone && c.safeToTrashLocal(j.group.trashPath) {
					j.group.trashed = true
					toTrash = j.group.trashPath
				}
			}
		} else if c.safeToTrashLocal(j.Path) {
			toTrash = j.Path
		}
	}
	c.mu.Unlock()

	if hist != nil {
		_, _ = hist.RecordCloudArchive(archivePaths, archiveRec)
	}

	cleanedLocal := false
	if toTrash != "" && TrashFile(toTrash) == nil {
		cleanedLocal = true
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
	c.saveJobsLocked()
	c.mu.Unlock()
	c.emitJobs()

	if c.emit != nil {
		c.emit("historyChanged", map[string]any{
			"reason":       "cloudArchived",
			"path":         firstNonEmpty(toTrash, j.Path),
			"cleanedLocal": cleanedLocal,
		})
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
