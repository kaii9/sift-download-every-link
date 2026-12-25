package sift

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var reValidRcloneRemote = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// RcloneRemoteInfo describes a remote configured in the user's rclone.conf.
type RcloneRemoteInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ValidateRcloneRemote ensures remote names cannot inject rclone flags or path traversal.
func ValidateRcloneRemote(name string) error {
	name = strings.TrimRight(strings.TrimSpace(name), ":")
	if !reValidRcloneRemote.MatchString(name) {
		return errors.New("无效的 rclone remote 名称（仅允许字母、数字、下划线、点、短横线，且不能以 - 开头）")
	}
	return nil
}

// RcloneProvider integrates an optional external rclone CLI binary as a CloudProvider.
type RcloneProvider struct {
	settings *SettingsStore

	mu          sync.Mutex
	cachedAt    time.Time
	cachedBin   string
	cachedCfg   string
	cachedVer   string
	cachedRems  []RcloneRemoteInfo
	cachedError string
}

func NewRcloneProvider(settings *SettingsStore) *RcloneProvider {
	return &RcloneProvider{settings: settings}
}

func (r *RcloneProvider) ID() string        { return "rclone" }
func (r *RcloneProvider) SupportsDir() bool { return true }

func (r *RcloneProvider) resolveBinary(s Settings) (string, error) {
	if custom := strings.TrimSpace(s.RcloneBin); custom != "" {
		if !filepath.IsAbs(custom) {
			return "", errors.New("自定义 rclone 路径必须为绝对路径")
		}
		if !isExecutableFile(custom) {
			return "", fmt.Errorf("自定义 rclone 路径不存在或不可执行：%s", custom)
		}
		return custom, nil
	}
	if p := FindBinary("rclone"); p != "" {
		return p, nil
	}
	return "", errors.New("未在本机检测到 rclone（可运行 brew install rclone 或从 rclone.org 安装）")
}

func (r *RcloneProvider) Ready() bool {
	if r == nil || r.settings == nil {
		return false
	}
	s := r.settings.Get()
	if s.RcloneRemote == "" || ValidateRcloneRemote(s.RcloneRemote) != nil {
		return false
	}
	_, err := r.resolveBinary(s)
	return err == nil
}

func (r *RcloneProvider) TargetLabel(folder []string) string {
	if r == nil || r.settings == nil {
		return "rclone"
	}
	s := r.settings.Get()
	remote := strings.TrimRight(strings.TrimSpace(s.RcloneRemote), ":")
	if remote == "" {
		return "rclone"
	}
	segs := SanitizeCloudFolderSegments(s.RcloneBasePath, folder)
	if len(segs) == 0 {
		return remote + ":"
	}
	return remote + ":" + strings.Join(segs, "/")
}

func (r *RcloneProvider) buildCmd(ctx context.Context, bin string, s Settings, args ...string) *exec.Cmd {
	fullArgs := make([]string, 0, len(args)+4)
	if cfg := strings.TrimSpace(s.RcloneConfig); cfg != "" {
		fullArgs = append(fullArgs, "--config", cfg)
	}
	// Never hang waiting for interactive password input on encrypted rclone.conf.
	fullArgs = append(fullArgs, "--ask-password=false")
	fullArgs = append(fullArgs, args...)
	cmd := HideCmd(exec.CommandContext(ctx, bin, fullArgs...))
	cmd.WaitDelay = 3 * time.Second
	effProxy := NormalizeGoProxyURL(firstNonEmpty(s.Proxy, SystemProxy()))
	cmd.Env = buildToolEnv("", effProxy)
	return cmd
}

func (r *RcloneProvider) probe(ctx context.Context, force bool) (bin, ver string, remotes []RcloneRemoteInfo, probeErr string) {
	if r == nil || r.settings == nil {
		return "", "", nil, "配置未初始化"
	}
	s := r.settings.Get()
	binPath, berr := r.resolveBinary(s)
	if berr != nil {
		return "", "", nil, berr.Error()
	}
	cfgPath := strings.TrimSpace(s.RcloneConfig)

	r.mu.Lock()
	if !force && r.cachedBin == binPath && r.cachedCfg == cfgPath && time.Since(r.cachedAt) < 15*time.Second {
		v := r.cachedVer
		rems := append([]RcloneRemoteInfo{}, r.cachedRems...)
		e := r.cachedError
		r.mu.Unlock()
		return binPath, v, rems, e
	}
	r.mu.Unlock()

	pctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	// 1. Version
	verCmd := HideCmd(exec.CommandContext(pctx, binPath, "version", "--check=false"))
	verCmd.WaitDelay = 2 * time.Second
	if out, err := verCmd.Output(); err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > 0 {
			ver = strings.TrimSpace(lines[0])
		}
	}

	// 2. Configured remotes (name + type only; never read rclone.conf directly)
	listCmd := r.buildCmd(pctx, binPath, s, "listremotes", "--long")
	var stdout, stderr bytes.Buffer
	listCmd.Stdout = &stdout
	listCmd.Stderr = &stderr
	if err := listCmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(msg), "password") || strings.Contains(strings.ToLower(msg), "encrypted") {
			probeErr = "检测到加密的 rclone.conf，请在宿主环境设置 RCLONE_CONFIG_PASS 后重试"
		} else if msg != "" {
			probeErr = Redact(firstLine(msg))
		} else {
			probeErr = Redact(err.Error())
		}
	} else {
		remotes = parseRcloneRemotesLong(stdout.String())
	}

	r.mu.Lock()
	r.cachedAt = time.Now()
	r.cachedBin = binPath
	r.cachedCfg = cfgPath
	r.cachedVer = ver
	r.cachedRems = append([]RcloneRemoteInfo{}, remotes...)
	r.cachedError = probeErr
	r.mu.Unlock()
	return binPath, ver, remotes, probeErr
}

func parseRcloneRemotesLong(raw string) []RcloneRemoteInfo {
	var out []RcloneRemoteInfo
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if ValidateRcloneRemote(name) != nil {
			continue
		}
		typ := strings.TrimSpace(line[colon+1:])
		out = append(out, RcloneRemoteInfo{Name: name, Type: typ})
	}
	return out
}

func (r *RcloneProvider) Refresh(ctx context.Context) map[string]any {
	r.probe(ctx, true)
	return r.Status(ctx)
}

func (r *RcloneProvider) Status(ctx context.Context) map[string]any {
	s := r.settings.Get()
	binPath, ver, remotes, probeErr := r.probe(ctx, false)
	if remotes == nil {
		remotes = []RcloneRemoteInfo{}
	}
	available := binPath != ""
	ready := available && s.RcloneRemote != "" && ValidateRcloneRemote(s.RcloneRemote) == nil && probeErr == ""
	return map[string]any{
		"available":  available,
		"binPath":    binPath,
		"customBin":  s.RcloneBin,
		"version":    ver,
		"configPath": s.RcloneConfig,
		"remote":     s.RcloneRemote,
		"basePath":   s.RcloneBasePath,
		"ready":      ready,
		"remotes":    remotes,
		"error":      probeErr,
	}
}

// TestConnection verifies reachability of the configured remote within 15 seconds.
func (r *RcloneProvider) TestConnection(ctx context.Context) (ok bool, message string, latencyMs int64) {
	started := time.Now()
	s := r.settings.Get()
	bin, err := r.resolveBinary(s)
	if err != nil {
		return false, err.Error(), time.Since(started).Milliseconds()
	}
	if err := ValidateRcloneRemote(s.RcloneRemote); err != nil {
		return false, err.Error(), time.Since(started).Milliseconds()
	}

	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	// Probe remote root first so a non-existent Sift subfolder still counts as reachable.
	target := s.RcloneRemote + ":"
	cmd := r.buildCmd(tctx, bin, s, "lsf", "--max-depth", "1", "--dirs-only", "--", target)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(strings.ToLower(msg), "password") || strings.Contains(strings.ToLower(msg), "encrypted") {
			return false, "rclone.conf 已加密，请在环境配置 RCLONE_CONFIG_PASS", time.Since(started).Milliseconds()
		}
		if msg != "" {
			return false, "连接失败：" + Redact(firstLine(msg)), time.Since(started).Milliseconds()
		}
		return false, "连接失败：" + Redact(err.Error()), time.Since(started).Milliseconds()
	}
	return true, fmt.Sprintf("连接成功（%s）", r.TargetLabel(nil)), time.Since(started).Milliseconds()
}

type rcloneLogLine struct {
	Level string `json:"level"`
	Msg   string `json:"msg"`
	Stats *struct {
		Bytes      int64   `json:"bytes"`
		TotalBytes int64   `json:"totalBytes"`
		Speed      float64 `json:"speed"`
	} `json:"stats"`
}

func (r *RcloneProvider) Upload(
	ctx context.Context,
	localPath string,
	folder []string,
	onProgress func(CloudProgress),
) (CloudUploadResult, error) {
	s := r.settings.Get()
	bin, err := r.resolveBinary(s)
	if err != nil {
		return CloudUploadResult{}, err
	}
	if err := ValidateRcloneRemote(s.RcloneRemote); err != nil {
		return CloudUploadResult{}, err
	}
	st, err := os.Stat(localPath)
	if err != nil {
		return CloudUploadResult{}, errors.New("找不到要上传的本地文件或目录")
	}

	segs := SanitizeCloudFolderSegments(s.RcloneBasePath, folder)
	baseName := cleanCloudSegment(filepath.Base(localPath))
	if baseName == "" {
		return CloudUploadResult{}, errors.New("本地文件名无效")
	}
	segs = append(segs, baseName)
	remoteTarget := s.RcloneRemote + ":" + strings.Join(segs, "/")

	subcmd := "copyto"
	expectedTotal := st.Size()
	if st.IsDir() {
		subcmd = "copy"
		if total, _, merr := measureUploadPath(localPath, true); merr == nil {
			expectedTotal = total
		}
	}

	args := []string{
		subcmd,
		"--use-json-log",
		"--stats", "1s",
		"--stats-log-level", "NOTICE",
		"--stats-one-line=false",
		"--stats-file-name-length", "0",
		"--retries", "3",
		"--low-level-retries", "5",
	}
	if s.SpeedLimitKBPS > 0 {
		args = append(args, "--bwlimit", fmt.Sprintf("%dk", s.SpeedLimitKBPS))
	}
	if st.IsDir() {
		// Skip transient incomplete artifacts inside package directories.
		args = append(args, "--exclude", "*.part", "--exclude", "*.ytdl", "--exclude", "*.state.json")
	}
	args = append(args, "--", localPath, remoteTarget)

	cmd := r.buildCmd(ctx, bin, s, args...)
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return CloudUploadResult{}, err
	}
	if err := cmd.Start(); err != nil {
		return CloudUploadResult{}, err
	}

	var errLines []string
	pushErr := func(line string) {
		line = Redact(strings.TrimSpace(line))
		if line == "" {
			return
		}
		if len(errLines) >= 5 {
			errLines = errLines[1:]
		}
		errLines = append(errLines, line)
	}

	scanner := bufio.NewScanner(stderrPipe)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var entry rcloneLogLine
		if json.Unmarshal([]byte(text), &entry) == nil && (entry.Stats != nil || entry.Level != "") {
			if entry.Stats != nil && onProgress != nil {
				total := expectedTotal
				if entry.Stats.TotalBytes > total {
					total = entry.Stats.TotalBytes
				}
				onProgress(CloudProgress{
					Done:  entry.Stats.Bytes,
					Size:  total,
					Speed: entry.Stats.Speed,
				})
			}
			if strings.EqualFold(entry.Level, "error") && entry.Msg != "" {
				pushErr(entry.Msg)
			}
		} else {
			pushErr(text)
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		if ctx.Err() != nil {
			return CloudUploadResult{}, ctx.Err()
		}
		if len(errLines) > 0 {
			return CloudUploadResult{}, fmt.Errorf("rclone 上传失败：%s", strings.Join(errLines, " | "))
		}
		return CloudUploadResult{}, fmt.Errorf("rclone 上传失败：%s", Redact(waitErr.Error()))
	}

	if onProgress != nil && expectedTotal > 0 {
		onProgress(CloudProgress{Done: expectedTotal, Size: expectedTotal, Speed: 0})
	}
	return CloudUploadResult{RemotePath: remoteTarget}, nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return strings.TrimSpace(s)
}
