package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pandl/internal/sift"
)

func TestRemoteCloudSecurityBoundaries(t *testing.T) {
	const token = "test-cloud-token-0123456789"
	srv, _, rs, dir := newTestRemoteEnv(t, token)
	dlDir := filepath.Join(dir, "downloads")
	outsideDir := filepath.Join(dir, "outside")
	_ = os.MkdirAll(dlDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)
	_, _ = srv.settings.Update(map[string]any{"download_dir": dlDir})

	rcloneProv := sift.NewRcloneProvider(srv.settings)
	gdriveSvc := sift.NewGDriveService(dir, srv.secrets, srv.settings, func(string, any) {})
	srv.gdrive = gdriveSvc
	srv.rclone = rcloneProv
	srv.cloud = sift.NewCloudSyncService(srv.settings, func(string, any) {}, gdriveSvc, rcloneProv)
	defer srv.cloud.Shutdown()

	handler := rs.routes()
	callRPC := func(method string, params map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"method": method, "params": params})
		req := httptest.NewRequest(http.MethodPost, "/api/rpc", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. Blocked host-only cloud configuration RPCs must return HTTP 403 remotely
	for _, blocked := range []string{"cloudConfigure", "cloudRcloneConfigure", "gdriveImportClient", "gdriveConnect", "gdriveDisconnect"} {
		w := callRPC(blocked, map[string]any{})
		if w.Code != http.StatusForbidden {
			t.Fatalf("remote %s: got HTTP %d, want 403", blocked, w.Code)
		}
	}

	// 2. settingsSave over remote HTTP must strip rclone_bin, rclone_config, cloud_provider, cloud_providers, rclone_remote, etc.
	w := callRPC("settingsSave", map[string]any{
		"settings": map[string]any{
			"rclone_bin":       "/bin/sh",
			"rclone_config":    "/etc/passwd",
			"cloud_provider":   "rclone",
			"cloud_providers":  []string{"rclone", "quark"},
			"rclone_remote":    "evil",
			"rclone_base_path": "evil",
			"quark_base_path":  "evil",
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("remote settingsSave HTTP %d", w.Code)
	}
	cur := srv.settings.Get()
	if cur.RcloneBin != "" || cur.RcloneConfig != "" || cur.CloudProvider != "gdrive" || len(cur.CloudProviders) != 1 || cur.CloudProviders[0] != "gdrive" || cur.RcloneRemote != "" {
		t.Fatalf("remote settingsSave leaked host cloud settings: %+v", cur)
	}

	// 3. isManagedOutputPath rejects outside files, symlink escapes, and DownloadDir root itself
	secretFile := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(secretFile, []byte("top-secret"), 0o600)
	if err := srv.isManagedOutputPath(secretFile); err == nil {
		t.Fatal("expected outside file rejected")
	}
	if err := srv.isManagedOutputPath(dlDir); err == nil {
		t.Fatal("expected DownloadDir root itself rejected")
	}
	symlinkEscape := filepath.Join(dlDir, "escape.txt")
	if err := os.Symlink(secretFile, symlinkEscape); err == nil {
		if err := srv.isManagedOutputPath(symlinkEscape); err == nil {
			t.Fatal("expected symlink escape outside DownloadDir rejected")
		}
	}
	validFile := filepath.Join(dlDir, "ok.mp4")
	_ = os.WriteFile(validFile, []byte("ok"), 0o644)
	if err := srv.isManagedOutputPath(validFile); err != nil {
		t.Fatalf("expected valid file inside DownloadDir allowed, got %v", err)
	}

	// 4. Remote cloudUpload attempting to upload /etc/passwd or outside file fails with clear error
	upResp := callRPC("cloudUpload", map[string]any{"path": secretFile, "title": "exfil"})
	if !strings.Contains(upResp.Body.String(), "只允许上传下载目录内") {
		t.Fatalf("expected outside cloudUpload rejected, got %s", upResp.Body.String())
	}

	// 5. Remote cloudStatus omits host binPath/customBin/configPath
	stResp := callRPC("cloudStatus", map[string]any{})
	if strings.Contains(stResp.Body.String(), `"binPath"`) ||
		strings.Contains(stResp.Body.String(), `"customBin"`) ||
		strings.Contains(stResp.Body.String(), `"configPath"`) {
		t.Fatalf("remote cloudStatus must not leak host paths: %s", stResp.Body.String())
	}
}
