// djhaibao-gateway is an experimental source-side read-only gateway.
// It has no installer and is not ready for production deployment.
package main

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/wofagh/djhaibao/internal/gateway"
)

type config struct {
	Listen      string `json:"listen"`
	WebDAVURL   string `json:"webdav_url"`
	TLSCert     string `json:"tls_cert"`
	TLSKey      string `json:"tls_key"`
	SecretsFile string `json:"secrets_file"`
}
type secrets struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	SigningKey string `json:"signing_key"`
}

func readJSONFile(name string, out any, private bool) error {
	if name == "" {
		return errors.New("missing required file")
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 || (private && info.Mode().Perm()&0077 != 0) {
		return errors.New("unreadable, non-regular, oversized, or insecure file")
	}
	file, err := os.Open(name)
	if err != nil {
		return errors.New("cannot open file")
	}
	defer file.Close()
	dec := json.NewDecoder(io.LimitReader(file, 65537))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil {
		return errors.New("invalid JSON file")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return errors.New("invalid JSON file")
	}
	return nil
}
func newServer(c config, s secrets) (*http.Server, error) {
	if c.Listen == "" || c.TLSCert == "" || c.TLSKey == "" {
		return nil, errors.New("listen address and TLS files are required")
	}
	if _, _, e := net.SplitHostPort(c.Listen); e != nil {
		return nil, errors.New("invalid listen address")
	}
	key, e := base64.RawURLEncoding.DecodeString(s.SigningKey)
	if e != nil || len(key) < 32 {
		return nil, errors.New("invalid signing key")
	}
	g, e := gateway.New(c.WebDAVURL, s.Username, s.Password, key)
	if e != nil {
		return nil, errors.New("invalid gateway settings")
	}
	return &http.Server{Addr: c.Listen, Handler: g, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20}, nil
}
func run(args []string) error {
	f := flag.NewFlagSet("djhaibao-gateway", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	configPath := f.String("config", "", "path to gateway configuration")
	if f.Parse(args) != nil || f.NArg() != 0 {
		return errors.New("invalid arguments")
	}
	var c config
	if e := readJSONFile(*configPath, &c, false); e != nil {
		return fmt.Errorf("invalid configuration: %w", e)
	}
	var s secrets
	if e := readJSONFile(c.SecretsFile, &s, true); e != nil {
		return fmt.Errorf("invalid secrets file: %w", e)
	}
	info, e := os.Lstat(c.TLSKey)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("TLS key must be a private regular file")
	}
	server, e := newServer(c, s)
	if e != nil {
		return e
	}
	// The process does not log request URLs: they contain bearer capabilities.
	fmt.Println("experimental gateway starting")
	return server.ListenAndServeTLS(c.TLSCert, c.TLSKey)
}
func main() {
	if e := run(os.Args[1:]); e != nil {
		log.Print("gateway stopped: ", e)
		os.Exit(1)
	}
}
