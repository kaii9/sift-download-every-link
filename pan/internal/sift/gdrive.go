package sift

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type gdriveClientFile struct {
	Installed *gdriveOAuthCred `json:"installed"`
	Web       *gdriveOAuthCred `json:"web"`
}

type gdriveOAuthCred struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

type gdriveToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresAt    int64  `json:"expires_at"`
	Email        string `json:"email"`
}

type GDriveJob struct {
	ID        int64    `json:"id"`
	Title     string   `json:"title"`
	Path      string   `json:"path"`
	Folder    []string `json:"folder"`
	Status    string   `json:"status"`
	Progress  float64  `json:"progress"`
	Done      int64    `json:"done"`
	Size      int64    `json:"size"`
	Error     string   `json:"error"`
	Link      string   `json:"link"`
	keepLocal bool
	cancel    context.CancelFunc
}

type GDriveService struct {
	dir      string
	secrets  *SecretStore
	settings *SettingsStore
	emit     func(event string, data any)
}

func NewGDriveService(dataDir string, secrets *SecretStore, settings *SettingsStore, emit func(string, any)) *GDriveService {
	return &GDriveService{
		dir:      filepath.Join(dataDir, "gdrive"),
		secrets:  secrets,
		settings: settings,
		emit:     emit,
	}
}

func (g *GDriveService) ID() string        { return "gdrive" }
func (g *GDriveService) Ready() bool       { return g != nil && g.Connected() }
func (g *GDriveService) SupportsDir() bool { return false }
func (g *GDriveService) TargetLabel(_ []string) string {
	return "Google Drive"
}

func (g *GDriveService) clientPath() string { return filepath.Join(g.dir, "client.json") }
func (g *GDriveService) tokenPath() string  { return filepath.Join(g.dir, "token.bin") }

func (g *GDriveService) loadClient() (*gdriveOAuthCred, error) {
	raw, err := os.ReadFile(g.clientPath())
	if err != nil {
		return nil, err
	}
	var f gdriveClientFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	cred := f.Installed
	if cred == nil {
		cred = f.Web
	}
	if cred == nil || cred.ClientID == "" || cred.ClientSecret == "" {
		return nil, errors.New("无效的 Google OAuth 密钥文件")
	}
	if cred.AuthURI == "" {
		cred.AuthURI = "https://accounts.google.com/o/oauth2/auth"
	}
	if cred.TokenURI == "" {
		cred.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return cred, nil
}

func (g *GDriveService) loadToken() (*gdriveToken, error) {
	var tok gdriveToken
	if err := g.secrets.ReadJSON(g.tokenPath(), &tok); err != nil {
		return nil, err
	}
	if tok.RefreshToken == "" && tok.AccessToken == "" {
		return nil, errors.New("未登录 Google Drive")
	}
	return &tok, nil
}

func (g *GDriveService) Connected() bool {
	_, err := g.loadToken()
	return err == nil
}

func (g *GDriveService) ImportClient(srcPath string) error {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	var f gdriveClientFile
	if err := json.Unmarshal(raw, &f); err != nil || (f.Installed == nil && f.Web == nil) {
		return errors.New("这不是有效的 Google OAuth 密钥文件（应为 client_secret_*.json）")
	}
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(g.clientPath(), raw, 0o600)
}

func (g *GDriveService) Status(_ context.Context) map[string]any {
	_, cerr := g.loadClient()
	tok, terr := g.loadToken()
	email := ""
	if terr == nil && tok != nil {
		email = tok.Email
	}
	return map[string]any{
		"available": cerr == nil,
		"connected": terr == nil,
		"email":     email,
	}
}

func (g *GDriveService) Disconnect() {
	g.secrets.Remove(g.tokenPath())
}

func (g *GDriveService) Connect(ctx context.Context) error {
	cred, err := g.loadClient()
	if err != nil {
		return errors.New("请先导入 Google OAuth 密钥 JSON 文件")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != state {
			http.Error(w, "Invalid state", http.StatusBadRequest)
			return
		}
		if e := r.URL.Query().Get("error"); e != "" {
			errCh <- errors.New(e)
			_, _ = w.Write([]byte("Google Drive authorization canceled."))
			return
		}
		code := r.URL.Query().Get("code")
		codeCh <- code
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<h3>Sift Google Drive 授权成功，请返回应用。</h3>"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	authURL := cred.AuthURI + "?" + url.Values{
		"client_id":     {cred.ClientID},
		"redirect_uri":  {redirectURI},
		"response_type": {"code"},
		"scope":         {"https://www.googleapis.com/auth/drive.file https://www.googleapis.com/auth/userinfo.email"},
		"access_type":   {"offline"},
		"prompt":        {"consent"},
		"state":         {state},
	}.Encode()
	_ = OpenURL(authURL)

	var code string
	select {
	case code = <-codeCh:
	case e := <-errCh:
		return e
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Minute):
		return errors.New("Google Drive 授权超时")
	}

	client := NewHTTPClient(g.settings.Get().Proxy, 20*time.Second)
	form := url.Values{
		"code":          {code},
		"client_id":     {cred.ClientID},
		"client_secret": {cred.ClientSecret},
		"redirect_uri":  {redirectURI},
		"grant_type":    {"authorization_code"},
	}
	resp, err := client.PostForm(cred.TokenURI, form)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var tr struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		ErrorDesc    string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return err
	}
	if tr.AccessToken == "" {
		return errors.New(firstNonEmpty(tr.ErrorDesc, "换取 Google 令牌失败"))
	}
	tok := gdriveToken{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		ExpiresAt:    time.Now().Unix() + tr.ExpiresIn - 60,
	}
	// Fetch user email best-effort
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/oauth2/v2/userinfo", nil); err == nil {
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		if r2, err := client.Do(req); err == nil {
			var u struct {
				Email string `json:"email"`
			}
			_ = json.NewDecoder(r2.Body).Decode(&u)
			_ = r2.Body.Close()
			tok.Email = u.Email
		}
	}
	return g.secrets.WriteJSON(g.tokenPath(), tok)
}

func (g *GDriveService) accessToken(ctx context.Context) (string, error) {
	tok, err := g.loadToken()
	if err != nil {
		return "", err
	}
	if tok.AccessToken != "" && time.Now().Unix() < tok.ExpiresAt {
		return tok.AccessToken, nil
	}
	cred, err := g.loadClient()
	if err != nil {
		return "", err
	}
	client := NewHTTPClient(g.settings.Get().Proxy, 20*time.Second)
	resp, err := client.PostForm(cred.TokenURI, url.Values{
		"client_id":     {cred.ClientID},
		"client_secret": {cred.ClientSecret},
		"refresh_token": {tok.RefreshToken},
		"grant_type":    {"refresh_token"},
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil || tr.AccessToken == "" {
		return "", errors.New("刷新 Google Drive 令牌失败，请重新授权")
	}
	tok.AccessToken = tr.AccessToken
	tok.ExpiresAt = time.Now().Unix() + tr.ExpiresIn - 60
	_ = g.secrets.WriteJSON(g.tokenPath(), tok)
	return tok.AccessToken, nil
}

// Upload implements CloudProvider for Google Drive single-file resumable uploads.
func (g *GDriveService) Upload(
	ctx context.Context,
	localPath string,
	_ []string,
	onProgress func(CloudProgress),
) (CloudUploadResult, error) {
	st, err := os.Stat(localPath)
	if err != nil {
		return CloudUploadResult{}, errors.New("找不到要上传的文件")
	}
	if !st.Mode().IsRegular() {
		return CloudUploadResult{}, errors.New("Google Drive 仅支持上传单个文件")
	}
	totalSize := st.Size()

	token, err := g.accessToken(ctx)
	if err != nil {
		return CloudUploadResult{}, err
	}
	client := NewHTTPClient(g.settings.Get().Proxy, 5*time.Minute)

	// Start resumable upload session
	metaBytes, _ := json.Marshal(map[string]any{"name": filepath.Base(localPath)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://www.googleapis.com/upload/drive/v3/files?uploadType=resumable&fields=id",
		bytes.NewReader(metaBytes))
	if err != nil {
		return CloudUploadResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Length", fmt.Sprintf("%d", totalSize))
	resp, err := client.Do(req)
	if err != nil {
		return CloudUploadResult{}, err
	}
	_ = resp.Body.Close()
	sessionURI := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusOK || sessionURI == "" {
		return CloudUploadResult{}, fmt.Errorf("初始化上传失败 (HTTP %d)", resp.StatusCode)
	}

	f, err := os.Open(localPath)
	if err != nil {
		return CloudUploadResult{}, err
	}
	defer f.Close()

	const chunk = 8 << 20
	buf := make([]byte, chunk)
	var offset int64
	var fileID string
	started := time.Now()
	for offset < totalSize {
		n, rerr := f.Read(buf)
		if n > 0 {
			end := offset + int64(n) - 1
			putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, sessionURI, bytes.NewReader(buf[:n]))
			putReq.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, end, totalSize))
			putResp, perr := client.Do(putReq)
			if perr != nil {
				return CloudUploadResult{}, perr
			}
			bodyBytes, _ := io.ReadAll(putResp.Body)
			_ = putResp.Body.Close()
			if putResp.StatusCode == http.StatusOK || putResp.StatusCode == http.StatusCreated {
				var out struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(bodyBytes, &out)
				fileID = out.ID
				offset = totalSize
			} else if putResp.StatusCode == 308 {
				offset += int64(n)
			} else {
				return CloudUploadResult{}, fmt.Errorf("上传分片失败 (HTTP %d)", putResp.StatusCode)
			}
			if onProgress != nil {
				elapsed := time.Since(started).Seconds()
				spd := 0.0
				if elapsed > 0.05 {
					spd = float64(offset) / elapsed
				}
				onProgress(CloudProgress{Done: offset, Size: totalSize, Speed: spd})
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return CloudUploadResult{}, rerr
		}
	}

	link := ""
	if fileID != "" {
		link = "https://drive.google.com/file/d/" + fileID + "/view"
	}
	return CloudUploadResult{
		RemotePath: "Google Drive/" + filepath.Base(localPath),
		Link:       link,
	}, nil
}
