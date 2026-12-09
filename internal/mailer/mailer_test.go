package mailer

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
)

func items() []state.ReportItem {
	start := time.Date(2026, 11, 10, 15, 0, 0, 0, time.UTC)
	return []state.ReportItem{
		{Path: "/data/a.csv", Size: 1200, Status: state.StatusOK, RemotePath: "/up/a.csv", StartedAt: start, FinishedAt: start.Add(1300 * time.Millisecond), Attempts: 1},
		{Path: "/data/b.bin", Size: 4 << 20, Status: state.StatusSkippedSame, RemotePath: "/up/b.bin", StartedAt: start, FinishedAt: start, Attempts: 1},
		{Path: "/data/c.bin", Size: 9, Status: state.StatusSkippedExists, RemotePath: "/up/c.bin", StartedAt: start, FinishedAt: start, Attempts: 1},
		{Path: "/data/d.bin", Size: 10, Status: state.StatusFailed, StartedAt: start, FinishedAt: start.Add(2 * time.Second), Attempts: 3, Error: "stall timeout after 3 attempts"},
	}
}

func TestSubject(t *testing.T) {
	got := Subject("[ftpup]", Batch{Seq: 3, Items: items()})
	want := "[ftpup] 批次 #3 成功 3 / 失败 1"
	if got != want {
		t.Fatalf("subject = %q, want %q", got, want)
	}
}

func TestBuildBody(t *testing.T) {
	body := BuildBody(Batch{Seq: 12, Items: items(), PendingDelete: 1, RemoteURL: "sftp://backup@host:22/upload"})
	for _, want := range []string{
		"批次 #12",
		"远程目标: sftp://backup@host:22/upload",
		"统计: 成功 3 (含跳过 2) / 失败 1 / 待删除 1",
		"a.csv",
		"stall timeout after 3 attempts",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if HumanSize(1200) != "1.2 KB" {
		t.Fatalf("human size = %s", HumanSize(1200))
	}
}

func TestLogMailerSend(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	l := &fakeLogSink{mu: &mu, lines: &lines}
	m := NewLogMailer(l)

	b := Batch{Seq: 4, Items: items(), PendingDelete: 2, RemoteURL: "ftp://backup@host:21/upload",
		Warnings: []string{"删除失败 x"}}
	if err := m.Send(b); err != nil {
		t.Fatalf("Send: %v", err)
	}
	body := strings.Join(lines, "\n")
	for _, want := range []string{
		"批次 #4",
		"远程目标: ftp://backup@host:21/upload",
		"统计: 成功 3 (含跳过 2) / 失败 1 / 待删除 2",
		"警告:",
		"  - 删除失败 x",
		"a.csv",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("log output missing %q:\n%s", want, body)
		}
	}
}

type fakeLogSink struct {
	mu    *sync.Mutex
	lines *[]string
}

func (f *fakeLogSink) Infof(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	*f.lines = append(*f.lines, fmt.Sprintf(format, args...))
}

func TestBuildCSV(t *testing.T) {
	data := string(BuildCSV(items()))
	if !strings.HasPrefix(data, "\ufeff") {
		t.Fatal("missing UTF-8 BOM")
	}
	if !strings.Contains(data, "\r\n") {
		t.Fatal("CSV should use CRLF")
	}
	if !strings.Contains(data, "path,size,status,remote_path,started_at,finished_at,duration_ms,attempts,error") {
		t.Fatalf("missing header:\n%s", data)
	}
	if !strings.Contains(data, ",failed,") {
		t.Fatalf("missing failed row:\n%s", data)
	}
}

func TestBuildMessage(t *testing.T) {
	b := Batch{Seq: 7, Items: items(), CSV: true, Warnings: []string{"删除失败 x"}}
	raw, err := Build("from@example.com", []string{"to@example.com"}, "subject", b)
	if err != nil {
		t.Fatal(err)
	}
	msg := string(raw)
	for _, want := range []string{
		"From: from@example.com",
		"To: to@example.com",
		"multipart/mixed",
		"text/csv",
		"ftpup-batch-7.csv",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q", want)
		}
	}

	plain, err := Build("from@example.com", []string{"to@example.com"}, "subject", Batch{Seq: 8, Items: items(), CSV: false})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plain), "text/plain") {
		t.Fatalf("plain message has wrong content type:\n%s", plain)
	}
}
