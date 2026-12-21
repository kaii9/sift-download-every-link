package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pandl/internal/sift"
)

// The unpacked extension's manifest.key keeps this origin stable across profiles.
const browserOrigin = "chrome-extension://kobmfieebjilmlmhonpmanfgkibhcnml"

// Add each verified store origin here after the dashboard assigns its CRX ID.
var browserOrigins = map[string]bool{browserOrigin: true}

const browserAddr = "127.0.0.1:17879"

type browserLink struct {
	URL  string `json:"url"`
	Kind string `json:"kind"`
}
type browserBatch struct {
	ID    string        `json:"id"`
	Links []browserLink `json:"links"`
}
type browserPair struct {
	Origin, Token string
}

type browserConfig struct {
	Enabled      bool
	Chrome, Edge browserPair
	Token        string `json:",omitempty"` // Earlier single-browser installation.
}

func (c *browserConfig) slot(browser string) *browserPair {
	switch browser {
	case "chrome":
		return &c.Chrome
	case "edge":
		return &c.Edge
	}
	return nil
}

type browserRequest struct {
	Proof, ID, Token string
	Time             int64
	URLs             []string
}

// A different process can occupy the port when Sift is closed. Never send it a
// bearer credential or a readable link. Web Crypto prefixes the 12-byte IV.
func openBrowserRequest(key []byte, context string, data []byte) (browserRequest, error) {
	var req browserRequest
	block, err := aes.NewCipher(key)
	if err != nil {
		return req, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return req, err
	}
	raw, err := gcm.Open(nil, nil, data, []byte(context))
	if err != nil {
		return req, err
	}
	err = json.Unmarshal(raw, &req)
	return req, err
}

type browserReceiver struct {
	mu       sync.Mutex
	config   browserConfig
	server   *http.Server
	secrets  *sift.SecretStore
	path     string
	notify   func(string)
	code     string
	expires  time.Time
	attempts int
	window   time.Time
	requests int
	pending  []browserBatch
	removed  map[string]time.Time
}

func (b *browserReceiver) init(s *server) {
	b.path = filepath.Join(s.dataDir, "browser-receiver.dat")
	b.secrets = s.secrets
	// Notify only the parent process. Never put the batch or its credentials on SSE.
	b.notify = func(name string) { s.out.send(event{Event: name}) }
	if err := b.secrets.ReadJSON(b.path, &b.config); err != nil && !errors.Is(err, os.ErrNotExist) {
		b.config = browserConfig{}
	}
	if b.config.Enabled {
		_ = b.start()
	}
}
func (b *browserReceiver) start() error {
	if b.server != nil {
		return nil
	}
	ln, err := net.Listen("tcp4", browserAddr)
	if err != nil {
		return errors.New("本机端口 17879 不可用，请检查其他 Sift 实例 / Local port 17879 unavailable. Check other Sift instances.")
	}
	b.server = &http.Server{Handler: b, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	go b.server.Serve(ln)
	return nil
}
func (b *browserReceiver) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closeLocked()
}
func (b *browserReceiver) closeLocked() {
	if b.server != nil {
		b.server.Close()
		b.server = nil
	}
	b.code = ""
}
func (b *browserReceiver) save(c browserConfig) error {
	if err := b.secrets.WriteJSON(b.path, c); err != nil {
		return err
	}
	b.config = c
	return nil
}

// All management and inbox operations are private to the desktop IPC pipe.
func (b *browserReceiver) command(action, id string) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch action {
	case "enable":
		if err := b.start(); err != nil {
			return nil, err
		}
		next := b.config
		next.Enabled = true
		if err := b.save(next); err != nil {
			b.closeLocked()
			return nil, err
		}
	case "disable":
		next := b.config
		next.Enabled = false
		if err := b.save(next); err != nil {
			return nil, err
		}
		b.closeLocked()
	case "revoke":
		next := b.config
		if id == "" {
			next = browserConfig{Enabled: next.Enabled}
		} else if slot := next.slot(id); slot != nil {
			*slot = browserPair{}
		} else {
			return nil, errors.New("unknown browser")
		}
		if err := b.save(next); err != nil {
			return nil, err
		}
		b.code = ""
	case "pair":
		if b.server == nil {
			return nil, errors.New("请先开启接收 / Enable the receiver first")
		}
		n, err := rand.Int(rand.Reader, big.NewInt(100000000))
		if err != nil {
			return nil, err
		}
		b.code = fmt.Sprintf("%08d", n)
		b.expires = time.Now().Add(2 * time.Minute)
		b.attempts = 0
		return b.code, nil
	case "inbox":
		return append([]browserBatch{}, b.pending...), nil
	case "remove":
		for i, batch := range b.pending {
			if batch.ID == id {
				b.pending = append(b.pending[:i], b.pending[i+1:]...)
				if b.removed == nil {
					b.removed = make(map[string]time.Time)
				}
				for key, until := range b.removed {
					if time.Now().After(until) {
						delete(b.removed, key)
					}
				}
				b.removed[id] = time.Now().Add(3 * time.Minute)
				b.notify("browserInboxChanged")
				return true, nil
			}
		}
		return false, nil
	case "status":
	default:
		return nil, errors.New("unknown action")
	}
	return map[string]bool{
		"running": b.server != nil, "enabled": b.config.Enabled,
		"paired": b.config.Token != "" || b.config.Chrome.Token != "" || b.config.Edge.Token != "",
		"chrome": b.config.Chrome.Token != "", "edge": b.config.Edge.Token != "",
	}, nil
}

func (b *browserReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	origin := r.Header.Get("Origin")
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if host != "127.0.0.1" || r.Host != browserAddr || !browserOrigins[origin] || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Content-Type") != "application/json" || r.URL.RawQuery != "" {
		w.WriteHeader(403)
		return
	}
	if r.URL.Path != "/pair" && r.URL.Path != "/links" && r.URL.Path != "/status" {
		w.WriteHeader(404)
		return
	}
	var body struct {
		Browser string
		Data    []byte
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	if json.Unmarshal(raw, &body) != nil {
		w.WriteHeader(400)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.config.Enabled {
		w.WriteHeader(503)
		return
	}
	if time.Since(b.window) >= time.Minute {
		b.window = time.Now()
		b.requests = 0
	}
	b.requests++
	if b.requests > 90 {
		w.WriteHeader(429)
		return
	}
	next := b.config
	slot := next.slot(body.Browser)
	pairing := r.URL.Path == "/pair"
	if pairing {
		b.attempts++
		if b.attempts > 5 {
			b.code = ""
			w.WriteHeader(429)
			return
		}
		if slot == nil || b.code == "" || time.Now().After(b.expires) || len(body.Data) < 16 {
			w.WriteHeader(403)
			return
		}
	}
	if slot == nil {
		w.WriteHeader(401)
		return
	}
	legacy := !pairing && next.Token != "" && origin == browserOrigin && slot.Token == ""
	if legacy {
		*slot = browserPair{origin, next.Token}
		next.Token = ""
	}
	var key []byte
	if pairing {
		// Web Crypto prefixes the random salt, then the AES-GCM IV.
		var err error
		key, err = pbkdf2.Key(sha256.New, b.code, body.Data[:16], 600000, 32)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		body.Data = body.Data[16:]
	} else {
		if slot.Token == "" || slot.Origin != origin {
			w.WriteHeader(401)
			return
		}
		sum := sha256.Sum256([]byte(slot.Token))
		key = sum[:]
	}
	req, err := openBrowserRequest(key, origin+"/"+body.Browser+r.URL.Path, body.Data)
	age := time.Since(time.UnixMilli(req.Time))
	if err != nil || len(req.Proof) > 64 || req.Proof == "" || age < -time.Minute || age > time.Minute || (pairing && len(req.Token) != 36) {
		if pairing {
			w.WriteHeader(403)
		} else {
			w.WriteHeader(401)
		}
		return
	}
	if pairing {
		*slot = browserPair{origin, req.Token}
		next.Token = ""
		b.code = ""
	}
	if pairing || legacy {
		if b.save(next) != nil {
			w.WriteHeader(500)
			return
		}
		b.notify("browserPaired")
	}
	// Only the paired receiver can return the fresh proof from inside this request.
	w.Header().Set("X-Sift-Proof", req.Proof)
	if pairing || r.URL.Path == "/status" {
		writeJSON(w, 200, map[string]bool{"paired": true})
		return
	}
	if len(req.ID) < 16 || len(req.ID) > 64 || len(req.URLs) == 0 || len(req.URLs) > 50 {
		w.WriteHeader(400)
		return
	}
	if time.Now().Before(b.removed[req.ID]) {
		w.WriteHeader(409)
		return
	}
	for _, pending := range b.pending {
		if pending.ID == req.ID {
			writeJSON(w, 200, map[string]int{"accepted": len(pending.Links)})
			return
		}
	}
	if len(b.pending) >= 20 {
		w.WriteHeader(429)
		return
	}
	batch := browserBatch{ID: req.ID}
	unique := map[string]bool{}
	for _, rawURL := range req.URLs {
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(rawURL, " \t\r\n\\") {
			continue
		}
		if unique[rawURL] {
			continue
		}
		unique[rawURL] = true
		batch.Links = append(batch.Links, browserLink{rawURL, sift.ClassifyURL(rawURL)})
	}
	if len(batch.Links) == 0 {
		w.WriteHeader(422)
		return
	}
	b.pending = append(b.pending, batch)
	b.notify("browserInboxChanged")
	writeJSON(w, 200, map[string]int{"accepted": len(batch.Links)})
}
