package quark

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"pandl/internal/account"
	"pandl/internal/share"
)

func TestQuarkUploaderMultipartRapidAndPackageDir(t *testing.T) {
	var (
		rapidUpload bool
		quotaTight  bool
		putCalls    atomic.Int32
		commitCalls atomic.Int32
		finishCalls atomic.Int32
		createdDirs []string
		dirCounter  atomic.Int32
	)

	ossSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS mock:") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut {
			_, _ = io.ReadAll(r.Body)
			n := putCalls.Add(1)
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, n))
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), "<CompleteMultipartUpload>") || r.Header.Get("Content-MD5") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			commitCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"status":200}`)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer ossSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/member"):
			total := int64(10 << 30)
			used := int64(1 << 30)
			if quotaTight {
				used = total - 5
			}
			fmt.Fprintf(w, `{"code":0,"data":{"total_capacity":%d,"use_capacity":%d}}`, total, used)
		case strings.HasSuffix(r.URL.Path, "/file/sort"):
			fmt.Fprint(w, `{"code":0,"data":{"list":[]},"metadata":{"_total":0}}`)
		case strings.HasSuffix(r.URL.Path, "/file"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdDirs = append(createdDirs, fmt.Sprint(body["file_name"]))
			fid := fmt.Sprintf("dir_%d", dirCounter.Add(1))
			fmt.Fprintf(w, `{"code":0,"data":{"fid":"%s"}}`, fid)
		case strings.HasSuffix(r.URL.Path, "/file/upload/pre"):
			fmt.Fprint(w, `{"code":0,"data":{"task_id":"task-1","finish":false,"upload_id":"up-1","obj_key":"obj/demo.bin","upload_url":"https://oss.example.com","bucket":"qbucket","auth_info":"auth-info-1","callback":{"callbackUrl":"https://cb.example.com","callbackBody":"ok"}},"metadata":{"part_size":1024}}`)
		case strings.HasSuffix(r.URL.Path, "/file/update/hash"):
			if rapidUpload {
				fmt.Fprint(w, `{"code":0,"data":{"finish":true}}`)
			} else {
				fmt.Fprint(w, `{"code":0,"data":{"finish":false}}`)
			}
		case strings.HasSuffix(r.URL.Path, "/file/upload/auth"):
			fmt.Fprint(w, `{"code":0,"data":{"auth_key":"OSS mock:sig"}}`)
		case strings.HasSuffix(r.URL.Path, "/file/upload/finish"):
			finishCalls.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"finish":true}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	prevAPI, prevOSS := apiBase, ossHostOverride
	apiBase = apiSrv.URL
	ossHostOverride = ossSrv.URL
	t.Cleanup(func() {
		apiBase = prevAPI
		ossHostOverride = prevOSS
	})

	store, err := account.Open(filepath.Join(t.TempDir(), "accounts.dat"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(account.Account{
		Provider: share.Quark,
		UID:      "u100",
		Nickname: "TestQuark",
		Cookies:  map[string]string{"__pus": "secret", "__puus": "p1"},
	}); err != nil {
		t.Fatal(err)
	}
	up := NewUploader(apiSrv.Client(), store)
	if !up.Connected() {
		t.Fatal("expected quark uploader connected")
	}

	// 1. Multi-part single file upload (2.5 KB with 1 KB parts -> 3 PUTs + 1 commit + 1 finish)
	tmpDir := t.TempDir()
	singleFile := filepath.Join(tmpDir, "clip.mp4")
	if err := os.WriteFile(singleFile, bytes.Repeat([]byte("A"), 2500), 0o644); err != nil {
		t.Fatal(err)
	}
	var lastDone int64
	remotePath, err := up.UploadPath(context.Background(), singleFile, []string{"Sift", "YouTube"}, 0, func(p UploadProgress) {
		lastDone = p.Done
	})
	if err != nil {
		t.Fatalf("multipart upload failed: %v", err)
	}
	if remotePath != "/Sift/YouTube/clip.mp4" || lastDone != 2500 {
		t.Fatalf("remotePath=%q lastDone=%d", remotePath, lastDone)
	}
	if putCalls.Load() != 3 || commitCalls.Load() != 1 || finishCalls.Load() != 1 {
		t.Fatalf("expected 3 PUT / 1 commit / 1 finish, got %d / %d / %d", putCalls.Load(), commitCalls.Load(), finishCalls.Load())
	}

	// 2. Rapid upload (秒传) must perform 0 additional OSS PUTs
	rapidUpload = true
	beforePut := putCalls.Load()
	if _, err := up.UploadPath(context.Background(), singleFile, []string{"Sift", "YouTube"}, 0, nil); err != nil {
		t.Fatalf("rapid upload failed: %v", err)
	}
	if putCalls.Load() != beforePut {
		t.Fatalf("rapid upload should not upload parts to OSS")
	}

	// 3. Full PackageDir recursive upload (video + subtitle + assets/photo.jpg)
	pkgDir := filepath.Join(tmpDir, "[小红书-图文] 测试包")
	if err := os.MkdirAll(filepath.Join(pkgDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "post.md"), []byte("# title"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "assets", "01.jpg"), []byte("jpegdata"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "temp.part"), []byte("skip-me"), 0o644)
	dirRemote, err := up.UploadPath(context.Background(), pkgDir, []string{"Sift", "小红书"}, 0, nil)
	if err != nil {
		t.Fatalf("package dir upload failed: %v", err)
	}
	if dirRemote != "/Sift/小红书/[小红书-图文] 测试包" {
		t.Fatalf("unexpected dir remote path: %q", dirRemote)
	}

	// 4. Quota-full check rejects cleanly before uploading
	quotaTight = true
	if _, err := up.UploadPath(context.Background(), singleFile, []string{"Sift"}, 0, nil); err == nil || !strings.Contains(err.Error(), "空间不足") {
		t.Fatalf("expected quota insufficient error, got %v", err)
	}
}
