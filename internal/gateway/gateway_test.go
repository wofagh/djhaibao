package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignedGateway(t *testing.T) {
	now := time.Unix(1800000000, 0)
	key := bytes.Repeat([]byte{1}, 32)
	content := []byte("0123456789")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "dav" || pass != "secret" {
			t.Error("wrong upstream authentication")
			http.Error(w, "denied", 401)
			return
		}
		if r.URL.Path != "/dav/电影/测试.mp4" || r.URL.RawQuery != "" {
			t.Errorf("unexpected upstream URL %q", r.URL.String())
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "测试.mp4", now, bytes.NewReader(content))
	}))
	defer upstream.Close()
	g, e := New(upstream.URL+"/dav/", "dav", "secret", key)
	if e != nil {
		t.Fatal(e)
	}
	g.now = func() time.Time { return now }
	token, e := Sign(key, "电影/测试.mp4", now.Add(time.Hour), now)
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("GET", prefix+token, nil)
	req.Header.Set("Range", "bytes=2-5")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("range: %d %q %q", w.Code, w.Body.String(), w.Header().Get("Content-Range"))
	}
	for _, tc := range []struct {
		method, url string
		code        int
	}{{"DELETE", prefix + token, 405}, {"GET", prefix + token + "x", 403}, {"GET", prefix + "unsigned", 403}, {"GET", prefix + token + "?x=1", 404}, {"HEAD", prefix + token, 200}} {
		w = httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(tc.method, tc.url, nil))
		if w.Code != tc.code {
			t.Errorf("%s got %d want %d", tc.method, w.Code, tc.code)
		}
	}
	g.now = func() time.Time { return now.Add(time.Hour) }
	w = httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", prefix+token, nil))
	if w.Code != 403 {
		t.Errorf("expired token: %d", w.Code)
	}
	for _, p := range []string{"../secret", "/absolute", "foo/../bar", "", `foo\bar`} {
		if _, e := Sign(key, p, now.Add(time.Hour), now); e == nil {
			t.Errorf("accepted invalid path %q", p)
		}
	}
	if _, e := New("http://example.com/dav", "dav", "secret", key); e == nil {
		t.Error("accepted insecure remote WebDAV")
	}
}

func TestUpstreamRedirectRejected(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://example.org/file", 302) }))
	defer up.Close()
	key := bytes.Repeat([]byte{2}, 32)
	g, e := New(up.URL, "u", "p", key)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	token, _ := Sign(key, "file.mp4", now.Add(time.Hour), now)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest("GET", prefix+token, nil))
	b, _ := io.ReadAll(w.Result().Body)
	if w.Code != 502 || strings.Contains(string(b), "example.org") {
		t.Fatalf("redirect: %d %s", w.Code, b)
	}
}

func TestConditionalNotModified(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "\"v1\"" {
			t.Error("missing conditional header")
		}
		w.Header().Set("ETag", "\"v1\"")
		w.WriteHeader(http.StatusNotModified)
	}))
	defer up.Close()
	key := bytes.Repeat([]byte{3}, 32)
	g, e := New(up.URL, "u", "p", key)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	token, e := Sign(key, "file.mp4", now.Add(time.Hour), now)
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("GET", prefix+token, nil)
	req.Header.Set("If-None-Match", "\"v1\"")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != 304 || w.Header().Get("ETag") != "\"v1\"" {
		t.Fatalf("conditional result: %d %q", w.Code, w.Header().Get("ETag"))
	}
}
