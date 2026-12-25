package quark

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"pandl/internal/account"
	"pandl/internal/engine"
	"pandl/internal/share"
)

const (
	ossUserAgent     = "aliyun-sdk-js/6.6.1 Chrome 98.0.4758.102 on Windows 10 64-bit"
	defaultPartSize  = 10 << 20 // 10 MiB fallback when Quark omits metadata.part_size
	maxUploadFolders = 16
)

// ossHostOverride allows unit tests to redirect OSS PUT/POST traffic to an httptest server.
var ossHostOverride string

// UploadProgress reports cumulative bytes uploaded and instantaneous transfer rate.
type UploadProgress struct {
	Done  int64
	Size  int64
	Speed float64
}

// AccountSummary describes the current Quark account state for Cloud Sync UI.
type AccountSummary struct {
	LoggedIn  bool   `json:"loggedIn"`
	Nickname  string `json:"nickname,omitempty"`
	UID       string `json:"uid,omitempty"`
	VIP       string `json:"vip,omitempty"`
	FreeBytes int64  `json:"freeBytes,omitempty"`
}

// Uploader uploads local files or entire package directories to the user's Quark Drive,
// reusing the existing QR-login session in account.Store.
type Uploader struct {
	client   *http.Client
	accounts *account.Store

	mu       sync.Mutex
	dirCache map[string]string // uid + "\x00" + parentFID + "\x00" + name -> fid
}

// NewUploader constructs a Quark Cloud Drive uploader backed by accounts.
func NewUploader(client *http.Client, accounts *account.Store) *Uploader {
	return &Uploader{
		client:   client,
		accounts: accounts,
		dirCache: map[string]string{},
	}
}

// Connected reports whether a Quark account with cookies is currently signed in.
func (u *Uploader) Connected() bool {
	if u == nil || u.accounts == nil {
		return false
	}
	acc, ok := u.accounts.Get(share.Quark)
	return ok && len(acc.Cookies) > 0
}

// Summary returns cached Quark account info for status panels without hitting the network.
func (u *Uploader) Summary() AccountSummary {
	if u == nil || u.accounts == nil {
		return AccountSummary{}
	}
	acc, ok := u.accounts.Get(share.Quark)
	if !ok || len(acc.Cookies) == 0 {
		return AccountSummary{}
	}
	return AccountSummary{
		LoggedIn: true,
		Nickname: acc.Nickname,
		UID:      acc.UID,
		VIP:      acc.VIP,
	}
}

func (u *Uploader) activeCookie(ctx context.Context) (cookie, uid string, freeBytes int64, err error) {
	if u == nil || u.accounts == nil {
		return "", "", 0, errors.New("夸克网盘未初始化")
	}
	acc, ok := u.accounts.Get(share.Quark)
	if !ok || len(acc.Cookies) == 0 {
		return "", "", 0, errors.New("请先在「账号中心 → 网盘」扫码登录夸克网盘")
	}
	merged, m, ferr := freshCookies(ctx, u.client, acc.Cookies)
	if ferr == nil {
		if !sameCookies(merged, acc.Cookies) {
			acc.Cookies = merged
			_ = u.accounts.Put(acc)
		}
		if m.TotalCapacity > 0 {
			freeBytes = m.TotalCapacity - m.UseCapacity
			if freeBytes < 0 {
				freeBytes = 0
			}
		}
	}
	return cookieString(acc.Cookies), acc.UID, freeBytes, nil
}

func (u *Uploader) listDir(ctx context.Context, cookie, pdir string) ([]driveItem, error) {
	var out []driveItem
	for page := 1; page < 100; page++ {
		var lr apiResp
		endpoint := fmt.Sprintf("%s/file/sort?%s&pdir_fid=%s&_page=%d&_size=100&_fetch_total=1&_fetch_sub_dirs=0&_sort=file_type:asc,updated_at:desc",
			apiBase, common, url.QueryEscape(pdir), page)
		if err := doJSON(ctx, u.client, http.MethodGet, endpoint, nil, cookie, "", &lr); err != nil {
			return nil, err
		}
		if err := apiErr(&lr, "读取目录"); err != nil {
			return nil, err
		}
		var d struct {
			List []driveItem `json:"list"`
		}
		if err := json.Unmarshal(lr.Data, &d); err != nil {
			return nil, errors.New("夸克目录列表无法识别")
		}
		out = append(out, d.List...)
		if len(d.List) < 100 || (lr.Meta.Total > 0 && len(out) >= lr.Meta.Total) {
			break
		}
	}
	return out, nil
}

func (u *Uploader) ensureChildDir(ctx context.Context, cookie, uid, parentFID, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return parentFID, nil
	}
	cacheKey := uid + "\x00" + parentFID + "\x00" + name
	u.mu.Lock()
	if fid, ok := u.dirCache[cacheKey]; ok && fid != "" {
		u.mu.Unlock()
		return fid, nil
	}
	u.mu.Unlock()

	items, err := u.listDir(ctx, cookie, parentFID)
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if it.Dir && it.Name == name {
			u.mu.Lock()
			u.dirCache[cacheKey] = it.FID
			u.mu.Unlock()
			return it.FID, nil
		}
	}

	var cr apiResp
	if err := doJSON(ctx, u.client, http.MethodPost, apiBase+"/file?"+common, map[string]any{
		"pdir_fid":      parentFID,
		"file_name":     name,
		"dir_path":      "",
		"dir_init_lock": false,
	}, cookie, "", &cr); err != nil {
		return "", err
	}
	if err := apiErr(&cr, "创建目录"); err != nil {
		return "", err
	}
	var d struct {
		FID string `json:"fid"`
	}
	if err := json.Unmarshal(cr.Data, &d); err != nil || d.FID == "" {
		return "", fmt.Errorf("夸克创建目录「%s」失败", name)
	}
	u.mu.Lock()
	u.dirCache[cacheKey] = d.FID
	u.mu.Unlock()
	return d.FID, nil
}

func (u *Uploader) ensureFolderPath(ctx context.Context, cookie, uid string, segments []string) (string, error) {
	cur := "0"
	depth := 0
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if depth >= maxUploadFolders {
			break
		}
		next, err := u.ensureChildDir(ctx, cookie, uid, cur, seg)
		if err != nil {
			return "", err
		}
		cur = next
		depth++
	}
	return cur, nil
}

// UploadPath uploads either a single regular file or an entire package directory recursively to Quark Drive.
// Returns the logical remote path (e.g. "/Sift/B站/video.mp4" or folder path).
func (u *Uploader) UploadPath(
	ctx context.Context,
	localPath string,
	folder []string,
	speedLimitKBPS int,
	onProgress func(UploadProgress),
) (string, error) {
	remotePath, _, _, err := u.UploadPathWithMeta(ctx, localPath, folder, speedLimitKBPS, onProgress)
	return remotePath, err
}

// UploadPathWithMeta uploads a file or directory to Quark Drive and additionally returns
// the destination folder FID (for direct Quark Web deep-linking) and account label.
func (u *Uploader) UploadPathWithMeta(
	ctx context.Context,
	localPath string,
	folder []string,
	speedLimitKBPS int,
	onProgress func(UploadProgress),
) (remotePath, targetFID, accountLabel string, err error) {
	st, err := os.Stat(localPath)
	if err != nil {
		return "", "", "", errors.New("找不到要上传的本地文件或目录")
	}
	cookie, uid, freeBytes, err := u.activeCookie(ctx)
	if err != nil {
		return "", "", "", err
	}
	if sum := u.Summary(); sum.Nickname != "" {
		accountLabel = sum.Nickname
	} else {
		accountLabel = uid
	}

	type uploadEntry struct {
		localPath string
		relDirs   []string
		name      string
		size      int64
	}
	var entries []uploadEntry
	var totalBytes int64
	isDir := st.IsDir()
	cleanFolder := make([]string, 0, len(folder)+1)
	for _, seg := range folder {
		seg = strings.TrimSpace(seg)
		if seg != "" && seg != "." && seg != ".." {
			cleanFolder = append(cleanFolder, seg)
		}
	}

	if !isDir {
		if !st.Mode().IsRegular() {
			return "", "", "", errors.New("仅支持上传常规文件或目录")
		}
		entries = append(entries, uploadEntry{
			localPath: localPath,
			name:      filepath.Base(localPath),
			size:      st.Size(),
		})
		totalBytes = st.Size()
	} else {
		rootName := filepath.Base(localPath)
		cleanFolder = append(cleanFolder, rootName)
		walkErr := filepath.WalkDir(localPath, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if d.IsDir() {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || !info.Mode().IsRegular() {
				return nil
			}
			// Skip transient partial files
			low := strings.ToLower(info.Name())
			if strings.HasSuffix(low, ".part") || strings.HasSuffix(low, ".ytdl") || strings.HasSuffix(low, ".state.json") {
				return nil
			}
			rel, rerr := filepath.Rel(localPath, p)
			if rerr != nil {
				return rerr
			}
			relDir := filepath.Dir(rel)
			var sub []string
			if relDir != "." && relDir != "" {
				for _, part := range strings.Split(filepath.ToSlash(relDir), "/") {
					if part != "" && part != "." && part != ".." {
						sub = append(sub, part)
					}
				}
			}
			entries = append(entries, uploadEntry{
				localPath: p,
				relDirs:   sub,
				name:      info.Name(),
				size:      info.Size(),
			})
			totalBytes += info.Size()
			return nil
		})
		if walkErr != nil {
			return "", "", "", walkErr
		}
		if len(entries) == 0 {
			return "", "", "", errors.New("目标文件夹中没有可上传的文件")
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].localPath < entries[j].localPath })
	}

	if freeBytes > 0 && totalBytes > freeBytes {
		return "", "", "", fmt.Errorf("夸克网盘剩余空间不足：需要 %s，剩余 %s", human(totalBytes), human(freeBytes))
	}

	var limiter *engine.RateLimiter
	if speedLimitKBPS > 0 {
		limiter = engine.NewRateLimiter(int64(speedLimitKBPS) * 1024)
	}

	baseFID, err := u.ensureFolderPath(ctx, cookie, uid, cleanFolder)
	if err != nil {
		return "", "", "", err
	}

	var completedBefore int64
	started := time.Now()
	report := func(curFileDone int64) {
		if onProgress == nil {
			return
		}
		done := completedBefore + curFileDone
		if done > totalBytes {
			done = totalBytes
		}
		elapsed := time.Since(started).Seconds()
		speed := 0.0
		if elapsed > 0.05 && done > 0 {
			speed = float64(done) / elapsed
		}
		onProgress(UploadProgress{Done: done, Size: totalBytes, Speed: speed})
	}

	for _, entry := range entries {
		if ctx.Err() != nil {
			return "", "", "", ctx.Err()
		}
		subTargetFID := baseFID
		if len(entry.relDirs) > 0 {
			subFID, serr := u.ensureFolderPath(ctx, cookie, uid, append(append([]string{}, cleanFolder...), entry.relDirs...))
			if serr != nil {
				return "", "", "", serr
			}
			subTargetFID = subFID
		}
		if err := u.uploadSingleFile(ctx, cookie, subTargetFID, entry.localPath, entry.name, entry.size, limiter, report); err != nil {
			return "", "", "", err
		}
		completedBefore += entry.size
		report(0)
	}

	remotePath = "/" + strings.Join(cleanFolder, "/")
	if !isDir {
		remotePath = strings.TrimRight(remotePath, "/") + "/" + entries[0].name
	}
	return remotePath, baseFID, accountLabel, nil
}

func fileHashes(ctx context.Context, localPath string) (md5Hex, sha1Hex string, err error) {
	f, err := os.Open(localPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	hMD5 := md5.New()
	hSHA1 := sha1.New()
	buf := make([]byte, 256<<10)
	for {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			_, _ = hMD5.Write(buf[:n])
			_, _ = hSHA1.Write(buf[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", "", rerr
		}
	}
	return hex.EncodeToString(hMD5.Sum(nil)), hex.EncodeToString(hSHA1.Sum(nil)), nil
}

type uploadPreResp struct {
	Status  int    `json:"status"`
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		TaskID    string          `json:"task_id"`
		Finish    bool            `json:"finish"`
		UploadID  string          `json:"upload_id"`
		ObjKey    string          `json:"obj_key"`
		UploadURL string          `json:"upload_url"`
		FID       string          `json:"fid"`
		Bucket    string          `json:"bucket"`
		Callback  json.RawMessage `json:"callback"`
		AuthInfo  string          `json:"auth_info"`
	} `json:"data"`
	Metadata struct {
		PartSize int64 `json:"part_size"`
	} `json:"metadata"`
}

func ossEndpointURL(uploadURL, bucket, objKey string) (string, error) {
	if ossHostOverride != "" {
		return strings.TrimRight(ossHostOverride, "/") + "/" + strings.TrimLeft(objKey, "/"), nil
	}
	raw := strings.TrimSpace(uploadURL)
	if raw == "" {
		return "", errors.New("夸克未返回上传节点地址")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", errors.New("夸克上传节点地址无效")
	}
	host := parsed.Host
	if bucket != "" && !strings.HasPrefix(host, bucket+".") {
		host = bucket + "." + host
	}
	return parsed.Scheme + "://" + host + "/" + strings.TrimLeft(objKey, "/"), nil
}

func (u *Uploader) uploadSingleFile(
	ctx context.Context,
	cookie, pdirFID, localPath, fileName string,
	size int64,
	limiter *engine.RateLimiter,
	onFileProgress func(done int64),
) error {
	md5Hex, sha1Hex, err := fileHashes(ctx, localPath)
	if err != nil {
		return err
	}
	mimeType := mime.TypeByExtension(filepath.Ext(fileName))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	// Strip charset parameters for clean OSS canonical signing
	if idx := strings.Index(mimeType, ";"); idx > 0 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}
	nowMS := time.Now().UnixMilli()

	// 1. Pre-create upload task
	preBody := map[string]any{
		"ccp_hash_update": true,
		"dir_name":        "",
		"file_name":       fileName,
		"format_type":     mimeType,
		"l_created_at":    nowMS,
		"l_updated_at":    nowMS,
		"pdir_fid":        pdirFID,
		"size":            size,
	}
	preBytes, _ := json.Marshal(preBody)
	preReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiBase+"/file/upload/pre?"+common, bytes.NewReader(preBytes))
	if err != nil {
		return err
	}
	preReq.Header.Set("User-Agent", ua)
	preReq.Header.Set("Referer", panBase+"/")
	preReq.Header.Set("Origin", panBase)
	preReq.Header.Set("Content-Type", "application/json")
	preReq.Header.Set("Cookie", cookie)
	preHTTPResp, err := u.client.Do(preReq)
	if err != nil {
		return err
	}
	preRaw, err := io.ReadAll(io.LimitReader(preHTTPResp.Body, 4<<20))
	_ = preHTTPResp.Body.Close()
	if err != nil {
		return err
	}
	var pre uploadPreResp
	if err := json.Unmarshal(preRaw, &pre); err != nil {
		return fmt.Errorf("夸克上传初始化响应异常（HTTP %d）", preHTTPResp.StatusCode)
	}
	if pre.Code != 0 {
		return apiErr(&apiResp{Status: pre.Status, Code: pre.Code, Message: pre.Message}, "初始化上传")
	}
	if pre.Data.Finish {
		onFileProgress(size)
		return nil
	}
	taskID := pre.Data.TaskID
	if taskID == "" {
		return errors.New("夸克未返回上传任务 ID")
	}

	// 2. Rapid-upload hash check (秒传)
	var hashResp apiResp
	if err := doJSON(ctx, u.client, http.MethodPost, apiBase+"/file/update/hash?"+common, map[string]any{
		"md5":     md5Hex,
		"sha1":    sha1Hex,
		"task_id": taskID,
	}, cookie, "", &hashResp); err != nil {
		return err
	}
	if err := apiErr(&hashResp, "校验文件哈希"); err != nil {
		return err
	}
	var hashData struct {
		Finish bool `json:"finish"`
	}
	_ = json.Unmarshal(hashResp.Data, &hashData)
	if hashData.Finish {
		onFileProgress(size)
		return nil
	}

	// 3. Aliyun OSS Multipart Upload
	partSize := pre.Metadata.PartSize
	if partSize <= 0 {
		partSize = defaultPartSize
	}
	ossBaseURL, err := ossEndpointURL(pre.Data.UploadURL, pre.Data.Bucket, pre.Data.ObjKey)
	if err != nil {
		return err
	}

	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	type completedPart struct {
		XMLName    xml.Name `xml:"Part"`
		PartNumber int      `xml:"PartNumber"`
		ETag       string   `xml:"ETag"`
	}
	var parts []completedPart
	var uploaded int64
	partNum := 1
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		remain := size - uploaded
		if size > 0 && remain <= 0 {
			break
		}
		chunkLen := partSize
		if size == 0 {
			chunkLen = 0
		} else if remain < chunkLen {
			chunkLen = remain
		}
		buf := make([]byte, chunkLen)
		if chunkLen > 0 {
			if _, err := io.ReadFull(f, buf); err != nil {
				return err
			}
		}

		gmtDate := time.Now().UTC().Format(http.TimeFormat)
		authMeta := fmt.Sprintf("PUT\n\n%s\n%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?partNumber=%d&uploadId=%s",
			mimeType, gmtDate, gmtDate, ossUserAgent, pre.Data.Bucket, pre.Data.ObjKey, partNum, pre.Data.UploadID)
		authKey, err := u.uploadAuth(ctx, cookie, taskID, pre.Data.AuthInfo, authMeta)
		if err != nil {
			return err
		}

		partURL := fmt.Sprintf("%s?partNumber=%d&uploadId=%s", ossBaseURL, partNum, url.QueryEscape(pre.Data.UploadID))
		var bodyReader io.Reader = &progressReader{
			ctx:     ctx,
			r:       bytes.NewReader(buf),
			limiter: limiter,
			onRead: func(n int) {
				onFileProgress(uploaded + int64(n))
			},
		}
		putReq, err := http.NewRequestWithContext(ctx, http.MethodPut, partURL, bodyReader)
		if err != nil {
			return err
		}
		putReq.ContentLength = int64(len(buf))
		putReq.Header.Set("Authorization", authKey)
		putReq.Header.Set("Content-Type", mimeType)
		putReq.Header.Set("Date", gmtDate)
		putReq.Header.Set("x-oss-date", gmtDate)
		putReq.Header.Set("x-oss-user-agent", ossUserAgent)
		putReq.Header.Set("User-Agent", ua)
		putResp, err := u.client.Do(putReq)
		if err != nil {
			return err
		}
		putBody, _ := io.ReadAll(io.LimitReader(putResp.Body, 1<<20))
		_ = putResp.Body.Close()
		if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
			return fmt.Errorf("夸克上传分片 %d 失败（HTTP %d：%s）", partNum, putResp.StatusCode, strings.TrimSpace(string(putBody)))
		}
		etag := strings.TrimSpace(putResp.Header.Get("ETag"))
		if etag == "" {
			return fmt.Errorf("夸克分片 %d 未返回 ETag", partNum)
		}
		parts = append(parts, completedPart{PartNumber: partNum, ETag: etag})
		uploaded += int64(len(buf))
		onFileProgress(uploaded)
		partNum++
		if size == 0 {
			break
		}
	}

	// 4. Commit OSS Multipart Upload with Quark callback
	type completeMultipart struct {
		XMLName xml.Name        `xml:"CompleteMultipartUpload"`
		Parts   []completedPart `xml:"Part"`
	}
	xmlBody, err := xml.Marshal(completeMultipart{Parts: parts})
	if err != nil {
		return err
	}
	xmlPayload := append([]byte(xml.Header), xmlBody...)
	xmlMD5Sum := md5.Sum(xmlPayload)
	xmlContentMD5 := base64.StdEncoding.EncodeToString(xmlMD5Sum[:])

	callbackB64 := ""
	if len(pre.Data.Callback) > 0 && string(pre.Data.Callback) != "null" {
		callbackB64 = base64.StdEncoding.EncodeToString(pre.Data.Callback)
	}
	gmtDate := time.Now().UTC().Format(http.TimeFormat)
	var ossHeaders []string
	if callbackB64 != "" {
		ossHeaders = append(ossHeaders, "x-oss-callback:"+callbackB64)
	}
	ossHeaders = append(ossHeaders, "x-oss-date:"+gmtDate, "x-oss-user-agent:"+ossUserAgent)
	sort.Strings(ossHeaders)

	commitAuthMeta := fmt.Sprintf("POST\n%s\napplication/xml\n%s\n%s\n/%s/%s?uploadId=%s",
		xmlContentMD5, gmtDate, strings.Join(ossHeaders, "\n"), pre.Data.Bucket, pre.Data.ObjKey, pre.Data.UploadID)
	commitAuthKey, err := u.uploadAuth(ctx, cookie, taskID, pre.Data.AuthInfo, commitAuthMeta)
	if err != nil {
		return err
	}

	commitURL := fmt.Sprintf("%s?uploadId=%s", ossBaseURL, url.QueryEscape(pre.Data.UploadID))
	commitReq, err := http.NewRequestWithContext(ctx, http.MethodPost, commitURL, bytes.NewReader(xmlPayload))
	if err != nil {
		return err
	}
	commitReq.Header.Set("Authorization", commitAuthKey)
	commitReq.Header.Set("Content-MD5", xmlContentMD5)
	commitReq.Header.Set("Content-Type", "application/xml")
	commitReq.Header.Set("Date", gmtDate)
	commitReq.Header.Set("x-oss-date", gmtDate)
	commitReq.Header.Set("x-oss-user-agent", ossUserAgent)
	if callbackB64 != "" {
		commitReq.Header.Set("x-oss-callback", callbackB64)
	}
	commitReq.Header.Set("User-Agent", ua)
	commitResp, err := u.client.Do(commitReq)
	if err != nil {
		return err
	}
	commitBody, _ := io.ReadAll(io.LimitReader(commitResp.Body, 1<<20))
	_ = commitResp.Body.Close()
	if commitResp.StatusCode < 200 || commitResp.StatusCode >= 300 {
		return fmt.Errorf("夸克合并上传分片失败（HTTP %d：%s）", commitResp.StatusCode, strings.TrimSpace(string(commitBody)))
	}

	// 5. Notify Quark Drive upload finish
	var fin apiResp
	if err := doJSON(ctx, u.client, http.MethodPost, apiBase+"/file/upload/finish?"+common, map[string]any{
		"obj_key": pre.Data.ObjKey,
		"task_id": taskID,
	}, cookie, "", &fin); err != nil {
		return err
	}
	if err := apiErr(&fin, "完成上传"); err != nil {
		return err
	}
	onFileProgress(size)
	return nil
}

func (u *Uploader) uploadAuth(ctx context.Context, cookie, taskID, authInfo, authMeta string) (string, error) {
	var ar apiResp
	if err := doJSON(ctx, u.client, http.MethodPost, apiBase+"/file/upload/auth?"+common, map[string]any{
		"auth_info": authInfo,
		"auth_meta": authMeta,
		"task_id":   taskID,
	}, cookie, "", &ar); err != nil {
		return "", err
	}
	if err := apiErr(&ar, "获取上传签名"); err != nil {
		return "", err
	}
	var d struct {
		AuthKey string `json:"auth_key"`
	}
	if err := json.Unmarshal(ar.Data, &d); err != nil || d.AuthKey == "" {
		return "", errors.New("夸克未返回上传签名")
	}
	return d.AuthKey, nil
}

type progressReader struct {
	ctx     context.Context
	r       io.Reader
	limiter *engine.RateLimiter
	readSo  int
	onRead  func(total int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	if p.ctx != nil && p.ctx.Err() != nil {
		return 0, p.ctx.Err()
	}
	n, err := p.r.Read(b)
	if n > 0 {
		if p.limiter != nil {
			if werr := p.limiter.WaitN(p.ctx, n); werr != nil {
				return n, werr
			}
		}
		p.readSo += n
		if p.onRead != nil {
			p.onRead(p.readSo)
		}
	}
	return n, err
}
