package sift

import (
	"context"
	"errors"
	"net/url"
	"path"
	"strings"

	"pandl/internal/provider/quark"
)

// QuarkCloudProvider adapts pan/internal/provider/quark.Uploader to CloudProvider,
// allowing users to archive downloads directly into their QR-signed-in Quark Drive.
type QuarkCloudProvider struct {
	uploader *quark.Uploader
	settings *SettingsStore
}

func NewQuarkCloudProvider(uploader *quark.Uploader, settings *SettingsStore) *QuarkCloudProvider {
	return &QuarkCloudProvider{uploader: uploader, settings: settings}
}

func (q *QuarkCloudProvider) ID() string        { return "quark" }
func (q *QuarkCloudProvider) SupportsDir() bool { return true }

func (q *QuarkCloudProvider) Ready() bool {
	return q != nil && q.uploader != nil && q.uploader.Connected()
}

func (q *QuarkCloudProvider) TargetLabel(folder []string) string {
	base := "Sift"
	if q != nil && q.settings != nil {
		base = q.settings.Get().QuarkBasePath
	}
	segs := SanitizeCloudFolderSegments(base, folder)
	if len(segs) == 0 {
		return "夸克网盘"
	}
	return "夸克网盘 · /" + strings.Join(segs, "/")
}

func (q *QuarkCloudProvider) Status(_ context.Context) map[string]any {
	base := "Sift"
	if q != nil && q.settings != nil {
		base = q.settings.Get().QuarkBasePath
	}
	if q == nil || q.uploader == nil {
		return map[string]any{
			"available": false,
			"connected": false,
			"basePath":  base,
		}
	}
	sum := q.uploader.Summary()
	return map[string]any{
		"available": true,
		"connected": sum.LoggedIn,
		"nickname":  sum.Nickname,
		"uid":       sum.UID,
		"vip":       sum.VIP,
		"basePath":  base,
	}
}

func (q *QuarkCloudProvider) Upload(
	ctx context.Context,
	localPath string,
	folder []string,
	onProgress func(CloudProgress),
) (CloudUploadResult, error) {
	if q == nil || q.uploader == nil {
		return CloudUploadResult{}, errors.New("夸克网盘上传组件未初始化")
	}
	base := "Sift"
	limitKBPS := 0
	if q.settings != nil {
		s := q.settings.Get()
		base = s.QuarkBasePath
		limitKBPS = s.SpeedLimitKBPS
	}
	segs := SanitizeCloudFolderSegments(base, folder)
	remotePath, targetFID, accountLabel, err := q.uploader.UploadPathWithMeta(ctx, localPath, segs, limitKBPS, func(p quark.UploadProgress) {
		if onProgress != nil {
			onProgress(CloudProgress{Done: p.Done, Size: p.Size, Speed: p.Speed})
		}
	})
	if err != nil {
		return CloudUploadResult{}, err
	}
	prefix := "夸克网盘"
	if accountLabel != "" {
		prefix = "夸克网盘(" + accountLabel + ")"
	}
	link := "https://pan.quark.cn/list#/list/all"
	if targetFID != "" {
		dirName := path.Base(strings.TrimRight(remotePath, "/"))
		if !strings.HasSuffix(remotePath, "/") && path.Ext(dirName) != "" && len(segs) > 0 {
			dirName = segs[len(segs)-1]
		}
		if dirName != "" && dirName != "." && dirName != "/" {
			link = "https://pan.quark.cn/list#/list/all/" + url.PathEscape(targetFID+"-"+dirName)
		} else {
			link = "https://pan.quark.cn/list#/list/all/" + url.PathEscape(targetFID)
		}
	}
	return CloudUploadResult{
		RemotePath: prefix + ":" + remotePath,
		Link:       link,
	}, nil
}
