package mailer

import (
	"crypto/tls"
	"encoding/base64"
	"encoding/csv"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/state"
)

// Batch is the data needed to render one summary e-mail.
type Batch struct {
	Seq           int
	Items         []state.ReportItem
	Warnings      []string
	PendingDelete int
	RemoteURL     string
	CSV           bool
}

// Mailer sends batch summaries over SMTP.
type Mailer struct {
	cfg      config.SMTP
	password string
	from     string
	to       []string
}

func New(cfg config.SMTP, password string) *Mailer {
	from := cfg.From
	if from == "" {
		from = "ftpup@localhost"
	}
	return &Mailer{cfg: cfg, password: password, from: from, to: append([]string(nil), cfg.To...)}
}

func (m *Mailer) From() string { return m.from }
func (m *Mailer) To() []string { return append([]string(nil), m.to...) }

// Send renders and sends a batch.
func (m *Mailer) Send(b Batch) error {
	subject := Subject(m.cfg.SubjectPrefix, b)
	raw, err := Build(m.from, m.to, subject, b)
	if err != nil {
		return err
	}
	return sendSMTP(m.cfg, m.password, m.from, m.to, raw)
}

// Subject builds the subject line per spec section 8.
func Subject(prefix string, b Batch) string {
	ok, fail := Counts(b.Items)
	if prefix == "" {
		prefix = "[ftpup]"
	}
	return fmt.Sprintf("%s 批次 #%d 成功 %d / 失败 %d", prefix, b.Seq, ok, fail)
}

// Counts returns success (including skipped) and failure totals.
func Counts(items []state.ReportItem) (ok, fail int) {
	for _, it := range items {
		if it.Status == state.StatusFailed {
			fail++
		} else {
			ok++
		}
	}
	return ok, fail
}

// LogSink is the subset of logging.Logger used by LogMailer.
type LogSink interface {
	Infof(format string, args ...any)
}

// LogMailer writes batch summaries to a log sink instead of sending e-mail.
// The rendered body is identical to the e-mail body; the CSV attachment has
// no meaning in a plain-text log and is ignored.
type LogMailer struct {
	log LogSink
}

// NewLogMailer builds a LogMailer writing to log.
func NewLogMailer(log LogSink) *LogMailer {
	return &LogMailer{log: log}
}

// Send writes the batch summary body to the log.
func (m *LogMailer) Send(b Batch) error {
	m.log.Infof("%s", BuildBody(b))
	return nil
}

// Build renders the full RFC 5322 message with an optional CSV attachment.
func Build(from string, to []string, subject string, b Batch) ([]byte, error) {
	body := BuildBody(b)
	boundary := fmt.Sprintf("ftpup-%d-%d", b.Seq, time.Now().UnixNano())

	var sb strings.Builder
	write := func(s string) { sb.WriteString(s); sb.WriteString("\r\n") }

	write("From: " + from)
	write("To: " + strings.Join(to, ", "))
	write("Subject: " + mime.QEncoding.Encode("utf-8", subject))
	write("Date: " + time.Now().Format(time.RFC1123Z))
	write("MIME-Version: 1.0")

	if !b.CSV {
		write("Content-Type: text/plain; charset=utf-8")
		write("Content-Transfer-Encoding: quoted-printable")
		write("")
		qp := quotedprintable.NewWriter(&sb)
		if _, err := qp.Write([]byte(body)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
		return []byte(sb.String()), nil
	}

	write("Content-Type: multipart/mixed; boundary=\"" + boundary + "\"")
	write("")
	write("--" + boundary)
	write("Content-Type: text/plain; charset=utf-8")
	write("Content-Transfer-Encoding: quoted-printable")
	write("")
	qp := quotedprintable.NewWriter(&sb)
	if _, err := qp.Write([]byte(body)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	sb.WriteString("\r\n")

	csvData := BuildCSV(b.Items)
	write("--" + boundary)
	write("Content-Type: text/csv; charset=utf-8; name=\"ftpup-batch-" + strconv.Itoa(b.Seq) + ".csv\"")
	write("Content-Transfer-Encoding: base64")
	write("Content-Disposition: attachment; filename=\"ftpup-batch-" + strconv.Itoa(b.Seq) + ".csv\"")
	write("")
	enc := base64.StdEncoding.EncodeToString(csvData)
	for len(enc) > 76 {
		sb.WriteString(enc[:76])
		sb.WriteString("\r\n")
		enc = enc[76:]
	}
	sb.WriteString(enc)
	sb.WriteString("\r\n")
	write("--" + boundary + "--")
	write("")
	return []byte(sb.String()), nil
}

// BuildBody renders the plain-text summary.
func BuildBody(b Batch) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "批次 #%d\n", b.Seq)
	if len(b.Items) > 0 {
		first := b.Items[0].StartedAt
		last := b.Items[0].FinishedAt
		for _, it := range b.Items {
			if it.StartedAt.Before(first) {
				first = it.StartedAt
			}
			if it.FinishedAt.After(last) {
				last = it.FinishedAt
			}
		}
		fmt.Fprintf(&buf, "时间范围: %s ~ %s\n", first.Format(time.RFC3339), last.Format(time.RFC3339))
	}
	if b.RemoteURL != "" {
		fmt.Fprintf(&buf, "远程目标: %s\n", b.RemoteURL)
	}
	ok, fail := Counts(b.Items)
	skipped := 0
	for _, it := range b.Items {
		if it.Status == state.StatusSkippedSame || it.Status == state.StatusSkippedExists {
			skipped++
		}
	}
	fmt.Fprintf(&buf, "统计: 成功 %d (含跳过 %d) / 失败 %d / 待删除 %d\n", ok, skipped, fail, b.PendingDelete)
	if len(b.Warnings) > 0 {
		buf.WriteString("警告:\n")
		for _, w := range b.Warnings {
			fmt.Fprintf(&buf, "  - %s\n", w)
		}
	}
	buf.WriteString("\n")

	tw := tabwriter.NewWriter(&buf, 2, 4, 1, ' ', 0)
	fmt.Fprintln(tw, "序号\t文件名\t大小\t状态\t耗时\t远程路径\t备注")
	for i, it := range b.Items {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n",
			i+1, baseName(it.Path), HumanSize(it.Size), it.Status,
			humanDuration(it), dash(it.RemotePath), dash(it.Error))
	}
	_ = tw.Flush()
	return buf.String()
}

// BuildCSV renders the CSV attachment (UTF-8 BOM, CRLF).
func BuildCSV(items []state.ReportItem) []byte {
	var buf strings.Builder
	buf.WriteString("\ufeff")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	_ = w.Write([]string{"path", "size", "status", "remote_path", "started_at", "finished_at", "duration_ms", "attempts", "error"})
	for _, it := range items {
		dur := int64(0)
		if !it.FinishedAt.IsZero() && !it.StartedAt.IsZero() {
			dur = it.FinishedAt.Sub(it.StartedAt).Milliseconds()
		}
		_ = w.Write([]string{
			it.Path,
			strconv.FormatInt(it.Size, 10),
			string(it.Status),
			it.RemotePath,
			it.StartedAt.Format(time.RFC3339),
			it.FinishedAt.Format(time.RFC3339),
			strconv.FormatInt(dur, 10),
			strconv.Itoa(it.Attempts),
			it.Error,
		})
	}
	w.Flush()
	return []byte(buf.String())
}

func sendSMTP(cfg config.SMTP, password, from string, to []string, msg []byte) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}

	var c *smtp.Client
	var err error
	switch cfg.Mode {
	case "tls":
		conn, derr := tls.Dial("tcp", addr, tlsCfg)
		if derr != nil {
			return fmt.Errorf("smtp tls dial: %w", derr)
		}
		c, err = smtp.NewClient(conn, cfg.Host)
	case "plain":
		c, err = smtp.Dial(addr)
	default: // starttls
		c, err = smtp.Dial(addr)
		if err != nil {
			return fmt.Errorf("smtp dial: %w", err)
		}
		if ok, _ := c.Extension("STARTTLS"); !ok {
			c.Close()
			return fmt.Errorf("smtp server does not support STARTTLS")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			c.Close()
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	defer c.Close()

	if cfg.User != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(smtp.PlainAuth("", cfg.User, password, cfg.Host)); err != nil {
				return fmt.Errorf("smtp auth: %w", err)
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt %s: %w", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	if err := c.Quit(); err != nil {
		return fmt.Errorf("smtp quit: %w", err)
	}
	return nil
}

func baseName(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func humanDuration(it state.ReportItem) string {
	if it.StartedAt.IsZero() || it.FinishedAt.IsZero() {
		return "-"
	}
	d := it.FinishedAt.Sub(it.StartedAt)
	if d < 0 {
		return "-"
	}
	return d.Round(100 * time.Millisecond).String()
}

// HumanSize formats a byte count for the e-mail body.
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
