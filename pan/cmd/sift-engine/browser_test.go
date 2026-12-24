package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserDelivery(t *testing.T) {
	s, _, _, dir := newTestRemoteEnv(t, "")
	events := 0
	b := &browserReceiver{path: filepath.Join(dir, "receiver.dat"), secrets: s.secrets, notify: func(event string) {
		if event == "browserInboxChanged" {
			events++
		}
	}}
	if b.config.Enabled || !remoteBlockedMethods["browserReceiver"] {
		t.Fatal("receiver must be opt-in and desktop-only")
	}
	// Exercise the handler without binding a developer's real receiver port.
	b.server = &http.Server{}
	b.config.Enabled = true
	token := ""
	browser := "chrome"
	stamp := time.Now().UnixMilli()
	origin := browserOrigin
	post := func(path, body string, want int, edit ...func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		if token != "" && path != "/pair" {
			var msg browserRequest
			if err := json.Unmarshal([]byte(body), &msg); err != nil {
				t.Fatal(err)
			}
			msg.Time = stamp
			msg.Proof = rand.Text()
			raw, _ := json.Marshal(msg)
			key := sha256.Sum256([]byte(token))
			block, _ := aes.NewCipher(key[:])
			gcm, _ := cipher.NewGCMWithRandomNonce(block)
			data := gcm.Seal(nil, nil, raw, []byte(origin+"/"+browser+path))
			wire, _ := json.Marshal(map[string]any{"browser": browser, "data": data})
			if strings.Contains(string(wire), "example.test") || strings.Contains(string(wire), token) {
				t.Fatal("cleartext request")
			}
			body = string(wire)
		}
		r := httptest.NewRequest("POST", "http://"+browserAddr+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		for _, change := range edit {
			change(r)
		}
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
		if want == 200 && w.Header().Get("X-Sift-Proof") == "" {
			t.Fatal("missing receipt")
		}
		return w
	}
	post("/api/rpc", "{}", 404)
	post("/links", "{}", 401)
	post("/links", "{}", 405, func(r *http.Request) { r.Method = "GET" })
	post("/links", "{}", 403, func(r *http.Request) { r.Host = "example.test" })
	post("/links", "{}", 403, func(r *http.Request) { r.RemoteAddr = "192.0.2.1:12345" })
	post("/links", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://example.test") })
	post("/links", "{}", 403, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	post("/links", strings.Repeat("x", 129<<10), 413)
	var pairedToken string
	pair := func() string {
		t.Helper()
		code, err := b.command("pair", "")
		if err != nil {
			t.Fatal(err)
		}
		salt := make([]byte, 16)
		rand.Read(salt)
		key, _ := pbkdf2.Key(sha256.New, code.(string), salt, 600000, 32)
		block, _ := aes.NewCipher(key)
		gcm, _ := cipher.NewGCMWithRandomNonce(block)
		pairedToken = rand.Text()[:18] + rand.Text()[:18]
		raw, _ := json.Marshal(browserRequest{Token: pairedToken, Proof: rand.Text(), Time: stamp})
		sealed := gcm.Seal(salt, nil, raw, []byte(origin+"/"+browser+"/pair"))
		wire, _ := json.Marshal(map[string]any{"browser": browser, "data": sealed})
		return string(wire)
	}
	expired := pair()
	b.expires = time.Now().Add(-time.Minute)
	post("/pair", expired, 403)
	locked := pair()
	for range 5 {
		post("/pair", "{}", 403)
	}
	post("/pair", locked, 429)
	code := pair()
	if strings.Contains(post("/pair", code, 200).Body.String(), pairedToken) {
		t.Fatal("cleartext token")
	}
	post("/pair", code, 403)
	token = pairedToken
	post("/status", "{}", 200)
	post("/links", `{"id":"0123456789abcdef","urls":["ftp://example.test","javascript:0","file:///x"]}`, 422)
	post("/links", `{"id":"0123456789abcdef","urls":[`+strings.Repeat(`"https://example.test",`, 50)+`"http://example.test"]}`, 400)
	const data = `{"id":"0123456789abcdef","urls":["https://example.test/a.pdf?i=2&k=3","https://example.test/a.pdf?i=2&k=3","ftp://example.test","https://pan.baidu.com/s/example","https://example.test/watch?next=https://example.test/a(b)!"],"titles":{"https://example.test/watch?next=https://example.test/a(b)!":"  Demo Video\nTitle  "}}`
	post("/links", data, 200)
	post("/links", data, 200)
	if len(b.pending) != 1 || len(b.pending[0].Links) != 3 {
		t.Fatal("unexpected inbox")
	}
	links := b.pending[0].Links
	if links[0].Kind != "direct" || links[0].URL != "https://example.test/a.pdf?i=2&k=3" || links[1].Kind != "share" || links[2].Kind != "video" || !strings.HasSuffix(links[2].URL, "a(b)!") || links[2].Title != "Demo Video Title" {
		t.Fatalf("bad classification or title: %+v", links)
	}
	if ok, err := b.command("remove", b.pending[0].ID); err != nil || ok != true {
		t.Fatal("remove failed")
	}
	post("/links", data, 409)
	if len(b.pending) != 0 || events != 2 {
		t.Fatal("replay added a batch")
	}
	// Multi-batch unified review: removeMany removes only reviewed batches and keeps newly arrived ones
	post("/links", `{"id":"batch00000000001","urls":["https://example.test/v1"]}`, 200)
	post("/links", `{"id":"batch00000000002","urls":["https://example.test/v2"]}`, 200)
	post("/links", `{"id":"batch00000000003","urls":["https://example.test/v3"]}`, 200)
	if n, err := b.command("removeMany", "", "batch00000000001", "batch00000000002"); err != nil || n != 2 {
		t.Fatalf("removeMany = (%v, %v), want 2", n, err)
	}
	if len(b.pending) != 1 || b.pending[0].ID != "batch00000000003" {
		t.Fatalf("expected batch 3 preserved, got %+v", b.pending)
	}
	post("/links", `{"id":"batch00000000001","urls":["https://example.test/v1"]}`, 409)
	if n, err := b.command("clearInbox", ""); err != nil || n != 1 || len(b.pending) != 0 {
		t.Fatalf("clearInbox = (%v, %v), pending=%d", n, err, len(b.pending))
	}
	// /favorites route must be removed in lightweight link-only mode
	post("/favorites", "{}", 404)
	stamp -= 120000
	post("/status", "{}", 401)
	stamp += 120000
	const testOrigin = "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	post("/status", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", testOrigin) })
	// Verify binding even when a second exact origin is trusted.
	browserOrigins[testOrigin] = true
	defer delete(browserOrigins, testOrigin)
	origin = testOrigin
	post("/status", "{}", 401)
	origin = browserOrigin
	chromeToken := token
	browser = "edge"
	post("/status", "{}", 401)
	post("/pair", pair(), 200)
	token = pairedToken
	post("/status", "{}", 200)
	if _, err := b.command("revoke", "chrome"); err != nil {
		t.Fatal(err)
	}
	post("/status", "{}", 200)
	browser = "chrome"
	token = chromeToken
	post("/status", "{}", 401)
	token = pairedToken
	browser = "edge"
	for i := range browserMaxPendingBatches {
		post("/links", strings.Replace(data, "0123456789abcdef", fmt.Sprintf("%016d", i), 1), 200)
	}
	post("/links", data, 409)
	post("/links", strings.Replace(data, "0123456789abcdef", "abcdef0123456789", 1), 429)
	if _, err := b.command("revoke", ""); err != nil {
		t.Fatal(err)
	}
	post("/links", data, 401)
	b.config.Token = token
	post("/status", "{}", 200)
	if b.config.Token != "" || b.config.Edge.Token != token {
		t.Fatal("single-browser upgrade")
	}
	b.requests = 90
	post("/status", "{}", 429)
}
