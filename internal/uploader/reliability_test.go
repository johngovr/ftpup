package uploader

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

func TestConnDeadMarkers(t *testing.T) {
	dead := []error{
		errors.New("wsasend: An established connection was aborted by the software in your host machine."),
		errors.New("wsarecv: An existing connection was forcibly closed by the remote host."),
		errors.New("WSAECONNABORTED"),
		errors.New("WSAECONNRESET"),
		errors.New("connection aborted"),
		errors.New("connection reset by peer"),
		errors.New("write: broken pipe"),
		io.EOF,
		io.ErrUnexpectedEOF,
		net.ErrClosed,
	}
	for _, err := range dead {
		if !connDead(err) {
			t.Errorf("connDead(%q) = false, want true", err)
		}
	}
	alive := []error{
		nil,
		errors.New("550 permission denied"),
		errors.New("502 command not implemented"),
	}
	for _, err := range alive {
		if connDead(err) {
			t.Errorf("connDead(%q) = true, want false", err)
		}
	}
}

type countingCloseConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *countingCloseConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func TestFTPCloseConnReleasesControlAndData(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close()
	d1, d2 := net.Pipe()
	defer d2.Close()
	control := &countingCloseConn{Conn: c1}
	data := &countingCloseConn{Conn: d1}

	target := newFTPTarget(config.Defaults().Remote, "pass", nil)
	target.trackControl(control, newResponseTimeoutConn(c1, time.Second, context.Background()))
	target.trackData(data)
	target.closeConn()

	if target.controlConn != nil || target.dataConn != nil || target.controlDeadline != nil {
		t.Fatalf("connection fields not cleared: %+v", target)
	}
	if got := control.closes.Load(); got != 1 {
		t.Fatalf("control closes = %d, want 1", got)
	}
	if got := data.closes.Load(); got != 1 {
		t.Fatalf("data closes = %d, want 1", got)
	}
	// Closing again must not touch the released sockets.
	target.closeConn()
	if control.closes.Load() != 1 || data.closes.Load() != 1 {
		t.Fatal("second closeConn closed released sockets again")
	}
}

func TestFTPGreetingTimeout(t *testing.T) {
	port, stop := startTestTCPServer(t, func(_ int, conn net.Conn) {
		_, _ = io.Copy(io.Discard, conn)
	})
	defer stop()

	cfg := ftpTestConfig(port, 1)
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	start := time.Now()
	_, err := target.Stat(context.Background(), "/x.txt")
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Stat error = %v, want ErrTimeout", err)
	}
	if elapsed < 500*time.Millisecond || elapsed > 1800*time.Millisecond {
		t.Fatalf("greeting timeout elapsed = %s, want about 1s", elapsed)
	}
	target.mu.Lock()
	cached := target.client
	control := target.controlConn
	data := target.dataConn
	target.mu.Unlock()
	if cached != nil || control != nil || data != nil {
		t.Fatalf("timed-out target kept cached state: client=%v control=%v data=%v", cached, control, data)
	}
}

func TestFTPSImplicitHandshakeTimeout(t *testing.T) {
	port, stop := startTestTCPServer(t, func(_ int, conn net.Conn) {
		_, _ = io.Copy(io.Discard, conn)
	})
	defer stop()

	cfg := ftpTestConfig(port, 1)
	cfg.Protocol = "ftps"
	cfg.TLS = config.TLSImplicit
	cfg.InsecureSkipVerify = true
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	start := time.Now()
	_, err := target.Stat(context.Background(), "/x.txt")
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Stat error = %v, want ErrTimeout", err)
	}
	if elapsed < 500*time.Millisecond || elapsed > 1800*time.Millisecond {
		t.Fatalf("TLS handshake timeout elapsed = %s, want about 1s", elapsed)
	}
}

func TestFTPControlTimeoutInvalidatesAndReconnects(t *testing.T) {
	var conns atomic.Int32
	port, stop := startTestTCPServer(t, func(idx int, conn net.Conn) {
		conns.Add(1)
		r := bufio.NewReader(conn)
		cmd, err := ftpLoginExchange(conn, r, " MLST\r\n")
		if err != nil {
			return
		}
		if idx == 1 {
			// Read the command but never answer; the client must time out.
			_, _ = io.Copy(io.Discard, r)
			return
		}
		if strings.HasPrefix(strings.ToUpper(cmd), "MLST") {
			_, _ = io.WriteString(conn,
				"250-File details\r\n Type=file;Size=5;Modify=20260102030405; /upload/x.txt\r\n250 End\r\n")
		}
		for {
			if _, err := ftpLine(r); err != nil {
				return
			}
		}
	})
	defer stop()

	cfg := ftpTestConfig(port, 1)
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	start := time.Now()
	_, err := target.Stat(context.Background(), "/upload/x.txt")
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("first Stat error = %v, want ErrTimeout", err)
	}
	if elapsed > 1800*time.Millisecond {
		t.Fatalf("control timeout elapsed = %s, want about 1s", elapsed)
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("timed-out control connection was not invalidated")
	}

	rf, err := target.Stat(context.Background(), "/upload/x.txt")
	if err != nil {
		t.Fatalf("Stat after timeout did not reconnect: %v", err)
	}
	if rf.Size != 5 {
		t.Fatalf("size = %d, want 5", rf.Size)
	}
	if got := conns.Load(); got != 2 {
		t.Fatalf("server connections = %d, want 2", got)
	}
}

func TestFTPControlContextCancel(t *testing.T) {
	sawCommand := make(chan struct{}, 1)
	serverDone := make(chan struct{})
	port, stop := startTestTCPServer(t, func(_ int, conn net.Conn) {
		defer close(serverDone)
		r := bufio.NewReader(conn)
		if _, err := ftpLoginExchange(conn, r, " MLST\r\n"); err != nil {
			return
		}
		sawCommand <- struct{}{}
		_, _ = io.Copy(io.Discard, r)
	})
	defer stop()

	cfg := ftpTestConfig(port, 30)
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := target.Stat(ctx, "/upload/x.txt")
		result <- err
	}()

	select {
	case <-sawCommand:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the control command")
	}
	start := time.Now()
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Stat succeeded after context cancellation")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("context cancellation took %s, want prompt abort", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("context cancellation did not unblock Stat")
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("connection was not invalidated on context cancellation")
	}
	select {
	case <-serverDone:
	case <-time.After(time.Second):
		t.Fatal("control socket was not closed promptly after cancellation")
	}
}

// TestFTPDataTLSHandshakeStall: the data connection's TLS handshake runs in
// the data phase, so a server that accepts but never completes it is caught by
// the stall watchdog rather than the control response timeout (ticket 05).
func TestFTPDataTLSHandshakeStall(t *testing.T) {
	certFile, keyFile := writeTestCert(t, testutil.TempDir(t))
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	dataPort, stopData := startTestTCPServer(t, func(_ int, conn net.Conn) {
		// Accept the data connection but never answer the TLS handshake.
		_, _ = io.Copy(io.Discard, conn)
	})
	defer stopData()

	controlPort, stopControl := startTestTCPServer(t, func(_ int, conn net.Conn) {
		r := bufio.NewReader(conn)
		if _, err := io.WriteString(conn, "220 ready\r\n"); err != nil {
			return
		}
		line, err := ftpLine(r)
		if err != nil || !strings.EqualFold(line, "AUTH TLS") {
			return
		}
		if _, err := io.WriteString(conn, "234 proceed with TLS\r\n"); err != nil {
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		defer tlsConn.Close()
		tr := bufio.NewReader(tlsConn)
		for {
			line, err := ftpLine(tr)
			if err != nil {
				return
			}
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "USER "):
				_, _ = io.WriteString(tlsConn, "331 password required\r\n")
			case strings.HasPrefix(up, "PASS "):
				_, _ = io.WriteString(tlsConn, "230 logged in\r\n")
			case up == "FEAT":
				_, _ = io.WriteString(tlsConn, "211-Features:\r\n211 End\r\n")
			case strings.HasPrefix(up, "TYPE "), strings.HasPrefix(up, "PBSZ "), strings.HasPrefix(up, "PROT "):
				_, _ = io.WriteString(tlsConn, "200 ok\r\n")
			case up == "EPSV":
				_, _ = fmt.Fprintf(tlsConn, "229 Entering Extended Passive Mode (|||%d|)\r\n", dataPort)
			case strings.HasPrefix(up, "STOR "):
				// Accept the transfer; the client then dials the data
				// connection and blocks in the TLS handshake, which the
				// stall watchdog must abort.
				_, _ = io.WriteString(tlsConn, "150 ok to send data\r\n")
			default:
				return
			}
		}
	})
	defer stopControl()

	cfg := ftpTestConfig(controlPort, 5)
	cfg.Protocol = "ftps"
	cfg.TLS = config.TLSExplicit
	cfg.InsecureSkipVerify = true
	cfg.ConnectTimeoutSeconds = 1
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	local := filepath.Join(testutil.TempDir(t), "a.txt")
	if err := os.WriteFile(local, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = target.Upload(context.Background(), local, "/a.txt", UploadOptions{
		Size: 5, Atomic: false, StallTimeout: time.Second,
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("Upload error = %v, want ErrStalled", err)
	}
	if elapsed < 700*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("data TLS handshake stall elapsed = %s, want about 1s", elapsed)
	}
	target.mu.Lock()
	cached := target.client
	data := target.dataConn
	target.mu.Unlock()
	if cached != nil || data != nil {
		t.Fatalf("stalled data connection kept state: client=%v data=%v", cached, data)
	}
}

func ftpTestConfig(port, responseTimeoutSeconds int) config.Remote {
	cfg := config.Defaults().Remote
	cfg.Protocol = "ftp"
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 1
	cfg.ResponseTimeoutSeconds = responseTimeoutSeconds
	cfg.Passive = true
	return cfg
}

func TestSFTPHandshakeTimeout(t *testing.T) {
	port, stop := startTestTCPServer(t, func(_ int, conn net.Conn) {
		_, _ = io.Copy(io.Discard, conn)
	})
	defer stop()

	cfg := sftpTestConfig(port, 1)
	target, err := newSFTPTarget(cfg, "pass", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	start := time.Now()
	_, err = target.Stat(context.Background(), "x.txt")
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("Stat error = %v, want ErrTimeout", err)
	}
	if elapsed < 500*time.Millisecond || elapsed > 1800*time.Millisecond {
		t.Fatalf("SFTP handshake timeout elapsed = %s, want about 1s", elapsed)
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("timed-out SFTP connection was not invalidated")
	}
}

func TestSFTPControlTimeoutInvalidatesAndReconnects(t *testing.T) {
	root := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "x.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	var conns atomic.Int32
	port, stop := startScriptedSFTPServer(t, root, true, nil, &conns)
	defer stop()

	cfg := sftpTestConfig(port, 1)
	target, err := newSFTPTarget(cfg, "pass", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	start := time.Now()
	_, err = target.Stat(context.Background(), "x.txt")
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("first Stat error = %v, want ErrTimeout", err)
	}
	if elapsed > 2200*time.Millisecond {
		t.Fatalf("SFTP control timeout elapsed = %s, want about 1s", elapsed)
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("timed-out SFTP connection was not invalidated")
	}

	rf, err := target.Stat(context.Background(), "x.txt")
	if err != nil {
		t.Fatalf("Stat after timeout did not reconnect: %v", err)
	}
	if rf.Size != 5 {
		t.Fatalf("size = %d, want 5", rf.Size)
	}
	if got := conns.Load(); got != 2 {
		t.Fatalf("server connections = %d, want 2", got)
	}
}

func TestSFTPControlContextCancel(t *testing.T) {
	root := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "x.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	sawRequest := make(chan struct{}, 1)
	port, stop := startScriptedSFTPServer(t, root, true, sawRequest, nil)
	defer stop()

	cfg := sftpTestConfig(port, 30)
	target, err := newSFTPTarget(cfg, "pass", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := target.Stat(ctx, "x.txt")
		result <- err
	}()

	select {
	case <-sawRequest:
	case <-time.After(3 * time.Second):
		t.Fatal("server did not receive the SFTP Stat request")
	}
	start := time.Now()
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Stat succeeded after context cancellation")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("context cancellation took %s, want prompt abort", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("context cancellation did not unblock SFTP Stat")
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("SFTP connection was not invalidated on context cancellation")
	}
}

func TestSFTPFailureDropsCachedConnection(t *testing.T) {
	root := testutil.TempDir(t)
	if err := os.WriteFile(filepath.Join(root, "x.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	var conns atomic.Int32
	port, stop := startScriptedSFTPServer(t, root, false, nil, &conns)
	defer stop()

	cfg := sftpTestConfig(port, 5)
	target, err := newSFTPTarget(cfg, "pass", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	if _, err := target.Stat(context.Background(), "x.txt"); err != nil {
		t.Fatalf("first Stat: %v", err)
	}
	if err := target.Rename(context.Background(), "missing.txt", "renamed.txt"); err == nil {
		t.Fatal("Rename of missing file unexpectedly succeeded")
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("failed SFTP operation did not drop cached connection")
	}
	if _, err := target.Stat(context.Background(), "x.txt"); err != nil {
		t.Fatalf("Stat after reconnect: %v", err)
	}
	if got := conns.Load(); got != 2 {
		t.Fatalf("server connections = %d, want 2", got)
	}
}

func sftpTestConfig(port, responseTimeoutSeconds int) config.Remote {
	cfg := config.Defaults().Remote
	cfg.Protocol = "sftp"
	cfg.Host = "127.0.0.1"
	cfg.Port = port
	cfg.User = "user"
	cfg.Auth = "password"
	cfg.BasePath = "/"
	cfg.ConnectTimeoutSeconds = 1
	cfg.ResponseTimeoutSeconds = responseTimeoutSeconds
	return cfg
}

// startScriptedSFTPServer starts an SSH/SFTP server. The first connection
// completes SSH and SFTP setup, then stalls on the first SFTP request after
// signaling sawRequest (when non-nil). Later connections serve the real
// filesystem rooted at root.
func startScriptedSFTPServer(t *testing.T, root string, stallFirst bool, sawRequest chan<- struct{}, conns *atomic.Int32) (int, func()) {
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

	return startTestTCPServer(t, func(idx int, conn net.Conn) {
		if conns != nil {
			conns.Add(1)
		}
		sc, chans, reqs, err := ssh.NewServerConn(conn, serverCfg)
		if err != nil {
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
				defer ch.Close()
				for req := range requests {
					ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
					_ = req.Reply(ok, nil)
					if !ok {
						continue
					}
					if stallFirst && idx == 1 {
						serveStalledSFTP(ch, sawRequest)
						return
					}
					srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
					if err != nil {
						return
					}
					_ = srv.Serve()
					_ = srv.Close()
					return
				}
			}()
		}
	})
}

func serveStalledSFTP(ch ssh.Channel, sawRequest chan<- struct{}) {
	// Client init: uint32 length=5, byte type=1, uint32 version.
	init := make([]byte, 9)
	if _, err := io.ReadFull(ch, init); err != nil || init[4] != 1 {
		return
	}
	// Version reply: uint32 length=5, byte type=2, uint32 version=3.
	if _, err := ch.Write([]byte{0, 0, 0, 5, 2, 0, 0, 0, 3}); err != nil {
		return
	}
	// Read one request (Stat), then signal and never answer it.
	header := make([]byte, 4)
	if _, err := io.ReadFull(ch, header); err != nil {
		return
	}
	body := make([]byte, binary.BigEndian.Uint32(header))
	if _, err := io.ReadFull(ch, body); err != nil {
		return
	}
	if sawRequest != nil {
		select {
		case sawRequest <- struct{}{}:
		default:
		}
	}
	_, _ = io.Copy(io.Discard, ch)
}

func ftpLoginExchange(conn net.Conn, r *bufio.Reader, features string) (string, error) {
	if _, err := io.WriteString(conn, "220 ready\r\n"); err != nil {
		return "", err
	}
	for {
		line, err := ftpLine(r)
		if err != nil {
			return "", err
		}
		up := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(up, "USER "):
			_, _ = io.WriteString(conn, "331 password required\r\n")
		case strings.HasPrefix(up, "PASS "):
			_, _ = io.WriteString(conn, "230 logged in\r\n")
		case up == "FEAT":
			_, _ = io.WriteString(conn, "211-Features:\r\n"+features+"211 End\r\n")
		case strings.HasPrefix(up, "TYPE "), strings.HasPrefix(up, "PBSZ "), strings.HasPrefix(up, "PROT "),
			strings.HasPrefix(up, "OPTS "), strings.HasPrefix(up, "CLNT "):
			_, _ = io.WriteString(conn, "200 ok\r\n")
		default:
			return line, nil
		}
	}
}

func ftpLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func startTestTCPServer(t *testing.T, handle func(idx int, conn net.Conn)) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var mu sync.Mutex
	active := make(map[net.Conn]struct{})
	var wg sync.WaitGroup
	var idx atomic.Int32
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			active[conn] = struct{}{}
			mu.Unlock()
			i := int(idx.Add(1))
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(active, conn)
					mu.Unlock()
					_ = conn.Close()
				}()
				handle(i, conn)
			}()
		}
	}()
	stop := func() {
		_ = ln.Close()
		<-acceptDone
		mu.Lock()
		for conn := range active {
			_ = conn.Close()
		}
		mu.Unlock()
		wg.Wait()
	}
	return port, stop
}

// TestFTPOperationFailureDropsConnection: a failed control operation must drop
// the cached session so the next attempt dials a fresh connection (ticket 04).
func TestFTPOperationFailureDropsConnection(t *testing.T) {
	var conns atomic.Int32
	port, stop := startTestTCPServer(t, func(idx int, conn net.Conn) {
		conns.Add(1)
		r := bufio.NewReader(conn)
		cmd, err := ftpLoginExchange(conn, r, " MLST\r\n")
		if err != nil {
			return
		}
		if idx == 1 {
			if strings.HasPrefix(strings.ToUpper(cmd), "MLST") {
				_, _ = io.WriteString(conn, "550 not found\r\n")
			}
			_, _ = io.Copy(io.Discard, r)
			return
		}
		if strings.HasPrefix(strings.ToUpper(cmd), "MLST") {
			_, _ = io.WriteString(conn,
				"250-File details\r\n Type=file;Size=7;Modify=20260102030405; /x.txt\r\n250 End\r\n")
		}
		for {
			if _, err := ftpLine(r); err != nil {
				return
			}
		}
	})
	defer stop()

	cfg := ftpTestConfig(port, 5)
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	if _, err := target.Stat(context.Background(), "/x.txt"); !errors.Is(err, ErrNotExist) {
		t.Fatalf("first Stat error = %v, want ErrNotExist", err)
	}
	target.mu.Lock()
	cached := target.client
	target.mu.Unlock()
	if cached != nil {
		t.Fatal("failed FTP operation did not drop the cached connection")
	}

	rf, err := target.Stat(context.Background(), "/x.txt")
	if err != nil {
		t.Fatalf("Stat after failure did not reconnect: %v", err)
	}
	if rf.Size != 7 {
		t.Fatalf("size = %d, want 7", rf.Size)
	}
	if got := conns.Load(); got != 2 {
		t.Fatalf("server connections = %d, want 2", got)
	}
}

// TestFTPDataPhaseNotBoundedByResponseTimeout: while data is transferred the
// control response timeout must not abort the transfer; only the stall
// watchdog governs the data phase (ticket 05).
func TestFTPDataPhaseNotBoundedByResponseTimeout(t *testing.T) {
	const size = 16 << 20
	port, stop := startStorServer(t, size, 1500*time.Millisecond)
	defer stop()

	cfg := ftpTestConfig(port, 1)
	cfg.ResponseTimeoutSeconds = 1
	cfg.StallTimeoutSeconds = 10
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	local := filepath.Join(testutil.TempDir(t), "big.bin")
	if err := os.WriteFile(local, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := target.Upload(context.Background(), local, "/f.bin", UploadOptions{
		Size: size, Atomic: false, StallTimeout: 10 * time.Second,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Upload error = %v, want nil", err)
	}
	if elapsed < 1200*time.Millisecond {
		t.Fatalf("upload elapsed = %s, want the slow data phase to outlast the response timeout", elapsed)
	}
}

// TestFTPDataPhaseStallTimeout: a data transfer that makes no progress must
// still be aborted by the stall watchdog.
func TestFTPDataPhaseStallTimeout(t *testing.T) {
	const size = 16 << 20
	port, stop := startStorServer(t, size, -1)
	defer stop()

	cfg := ftpTestConfig(port, 10)
	cfg.ResponseTimeoutSeconds = 10
	cfg.StallTimeoutSeconds = 1
	target := newFTPTarget(cfg, "pass", nil)
	defer target.Close()

	local := filepath.Join(testutil.TempDir(t), "stall.bin")
	if err := os.WriteFile(local, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	err := target.Upload(context.Background(), local, "/f.bin", UploadOptions{
		Size: size, Atomic: false, StallTimeout: time.Second,
	})
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("Upload error = %v, want ErrStalled", err)
	}
}

// startStorServer starts a small FTP server that accepts STOR. drainDelay > 0
// pauses before draining the data connection; a negative drainDelay never
// reads it, so the client write blocks until the connection is torn down.
func startStorServer(t *testing.T, size int, drainDelay time.Duration) (int, func()) {
	t.Helper()
	dataLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dataPort := dataLn.Addr().(*net.TCPAddr).Port
	release := make(chan struct{})
	var mu sync.Mutex
	var dataConn net.Conn
	dataDone := make(chan struct{})
	go func() {
		defer close(dataDone)
		c, err := dataLn.Accept()
		if err != nil {
			return
		}
		mu.Lock()
		dataConn = c
		mu.Unlock()
		defer c.Close()
		switch {
		case drainDelay < 0:
			<-release
		case drainDelay > 0:
			time.Sleep(drainDelay)
		}
		_, _ = io.Copy(io.Discard, c)
	}()

	port, stopControl := startTestTCPServer(t, func(_ int, conn net.Conn) {
		r := bufio.NewReader(conn)
		line, err := ftpLoginExchange(conn, r, " MLST\r\n EPSV\r\n")
		if err != nil {
			return
		}
		for {
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "EPSV"):
				_, _ = fmt.Fprintf(conn, "229 Entering Extended Passive Mode (|||%d|)\r\n", dataPort)
			case strings.HasPrefix(up, "MKD"):
				_, _ = io.WriteString(conn, "257 \"/\" created\r\n")
			case strings.HasPrefix(up, "STOR"):
				_, _ = io.WriteString(conn, "150 about to open data connection\r\n")
				_, _ = io.WriteString(conn, "226 transfer complete\r\n")
			case strings.HasPrefix(up, "MLST"):
				_, _ = fmt.Fprintf(conn,
					"250-File details\r\n Type=file;Size=%d;Modify=20260102030405; /f.bin\r\n250 End\r\n", size)
			default:
				_, _ = io.WriteString(conn, "200 ok\r\n")
			}
			line, err = ftpLine(r)
			if err != nil {
				return
			}
		}
	})

	stop := func() {
		stopControl()
		close(release)
		_ = dataLn.Close()
		mu.Lock()
		if dataConn != nil {
			_ = dataConn.Close()
		}
		mu.Unlock()
		<-dataDone
	}
	return port, stop
}
