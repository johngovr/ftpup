package uploader

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"github.com/johngovr/ftpup/internal/config"
)

type ftpTarget struct {
	cfg      config.Remote
	password string

	mu     sync.Mutex
	client *ftp.ServerConn
	conn   net.Conn
}

func newFTPTarget(cfg config.Remote, password string) *ftpTarget {
	return &ftpTarget{cfg: cfg, password: password}
}

func (t *ftpTarget) addr() string {
	return net.JoinHostPort(t.cfg.Host, fmt.Sprintf("%d", t.cfg.Port))
}

func (t *ftpTarget) connect(ctx context.Context) (*ftp.ServerConn, error) {
	t.mu.Lock()
	if t.client != nil {
		c := t.client
		t.mu.Unlock()
		return c, nil
	}
	t.mu.Unlock()

	dialer := &net.Dialer{Timeout: t.cfg.ConnectTimeout()}
	opts := []ftp.DialOption{
		ftp.DialWithContext(ctx),
		ftp.DialWithTimeout(t.cfg.ConnectTimeout()),
		ftp.DialWithDialFunc(func(network, address string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			t.mu.Lock()
			t.conn = c
			t.mu.Unlock()
			return c, nil
		}),
	}
	if t.cfg.Protocol == "ftps" {
		tlsCfg := &tls.Config{
			ServerName:         t.cfg.Host,
			InsecureSkipVerify: t.cfg.InsecureSkipVerify,
			MinVersion:         tls.VersionTLS12,
		}
		if t.cfg.TLS == "implicit" {
			opts = append(opts, ftp.DialWithTLS(tlsCfg))
		} else {
			opts = append(opts, ftp.DialWithExplicitTLS(tlsCfg))
		}
	}

	c, err := ftp.Dial(t.addr(), opts...)
	if err != nil {
		return nil, classify(err, nil)
	}
	if err := c.Login(t.cfg.User, t.password); err != nil {
		_ = c.Quit()
		return nil, fmt.Errorf("ftp login: %w", err)
	}
	t.mu.Lock()
	t.client = c
	t.mu.Unlock()
	return c, nil
}

func (t *ftpTarget) closeConn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}
	t.client = nil
}

func (t *ftpTarget) Stat(ctx context.Context, remotePath string) (RemoteFile, error) {
	c, err := t.connect(ctx)
	if err != nil {
		return RemoteFile{}, err
	}
	entry, err := c.GetEntry(remotePath)
	if err == nil {
		return RemoteFile{Size: int64(entry.Size), ModTime: entry.Time}, nil
	}
	if isNotFound(err) {
		return RemoteFile{}, ErrNotExist
	}
	if isUnsupported(err) {
		size, serr := c.FileSize(remotePath)
		if serr != nil {
			if isNotFound(serr) {
				return RemoteFile{}, ErrNotExist
			}
			return RemoteFile{}, fmt.Errorf("ftp size %s: %w", remotePath, serr)
		}
		tm, terr := c.GetTime(remotePath)
		if terr != nil {
			tm = time.Time{}
		}
		return RemoteFile{Size: size, ModTime: tm}, nil
	}
	return RemoteFile{}, fmt.Errorf("ftp stat %s: %w", remotePath, err)
}

func isUnsupported(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "502") || strings.Contains(msg, "500") ||
		strings.Contains(msg, "not implemented") || strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "unknown command")
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "550") || strings.Contains(msg, "not found") ||
		strings.Contains(msg, "no such file")
}

func (t *ftpTarget) MkdirAll(ctx context.Context, remoteDir string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	remoteDir = path.Clean(strings.ReplaceAll(remoteDir, "\\", "/"))
	if remoteDir == "." || remoteDir == "/" || remoteDir == "" {
		return nil
	}
	cur := ""
	if strings.HasPrefix(remoteDir, "/") {
		cur = "/"
	}
	for _, part := range strings.Split(strings.Trim(remoteDir, "/"), "/") {
		if part == "" {
			continue
		}
		cur = path.Join(cur, part)
		// MakeDir fails when the directory exists; ignore that case.
		_ = c.MakeDir(cur)
	}
	return nil
}

func (t *ftpTarget) Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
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
			_ = c.Delete(temp)
			return err
		}
		if err := c.Rename(temp, remotePath); err != nil {
			_ = c.Delete(temp)
			// D7: fall back to a direct overwrite when rename is unsupported.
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

func (t *ftpTarget) store(ctx context.Context, c *ftp.ServerConn, localPath, remotePath string, opts UploadOptions) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()

	pr := newProgressReader(f)
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := startWatchdog(actx, opts.StallTimeout, pr, cancel, t.closeConn)
	defer w.Close()

	if err := c.Stor(remotePath, pr); err != nil {
		return classify(err, w)
	}
	return nil
}

func (t *ftpTarget) verify(ctx context.Context, remotePath string, expected int64) error {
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

func (t *ftpTarget) Rename(ctx context.Context, from, to string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if err := c.Rename(from, to); err != nil {
		return fmt.Errorf("%w: %v", ErrRenameUnsupported, err)
	}
	return nil
}

func (t *ftpTarget) Close() error {
	t.mu.Lock()
	c := t.client
	t.client = nil
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()

	var errs []error
	if c != nil {
		if err := c.Quit(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if conn != nil {
		_ = conn.Close()
	}
	return errors.Join(errs...)
}

func tempSuffix() string {
	return fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
}
