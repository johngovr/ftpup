package uploader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/johngovr/ftpup/internal/config"
)

type sftpTarget struct {
	cfg        config.Remote
	password   string
	passphrase string

	mu     sync.Mutex
	conn   net.Conn
	ssh    *ssh.Client
	client *sftp.Client
}

func newSFTPTarget(cfg config.Remote, password, passphrase string) (*sftpTarget, error) {
	return &sftpTarget{cfg: cfg, password: password, passphrase: passphrase}, nil
}

func (t *sftpTarget) addr() string {
	return net.JoinHostPort(t.cfg.Host, fmt.Sprintf("%d", t.cfg.Port))
}

func (t *sftpTarget) connect(ctx context.Context) (*sftp.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		return t.client, nil
	}

	auth, err := t.authMethods()
	if err != nil {
		return nil, err
	}
	sshCfg := &ssh.ClientConfig{
		User:            t.cfg.User,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // D4: intentionally skipped
		Timeout:         t.cfg.ConnectTimeout(),
	}

	dialer := &net.Dialer{Timeout: t.cfg.ConnectTimeout()}
	conn, err := dialer.DialContext(ctx, "tcp", t.addr())
	if err != nil {
		return nil, classify(err, nil)
	}
	_ = conn.SetDeadline(time.Now().Add(t.cfg.ConnectTimeout()))
	sconn, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), sshCfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ssh handshake: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	scConn := ssh.NewClient(sconn, chans, reqs)
	sc, err := sftp.NewClient(scConn)
	if err != nil {
		_ = sconn.Close()
		return nil, fmt.Errorf("sftp session: %w", err)
	}
	t.conn = conn
	t.ssh = scConn
	t.client = sc
	return sc, nil
}

func (t *sftpTarget) authMethods() ([]ssh.AuthMethod, error) {
	if t.cfg.Auth == "key" {
		raw, err := os.ReadFile(t.cfg.KeyPath)
		if err != nil {
			return nil, fmt.Errorf("read private key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(raw)
		if err != nil {
			var pm *ssh.PassphraseMissingError
			if errors.As(err, &pm) {
				if t.passphrase == "" {
					return nil, fmt.Errorf("private key is encrypted but %s is not set", t.cfg.KeyPassphraseEnv)
				}
				signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(t.passphrase))
				if err != nil {
					return nil, fmt.Errorf("parse private key: %w", err)
				}
			} else {
				return nil, fmt.Errorf("parse private key: %w", err)
			}
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	return []ssh.AuthMethod{ssh.Password(t.password)}, nil
}

func (t *sftpTarget) closeConn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		_ = t.client.Close()
	}
	if t.ssh != nil {
		_ = t.ssh.Close()
	}
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.client, t.ssh, t.conn = nil, nil, nil
}

func (t *sftpTarget) Stat(ctx context.Context, remotePath string) (RemoteFile, error) {
	c, err := t.connect(ctx)
	if err != nil {
		return RemoteFile{}, err
	}
	info, err := c.Stat(remotePath)
	if err != nil {
		if os.IsNotExist(err) {
			return RemoteFile{}, ErrNotExist
		}
		return RemoteFile{}, fmt.Errorf("sftp stat %s: %w", remotePath, err)
	}
	return RemoteFile{Size: info.Size(), ModTime: info.ModTime()}, nil
}

func (t *sftpTarget) MkdirAll(ctx context.Context, remoteDir string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	remoteDir = path.Clean(strings.ReplaceAll(remoteDir, "\\", "/"))
	if remoteDir == "." || remoteDir == "/" || remoteDir == "" {
		return nil
	}
	if err := c.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("sftp mkdirall %s: %w", remoteDir, err)
	}
	return nil
}

func (t *sftpTarget) Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if err := t.MkdirAll(ctx, path.Dir(remotePath)); err != nil {
		return err
	}
	if opts.Atomic {
		temp := remotePath + ".ftpup-tmp-" + tempSuffix()
		if err := t.store(ctx, c, localPath, temp, opts); err != nil {
			_ = c.Remove(temp)
			return err
		}
		if err := c.Rename(temp, remotePath); err != nil {
			_ = c.Remove(temp)
			if err2 := t.store(ctx, c, localPath, remotePath, opts); err2 != nil {
				return err2
			}
		}
		return t.verify(ctx, remotePath, opts.Size)
	}
	if err := t.store(ctx, c, localPath, remotePath, opts); err != nil {
		return err
	}
	return t.verify(ctx, remotePath, opts.Size)
}

func (t *sftpTarget) store(ctx context.Context, c *sftp.Client, localPath, remotePath string, opts UploadOptions) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	rf, err := c.Create(remotePath)
	if err != nil {
		return fmt.Errorf("create remote file: %w", err)
	}
	defer rf.Close()

	pr := newProgressReader(f)
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := startWatchdog(actx, opts.StallTimeout, pr, cancel, t.closeConn)
	defer w.Close()

	buf := make([]byte, 64*1024)
	if _, err := io.CopyBuffer(rf, pr, buf); err != nil {
		return classify(err, w)
	}
	if err := rf.Close(); err != nil {
		return classify(err, w)
	}
	return nil
}

func (t *sftpTarget) verify(ctx context.Context, remotePath string, expected int64) error {
	if expected < 0 {
		return nil
	}
	f, err := t.Stat(ctx, remotePath)
	if err != nil {
		return fmt.Errorf("verify upload: %w", err)
	}
	if f.Size != expected {
		return fmt.Errorf("verify upload: remote size %d != local size %d", f.Size, expected)
	}
	return nil
}

func (t *sftpTarget) Rename(ctx context.Context, from, to string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if err := c.Rename(from, to); err != nil {
		return fmt.Errorf("%w: %v", ErrRenameUnsupported, err)
	}
	return nil
}

func (t *sftpTarget) Close() error {
	t.closeConn()
	return nil
}
