package server

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wofagh/djhaibao/internal/gateway"
)

//go:embed web/index.html
var indexHTML []byte

type Config struct {
	Listen    string    `json:"listen"`
	DataDir   string    `json:"data_dir"`
	TLSCert   string    `json:"tls_cert,omitempty"`
	TLSKey    string    `json:"tls_key,omitempty"`
	Libraries []Library `json:"libraries"`
}
type Library struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Root          string `json:"root"`
	UsernameEnv   string `json:"username_env,omitempty"`
	PasswordEnv   string `json:"password_env,omitempty"`
	GatewayURL    string `json:"gateway_url,omitempty"`
	GatewayKeyEnv string `json:"gateway_key_env,omitempty"`
	gatewayKey    []byte
}
type Item struct {
	ID           string `json:"id"`
	LibraryID    string `json:"library_id"`
	Name         string `json:"name"`
	RelativePath string `json:"-"`
	Kind         string `json:"kind"`
	Proxy        bool   `json:"proxy"`
}
type storedItem struct {
	ID           string `json:"id"`
	LibraryID    string `json:"library_id"`
	Name         string `json:"name"`
	RelativePath string `json:"relative_path"`
	Kind         string `json:"kind"`
	Proxy        bool   `json:"proxy"`
}
type state struct {
	ForceProxy     bool            `json:"force_proxy"`
	AllowTranscode bool            `json:"allow_transcode"`
	Items          []storedItem    `json:"items"`
	GatewayEnabled map[string]bool `json:"gateway_enabled,omitempty"`
}
type App struct {
	cfg      Config
	password string
	mu       sync.RWMutex
	scanMu   sync.Mutex
	state    state
	client   *http.Client
}

func New(cfg Config, password string) (*App, error) {
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8096"
	}
	if cfg.DataDir == "" {
		return nil, errors.New("data_dir is required")
	}
	if len(password) < 12 {
		return nil, errors.New("password too short")
	}
	ids := map[string]bool{}
	for i := range cfg.Libraries {
		l := &cfg.Libraries[i]
		if l.ID == "" || ids[l.ID] {
			return nil, errors.New("library IDs must be unique and nonempty")
		}
		ids[l.ID] = true
		switch l.Type {
		case "local":
			p, e := filepath.Abs(l.Root)
			if e != nil {
				return nil, e
			}
			l.Root = p
		case "webdav":
			u, e := url.Parse(l.Root)
			if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
				return nil, fmt.Errorf("invalid WebDAV URL for library %s", l.ID)
			}
			if (l.UsernameEnv == "") != (l.PasswordEnv == "") {
				return nil, fmt.Errorf("WebDAV library %s must configure both credential environment names", l.ID)
			}
			if l.UsernameEnv != "" && (os.Getenv(l.UsernameEnv) == "" || os.Getenv(l.PasswordEnv) == "") {
				return nil, fmt.Errorf("WebDAV library %s credentials are missing", l.ID)
			}
			l.Root = strings.TrimRight(u.String(), "/") + "/"
			if (l.GatewayURL == "") != (l.GatewayKeyEnv == "") {
				return nil, fmt.Errorf("gateway URL and key must both be configured for library %s", l.ID)
			}
			if l.GatewayURL != "" {
				base, err := url.Parse(l.GatewayURL)
				if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
					return nil, fmt.Errorf("invalid HTTPS gateway URL for library %s", l.ID)
				}
				key, err := base64.RawURLEncoding.DecodeString(os.Getenv(l.GatewayKeyEnv))
				if err != nil || len(key) < 32 {
					return nil, fmt.Errorf("invalid gateway key for library %s", l.ID)
				}
				l.GatewayURL = strings.TrimRight(base.String(), "/")
				l.gatewayKey = key
			}
		default:
			return nil, fmt.Errorf("unsupported library type: %s", l.Type)
		}
	}
	if err := os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return nil, err
	}
	a := &App{cfg: cfg, password: password, client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	b, err := os.ReadFile(filepath.Join(cfg.DataDir, "state.json"))
	if err == nil {
		if e := json.Unmarshal(b, &a.state); e != nil {
			return nil, fmt.Errorf("invalid state: %w", e)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return a, nil
}
func (a *App) saveLocked() error {
	b, e := json.MarshalIndent(a.state, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(a.cfg.DataDir, ".state-*")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp, filepath.Join(a.cfg.DataDir, "state.json"))
}
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, pass, ok := r.BasicAuth()
	if !ok || subtle.ConstantTimeCompare([]byte(user), []byte("admin")) != 1 || subtle.ConstantTimeCompare([]byte(pass), []byte(a.password)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="djhaibao", charset="UTF-8"`)
		http.Error(w, "authentication required", 401)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		if o := r.Header.Get("Origin"); o != "" {
			u, e := url.Parse(o)
			if e != nil || !strings.EqualFold(u.Host, r.Host) || (u.Scheme != "http" && u.Scheme != "https") {
				apiError(w, 403, "cross-origin request rejected")
				return
			}
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			apiError(w, 415, "application/json required")
			return
		}
	}
	switch {
	case r.URL.Path == "/" && r.Method == "GET":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; media-src 'self' https: http:; object-src 'none'; base-uri 'none'")
		_, _ = w.Write(indexHTML)
	case r.URL.Path == "/api/status" && r.Method == "GET":
		a.mu.RLock()
		defer a.mu.RUnlock()
		writeJSON(w, 200, map[string]any{"force_proxy": a.state.ForceProxy, "allow_transcode": a.state.AllowTranscode, "items": a.itemsLocked(), "libraries": a.publicLibraries()})
	case r.URL.Path == "/api/scan" && r.Method == "POST":
		a.scan(w)
	case r.URL.Path == "/api/settings" && r.Method == "POST":
		var v struct {
			ForceProxy     bool `json:"force_proxy"`
			AllowTranscode bool `json:"allow_transcode"`
		}
		if !decode(w, r, &v) {
			return
		}
		a.mu.Lock()
		old := a.state
		a.state.ForceProxy = v.ForceProxy
		a.state.AllowTranscode = v.AllowTranscode
		if e := a.saveLocked(); e != nil {
			a.state = old
			a.mu.Unlock()
			apiError(w, 500, "cannot save settings")
			return
		}
		a.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
	case strings.HasPrefix(r.URL.Path, "/api/libraries/") && strings.HasSuffix(r.URL.Path, "/gateway") && r.Method == "POST":
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/libraries/"), "/gateway")
		var v struct {
			Enabled bool `json:"enabled"`
		}
		if !decode(w, r, &v) {
			return
		}
		a.setGateway(w, id, v.Enabled)
	case strings.HasPrefix(r.URL.Path, "/api/items/") && strings.HasSuffix(r.URL.Path, "/proxy") && r.Method == "POST":
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/items/"), "/proxy")
		var v struct {
			Proxy bool `json:"proxy"`
		}
		if !decode(w, r, &v) {
			return
		}
		a.mu.Lock()
		found := false
		for i := range a.state.Items {
			if a.state.Items[i].ID == id && a.state.Items[i].Kind == "webdav" {
				old := a.state.Items[i].Proxy
				a.state.Items[i].Proxy = v.Proxy
				if e := a.saveLocked(); e != nil {
					a.state.Items[i].Proxy = old
					a.mu.Unlock()
					apiError(w, 500, "cannot save setting")
					return
				}
				found = true
				break
			}
		}
		a.mu.Unlock()
		if !found {
			apiError(w, 404, "item not found or not WebDAV")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	case strings.HasPrefix(r.URL.Path, "/api/items/") && strings.HasSuffix(r.URL.Path, "/play") && r.Method == "POST":
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/items/"), "/play")
		var v struct {
			Transcode bool `json:"transcode"`
		}
		if !decode(w, r, &v) {
			return
		}
		a.play(w, id, v.Transcode)
	case strings.HasPrefix(r.URL.Path, "/stream/") && (r.Method == "GET" || r.Method == "HEAD"):
		a.stream(w, r, strings.TrimPrefix(r.URL.Path, "/stream/"))
	default:
		http.NotFound(w, r)
	}
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		apiError(w, 400, "invalid JSON")
		return false
	}
	return true
}

// Caller holds a.mu for reading.
func (a *App) publicLibraries() []map[string]any {
	out := []map[string]any{}
	for _, l := range a.cfg.Libraries {
		out = append(out, map[string]any{"id": l.ID, "name": l.Name, "type": l.Type,
			"gateway_available": l.Type == "webdav" && l.GatewayURL != "", "gateway_enabled": l.GatewayURL != "" && a.state.GatewayEnabled[l.ID]})
	}
	return out
}
func (a *App) setGateway(w http.ResponseWriter, id string, enabled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	l, ok := a.library(id)
	if !ok || l.Type != "webdav" {
		apiError(w, 404, "WebDAV library not found")
		return
	}
	if enabled && l.GatewayURL == "" {
		apiError(w, 409, "direct gateway is not configured")
		return
	}
	if a.state.GatewayEnabled == nil {
		a.state.GatewayEnabled = make(map[string]bool)
	}
	old, existed := a.state.GatewayEnabled[id]
	a.state.GatewayEnabled[id] = enabled
	if err := a.saveLocked(); err != nil {
		if existed {
			a.state.GatewayEnabled[id] = old
		} else {
			delete(a.state.GatewayEnabled, id)
		}
		apiError(w, 500, "cannot save gateway setting")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (a *App) itemsLocked() []Item {
	out := make([]Item, 0, len(a.state.Items))
	for _, i := range a.state.Items {
		out = append(out, Item{ID: i.ID, LibraryID: i.LibraryID, Name: i.Name, Kind: i.Kind, Proxy: i.Proxy})
	}
	return out
}
func itemID(lib, relative string) string {
	h := sha256.Sum256([]byte(lib + "\x00" + relative))
	return hex.EncodeToString(h[:16])
}
func isVideo(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".mp4", ".mkv", ".mov", ".m4v", ".avi", ".webm", ".ts":
		return true
	}
	return false
}
func (a *App) library(id string) (Library, bool) {
	for _, l := range a.cfg.Libraries {
		if l.ID == id {
			return l, true
		}
	}
	return Library{}, false
}
func (a *App) lookup(id string) (storedItem, Library, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, i := range a.state.Items {
		if i.ID == id {
			l, ok := a.library(i.LibraryID)
			return i, l, ok
		}
	}
	return storedItem{}, Library{}, false
}
func (a *App) scan(w http.ResponseWriter) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	var all []storedItem
	fail := []string{}
	a.mu.RLock()
	prior := append([]storedItem(nil), a.state.Items...)
	a.mu.RUnlock()
	old := map[string]storedItem{}
	for _, i := range prior {
		old[i.ID] = i
	}
	for _, l := range a.cfg.Libraries {
		var found []storedItem
		var e error
		if l.Type == "local" {
			found, e = scanLocal(l)
		} else {
			found, e = a.scanDAV(l)
		}
		if e != nil {
			log.Printf("scan library %s failed: %v", l.ID, e)
			fail = append(fail, l.Name)
			for _, i := range prior {
				if i.LibraryID == l.ID {
					all = append(all, i)
				}
			}
			continue
		}
		for i := range found {
			if prev, ok := old[found[i].ID]; ok {
				found[i].Proxy = prev.Proxy
			}
			all = append(all, found[i])
		}
	}
	sort.Slice(all, func(i, j int) bool { return strings.ToLower(all[i].Name) < strings.ToLower(all[j].Name) })
	a.mu.Lock()
	current := map[string]bool{}
	for _, i := range a.state.Items {
		current[i.ID] = i.Proxy
	}
	for n := range all {
		if v, ok := current[all[n].ID]; ok {
			all[n].Proxy = v
		}
	}
	previous := a.state.Items
	a.state.Items = all
	if e := a.saveLocked(); e != nil {
		a.state.Items = previous
		a.mu.Unlock()
		apiError(w, 500, "cannot save scan")
		return
	}
	a.mu.Unlock()
	writeJSON(w, 200, map[string]any{"count": len(all), "failed_libraries": fail})
}
func scanLocal(l Library) ([]storedItem, error) {
	root, e := filepath.EvalSymlinks(l.Root)
	if e != nil {
		return nil, e
	}
	var out []storedItem
	e = filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.Type().IsRegular() && isVideo(p) {
			rel, e := filepath.Rel(root, p)
			if e != nil {
				return e
			}
			out = append(out, storedItem{ID: itemID(l.ID, rel), LibraryID: l.ID, Name: strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())), RelativePath: rel, Kind: "local"})
		}
		return nil
	})
	return out, e
}
func (a *App) play(w http.ResponseWriter, id string, transcode bool) {
	i, l, ok := a.lookup(id)
	if !ok {
		apiError(w, 404, "item not found")
		return
	}
	a.mu.RLock()
	force, allow, gatewayEnabled := a.state.ForceProxy, a.state.AllowTranscode, a.state.GatewayEnabled[i.LibraryID]
	a.mu.RUnlock()
	if transcode {
		if !allow {
			apiError(w, 403, "global transcoding disabled")
			return
		}
		apiError(w, 501, "transcoding is not implemented in this preview")
		return
	}
	if l.Type == "webdav" && !force && !i.Proxy {
		if l.GatewayURL != "" && gatewayEnabled {
			now := time.Now()
			token, err := gateway.Sign(l.gatewayKey, i.RelativePath, now.Add(6*time.Hour), now)
			if err != nil {
				apiError(w, 500, "cannot create direct playback link")
				return
			}
			writeJSON(w, 200, map[string]string{"url": l.GatewayURL + "/v1/media/" + token, "mode": "direct"})
			return
		}
		if os.Getenv(l.UsernameEnv) != "" || os.Getenv(l.PasswordEnv) != "" {
			apiError(w, 409, "authenticated WebDAV direct playback is not yet supported; enable forwarding")
			return
		}
		u, e := davURL(l, i.RelativePath)
		if e != nil {
			apiError(w, 500, "invalid remote path")
			return
		}
		writeJSON(w, 200, map[string]string{"url": u, "mode": "direct"})
		return
	}
	writeJSON(w, 200, map[string]string{"url": "/stream/" + i.ID, "mode": "forward"})
}
func (a *App) stream(w http.ResponseWriter, r *http.Request, id string) {
	i, l, ok := a.lookup(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if l.Type == "local" {
		root, e := filepath.EvalSymlinks(l.Root)
		if e != nil {
			http.Error(w, "library unavailable", 503)
			return
		}
		full, e := filepath.EvalSymlinks(filepath.Join(root, i.RelativePath))
		if e != nil {
			http.NotFound(w, r)
			return
		}
		rel, e := filepath.Rel(root, full)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			http.Error(w, "invalid media path", 403)
			return
		}
		f, e := os.Open(full)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() {
			http.Error(w, "invalid file", 404)
			return
		}
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
		return
	}
	a.mu.RLock()
	permitted := a.state.ForceProxy || i.Proxy
	a.mu.RUnlock()
	if !permitted {
		http.Error(w, "forwarding is disabled for this item", 403)
		return
	}
	u, e := davURL(l, i.RelativePath)
	if e != nil {
		http.Error(w, "invalid path", 500)
		return
	}
	req, e := http.NewRequestWithContext(r.Context(), r.Method, u, nil)
	if e != nil {
		http.Error(w, "invalid request", 500)
		return
	}
	davAuth(req, l)
	for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	// No total timeout for a stream; its cancellation is tied to the client.
	c := *a.client
	c.Timeout = 0
	resp, e := c.Do(req)
	if e != nil {
		http.Error(w, "remote media unavailable", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "WebDAV redirects are not supported", 502)
		return
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
func davURL(l Library, rel string) (string, error) {
	if rel == "" || strings.HasPrefix(rel, "/") || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", errors.New("invalid relative path")
	}
	base, e := url.Parse(l.Root)
	if e != nil {
		return "", e
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/" + rel
	base.RawPath = ""
	return base.String(), nil
}
func davAuth(r *http.Request, l Library) {
	u, p := os.Getenv(l.UsernameEnv), os.Getenv(l.PasswordEnv)
	if u != "" || p != "" {
		r.SetBasicAuth(u, p)
	}
}
