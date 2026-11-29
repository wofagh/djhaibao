// Package gateway implements an experimental read-only signed WebDAV gateway.
// It is not wired into the installer or the media server yet.
package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

const maxLifetime = 24 * time.Hour
const prefix = "/v1/media/"

var enc = base64.RawURLEncoding

type claim struct {
	Path    string `json:"p"`
	Expires int64  `json:"e"`
}

func validPath(p string) bool {
	if p == "" || len(p) > 4096 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	return true
}

// Sign creates a bearer capability for one relative path. Callers must keep
// the key secret and only return the token over an authenticated connection.
func Sign(key []byte, relative string, expires, now time.Time) (string, error) {
	if len(key) < 32 || !validPath(relative) || !expires.After(now) || expires.Sub(now) > maxLifetime {
		return "", errors.New("invalid signing parameters")
	}
	data, err := json.Marshal(claim{relative, expires.Unix()})
	if err != nil {
		return "", err
	}
	payload := enc.EncodeToString(data)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return payload + "." + enc.EncodeToString(mac.Sum(nil)), nil
}

func verify(key []byte, token string, now time.Time) (string, error) {
	if len(key) < 32 || len(token) > 8192 {
		return "", errors.New("invalid token")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", errors.New("invalid token")
	}
	signature, err := enc.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("invalid token")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(parts[0]))
	if subtle.ConstantTimeCompare(signature, mac.Sum(nil)) != 1 {
		return "", errors.New("invalid token")
	}
	data, err := enc.DecodeString(parts[0])
	if err != nil {
		return "", errors.New("invalid token")
	}
	var c claim
	if json.Unmarshal(data, &c) != nil || !validPath(c.Path) || c.Expires <= now.Unix() || c.Expires > now.Add(maxLifetime).Unix() {
		return "", errors.New("invalid token")
	}
	return c.Path, nil
}

type Gateway struct {
	base               *url.URL
	key                []byte
	username, password string
	client             *http.Client
	now                func() time.Time
}

// New requires HTTPS upstream, except for an explicitly local loopback backend.
// The HTTP listener itself must be protected by trusted TLS or an HTTPS reverse proxy.
func New(upstream, username, password string, key []byte) (*Gateway, error) {
	u, e := url.Parse(upstream)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname()))) || len(key) < 32 || username == "" || password == "" {
		return nil, errors.New("invalid gateway configuration")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return &Gateway{base: u, key: append([]byte(nil), key...), username: username, password: password, now: time.Now, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func loopback(host string) bool { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !strings.HasPrefix(r.URL.Path, prefix) || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	rel, e := verify(g.key, strings.TrimPrefix(r.URL.Path, prefix), g.now())
	if e != nil {
		http.Error(w, "invalid or expired link", 403)
		return
	}
	target := *g.base
	target.Path += rel
	target.RawPath = ""
	req, e := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	if e != nil {
		http.Error(w, "upstream unavailable", 502)
		return
	}
	req.SetBasicAuth(g.username, g.password)
	for _, h := range []string{"Range", "If-Range", "If-Modified-Since", "If-None-Match"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, e := g.client.Do(req)
	if e != nil {
		http.Error(w, "upstream unavailable", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
		http.Error(w, "upstream redirect not supported", 502)
		return
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method != "HEAD" {
		_, _ = io.Copy(w, resp.Body)
	}
}
