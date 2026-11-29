package setup

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWritesIndependentServiceAndSecrets(t *testing.T) {
	root := t.TempDir()
	media := filepath.Join(root, "media")
	if e := os.Mkdir(media, 0755); e != nil {
		t.Fatal(e)
	}
	src := filepath.Join(root, "bootstrap")
	if e := os.WriteFile(src, []byte("fake binary"), 0700); e != nil {
		t.Fatal(e)
	}
	services := filepath.Join(root, "services")
	if e := os.Mkdir(services, 0755); e != nil {
		t.Fatal(e)
	}
	calls := []string{}
	a := &Installer{System: "systemd", Executable: src, ServiceDir: services, WaitReady: func(_ context.Context, _ int, _ []byte, _ string) error { return nil }, RunCommand: func(_ context.Context, cmd string, args ...string) error {
		calls = append(calls, cmd+" "+strings.Join(args, " "))
		return nil
	}}
	r := InstallRequest{InstallDir: filepath.Join(root, "install"), DataDir: filepath.Join(root, "install", "data"), Port: 8096, AdminPassword: "a-strong-admin-pass", LocalPath: media, DAVURL: "https://example.invalid/dav/", DAVUser: "dav-user", DAVPassword: "dav-secret"}
	if e := validate(r); e != nil {
		t.Fatal(e)
	}
	if e := a.install(context.Background(), r); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(src); e != nil {
		t.Fatal(e)
	}
	bin, e := os.ReadFile(filepath.Join(r.InstallDir, "djhaibao"))
	if e != nil || string(bin) != "fake binary" {
		t.Fatalf("installed binary: %v", e)
	}
	unit, e := os.ReadFile(filepath.Join(services, "djhaibao.service"))
	if e != nil || strings.Contains(string(unit), "dav-secret") || !strings.Contains(string(unit), r.InstallDir) {
		t.Fatalf("bad unit %s %v", unit, e)
	}
	st, e := os.Stat(filepath.Join(r.InstallDir, "secrets.json"))
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	var secrets map[string]string
	b, _ := os.ReadFile(filepath.Join(r.InstallDir, "secrets.json"))
	if json.Unmarshal(b, &secrets) != nil || secrets["DJHAIBAO_DAV_PASSWORD"] != "dav-secret" {
		t.Fatal("invalid secrets")
	}
	if len(calls) != 3 {
		t.Fatal(calls)
	}
	if e := a.install(context.Background(), r); e == nil {
		t.Fatal("overwrote service")
	}
}
func TestValidationAndAuthentication(t *testing.T) {
	r := InstallRequest{InstallDir: "/opt/djhaibao", DataDir: "/opt/djhaibao/data", Port: 8096, AdminPassword: "long-enough-password", DAVURL: "http://example.test/", DAVUser: "user", DAVPassword: "pass"}
	if validate(r) == nil {
		t.Fatal("accepted insecure credentials")
	}
	r.DAVURL = "https://example.test/"
	if e := validate(r); e != nil {
		t.Fatal(e)
	}
	r.InstallDir = "/opt/with spaces"
	if validate(r) == nil {
		t.Fatal("unsafe path")
	}
	a := &Installer{Code: "temporary-password"}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
	req := httptest.NewRequest("POST", "https://host/api/install", strings.NewReader("{}"))
	req.SetBasicAuth("setup", "temporary-password")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://attacker.test")
	w = httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
func TestCertificate(t *testing.T) {
	cert, key, e := certificate()
	if e != nil || !strings.Contains(string(cert), "BEGIN CERTIFICATE") || !strings.Contains(string(key), "BEGIN PRIVATE KEY") {
		t.Fatalf("%v", e)
	}
}
