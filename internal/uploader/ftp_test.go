package uploader

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	filedriver "github.com/goftp/file-driver"
	ftpserver "github.com/goftp/server"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

func startFTPServer(t *testing.T, root string) (port int, stop func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port = ln.Addr().(*net.TCPAddr).Port
	srv := ftpserver.NewServer(&ftpserver.ServerOpts{
		Factory:  &filedriver.FileDriverFactory{RootPath: root, Perm: ftpserver.NewSimplePerm("test", "test")},
		Auth:     &ftpserver.SimpleAuth{Name: "user", Password: "pass"},
		Hostname: "127.0.0.1",
		PublicIp: "127.0.0.1",
		Port:     port,
	})
	go func() { _ = srv.Serve(ln) }()
	return port, func() { _ = srv.Shutdown() }
}

func TestFTPTargetUploadStatAndMkdir(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startFTPServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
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

	if _, err := target.Stat(ctx, "/upload/nope.txt"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}

	local := filepath.Join(testutil.TempDir(t), "hello.txt")
	if err := os.WriteFile(local, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := target.Upload(ctx, local, "/upload/sub/hello.txt", UploadOptions{
		Size: 11, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(remoteRoot, "upload", "sub", "hello.txt"))
	if err != nil {
		t.Fatalf("read remote: %v", err)
	}
	if string(got) != "hello world" {
		t.Fatalf("remote content = %q", got)
	}

	rf, err := target.Stat(ctx, "/upload/sub/hello.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if rf.Size != 11 {
		t.Fatalf("remote size = %d", rf.Size)
	}

	// A second upload overwrites atomically and still verifies.
	if err := target.Upload(ctx, local, "/upload/sub/hello.txt", UploadOptions{
		Size: 11, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
}

func TestFTPUploadCompleteLoggedAtInfo(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startFTPServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5

	log := &recordingLogger{}
	target := newFTPTarget(cfg, "pass", log)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "hello.txt")
	if err := os.WriteFile(local, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, "/upload/hello.txt", UploadOptions{
		Size: 11, Atomic: false, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}

	if out := log.infoText(); !strings.Contains(out, "upload complete local=") {
		t.Fatalf("upload complete not logged at info: %q", out)
	}
}

func TestFTPTargetVerifyDetectsSizeMismatch(t *testing.T) {
	remoteRoot := testutil.TempDir(t)
	port, stop := startFTPServer(t, remoteRoot)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.ConnectTimeoutSeconds = 5

	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	local := filepath.Join(testutil.TempDir(t), "hello.txt")
	if err := os.WriteFile(local, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := target.Upload(ctx, local, "/hello.txt", UploadOptions{
		Size: 999, Atomic: true, StallTimeout: 5 * time.Second,
	})
	if err == nil {
		t.Fatal("expected size verification error")
	}
}
