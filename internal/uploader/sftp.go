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
	log        Logger

	mu     sync.Mutex
	conn   net.Conn
	ssh    *ssh.Client
	client *sftp.Client
}

func newSFTPTarget(cfg config.Remote, password, passphrase string, log Logger) (*sftpTarget, error) {
	return &sftpTarget{cfg: cfg, password: password, passphrase: passphrase, log: log}, nil
}

func (t *sftpTarget) debugf(format string, args ...any) {
	if t.log != nil {
		t.log.Debugf(format, args...)
	}
}

func (t *sftpTarget) infof(format string, args ...any) {
	if t.log != nil {
		t.log.Infof(format, args...)
	}
}

func (t *sftpTarget) addr() string {
	return net.JoinHostPort(t.cfg.Host, fmt.Sprintf("%d", t.cfg.Port))
}

func (t *sftpTarget) connect(ctx context.Context) (*sftp.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		t.debugf("connect: reuse cached SFTP connection to %s", t.addr())
		return t.client, nil
	}

	auth, err := t.authMethods()
	if err != nil {
		return nil, err
	}
	t.debugf("connect: dialing SFTP %s", t.addr())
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
	t.debugf("connected to SFTP %s", t.addr())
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
	t.debugf("closed SFTP connection to %s", t.addr())
}

func (t *sftpTarget) Stat(ctx context.Context, remotePath string) (RemoteFile, error) {
	c, err := t.connect(ctx)
	if err != nil {
		return RemoteFile{}, err
	}
	info, err := c.Stat(remotePath)
	if err != nil {
		if os.IsNotExist(err) {
			t.debugf("remote stat %s: not found", remotePath)
			return RemoteFile{}, ErrNotExist
		}
		return RemoteFile{}, fmt.Errorf("sftp stat %s: %w", remotePath, err)
	}
	t.debugf("remote stat %s: size=%d mtime=%s", remotePath, info.Size(), info.ModTime().Format(time.RFC3339))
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
	t.debugf("mkdir remote dir=%s", remoteDir)
	if err := c.MkdirAll(remoteDir); err != nil {
		return fmt.Errorf("sftp mkdirall %s: %w", remoteDir, err)
	}
	return nil
}

func (t *sftpTarget) Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	t.debugf("upload begin local=%s remote=%s size=%d atomic=%t stall=%s", localPath, remotePath, opts.Size, opts.Atomic, opts.StallTimeout)
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if err := t.MkdirAll(ctx, path.Dir(remotePath)); err != nil {
		return err
	}
	if opts.Atomic {
		temp := remotePath + ".ftpup-tmp"
		// Best-effort cleanup of a leftover temp from an earlier interrupted
		// run; the name is deterministic so a stale temp is recognizable.
		t.debugf("atomic upload: remove stale temp %s", temp)
		_ = c.Remove(temp)
		if err := t.store(ctx, c, localPath, temp, opts); err != nil {
			_ = c.Remove(temp)
			return err
		}
		if err := c.Rename(temp, remotePath); err != nil {
			t.debugf("atomic rename %s -> %s failed (%v); falling back to direct overwrite", temp, remotePath, err)
			_ = c.Remove(temp)
			if err2 := t.store(ctx, c, localPath, remotePath, opts); err2 != nil {
				return err2
			}
		} else {
			t.debugf("atomic rename ok %s -> %s", temp, remotePath)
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

	t.debugf("upload store begin local=%s remote=%s size=%d", localPath, remotePath, opts.Size)
	pr := newProgressReader(f)
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := startWatchdog(actx, opts.StallTimeout, pr, cancel, t.closeConn, t.log,
		fmt.Sprintf("local=%s remote=%s", localPath, remotePath))
	defer w.Close()

	reporter := startProgressReporter(actx, t.log, localPath, remotePath, opts.Size, pr, 30*time.Second)
	defer reporter.Close()

	buf := make([]byte, 64*1024)
	started := time.Now()
	if _, err := io.CopyBuffer(rf, pr, buf); err != nil {
		t.debugf("sftp transfer interrupted remote=%s: %v", remotePath, err)
		return classify(err, w)
	}
	if err := rf.Close(); err != nil {
		t.debugf("sftp transfer interrupted while closing remote=%s: %v", remotePath, err)
		return classify(err, w)
	}
	elapsed := time.Since(started)
	rate := float64(0)
	if secs := elapsed.Seconds(); secs > 0 {
		rate = float64(pr.bytes()) / secs
	}
	t.infof("upload complete local=%s remote=%s percent=%d bytes=%d elapsed=%s rate=%s",
		localPath, remotePath, percentOf(pr.bytes(), opts.Size), pr.bytes(), elapsed.Round(time.Millisecond), formatRate(rate))
	return nil
}

func (t *sftpTarget) verify(ctx context.Context, remotePath string, expected int64) error {
	t.debugf("verify start remote=%s expected=%d retries=%d", remotePath, expected, t.cfg.VerifyRetries)
	if err := verifyRemote(ctx, t.Stat, remotePath, expected, t.cfg.VerifyRetries); err != nil {
		t.debugf("verify failed remote=%s: %v", remotePath, err)
		return err
	}
	t.debugf("verify ok remote=%s size=%d", remotePath, expected)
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
