package uploader

import (
	"context"
	"testing"
	"time"
)

func shortVerifyBackoff(t *testing.T) {
	t.Helper()
	old := verifyBackoffUnit
	verifyBackoffUnit = time.Millisecond
	t.Cleanup(func() { verifyBackoffUnit = old })
}

func TestVerifyRemoteRetriesThenSucceeds(t *testing.T) {
	shortVerifyBackoff(t)
	calls := 0
	stat := func(ctx context.Context, p string) (RemoteFile, error) {
		calls++
		if calls < 3 {
			return RemoteFile{Size: 1}, nil
		}
		return RemoteFile{Size: 5}, nil
	}
	if err := verifyRemote(context.Background(), stat, "/x", 5, 2); err != nil {
		t.Fatalf("verifyRemote: %v", err)
	}
	if calls != 3 {
		t.Fatalf("stat calls = %d, want 3", calls)
	}
}

func TestVerifyRemoteExhaustsRetries(t *testing.T) {
	shortVerifyBackoff(t)
	calls := 0
	stat := func(ctx context.Context, p string) (RemoteFile, error) {
		calls++
		return RemoteFile{Size: 1}, nil
	}
	if err := verifyRemote(context.Background(), stat, "/x", 5, 1); err == nil {
		t.Fatal("expected a verification error")
	}
	if calls != 2 {
		t.Fatalf("stat calls = %d, want 2", calls)
	}
}

func TestVerifyRemoteSkipsUnknownSize(t *testing.T) {
	stat := func(context.Context, string) (RemoteFile, error) {
		t.Fatal("stat must not be called when the expected size is unknown")
		return RemoteFile{}, nil
	}
	if err := verifyRemote(context.Background(), stat, "/x", -1, 2); err != nil {
		t.Fatalf("verifyRemote: %v", err)
	}
}

func TestVerifyRemoteStopsOnContextCancel(t *testing.T) {
	shortVerifyBackoff(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stat := func(context.Context, string) (RemoteFile, error) {
		return RemoteFile{Size: 1}, nil
	}
	if err := verifyRemote(ctx, stat, "/x", 5, 3); err == nil {
		t.Fatal("expected an error after cancellation")
	}
}
