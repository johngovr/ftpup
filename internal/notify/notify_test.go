package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
)

func TestNewFileEvent(t *testing.T) {
	now := time.Now()
	item := state.ReportItem{
		Path: "/in/report.csv", FileName: "report.csv", Size: 2048,
		Status: state.StatusOK, RemotePath: "/up/report.csv",
		StartedAt: now, FinishedAt: now.Add(1500 * time.Millisecond),
	}
	n := NewFileEvent(item, now)
	if n.Kind != state.NotificationFile || n.Severity != state.SeverityInfo {
		t.Fatalf("kind/severity = %s/%s", n.Kind, n.Severity)
	}
	if !strings.Contains(n.Title, "report.csv") {
		t.Fatalf("title = %q", n.Title)
	}
	for _, want := range []string{"2.0 KB", "1.5s", "ok"} {
		if !strings.Contains(n.Body, want) {
			t.Fatalf("body missing %q: %q", want, n.Body)
		}
	}
	if strings.Contains(n.Body, "/up/report.csv") {
		t.Fatalf("body must not include the full remote path: %q", n.Body)
	}
	if n.Bytes != 2048 {
		t.Fatalf("bytes = %d", n.Bytes)
	}

	failed := item
	failed.Status = state.StatusFailed
	failed.Error = "connection reset"
	fn := NewFileEvent(failed, now)
	if fn.Severity != state.SeverityError || !strings.Contains(fn.Title, "失败") {
		t.Fatalf("failed event = %+v", fn)
	}
	if !strings.Contains(fn.Body, "connection reset") {
		t.Fatalf("failed body missing error: %q", fn.Body)
	}
}

func TestNewBatchEvent(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	items := []state.ReportItem{
		{FileName: "a", Size: 100, Status: state.StatusOK, StartedAt: now, FinishedAt: now.Add(time.Second)},
		{FileName: "b", Size: 200, Status: state.StatusOverwritten, StartedAt: now.Add(2 * time.Second), FinishedAt: now.Add(3 * time.Second)},
		{FileName: "c", Size: 50, Status: state.StatusFailed, StartedAt: now.Add(2 * time.Second), FinishedAt: now.Add(4 * time.Second)},
		{FileName: "d", Size: 400, Status: state.StatusSkippedSame, StartedAt: now.Add(time.Second), FinishedAt: now.Add(time.Second)},
	}
	n := NewBatchEvent(3, items, 2, now)
	if n.Kind != state.NotificationBatch || n.Severity != state.SeverityError {
		t.Fatalf("kind/severity = %s/%s", n.Kind, n.Severity)
	}
	if !strings.Contains(n.Title, "批次 #3") {
		t.Fatalf("title = %q", n.Title)
	}
	for _, want := range []string{"文件数: 4", "耗时: 4s", "成功: 2 / 失败: 1 / 跳过: 1", "待删除: 2"} {
		if !strings.Contains(n.Body, want) {
			t.Fatalf("body missing %q: %q", want, n.Body)
		}
	}
	if n.Bytes != 750 {
		t.Fatalf("bytes = %d", n.Bytes)
	}
}
