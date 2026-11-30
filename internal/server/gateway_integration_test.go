package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wofagh/djhaibao/internal/gateway"
)

// Optional integration test: the test runner must supply a separately built
// GoWebDav binary. No external service or user credentials are used.
func TestPlaybackThroughRealGoWebDAVGateway(t *testing.T) {
	binary := os.Getenv("DJ_TEST_GOWEBDAV")
	if binary == "" {
		t.Skip("set DJ_TEST_GOWEBDAV to an isolated test binary")
	}
	dir := t.TempDir()
	if e := os.Mkdir(filepath.Join(dir, "电影"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "电影", "测试.mp4"), []byte("0123456789"), 0600); e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := ln.Addr().String()
	ln.Close()
	cmd := exec.Command(binary, "-http", addr, "-dir", dir, "-user", "davtest", "-password", "test-only-password", "-read-only")
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	root := "http://" + addr + "/"
	ready := false
	client := &http.Client{Timeout: time.Second}
	for i := 0; i < 100; i++ {
		r, err := client.Get(root)
		if err == nil {
			r.Body.Close()
			if r.StatusCode != 401 {
				t.Fatalf("GoWebDav must require auth, got %d", r.StatusCode)
			}
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatal("GoWebDav did not start")
	}
	key := bytes.Repeat([]byte{23}, 32)
	gw, e := gateway.New(root, "davtest", "test-only-password", key)
	if e != nil {
		t.Fatal(e)
	}
	gwServer := httptest.NewTLSServer(gw)
	defer gwServer.Close()
	t.Setenv("DJ_TEST_GATEWAY_KEY", base64.RawURLEncoding.EncodeToString(key))
	t.Setenv("DJ_TEST_DAV_USER", "davtest")
	t.Setenv("DJ_TEST_DAV_PASS", "test-only-password")
	l := Library{ID: "remote", Name: "Remote", Type: "webdav", Root: root, UsernameEnv: "DJ_TEST_DAV_USER", PasswordEnv: "DJ_TEST_DAV_PASS", GatewayURL: gwServer.URL, GatewayKeyEnv: "DJ_TEST_GATEWAY_KEY"}
	a, e := New(Config{DataDir: t.TempDir(), Libraries: []Library{l}}, secret)
	if e != nil {
		t.Fatal(e)
	}
	result := request(a, "POST", "/api/scan", "{}")
	if result.Code != 200 || len(a.state.Items) != 1 {
		t.Fatalf("scan %d %s %+v", result.Code, result.Body, a.state.Items)
	}
	id := a.state.Items[0].ID
	// A configured gateway is disabled until an administrator enables it.
	if w := request(a, "POST", "/api/items/"+id+"/play", `{"transcode":false}`); w.Code != 409 {
		t.Fatalf("default gateway state: %d %s", w.Code, w.Body)
	}
	if w := request(a, "POST", "/api/libraries/remote/gateway", `{"enabled":true}`); w.Code != 200 {
		t.Fatalf("enable gateway: %d %s", w.Code, w.Body)
	}
	result = request(a, "POST", "/api/items/"+id+"/play", `{"transcode":false}`)
	if result.Code != 200 {
		t.Fatalf("play: %d %s", result.Code, result.Body)
	}
	var playback struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	}
	if e = json.Unmarshal(result.Body.Bytes(), &playback); e != nil {
		t.Fatal(e)
	}
	if playback.Mode != "direct" || !strings.HasPrefix(playback.URL, gwServer.URL+"/v1/media/") || strings.Contains(playback.URL, "test-only-password") || strings.Contains(playback.URL, "davtest") {
		t.Fatalf("unsafe or invalid URL %q", playback.URL)
	}
	req, _ := http.NewRequest("GET", playback.URL, nil)
	req.Header.Set("Range", "bytes=2-5")
	resp, e := gwServer.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	body, e := io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || resp.StatusCode != 206 || string(body) != "2345" {
		t.Fatalf("direct range: %d %q %v", resp.StatusCode, body, e)
	}
	// Both existing relay policies must override signed direct links.
	for _, tc := range []struct{ route, body string }{{"/api/items/" + id + "/proxy", `{"proxy":true}`}, {"/api/settings", `{"force_proxy":true,"allow_transcode":false}`}} {
		if tc.route == "/api/settings" {
			request(a, "POST", "/api/items/"+id+"/proxy", `{"proxy":false}`)
		}
		if w := request(a, "POST", tc.route, tc.body); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		w := request(a, "POST", "/api/items/"+id+"/play", `{"transcode":false}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `/stream/`+id) {
			t.Fatalf("relay override: %d %s", w.Code, w.Body)
		}
	}
}

func TestGatewayConfigurationValidation(t *testing.T) {
	base := Library{ID: "remote", Type: "webdav", Root: "https://dav.example/"}
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	t.Setenv("DJ_TEST_SIGNING_KEY", key)
	for _, tc := range []struct{ url, keyenv string }{{"https://gateway.example/", ""}, {"", "DJ_TEST_SIGNING_KEY"}, {"http://gateway.example/", "DJ_TEST_SIGNING_KEY"}, {"https://user:pass@gateway.example/", "DJ_TEST_SIGNING_KEY"}, {"https://gateway.example/path", "DJ_TEST_SIGNING_KEY"}, {"https://gateway.example/?secret=x", "DJ_TEST_SIGNING_KEY"}, {"https://gateway.example/", "DOES_NOT_EXIST"}} {
		l := base
		l.GatewayURL = tc.url
		l.GatewayKeyEnv = tc.keyenv
		if _, e := New(Config{DataDir: t.TempDir(), Libraries: []Library{l}}, secret); e == nil {
			t.Errorf("accepted invalid gateway configuration %q %q", tc.url, tc.keyenv)
		}
	}
}
