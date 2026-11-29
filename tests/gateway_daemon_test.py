"""Isolated end-to-end test; requires test binaries and a test certificate."""

import base64, hashlib, hmac, json, os, pathlib, shutil, socket, ssl, subprocess, tempfile, time, urllib.request, urllib.error
B = pathlib.Path(os.environ['DJ_TEST_CERT_DIR'])
daemon = os.environ['DJ_TEST_GATEWAY_BIN']
davbin = os.environ['DJ_TEST_GOWEBDAV']
temp = tempfile.TemporaryDirectory()
root = pathlib.Path(temp.name)
media = root / 'media'
media.mkdir()
(media / '测试.mp4').write_bytes(b'0123456789')
cert = root / 'cert.pem'
tlskey = root / 'tls-key.pem'
shutil.copyfile(B / 'test-cert.pem', cert)
shutil.copyfile(B / 'test-key.pem', tlskey)
tlskey.chmod(384)

def port():
    s = socket.socket()
    s.bind(('127.0.0.1', 0))
    p = s.getsockname()[1]
    s.close()
    return p
davport, gwport = (port(), port())
key = bytes(range(32))
key64 = base64.urlsafe_b64encode(key).decode().rstrip('=')
secret = root / 'secrets.json'
secret.write_text(json.dumps({'username': 'test-user', 'password': 'test-password', 'signing_key': key64}))
secret.chmod(384)
cfg = root / 'config.json'
cfg.write_text(json.dumps({'listen': f'127.0.0.1:{gwport}', 'webdav_url': f'http://127.0.0.1:{davport}/', 'tls_cert': str(cert), 'tls_key': str(tlskey), 'secrets_file': str(secret)}))
dav = subprocess.Popen([davbin, '-http', f'127.0.0.1:{davport}', '-dir', str(media), '-user', 'test-user', '-password', 'test-password', '-read-only'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
log = root / 'gateway.log'
logfile = log.open('w+')
gw = subprocess.Popen([daemon, '-config', str(cfg)], stdout=logfile, stderr=logfile)
ctx = ssl.create_default_context(cafile=str(cert))
base = f'https://127.0.0.1:{gwport}/v1/media/'

def token(path, exp):
    raw = json.dumps({'p': path, 'e': exp}, ensure_ascii=False, separators=(',', ':')).encode()
    enc = lambda b: base64.urlsafe_b64encode(b).decode().rstrip('=')
    p = enc(raw)
    return p + '.' + enc(hmac.new(key, p.encode(), hashlib.sha256).digest())

def req(url, method='GET', headers=None):
    try:
        with urllib.request.urlopen(urllib.request.Request(url, method=method, headers=headers or {}), context=ctx, timeout=3) as r:
            return (r.status, r.read(), dict(r.headers))
    except urllib.error.HTTPError as e:
        return (e.code, e.read(), dict(e.headers))
try:
    for i in range(100):
        try:
            if req(base + 'invalid')[0] == 403:
                break
        except (OSError, urllib.error.URLError):
            time.sleep(0.1)
    else:
        raise RuntimeError('gateway did not start')
    tok = token('测试.mp4', int(time.time()) + 3600)
    u = base + tok
    status, data, headers = req(u, headers={'Range': 'bytes=2-5'})
    assert (status, data, headers.get('Content-Range')) == (206, b'2345', 'bytes 2-5/10'), (status, data, headers)
    assert req(u, 'HEAD')[0] == 200
    assert req(u, 'DELETE')[0] == 405
    assert req(base + tok + 'x')[0] == 403
    assert req(base + token('测试.mp4', int(time.time()) - 1))[0] == 403
    assert (media / '测试.mp4').read_bytes() == b'0123456789'
    logfile.flush()
    text = log.read_text()
    assert tok not in text and 'test-password' not in text and (key64 not in text)
    print('DJHAIBAO_GATEWAY_DAEMON_VM_PASS: TLS, GoWebDav basic auth, signed Range, HEAD, invalid/expired links, read-only, log redaction', flush=True)
finally:
    gw.terminate()
    dav.terminate()
    gw.wait(timeout=5)
    dav.wait(timeout=5)
    logfile.close()
    temp.cleanup()
