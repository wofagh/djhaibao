package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secret = "a-long-test-password"

func request(a *App, method, route, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, route, strings.NewReader(body))
	r.SetBasicAuth("admin", secret)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}
func TestLocalScanPlaybackAndPersistence(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "Film.mp4"), []byte("0123456789"), 0600); e != nil {
		t.Fatal(e)
	}
	app, e := New(Config{DataDir: data, Libraries: []Library{{ID: "one", Name: "One", Type: "local", Root: root}}}, secret)
	if e != nil {
		t.Fatal(e)
	}
	if x := request(app, "POST", "/api/scan", "{}"); x.Code != 200 {
		t.Fatal(x.Code, x.Body.String())
	}
	app.mu.RLock()
	items := app.itemsLocked()
	app.mu.RUnlock()
	if len(items) != 1 {
		t.Fatal(items)
	}
	id := items[0].ID
	r := httptest.NewRequest("GET", "/stream/"+id, nil)
	r.SetBasicAuth("admin", secret)
	r.Header.Set("Range", "bytes=2-5")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "2345" {
		t.Fatalf("range: %d %q", w.Code, w.Body.String())
	}
	if w = request(app, "POST", "/api/items/"+id+"/play", `{"transcode":true}`); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w = request(app, "POST", "/api/settings", `{"allow_transcode":true,"force_proxy":true}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w = request(app, "POST", "/api/items/"+id+"/play", `{"transcode":true}`); w.Code != 501 {
		t.Fatal(w.Code)
	}
	again, e := New(app.cfg, secret)
	if e != nil || !again.state.ForceProxy || !again.state.AllowTranscode || len(again.state.Items) != 1 {
		t.Fatalf("reload: %+v %v", again, e)
	}
	unauth := httptest.NewRecorder()
	again.ServeHTTP(unauth, httptest.NewRequest("GET", "/api/status", nil))
	if unauth.Code != 401 {
		t.Fatal(unauth.Code)
	}
}
func TestDAVProxyPolicyAndFailureRetention(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, p, ok := r.BasicAuth()
		if !ok || user != "dav" || p != "password" {
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			fmt.Fprint(w, `<d:multistatus xmlns:d="DAV:"><d:response><d:href>/media/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response><d:response><d:href>/media/Film.mp4</d:href><d:propstat><d:prop><d:resourcetype/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response><d:response><d:href>http://evil.example/media/evil.mp4</d:href><d:propstat><d:prop><d:resourcetype/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
		case "GET":
			if r.Header.Get("Range") != "bytes=1-3" {
				t.Errorf("range not passed")
			}
			w.Header().Set("Content-Range", "bytes 1-3/10")
			w.WriteHeader(206)
			fmt.Fprint(w, "123")
		default:
			w.WriteHeader(405)
		}
	}))
	defer up.Close()
	t.Setenv("TEST_DAV_USER", "dav")
	t.Setenv("TEST_DAV_PASS", "password")
	app, e := New(Config{DataDir: t.TempDir(), Libraries: []Library{{ID: "remote", Name: "remote", Type: "webdav", Root: up.URL + "/media/", UsernameEnv: "TEST_DAV_USER", PasswordEnv: "TEST_DAV_PASS"}}}, secret)
	if e != nil {
		t.Fatal(e)
	}
	w := request(app, "POST", "/api/scan", "{}")
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	if len(app.state.Items) != 1 {
		t.Fatal(app.state.Items)
	}
	id := app.state.Items[0].ID
	w = request(app, "POST", "/api/items/"+id+"/play", `{"transcode":false}`)
	if w.Code != 409 || bytes.Contains(w.Body.Bytes(), []byte("password")) {
		t.Fatal(w.Code, w.Body)
	}
	w = request(app, "POST", "/api/items/"+id+"/proxy", `{"proxy":true}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	r := httptest.NewRequest("GET", "/stream/"+id, nil)
	r.SetBasicAuth("admin", secret)
	r.Header.Set("Range", "bytes=1-3")
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "123" {
		t.Fatalf("proxy: %d %q", w.Code, w.Body)
	}
	w = request(app, "POST", "/api/scan", "{}")
	if w.Code != 200 || !app.state.Items[0].Proxy {
		t.Fatal("proxy setting was not preserved")
	}
	up.Close()
	w = request(app, "POST", "/api/scan", "{}")
	if w.Code != 200 || len(app.state.Items) != 1 {
		t.Fatal("failed scan lost index")
	}
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if len(result["failed_libraries"].([]any)) != 1 {
		t.Fatal(result)
	}
}
func TestDirectPublicAndGlobalOverride(t *testing.T) {
	app, e := New(Config{DataDir: t.TempDir(), Libraries: []Library{{ID: "remote", Name: "R", Type: "webdav", Root: "https://example.test/dav/"}}}, secret)
	if e != nil {
		t.Fatal(e)
	}
	app.state.Items = []storedItem{{ID: "id", LibraryID: "remote", Name: "movie", Kind: "webdav", RelativePath: "Movie Name.mp4"}}
	w := request(app, "POST", "/api/items/id/play", `{"transcode":false}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Movie%20Name.mp4") {
		t.Fatal(w.Code, w.Body)
	}
	w = request(app, "GET", "/stream/id", "")
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	w = request(app, "POST", "/api/settings", `{"force_proxy":true,"allow_transcode":false}`)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	w = request(app, "POST", "/api/items/id/play", `{"transcode":false}`)
	if !strings.Contains(w.Body.String(), "/stream/id") {
		t.Fatal(w.Body)
	}
}
func TestCrossOriginAndPathValidation(t *testing.T) {
	a, e := New(Config{DataDir: t.TempDir()}, secret)
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "http://localhost/api/settings", strings.NewReader(`{}`))
	r.SetBasicAuth("admin", secret)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	l := Library{Root: "https://example.com/dav/"}
	for _, s := range []string{"../escape.mp4", "/root.mp4", "foo/../../escape.mp4"} {
		if _, e := davURL(l, s); e == nil {
			t.Fatal("accepted", s)
		}
	}
	_, _ = io.Copy(io.Discard, w.Body)
}
