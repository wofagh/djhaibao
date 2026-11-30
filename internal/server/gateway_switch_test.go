package server

import (
	"bytes"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewaySwitchPersistenceAndPrivacy(t *testing.T) {
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{4}, 32))
	t.Setenv("TEST_GATEWAY_SIGN", key)
	t.Setenv("TEST_GATEWAY_DAV_USER", "user")
	t.Setenv("TEST_GATEWAY_DAV_PASS", "only-test-password")
	cfg := Config{DataDir: t.TempDir(), Libraries: []Library{{ID: "r", Type: "webdav", Root: "https://dav.example/", UsernameEnv: "TEST_GATEWAY_DAV_USER", PasswordEnv: "TEST_GATEWAY_DAV_PASS", GatewayURL: "https://gateway.example", GatewayKeyEnv: "TEST_GATEWAY_SIGN"}, {ID: "unconfigured", Type: "webdav", Root: "https://dav.example/"}}}
	app, e := New(cfg, secret)
	if e != nil {
		t.Fatal(e)
	}
	app.state.Items = []storedItem{{ID: "film", LibraryID: "r", Kind: "webdav", RelativePath: "film.mp4"}}
	if w := request(app, "POST", "/api/items/film/play", `{"transcode":false}`); w.Code != 409 {
		t.Fatalf("expected off by default: %d", w.Code)
	}
	if w := request(app, "POST", "/api/libraries/unconfigured/gateway", `{"enabled":true}`); w.Code != 409 {
		t.Fatalf("enabled unconfigured gateway: %d", w.Code)
	}
	if w := request(app, "POST", "/api/libraries/r/gateway", `{"enabled":true}`); w.Code != 200 {
		t.Fatalf("enable %d %s", w.Code, w.Body)
	}
	if w := request(app, "POST", "/api/items/film/play", `{"transcode":false}`); w.Code != 200 || !strings.Contains(w.Body.String(), "https://gateway.example/v1/media/") {
		t.Fatalf("signed link %d %s", w.Code, w.Body)
	}
	w := request(app, "GET", "/api/status", "")
	if strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "only-test-password") {
		t.Fatal("status leaked credentials")
	}
	if info, e := os.Stat(filepath.Join(cfg.DataDir, "state.json")); e != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("state permissions: %v %v", info, e)
	}
	b, e := os.ReadFile(filepath.Join(cfg.DataDir, "state.json"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(b), key) || strings.Contains(string(b), "only-test-password") {
		t.Fatal("persisted state leaked credentials")
	}
	again, e := New(cfg, secret)
	if e != nil {
		t.Fatal(e)
	}
	if !again.state.GatewayEnabled["r"] {
		t.Fatal("switch did not persist")
	}
	if w = request(again, "POST", "/api/libraries/r/gateway", `{"enabled":false}`); w.Code != 200 {
		t.Fatalf("disable %d", w.Code)
	}
	if w = request(again, "POST", "/api/items/film/play", `{"transcode":false}`); w.Code != 409 {
		t.Fatalf("expected disabled: %d", w.Code)
	}
	last, e := New(cfg, secret)
	if e != nil || last.state.GatewayEnabled["r"] {
		t.Fatal("disabled state did not persist", e)
	}
}

func TestGatewaySwitchAuthorizationAndSaveFailure(t *testing.T) {
	t.Setenv("TEST_GATEWAY_SAVE_KEY", base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	cfg := Config{DataDir: filepath.Join(t.TempDir(), "data"), Libraries: []Library{{ID: "r", Type: "webdav", Root: "https://dav.example/", GatewayURL: "https://gateway.example/", GatewayKeyEnv: "TEST_GATEWAY_SAVE_KEY"}}}
	app, e := New(cfg, secret)
	if e != nil {
		t.Fatal(e)
	}
	unauth := httptest.NewRequest("POST", "/api/libraries/r/gateway", strings.NewReader(`{"enabled":true}`))
	unauth.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, unauth)
	if w.Code != 401 {
		t.Fatalf("unauthenticated switch: %d", w.Code)
	}
	foreign := httptest.NewRequest("POST", "http://localhost/api/libraries/r/gateway", strings.NewReader(`{"enabled":true}`))
	foreign.SetBasicAuth("admin", secret)
	foreign.Header.Set("Content-Type", "application/json")
	foreign.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	app.ServeHTTP(w, foreign)
	if w.Code != 403 {
		t.Fatalf("cross origin switch: %d", w.Code)
	}
	if e = os.RemoveAll(cfg.DataDir); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(cfg.DataDir, []byte("not a directory"), 0600); e != nil {
		t.Fatal(e)
	}
	w = request(app, "POST", "/api/libraries/r/gateway", `{"enabled":true}`)
	if w.Code != 500 || app.state.GatewayEnabled["r"] {
		t.Fatalf("failed write must roll back: %d %+v", w.Code, app.state.GatewayEnabled)
	}
}
