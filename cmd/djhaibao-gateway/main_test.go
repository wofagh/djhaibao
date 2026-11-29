package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateJSONFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "secrets.json")
	if e := os.WriteFile(p, []byte(`{"username":"u","password":"p","signing_key":"abc"}`), 0600); e != nil {
		t.Fatal(e)
	}
	var s secrets
	if e := readJSONFile(p, &s, true); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(p, 0644); e != nil {
		t.Fatal(e)
	}
	if e := readJSONFile(p, &s, true); e == nil {
		t.Fatal("accepted world-readable secrets")
	}
	if e := os.Chmod(p, 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, "link")
	if e := os.Symlink(p, link); e != nil {
		t.Fatal(e)
	}
	if e := readJSONFile(link, &s, true); e == nil {
		t.Fatal("accepted symlink")
	}
	for _, data := range []string{`{"username":"u","unexpected":true}`, `{"username":"u"} {}`, strings.Repeat("x", 65537)} {
		if e := os.WriteFile(p, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
		if e := readJSONFile(p, &s, true); e == nil {
			t.Fatal("accepted malformed or oversized secret")
		}
	}
}
func TestNewServerValidation(t *testing.T) {
	s := secrets{Username: "test", Password: "test", SigningKey: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))}
	good := config{Listen: "127.0.0.1:8765", WebDAVURL: "http://127.0.0.1:8888/", TLSCert: "cert", TLSKey: "key"}
	if _, e := newServer(good, s); e != nil {
		t.Fatal(e)
	}
	for _, c := range []config{{}, {Listen: "invalid", WebDAVURL: good.WebDAVURL, TLSCert: "cert", TLSKey: "key"}, {Listen: good.Listen, WebDAVURL: "http://example.com/", TLSCert: "cert", TLSKey: "key"}, {Listen: good.Listen, WebDAVURL: good.WebDAVURL, TLSKey: "key"}} {
		if _, e := newServer(c, s); e == nil {
			t.Errorf("accepted invalid config %+v", c)
		}
	}
	s.SigningKey = "bad"
	if _, e := newServer(good, s); e == nil {
		t.Fatal("accepted short signing key")
	}
}
