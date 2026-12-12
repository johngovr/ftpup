package uploader

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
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
	log      Logger

	mu      sync.Mutex
	client  *ftp.ServerConn
	conn    net.Conn
	secured bool

	tlsOnce sync.Once
	tlsCfg  *tls.Config
}

func newFTPTarget(cfg config.Remote, password string, log Logger) *ftpTarget {
	return &ftpTarget{cfg: cfg, password: password, log: log}
}

// tlsConfig lazily builds one TLS config per target so the control and data
// connections share a session cache (vsFTPd requires TLS session reuse on
// data connections by default). MaxVersion is capped at TLS 1.2: crypto/tls
// TLS 1.3 large uploads fail against some server/network paths with a
// server-side 426, while TLS 1.2 transfers succeed.
func (t *ftpTarget) tlsConfig() *tls.Config {
	t.tlsOnce.Do(func() {
		t.tlsCfg = &tls.Config{
			ServerName:         t.cfg.Host,
			InsecureSkipVerify: t.cfg.InsecureSkipVerify,
			MinVersion:         tls.VersionTLS12,
			MaxVersion:         tls.VersionTLS12,
			ClientSessionCache: tls.NewLRUClientSessionCache(4),
		}
	})
	return t.tlsCfg
}

func (t *ftpTarget) addr() string {
	return net.JoinHostPort(t.cfg.Host, fmt.Sprintf("%d", t.cfg.Port))
}

func (t *ftpTarget) warnf(format string, args ...any) {
	if t.log != nil {
		t.log.Warnf(format, args...)
	}
}

func (t *ftpTarget) debugf(format string, args ...any) {
	if t.log != nil {
		t.log.Debugf(format, args...)
	}
}

func (t *ftpTarget) dataSecured() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.secured
}

// dial opens a control connection. tlsCfg nil means plaintext. explicit selects
// RFC 4217 AUTH TLS; otherwise TLS is used from the first byte (implicit).
// Data connections are wrapped only when the session is actually secured, so a
// plaintext fallback never produces a mixed control/data state.
func (t *ftpTarget) dial(ctx context.Context, tlsCfg *tls.Config, explicit bool) (*ftp.ServerConn, error) {
	dialer := &net.Dialer{Timeout: t.cfg.ConnectTimeout()}
	controlAddr := t.addr()

	opts := []ftp.DialOption{
		ftp.DialWithContext(ctx),
		ftp.DialWithTimeout(t.cfg.ConnectTimeout()),
		ftp.DialWithDialFunc(func(network, address string) (net.Conn, error) {
			c, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			// jlaffaye/ftp bypasses TLS for connections returned by a custom
			// dial function, so FTPS data connections would go out in
			// plaintext. Wrap them here; explicit TLS keeps the control
			// connection plaintext until the library sends AUTH TLS.
			if tlsCfg != nil && (!explicit || (address != controlAddr && t.dataSecured())) {
				c = tls.Client(c, tlsCfg)
			}
			t.mu.Lock()
			t.conn = c
			t.mu.Unlock()
			return c, nil
		}),
	}
	if tlsCfg != nil {
		if explicit {
			opts = append(opts, ftp.DialWithExplicitTLS(tlsCfg))
		} else {
			opts = append(opts, ftp.DialWithTLS(tlsCfg))
		}
	}

	return ftp.Dial(t.addr(), opts...)
}

func (t *ftpTarget) login(c *ftp.ServerConn) (*ftp.ServerConn, error) {
	if err := c.Login(t.cfg.User, t.password); err != nil {
		_ = c.Quit()
		t.closeConn()
		return nil, fmt.Errorf("ftp login: %w", err)
	}
	return c, nil
}

func (t *ftpTarget) finishConnect(c *ftp.ServerConn, secured bool) {
	t.mu.Lock()
	t.client = c
	t.secured = secured
	t.mu.Unlock()
}

func (t *ftpTarget) connect(ctx context.Context) (*ftp.ServerConn, error) {
	t.mu.Lock()
	if t.client != nil {
		c := t.client
		t.mu.Unlock()
		return c, nil
	}
	t.secured = false
	t.mu.Unlock()

	c, err := t.open(ctx)
	if err != nil {
		return nil, classify(err, nil)
	}
	return c, nil
}

func (t *ftpTarget) open(ctx context.Context) (*ftp.ServerConn, error) {
	switch {
	case t.cfg.RequiresTLS():
		explicit := t.cfg.TLS != config.TLSImplicit
		c, err := t.dial(ctx, t.tlsConfig(), explicit)
		if err != nil {
			return nil, err
		}
		c, err = t.login(c)
		if err != nil {
			return nil, err
		}
		t.finishConnect(c, true)
		return c, nil

	case t.cfg.OpportunisticTLS():
		c, err := t.dial(ctx, t.tlsConfig(), true)
		if err == nil {
			c, err = t.login(c)
			if err != nil {
				return nil, err
			}
			t.finishConnect(c, true)
			return c, nil
		}
		// Only an explicit FTP rejection of AUTH TLS triggers the plaintext
		// fallback. Handshake, certificate and network errors fail closed.
		if !isAuthTLSUnavailable(err) {
			return nil, err
		}
		t.warnf("explicit TLS unavailable at %s (%v); falling back to plaintext FTP", t.addr(), err)
		c, err = t.dial(ctx, nil, false)
		if err != nil {
			return nil, err
		}
		c, err = t.login(c)
		if err != nil {
			return nil, err
		}
		t.finishConnect(c, false)
		return c, nil

	default:
		c, err := t.dial(ctx, nil, false)
		if err != nil {
			return nil, err
		}
		c, err = t.login(c)
		if err != nil {
			return nil, err
		}
		t.finishConnect(c, false)
		return c, nil
	}
}

// isAuthTLSUnavailable reports whether the server answered AUTH TLS with a
// permanent FTP error (5xx), which is the only case where opportunistic TLS
// falls back to plaintext.
func isAuthTLSUnavailable(err error) bool {
	var pe *textproto.Error
	return errors.As(err, &pe) && pe.Code >= 500 && pe.Code < 600
}

// connDead reports whether err means the underlying connection is unusable
// (peer closed, reset, broken pipe). Operations must then drop the cached
// connection so the next attempt reconnects instead of retrying on a dead
// session (which turns successful uploads into spurious failures).
func connDead(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "use of closed network connection") || strings.Contains(msg, "connection refused")
}

func (t *ftpTarget) closeConn() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}
	t.client = nil
	t.secured = false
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
	if connDead(err) {
		t.closeConn()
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
			if connDead(serr) {
				t.closeConn()
			}
			return RemoteFile{}, fmt.Errorf("ftp size %s: %w", remotePath, serr)
		}
		tm, terr := c.GetTime(remotePath)
		if terr != nil {
			tm = time.Time{}
		}
		return RemoteFile{Size: size, ModTime: tm}, nil
	}
	if connDead(err) {
		t.closeConn()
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
		temp := remotePath + ".ftpup-tmp"
		// Best-effort cleanup of a leftover temp from an earlier interrupted
		// run; the name is deterministic so a stale temp is recognizable.
		_ = c.Delete(temp)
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

	// Progress log so long transfers stay observable (debug level): the
	// FTP library gives no intermediate feedback during io.Copy.
	progDone := make(chan struct{})
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-actx.Done():
				return
			case <-progDone:
				return
			case <-tick.C:
				mb := float64(opts.Size) / 1e6
				t.debugf("upload %s -> %s: %.1f MB in %s", localPath, remotePath, mb, opts.StallTimeout)
			}
		}
	}()
	defer close(progDone)

	// The FTP library's io.Copy ignores ctx, so an in-flight transfer would
	// otherwise only stop at the stall timeout or the shutdown grace
	// period. Close the connection as soon as the operation is cancelled
	// (e.g. Ctrl+C) to abort promptly.
	abort := make(chan struct{})
	go func() {
		select {
		case <-actx.Done():
			t.closeConn()
		case <-abort:
		}
	}()
	defer close(abort)

	if err := c.Stor(remotePath, pr); err != nil {
		if connDead(err) {
			t.closeConn()
		}
		return classify(err, w)
	}
	return nil
}

func (t *ftpTarget) verify(ctx context.Context, remotePath string, expected int64) error {
	return verifyRemote(ctx, t.Stat, remotePath, expected, t.cfg.VerifyRetries)
}

func (t *ftpTarget) Rename(ctx context.Context, from, to string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if err := c.Rename(from, to); err != nil {
		if connDead(err) {
			t.closeConn()
		}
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
	t.secured = false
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
