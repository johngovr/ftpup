package uploader

import (
	"context"
	"os"
	"path"
	"sync"
	"time"
)

// FakeFS is a shared in-memory remote filesystem for tests.
type FakeFS struct {
	mu sync.Mutex

	Files map[string]RemoteFile
	// UploadHook may inject failures; a non-nil return aborts the upload.
	UploadHook func(localPath, remotePath string) error
	// Delay simulates transfer time.
	Delay time.Duration

	Uploads []string
	Mkdirs  []string
	Stats   []string
	Renames int
	Removes []string
}

func NewFakeFS() *FakeFS {
	return &FakeFS{Files: make(map[string]RemoteFile)}
}

// Factory returns a Factory whose Targets share this filesystem.
func (fs *FakeFS) Factory() Factory {
	return func() (Target, error) { return &FakeTarget{fs: fs}, nil }
}

func (fs *FakeFS) Put(remotePath string, size int64, mtime time.Time) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.Files[remotePath] = RemoteFile{Size: size, ModTime: mtime}
}

func (fs *FakeFS) Get(remotePath string) (RemoteFile, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	f, ok := fs.Files[remotePath]
	return f, ok
}

func (fs *FakeFS) UploadCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.Uploads)
}

type FakeTarget struct{ fs *FakeFS }

func (t *FakeTarget) Stat(ctx context.Context, remotePath string) (RemoteFile, error) {
	t.fs.mu.Lock()
	defer t.fs.mu.Unlock()
	t.fs.Stats = append(t.fs.Stats, remotePath)
	f, ok := t.fs.Files[remotePath]
	if !ok {
		return RemoteFile{}, ErrNotExist
	}
	return f, nil
}

func (t *FakeTarget) MkdirAll(ctx context.Context, remoteDir string) error {
	t.fs.mu.Lock()
	defer t.fs.mu.Unlock()
	t.fs.Mkdirs = append(t.fs.Mkdirs, remoteDir)
	return nil
}

func (t *FakeTarget) Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error {
	t.fs.mu.Lock()
	hook := t.fs.UploadHook
	delay := t.fs.Delay
	t.fs.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if hook != nil {
		if err := hook(localPath, remotePath); err != nil {
			return err
		}
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	t.fs.mu.Lock()
	defer t.fs.mu.Unlock()
	t.fs.Uploads = append(t.fs.Uploads, remotePath)
	t.fs.Files[remotePath] = RemoteFile{Size: info.Size(), ModTime: time.Now()}
	return nil
}

func (t *FakeTarget) Rename(ctx context.Context, from, to string) error {
	t.fs.mu.Lock()
	defer t.fs.mu.Unlock()
	f, ok := t.fs.Files[from]
	if !ok {
		return ErrNotExist
	}
	delete(t.fs.Files, from)
	t.fs.Files[to] = f
	t.fs.Renames++
	return nil
}

func (t *FakeTarget) Close() error { return nil }

// RemotePath joins a remote base path with a relative path using forward
// slashes, independent of the host OS.
func RemotePath(base, rel string) string {
	return path.Join(base, rel)
}
