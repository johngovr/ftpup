package uploader

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

func startSFTPServer(t *testing.T, root string) (port int, stop func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	serverCfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if meta.User() == "user" && string(pass) == "pass" {
				return nil, nil
			}
			return nil, errors.New("invalid credentials")
		},
	}
	serverCfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSFTPConn(conn, serverCfg, root)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

func serveSFTPConn(conn net.Conn, cfg *ssh.ServerConfig, root string) {
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "only session is supported")
			continue
		}
		ch, requests, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range requests {
				ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
				_ = req.Reply(ok, nil)
				if ok {
					srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
					if err != nil {
						return
					}
					_ = srv.Serve()
					_ = srv.Close()
				}
			}
		}()
	}
}

func TestSFTPTargetUploadStatAndMkdir(t *testing.T) {
	root := testutil.TempDir(t)
	port, stop := startSFTPServer(t, root)
	defer stop()

	cfg := config.Defaults().Remote
	cfg.Protocol = "sftp"
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.Auth = "password"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 5

	target, err := newSFTPTarget(cfg, "pass", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := target.Stat(ctx, "upload/nope.txt"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}

	local := filepath.Join(testutil.TempDir(t), "hello.txt")
	if err := os.WriteFile(local, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := target.Upload(ctx, local, "upload/sub/hello.txt", UploadOptions{
		Size: 11, Atomic: true, StallTimeout: 5 * time.Second,
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, "upload", "sub", "hello.txt"))
	if err != nil {
		t.Fatalf("read remote: %v", err)
	}
	if string(got) != "hello world" {
		t.Fatalf("remote content = %q", got)
	}
	rf, err := target.Stat(ctx, "upload/sub/hello.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if rf.Size != 11 {
		t.Fatalf("remote size = %d", rf.Size)
	}
}

func TestSFTPAuthMethods(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(testutil.TempDir(t), "id_ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.Defaults().Remote
	cfg.Auth = "key"
	cfg.KeyPath = keyPath
	target := &sftpTarget{cfg: cfg}
	methods, err := target.authMethods()
	if err != nil {
		t.Fatalf("authMethods: %v", err)
	}
	if len(methods) != 1 {
		t.Fatalf("methods = %d", len(methods))
	}
}
