package gateway

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The binary is a separately built 1715173329/gowebdav server. This test is
// opt-in because that external program is not a project dependency.
func TestRealGoWebDAV(t *testing.T) {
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
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := listener.Addr().String()
	listener.Close()
	cmd := exec.Command(binary, "-http", addr, "-dir", dir, "-user", "test-user", "-password", "test-password", "-read-only")
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	upstream := "http://" + addr + "/"
	client := &http.Client{Timeout: time.Second}
	ready := false
	for i := 0; i < 100; i++ {
		resp, err := client.Get(upstream)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != 401 {
				t.Fatalf("unauthenticated GoWebDav returned %d", resp.StatusCode)
			}
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatal("GoWebDav did not start")
	}
	key := bytes.Repeat([]byte{7}, 32)
	g, e := New(upstream, "test-user", "test-password", key)
	if e != nil {
		t.Fatal(e)
	}
	gateway := httptest.NewServer(g)
	defer gateway.Close()
	now := time.Now()
	token, e := Sign(key, "电影/测试.mp4", now.Add(time.Hour), now)
	if e != nil {
		t.Fatal(e)
	}
	req, e := http.NewRequest("GET", gateway.URL+prefix+token, nil)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Range", "bytes=2-5")
	resp, e := client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	data, e := io.ReadAll(resp.Body)
	resp.Body.Close()
	if e != nil || resp.StatusCode != 206 || string(data) != "2345" || resp.Header.Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("range got %d %q %q %v", resp.StatusCode, data, resp.Header.Get("Content-Range"), e)
	}
	req, e = http.NewRequest("HEAD", gateway.URL+prefix+token, nil)
	if e != nil {
		t.Fatal(e)
	}
	resp, e = client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != 10 {
		t.Fatalf("HEAD status=%d len=%d", resp.StatusCode, resp.ContentLength)
	}
	req, e = http.NewRequest("DELETE", gateway.URL+prefix+token, nil)
	if e != nil {
		t.Fatal(e)
	}
	resp, e = client.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Fatalf("DELETE status=%d", resp.StatusCode)
	}
	if _, e = os.Stat(filepath.Join(dir, "电影", "测试.mp4")); e != nil {
		t.Fatal("read-only file disappeared")
	}
}
