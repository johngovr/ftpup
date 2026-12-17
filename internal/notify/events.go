// Package notify turns upload results into desktop notification events and
// displays them through a user-session agent.
package notify

import (
	"fmt"
	"strings"
	"time"

	"github.com/johngovr/ftpup/internal/mailer"
	"github.com/johngovr/ftpup/internal/state"
)

// NewFileEvent renders the notification for one terminal upload result.
func NewFileEvent(item state.ReportItem, now time.Time) state.Notification {
	title := "上传完成: " + item.FileName
	severity := state.SeverityInfo
	if item.Status == state.StatusFailed {
		title = "上传失败: " + item.FileName
		severity = state.SeverityError
	}
	lines := []string{
		"大小: " + mailer.HumanSize(item.Size),
		"耗时: " + FormatDuration(item.FinishedAt.Sub(item.StartedAt)),
		"状态: " + string(item.Status),
	}
	if item.Status == state.StatusFailed && item.Error != "" {
		lines = append(lines, "错误: "+truncate(item.Error, 200))
	}
	return state.Notification{
		Kind:      state.NotificationFile,
		Severity:  severity,
		Title:     title,
		Body:      strings.Join(lines, "\n"),
		Bytes:     item.Size,
		CreatedAt: now,
	}
}

// NewBatchEvent renders the summary notification for a sent batch.
func NewBatchEvent(seq int, items []state.ReportItem, pendingDelete int, now time.Time) state.Notification {
	var total int64
	var ok, fail, skipped int
	var first, last time.Time
	for _, it := range items {
		total += it.Size
		switch it.Status {
		case state.StatusFailed:
			fail++
		case state.StatusSkippedSame, state.StatusSkippedExists:
			skipped++
		default:
			ok++
		}
		if first.IsZero() || (!it.StartedAt.IsZero() && it.StartedAt.Before(first)) {
			first = it.StartedAt
		}
		if last.IsZero() || it.FinishedAt.After(last) {
			last = it.FinishedAt
		}
	}
	severity := state.SeverityInfo
	if fail > 0 {
		severity = state.SeverityError
	}
	lines := []string{
		fmt.Sprintf("文件数: %d", len(items)),
		"总大小: " + mailer.HumanSize(total),
		"耗时: " + FormatDuration(last.Sub(first)),
		fmt.Sprintf("成功: %d / 失败: %d / 跳过: %d", ok, fail, skipped),
		fmt.Sprintf("待删除: %d", pendingDelete),
	}
	return state.Notification{
		Kind:      state.NotificationBatch,
		Severity:  severity,
		Title:     fmt.Sprintf("批次 #%d 已发送", seq),
		Body:      strings.Join(lines, "\n"),
		Bytes:     total,
		CreatedAt: now,
	}
}

// NewSummaryEvent collapses several file notifications into one toast.
func NewSummaryEvent(events []state.Notification, now time.Time) state.Notification {
	var total int64
	for _, e := range events {
		total += e.Bytes
	}
	return state.Notification{
		Kind:      state.NotificationFile,
		Severity:  state.SeverityInfo,
		Title:     fmt.Sprintf("已上传 %d 个文件", len(events)),
		Body:      "共 " + mailer.HumanSize(total),
		Bytes:     total,
		CreatedAt: now,
	}
}

// IsSkipped reports whether a status means the file was not transferred.
func IsSkipped(status state.Status) bool {
	return status == state.StatusSkippedSame || status == state.StatusSkippedExists
}

// FormatDuration renders a transfer duration for a toast body.
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	return d.Round(100 * time.Millisecond).String()
}

func truncate(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}
