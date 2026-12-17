package uploader

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	filedriver "github.com/goftp/file-driver"
	ftpserver "github.com/goftp/server"
	"github.com/jlaffaye/ftp"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

func writeTestCert(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "ftpup-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(dir, "cert.pem")
	cf, err := os.Create(certFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := pem.Encode(cf, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		t.Fatal(err)
	}
	if err := cf.Close(); err != nil {
		t.Fatal(err)
	}
	keyFile = filepath.Join(dir, "key.pem")
	kf, err := os.Create(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := pem.Encode(kf, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}); err != nil {
		t.Fatal(err)
	}
	if err := kf.Close(); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

// startTLSServer starts a goftp server that requires explicit AUTH TLS on the
// control connection and TLS on data connections.
func startTLSServer(t *testing.T, root string) (port int, stop func()) {
	t.Helper()
	certFile, keyFile := writeTestCert(t, testutil.TempDir(t))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port = ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	srv := ftpserver.NewServer(&ftpserver.ServerOpts{
		Factory:      &filedriver.FileDriverFactory{RootPath: root, Perm: ftpserver.NewSimplePerm("test", "test")},
		Auth:         &ftpserver.SimpleAuth{Name: "user", Password: "pass"},
		Hostname:     "127.0.0.1",
		PublicIp:     "127.0.0.1",
		Port:         port,
		TLS:          true,
		ExplicitFTPS: true,
		CertFile:     certFile,
		KeyFile:      keyFile,
	})
	go func() { _ = srv.ListenAndServe() }()

	// Wait for the listener to accept connections before the test dials it.
	deadline := time.Now().Add(3 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("TLS test server did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return port, func() { _ = srv.Shutdown() }
}

// TestFTPTargetExplicitTLSUpload guards against regressing the data-connection
// TLS wrapping: jlaffaye/ftp skips TLS for connections produced by a custom
// dial function, which ftpup uses to keep a handle for the stall watchdog.
// goftp/server always requires AUTH TLS, so only explicit TLS can be exercised
// against it.
func TestFTPTargetExplicitTLSUpload(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startTLSServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftps"
	cfg.TLS = "explicit"
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "tls.txt")
	if err := os.WriteFile(local, []byte("hello tls"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, "/upload/tls.txt", UploadOptions{
		Size: 9, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload over explicit TLS: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(remoteRoot, "upload", "tls.txt"))
	if err != nil {
		t.Fatalf("read remote: %v", err)
	}
	if string(got) != "hello tls" {
		t.Fatalf("remote content = %q", got)
	}
}

type recordingLogger struct {
	mu       sync.Mutex
	warnings []string
	infos    []string
}

func (l *recordingLogger) Debugf(format string, args ...any) {}

func (l *recordingLogger) Infof(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.infos = append(l.infos, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) Warnf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warnings = append(l.warnings, fmt.Sprintf(format, args...))
}

func (l *recordingLogger) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.warnings, "\n")
}

func (l *recordingLogger) infoText() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.infos, "\n")
}

func uploadTestFile(t *testing.T, cfg config.Remote, log Logger, remotePath string) {
	t.Helper()
	target := newFTPTarget(cfg, "pass", log)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "auto.txt")
	if err := os.WriteFile(local, []byte("hello auto"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, remotePath, UploadOptions{
		Size: 10, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}
}

func TestFTPTargetExplicitIfAvailableUsesTLS(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startTLSServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
	cfg.TLS = config.TLSExplicitIfAvailable
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	log := &recordingLogger{}
	uploadTestFile(t, cfg, log, "/upload/auto.txt")
	got, err := os.ReadFile(filepath.Join(remoteRoot, "upload", "auto.txt"))
	if err != nil {
		t.Fatalf("read remote: %v", err)
	}
	if string(got) != "hello auto" {
		t.Fatalf("remote content = %q", got)
	}
	if log.text() != "" {
		t.Fatalf("unexpected plaintext fallback: %s", log.text())
	}
}

func TestFTPTargetExplicitIfAvailableFallsBackToPlaintext(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startFTPServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
	cfg.TLS = config.TLSExplicitIfAvailable
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	log := &recordingLogger{}
	uploadTestFile(t, cfg, log, "/upload/plain.txt")
	got, err := os.ReadFile(filepath.Join(remoteRoot, "upload", "plain.txt"))
	if err != nil {
		t.Fatalf("read remote: %v", err)
	}
	if string(got) != "hello auto" {
		t.Fatalf("remote content = %q", got)
	}
	if !strings.Contains(log.text(), "falling back to plaintext FTP") {
		t.Fatalf("missing fallback warning: %q", log.text())
	}
}

func TestFTPTargetRequiredTLSDoesNotFallBack(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startFTPServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftps"
	cfg.TLS = config.TLSExplicit
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := target.Stat(ctx, "/nope.txt"); err == nil {
		t.Fatal("expected ftps to fail against a plaintext-only server")
	}
}

func TestFTPTargetTLSConfigCapsTLS12(t *testing.T) {
	cfg := config.Defaults().Remote
	cfg.Host = "example.com"
	target := newFTPTarget(cfg, "pass", nil)
	tc := target.tlsConfig()
	if tc.MinVersion != tls.VersionTLS12 || tc.MaxVersion != tls.VersionTLS12 {
		t.Fatalf("tls config versions = min %x max %x, want TLS 1.2 only", tc.MinVersion, tc.MaxVersion)
	}
	if tc.ClientSessionCache == nil {
		t.Fatal("tls config must share a client session cache between control and data connections")
	}
	// Same target must hand out the same config (shared session state).
	if target.tlsConfig() != tc {
		t.Fatal("tlsConfig must be built once per target")
	}
}

func TestIsAuthTLSUnavailable(t *testing.T) {
	if !isAuthTLSUnavailable(&textproto.Error{Code: 500, Msg: "unknown command"}) {
		t.Fatal("500 should be treated as AUTH TLS unavailable")
	}
	if !isAuthTLSUnavailable(&textproto.Error{Code: 530, Msg: "please login"}) {
		t.Fatal("530 should be treated as AUTH TLS unavailable")
	}
	if isAuthTLSUnavailable(&textproto.Error{Code: 421, Msg: "service not available"}) {
		t.Fatal("temporary 4xx must not trigger fallback")
	}
	if isAuthTLSUnavailable(fmt.Errorf("tls handshake: %w", errTestHandshake)) {
		t.Fatal("TLS handshake errors must not trigger fallback")
	}
}

var errTestHandshake = errors.New("bad certificate")

// TestConnDeadInvalidatesConnection: after a connection-level failure (peer
// closed the control connection), the cached connection must be dropped so the
// next operation reconnects instead of failing forever (F1).
func TestConnDeadInvalidatesConnection(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startTLSServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftps"
	cfg.TLS = "explicit"
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "a.txt")
	if err := os.WriteFile(local, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, "/upload/a.txt", UploadOptions{
		Size: 5, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}

	// Simulate the server closing the control connection: the cached
	// client must be invalidated on the next connection-level failure so
	// the operation reconnects instead of failing forever.
	target.mu.Lock()
	c := target.client
	target.mu.Unlock()
	if err := c.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}

	if _, err := target.Stat(ctx, "/upload/a.txt"); err == nil {
		t.Fatal("expected Stat to fail once after the control connection died")
	} else {
		t.Logf("first Stat error (expected): %v", err)
	}
	rf, err := target.Stat(ctx, "/upload/a.txt")
	if err != nil {
		t.Fatalf("Stat after reconnect: %v", err)
	}
	if rf.Size != 5 {
		t.Fatalf("size = %d", rf.Size)
	}
}

// TestAtomicUploadReplacesStaleTemp: a leftover .ftpup-tmp from an earlier
// interrupted run must be removed before the atomic upload (F2).
func TestAtomicUploadReplacesStaleTemp(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startTLSServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftps"
	cfg.TLS = "explicit"
	cfg.InsecureSkipVerify = true
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5
	cfg.Passive = true

	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "b.txt")
	if err := os.WriteFile(local, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, "/upload/b.txt", UploadOptions{
		Size: 5, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("first upload: %v", err)
	}

	// Plant a stale temp like an interrupted earlier run would leave.
	dial, err := ftp.Dial(net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port)),
		ftp.DialWithTimeout(5*time.Second),
		ftp.DialWithExplicitTLS(&tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}))
	if err := dial.Login(cfg.User, "pass"); err != nil {
		t.Fatal(err)
	}
	if err := dial.Stor("/upload/b.txt.ftpup-tmp", strings.NewReader("stale junk")); err != nil {
		t.Fatal(err)
	}
	_ = dial.Quit()

	if err := target.Upload(ctx, local, "/upload/b.txt", UploadOptions{
		Size: 5, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("second upload: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(remoteRoot, "upload", "b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "first" {
		t.Fatalf("remote content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(remoteRoot, "upload", "b.txt.ftpup-tmp")); !os.IsNotExist(err) {
		t.Fatalf("stale temp still present: %v", err)
	}
}
