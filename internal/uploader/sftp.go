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

func (t *sftpTarget) responseTimeout() time.Duration {
	return responseTimeout(t.cfg.ResponseTimeout(), t.cfg.ConnectTimeout())
}

func (t *sftpTarget) connectTimeout() time.Duration {
	if d := t.cfg.ConnectTimeout(); d > 0 {
		return d
	}
	return t.responseTimeout()
}

// opDeadline computes the response deadline for one control operation.
func (t *sftpTarget) opDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(t.responseTimeout())
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return deadline
}

func (t *sftpTarget) connect(ctx context.Context) (*sftp.Client, net.Conn, error) {
	t.mu.Lock()
	if t.client != nil {
		c, conn := t.client, t.conn
		t.mu.Unlock()
		t.debugf("connect: reuse cached SFTP connection to %s", t.addr())
		return c, conn, nil
	}
	t.mu.Unlock()

	auth, err := t.authMethods()
	if err != nil {
		return nil, nil, err
	}
	t.debugf("connect: dialing SFTP %s", t.addr())
	connectTimeout := t.connectTimeout()
	sshCfg := &ssh.ClientConfig{
		User:            t.cfg.User,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // D4: intentionally skipped
		Timeout:         connectTimeout,
	}

	dialer := &net.Dialer{Timeout: connectTimeout}
	dialCtx, cancelDial := context.WithTimeout(ctx, connectTimeout)
	conn, err := dialer.DialContext(dialCtx, "tcp", t.addr())
	cancelDial()
	if err != nil {
		return nil, nil, classify(err, nil)
	}

	// Bound the SSH handshake and SFTP session setup by the response timeout
	// (or the caller's earlier deadline). Cancellation closes the socket so
	// the blocking handshake returns immediately.
	deadline := t.opDeadline(ctx)
	_ = conn.SetDeadline(deadline)
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })

	sconn, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), sshCfg)
	if err != nil {
		stopClose()
		_ = conn.Close()
		return nil, nil, handshakeError(ctx, deadline, fmt.Errorf("ssh handshake: %w", err))
	}
	scConn := ssh.NewClient(sconn, chans, reqs)
	sc, err := sftp.NewClient(scConn)
	if err != nil {
		stopClose()
		_ = scConn.Close()
		_ = conn.Close()
		return nil, nil, handshakeError(ctx, deadline, fmt.Errorf("sftp session: %w", err))
	}
	stopClose()
	if err := ctx.Err(); err != nil {
		_ = sc.Close()
		_ = scConn.Close()
		_ = conn.Close()
		return nil, nil, classify(err, nil)
	}
	_ = conn.SetDeadline(time.Time{})

	t.mu.Lock()
	t.conn = conn
	t.ssh = scConn
	t.client = sc
	t.mu.Unlock()
	t.debugf("connected to SFTP %s", t.addr())
	return sc, conn, nil
}

func handshakeError(ctx context.Context, deadline time.Time, err error) error {
	if ctx.Err() != nil {
		return classify(ctx.Err(), nil)
	}
	if isTimeoutErr(err) || !time.Now().Before(deadline) {
		return classify(fmt.Errorf("%w: %v", ErrTimeout, err), nil)
	}
	return classify(err, nil)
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
	conn, sshConn, client := t.conn, t.ssh, t.client
	t.conn, t.ssh, t.client = nil, nil, nil
	t.mu.Unlock()
	// Close the raw socket first so any goroutine blocked in the SSH/SFTP
	// stack unblocks before the wrappers are closed.
	if conn != nil {
		_ = conn.Close()
	}
	if sshConn != nil {
		_ = sshConn.Close()
	}
	if client != nil {
		_ = client.Close()
	}
	t.debugf("closed SFTP connection to %s", t.addr())
}

func (t *sftpTarget) clearDeadline(conn net.Conn) {
	t.mu.Lock()
	same := t.conn == conn && conn != nil
	t.mu.Unlock()
	if same {
		_ = conn.SetDeadline(time.Time{})
	}
}

// withOp establishes/reuses the cached SFTP connection, bounds one control
// operation by the response timeout and the caller's context, and drops the
// cached connection whenever the operation fails so the next attempt
// reconnects instead of reusing a dead session.
func (t *sftpTarget) withOp(ctx context.Context, fn func(*sftp.Client) error) error {
	if err := ctx.Err(); err != nil {
		t.closeConn()
		return classify(err, nil)
	}
	c, conn, err := t.connect(ctx)
	if err != nil {
		return classify(err, nil)
	}
	if err := ctx.Err(); err != nil {
		t.closeConn()
		return classify(err, nil)
	}
	deadline := t.opDeadline(ctx)
	if err := conn.SetDeadline(deadline); err != nil {
		t.closeConn()
		return classify(err, nil)
	}
	stop := context.AfterFunc(ctx, func() { t.closeConn() })
	err = fn(c)
	stop()
	if err != nil {
		t.closeConn()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return classify(ctxErr, nil)
		}
		if isTimeoutErr(err) || !time.Now().Before(deadline) {
			return classify(fmt.Errorf("%w: %v", ErrTimeout, err), nil)
		}
		return classify(err, nil)
	}
	t.clearDeadline(conn)
	return nil
}

func (t *sftpTarget) Stat(ctx context.Context, remotePath string) (RemoteFile, error) {
	var result RemoteFile
	var notFound bool
	err := t.withOp(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(remotePath)
		if err != nil {
			if os.IsNotExist(err) {
				notFound = true
				return nil
			}
			return fmt.Errorf("sftp stat %s: %w", remotePath, err)
		}
		result = RemoteFile{Size: info.Size(), ModTime: info.ModTime()}
		return nil
	})
	if err != nil {
		return RemoteFile{}, err
	}
	if notFound {
		t.debugf("remote stat %s: not found", remotePath)
		return RemoteFile{}, ErrNotExist
	}
	t.debugf("remote stat %s: size=%d mtime=%s", remotePath, result.Size, result.ModTime.Format(time.RFC3339))
	return result, nil
}

func (t *sftpTarget) MkdirAll(ctx context.Context, remoteDir string) error {
	remoteDir = path.Clean(strings.ReplaceAll(remoteDir, "\\", "/"))
	if remoteDir == "." || remoteDir == "/" || remoteDir == "" {
		return nil
	}
	err := t.withOp(ctx, func(c *sftp.Client) error {
		t.debugf("mkdir remote dir=%s", remoteDir)
		if err := c.MkdirAll(remoteDir); err != nil {
			return fmt.Errorf("sftp mkdirall %s: %w", remoteDir, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (t *sftpTarget) Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	t.debugf("upload begin local=%s remote=%s size=%d atomic=%t stall=%s", localPath, remotePath, opts.Size, opts.Atomic, opts.StallTimeout)
	if err := t.MkdirAll(ctx, path.Dir(remotePath)); err != nil {
		return err
	}
	if opts.Atomic {
		temp := remotePath + ".ftpup-tmp"
		// Best-effort cleanup of a leftover temp from an earlier interrupted
		// run; the name is deterministic so a stale temp is recognizable.
		t.debugf("atomic upload: remove stale temp %s", temp)
		_ = t.remove(ctx, temp)
		if err := t.store(ctx, localPath, temp, opts); err != nil {
			_ = t.remove(ctx, temp)
			return err
		}
		if err := t.Rename(ctx, temp, remotePath); err != nil {
			if ctx.Err() != nil || errors.Is(err, ErrTimeout) || connectionFailure(ctx, err) {
				return err
			}
			t.debugf("atomic rename %s -> %s failed (%v); falling back to direct overwrite", temp, remotePath, err)
			_ = t.remove(ctx, temp)
			if err2 := t.store(ctx, localPath, remotePath, opts); err2 != nil {
				return err2
			}
		} else {
			t.debugf("atomic rename ok %s -> %s", temp, remotePath)
		}
		return t.verify(ctx, remotePath, opts.Size)
	}
	if err := t.store(ctx, localPath, remotePath, opts); err != nil {
		return err
	}
	return t.verify(ctx, remotePath, opts.Size)
}

func (t *sftpTarget) remove(ctx context.Context, remotePath string) error {
	return t.withOp(ctx, func(c *sftp.Client) error {
		if err := c.Remove(remotePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("sftp remove %s: %w", remotePath, err)
		}
		return nil
	})
}

func (t *sftpTarget) store(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	var rf *sftp.File
	if err := t.withOp(ctx, func(c *sftp.Client) error {
		fh, err := c.Create(remotePath)
		if err != nil {
			return fmt.Errorf("create remote file: %w", err)
		}
		rf = fh
		return nil
	}); err != nil {
		return err
	}

	t.debugf("upload store begin local=%s remote=%s size=%d", localPath, remotePath, opts.Size)
	pr := newProgressReader(f)
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := startWatchdog(actx, opts.StallTimeout, pr, cancel, t.closeConn, t.log,
		fmt.Sprintf("local=%s remote=%s", localPath, remotePath))
	defer w.Close()

	reporter := startProgressReporter(actx, t.log, localPath, remotePath, opts.Size, pr, 30*time.Second)
	defer reporter.Close()

	abort := make(chan struct{})
	go func() {
		select {
		case <-actx.Done():
			t.debugf("upload aborted by context local=%s remote=%s; closing connection", localPath, remotePath)
			t.closeConn()
		case <-abort:
		}
	}()
	defer close(abort)

	// The data phase deliberately runs without a response deadline: it is
	// guarded by the stall watchdog and context cancellation instead.
	buf := make([]byte, 64*1024)
	started := time.Now()
	if _, err := io.CopyBuffer(rf, pr, buf); err != nil {
		t.debugf("sftp transfer interrupted remote=%s: %v", remotePath, err)
		t.closeConn()
		return classify(err, w)
	}
	if err := t.withOp(ctx, func(c *sftp.Client) error {
		if err := rf.Close(); err != nil {
			return fmt.Errorf("sftp close %s: %w", remotePath, err)
		}
		return nil
	}); err != nil {
		t.debugf("sftp transfer interrupted while closing remote=%s: %v", remotePath, err)
		return err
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
	return t.withOp(ctx, func(c *sftp.Client) error {
		if err := c.Rename(from, to); err != nil {
			return fmt.Errorf("%w: %w", ErrRenameUnsupported, err)
		}
		return nil
	})
}

func (t *sftpTarget) Close() error {
	t.closeConn()
	return nil
}
