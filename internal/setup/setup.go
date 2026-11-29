// Package setup hosts the temporary, authenticated installation wizard.
package setup

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wofagh/djhaibao/internal/server"
)

//go:embed web/index.html
var wizard []byte

type InstallRequest struct {
	InstallDir    string `json:"install_dir"`
	DataDir       string `json:"data_dir"`
	Port          int    `json:"port"`
	AdminPassword string `json:"admin_password"`
	LocalPath     string `json:"local_path"`
	DAVURL        string `json:"dav_url"`
	DAVUser       string `json:"dav_user"`
	DAVPassword   string `json:"dav_password"`
}
type Installer struct {
	Code       string
	System     string
	Executable string
	ServiceDir string
	RunCommand func(context.Context, string, ...string) error
	WaitReady  func(context.Context, int, []byte, string) error
	Done       chan struct{}
	SetupPort  int
	mu         sync.Mutex
	installed  bool
}

var safeInstallPath = regexp.MustCompile(`^/[A-Za-z0-9_./+-]+$`)

func validate(r InstallRequest) error {
	if !safeInstallPath.MatchString(r.InstallDir) || filepath.Clean(r.InstallDir) != r.InstallDir || r.InstallDir == "/" {
		return errors.New("安装目录必须为规范的绝对路径，且只能包含英文字母、数字、/、点、下划线、加号和连字符")
	}
	if !filepath.IsAbs(r.DataDir) || filepath.Clean(r.DataDir) != r.DataDir {
		return errors.New("数据目录必须是规范的绝对路径")
	}
	if r.Port < 1 || r.Port > 65535 {
		return errors.New("服务端口无效或与安装端口冲突")
	}
	if len(r.AdminPassword) < 12 || len(r.AdminPassword) > 1024 {
		return errors.New("管理员密码须为 12 至 1024 字节")
	}
	if r.LocalPath == "" && r.DAVURL == "" {
		return errors.New("至少配置一个本地或 WebDAV 媒体目录")
	}
	if r.LocalPath != "" {
		if !filepath.IsAbs(r.LocalPath) {
			return errors.New("本地媒体目录须为绝对路径")
		}
		st, e := os.Stat(r.LocalPath)
		if e != nil || !st.IsDir() {
			return errors.New("本地媒体目录不存在或不可访问")
		}
	}
	if r.DAVURL != "" {
		u, e := url.Parse(r.DAVURL)
		if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("WebDAV 地址无效或包含凭据、查询参数")
		}
		if (r.DAVUser == "") != (r.DAVPassword == "") {
			return errors.New("WebDAV 用户名和密码必须同时填写")
		}
		if r.DAVUser != "" && u.Scheme != "https" {
			return errors.New("带账号密码的 WebDAV 必须使用 HTTPS")
		}
	}
	return nil
}
func detect() (string, string, error) {
	if st, e := os.Stat("/run/systemd/system"); e == nil && st.IsDir() {
		return "systemd", "/etc/systemd/system", nil
	}
	if _, e := os.Stat("/sbin/procd"); e == nil {
		return "procd", "/etc/init.d", nil
	}
	return "", "", errors.New("不支持的系统：需要 systemd 或 OpenWrt procd")
}
func Run(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	listen := fs.String("listen", ":8097", "temporary HTTPS setup address")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if os.Geteuid() != 0 {
		return errors.New("安装向导需要管理员权限，请使用 sudo 或 root 启动")
	}
	kind, dir, e := detect()
	if e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	b := make([]byte, 24)
	if _, e = rand.Read(b); e != nil {
		return e
	}
	code := base64.RawURLEncoding.EncodeToString(b)
	cert, key, e := certificate()
	if e != nil {
		return e
	}
	pair, e := tls.X509KeyPair(cert, key)
	if e != nil {
		return e
	}
	a := &Installer{Code: code, System: kind, Executable: exe, ServiceDir: dir, RunCommand: runCommand, WaitReady: waitReady, Done: make(chan struct{})}
	ln, e := net.Listen("tcp", *listen)
	if e != nil {
		return e
	}
	a.SetupPort, _ = strconv.Atoi(portOf(ln.Addr()))
	fmt.Printf("\n临时安装页面: https://<设备IP>:%s/\n用户名: setup\n一次性密码: %s\n自签名证书需要浏览器手动确认。仅在可信网络安装。\n", portOf(ln.Addr()), code)
	h := &http.Server{Handler: a, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 1 << 20, TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
	go func() {
		<-a.Done
		time.Sleep(time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.Shutdown(ctx)
	}()
	err := h.ServeTLS(ln, "", "")
	if errors.Is(err, http.ErrServerClosed) {
		fmt.Println("安装向导已退出，可以删除临时安装器。 ")
		return nil
	}
	return err
}
func portOf(a net.Addr) string {
	_, p, e := net.SplitHostPort(a.String())
	if e != nil {
		return "8097"
	}
	return p
}
func runCommand(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}
func certificate() ([]byte, []byte, error) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, nil, e
	}
	n, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return nil, nil, e
	}
	now := time.Now()
	t := &x509.Certificate{SerialNumber: n, Subject: pkix.Name{CommonName: "DJ Haibao local"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}}
	ifaces, _ := net.InterfaceAddrs()
	for _, v := range ifaces {
		if ipnet, ok := v.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
			t.IPAddresses = append(t.IPAddresses, ipnet.IP)
		}
	}
	der, e := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if e != nil {
		return nil, nil, e
	}
	private, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return nil, nil, e
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), nil
}
func (a *Installer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	u, p, ok := r.BasicAuth()
	if !ok || subtle.ConstantTimeCompare([]byte(u), []byte("setup")) != 1 || subtle.ConstantTimeCompare([]byte(p), []byte(a.Code)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="djhaibao setup"`)
		http.Error(w, "authentication required", 401)
		return
	}
	if r.Method == "POST" {
		origin := r.Header.Get("Origin")
		if origin != "" {
			o, e := url.Parse(origin)
			if e != nil || o.Scheme != "https" || !strings.EqualFold(o.Host, r.Host) {
				http.Error(w, "cross-origin request rejected", 403)
				return
			}
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "application/json required", 415)
			return
		}
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(wizard)
	case r.Method == "GET" && r.URL.Path == "/api/directories":
		a.browse(w, r)
	case r.Method == "POST" && r.URL.Path == "/api/install":
		var v InstallRequest
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&v) != nil {
			reply(w, 400, "请求格式错误")
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.installed {
			reply(w, 409, "已安装；请关闭安装器")
			return
		}
		if e := validate(v); e != nil {
			reply(w, 400, e.Error())
			return
		}
		if v.Port == a.SetupPort {
			reply(w, 400, "服务端口不能与安装端口相同")
			return
		}
		if e := a.install(r.Context(), v); e != nil {
			reply(w, 500, e.Error())
			return
		}
		a.installed = true
		reply(w, 200, "安装完成，服务已启动；临时安装器即将自动退出，可以删除。")
		if a.Done != nil {
			close(a.Done)
		}
	default:
		http.NotFound(w, r)
	}
}
func reply(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}
func (a *Installer) browse(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p = "/"
	}
	if !filepath.IsAbs(p) {
		reply(w, 400, "路径必须为绝对路径")
		return
	}
	p = filepath.Clean(p)
	entries, e := os.ReadDir(p)
	if e != nil {
		reply(w, 400, "目录不可读取")
		return
	}
	names := make([]string, 0)
	for _, ent := range entries {
		if ent.IsDir() && len(names) < 1000 {
			names = append(names, ent.Name())
		}
	}
	sort.Strings(names)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"path": p, "directories": names})
}
func writeNew(name string, b []byte, mode os.FileMode) error {
	f, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = f.Write(b)
	return e
}
func (a *Installer) install(ctx context.Context, r InstallRequest) error {
	servicePath := filepath.Join(a.ServiceDir, "djhaibao.service")
	if a.System == "procd" {
		servicePath = filepath.Join(a.ServiceDir, "djhaibao")
	}
	if _, e := os.Lstat(servicePath); e == nil {
		return errors.New("服务已存在，拒绝覆盖")
	} else if !os.IsNotExist(e) {
		return errors.New("无法检查已有服务")
	}
	if e := os.Mkdir(r.InstallDir, 0755); e != nil {
		return errors.New("安装目录必须不存在，且其父目录必须存在；未覆盖任何内容")
	}
	fail := func() error {
		return errors.New("安装失败；请检查安装目录与系统服务状态，未自动删除已写入文件")
	}
	src, e := os.Open(a.Executable)
	if e != nil {
		return fail()
	}
	dst, e := os.OpenFile(filepath.Join(r.InstallDir, "djhaibao"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
	if e != nil {
		src.Close()
		return fail()
	}
	_, e = io.Copy(dst, src)
	ce := dst.Close()
	src.Close()
	if e != nil || ce != nil {
		return fail()
	}
	cert, key, e := certificate()
	if e != nil {
		return fail()
	}
	certPath := filepath.Join(r.InstallDir, "server.crt")
	keyPath := filepath.Join(r.InstallDir, "server.key")
	if writeNew(certPath, cert, 0644) != nil || writeNew(keyPath, key, 0600) != nil {
		return fail()
	}
	cfg := server.Config{Listen: net.JoinHostPort("0.0.0.0", strconv.Itoa(r.Port)), DataDir: r.DataDir, TLSCert: certPath, TLSKey: keyPath}
	secrets := map[string]string{"DJHAIBAO_PASSWORD": r.AdminPassword}
	if r.LocalPath != "" {
		cfg.Libraries = append(cfg.Libraries, server.Library{ID: "local", Name: "本地媒体", Type: "local", Root: r.LocalPath})
	}
	if r.DAVURL != "" {
		l := server.Library{ID: "remote", Name: "WebDAV 媒体", Type: "webdav", Root: r.DAVURL}
		if r.DAVUser != "" {
			l.UsernameEnv = "DJHAIBAO_DAV_USER"
			l.PasswordEnv = "DJHAIBAO_DAV_PASSWORD"
			secrets[l.UsernameEnv] = r.DAVUser
			secrets[l.PasswordEnv] = r.DAVPassword
		}
		cfg.Libraries = append(cfg.Libraries, l)
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if writeNew(filepath.Join(r.InstallDir, "config.json"), b, 0600) != nil {
		return fail()
	}
	b, _ = json.Marshal(secrets)
	if writeNew(filepath.Join(r.InstallDir, "secrets.json"), b, 0600) != nil {
		return fail()
	}
	binary := filepath.Join(r.InstallDir, "djhaibao")
	conf := filepath.Join(r.InstallDir, "config.json")
	secret := filepath.Join(r.InstallDir, "secrets.json")
	var service string
	mode := os.FileMode(0644)
	if a.System == "systemd" {
		service = fmt.Sprintf("[Unit]\nDescription=DJ Haibao media service (development preview)\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=%s -config %s -secrets %s\nRestart=on-failure\nUMask=0077\nNoNewPrivileges=true\n\n[Install]\nWantedBy=multi-user.target\n", binary, conf, secret)
	} else if a.System == "procd" {
		mode = 0755
		service = fmt.Sprintf("#!/bin/sh /etc/rc.common\nSTART=95\nUSE_PROCD=1\nstart_service() {\n procd_open_instance\n procd_set_param command %s -config %s -secrets %s\n procd_set_param respawn\n procd_close_instance\n}\n", binary, conf, secret)
	} else {
		return fail()
	}
	if writeNew(servicePath, []byte(service), mode) != nil {
		return fail()
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if a.System == "systemd" {
		if a.RunCommand(ctx, "systemctl", "daemon-reload") != nil || a.RunCommand(ctx, "systemctl", "enable", "--now", "djhaibao.service") != nil || a.RunCommand(ctx, "systemctl", "is-active", "--quiet", "djhaibao.service") != nil {
			return errors.New("文件已写入，但服务启动失败；请检查系统服务日志，不要删除安装目录")
		}
	} else {
		if a.RunCommand(ctx, servicePath, "enable") != nil || a.RunCommand(ctx, servicePath, "start") != nil {
			return errors.New("文件已写入，但服务启动失败；请检查系统服务日志，不要删除安装目录")
		}
	}
	if a.WaitReady == nil || a.WaitReady(ctx, r.Port, cert, r.AdminPassword) != nil {
		return errors.New("服务已注册，但网页未通过就绪检查；请检查系统服务日志，不要删除安装目录")
	}
	return nil
}

// waitReady pins the freshly created certificate and verifies the actual web API,
// not merely systemd's process-start notification.
func waitReady(ctx context.Context, port int, cert []byte, password string) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(cert) {
		return errors.New("invalid certificate")
	}
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	for {
		req, e := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("https://127.0.0.1:%d/api/status", port), nil)
		if e != nil {
			return e
		}
		req.SetBasicAuth("admin", password)
		if resp, e := client.Do(req); e == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("service did not become ready")
		case <-time.After(200 * time.Millisecond):
		}
	}
}
