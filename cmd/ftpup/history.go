package main

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/mailer"
	"github.com/johngovr/ftpup/internal/state"
)

const timeLayout = "2006-01-02 15:04:05"

var validStatuses = map[state.Status]bool{
	state.StatusOK:            true,
	state.StatusSkippedSame:   true,
	state.StatusSkippedExists: true,
	state.StatusOverwritten:   true,
	state.StatusFailed:        true,
}

// statusFlags collects repeated -status values.
type statusFlags []string

func (s *statusFlags) String() string { return strings.Join(*s, ",") }

func (s *statusFlags) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func cmdHistory(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	dbFlag := fs.String("db", "", "state database path (default: general.state_db)")
	file := fs.String("file", "", "fuzzy file-name filter (case-insensitive substring)")
	days := fs.Int("days", 0, "only the last N days, including today (0 = no time filter)")
	sinceStr := fs.String("since", "", "start time (YYYY-MM-DD or RFC3339)")
	untilStr := fs.String("until", "", "end time (YYYY-MM-DD or RFC3339; date means end of day)")
	limit := fs.Int("limit", 20, "maximum rows (0 = no limit)")
	asJSON := fs.Bool("json", false, "print JSON")
	asCSV := fs.Bool("csv", false, "print CSV")
	var statuses statusFlags
	fs.Var(&statuses, "status", "filter by status (repeatable: ok|skipped_same|skipped_exists|overwritten|failed)")

	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if *asJSON && *asCSV {
		fmt.Fprintln(os.Stderr, "history: -json and -csv are mutually exclusive")
		return exitConfig
	}
	if *limit < 0 {
		fmt.Fprintln(os.Stderr, "history: -limit must be >= 0")
		return exitConfig
	}
	sts, err := parseStatuses(statuses)
	if err != nil {
		fmt.Fprintf(os.Stderr, "history: %v\n", err)
		return exitConfig
	}

	cfg, dbPath, code := loadQueryConfig(*cfgFlag, *dbFlag)
	if code != exitOK {
		return code
	}
	loc := cfg.General.Location
	since, until, err := parseRange(*days, *sinceStr, *untilStr, loc, time.Now().In(loc))
	if err != nil {
		fmt.Fprintf(os.Stderr, "history: %v\n", err)
		return exitConfig
	}

	store, err := state.OpenReadOnly(dbPath, loc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "history: %v\n", err)
		return exitConfig
	}
	defer store.Close()

	items, err := store.QueryHistory(state.HistoryFilter{
		FileContains: *file,
		Statuses:     sts,
		Since:        since,
		Until:        until,
		Limit:        *limit,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "history: %v\n", err)
		return exitFailure
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "无记录")
		return exitOK
	}

	switch {
	case *asJSON:
		if err := writeHistoryJSON(out, items, loc); err != nil {
			fmt.Fprintf(os.Stderr, "history: %v\n", err)
			return exitFailure
		}
	case *asCSV:
		if err := writeHistoryCSV(out, items); err != nil {
			fmt.Fprintf(os.Stderr, "history: %v\n", err)
			return exitFailure
		}
	default:
		writeHistoryTable(out, items, loc)
	}
	return exitOK
}

func cmdStats(args []string, out io.Writer) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	dbFlag := fs.String("db", "", "state database path (default: general.state_db)")
	days := fs.Int("days", 7, "statistics window in days, including today")
	sinceStr := fs.String("since", "", "start time (YYYY-MM-DD or RFC3339)")
	untilStr := fs.String("until", "", "end time (YYYY-MM-DD or RFC3339; date means end of day)")
	asJSON := fs.Bool("json", false, "print JSON")
	asCSV := fs.Bool("csv", false, "print CSV")

	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if *asJSON && *asCSV {
		fmt.Fprintln(os.Stderr, "stats: -json and -csv are mutually exclusive")
		return exitConfig
	}
	if *days < 0 {
		fmt.Fprintln(os.Stderr, "stats: -days must be >= 0")
		return exitConfig
	}

	cfg, dbPath, code := loadQueryConfig(*cfgFlag, *dbFlag)
	if code != exitOK {
		return code
	}
	loc := cfg.General.Location
	since, until, err := parseRange(*days, *sinceStr, *untilStr, loc, time.Now().In(loc))
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats: %v\n", err)
		return exitConfig
	}
	if since == nil || until == nil {
		fmt.Fprintln(os.Stderr, "stats: requires -days > 0 or both -since and -until")
		return exitConfig
	}
	if !until.After(*since) {
		fmt.Fprintln(os.Stderr, "stats: -until must be after -since")
		return exitConfig
	}

	store, err := state.OpenReadOnly(dbPath, loc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats: %v\n", err)
		return exitConfig
	}
	defer store.Close()

	result, err := store.AggregateStats(*since, *until)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats: %v\n", err)
		return exitFailure
	}

	switch {
	case *asJSON:
		if err := writeStatsJSON(out, result, loc); err != nil {
			fmt.Fprintf(os.Stderr, "stats: %v\n", err)
			return exitFailure
		}
	case *asCSV:
		if err := writeStatsCSV(out, result); err != nil {
			fmt.Fprintf(os.Stderr, "stats: %v\n", err)
			return exitFailure
		}
	default:
		writeStatsTable(out, result, loc)
	}
	return exitOK
}

// loadQueryConfig resolves the config (optional when -db is given) and the
// database path.
func loadQueryConfig(configFlag, dbFlag string) (*config.Config, string, int) {
	cfg := config.Defaults()
	cfg.General.Location = time.Local

	cfgPath, _, err := config.ResolveConfigPath(configFlag)
	switch {
	case err == nil:
		loaded, lerr := config.Load(cfgPath)
		if lerr != nil {
			fmt.Fprintf(os.Stderr, "config error: %v\n", lerr)
			return nil, "", exitConfig
		}
		cfg = loaded
	case configFlag != "" || dbFlag == "":
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return nil, "", exitConfig
	}

	db := dbFlag
	if db == "" {
		db = cfg.General.StateDB
	} else if !filepath.IsAbs(db) {
		abs, aerr := filepath.Abs(db)
		if aerr != nil {
			fmt.Fprintf(os.Stderr, "config error: resolve -db: %v\n", aerr)
			return nil, "", exitConfig
		}
		db = abs
	}
	return cfg, db, exitOK
}

func parseStatuses(raw []string) ([]state.Status, error) {
	out := make([]state.Status, 0, len(raw))
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			st := state.Status(part)
			if !validStatuses[st] {
				return nil, fmt.Errorf("invalid status %q (ok|skipped_same|skipped_exists|overwritten|failed)", part)
			}
			out = append(out, st)
		}
	}
	return out, nil
}

// parseRange turns -days / -since / -until into a half-open time window.
func parseRange(days int, sinceStr, untilStr string, loc *time.Location, now time.Time) (*time.Time, *time.Time, error) {
	var since, until *time.Time
	if strings.TrimSpace(sinceStr) != "" {
		t, err := parseTimeArg(sinceStr, loc, false)
		if err != nil {
			return nil, nil, err
		}
		since = &t
	}
	if strings.TrimSpace(untilStr) != "" {
		t, err := parseTimeArg(untilStr, loc, true)
		if err != nil {
			return nil, nil, err
		}
		until = &t
	}
	if since == nil && until == nil && days > 0 {
		start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).
			AddDate(0, 0, -(days - 1))
		since = &start
		end := now
		until = &end
	}
	if since != nil && until == nil {
		end := now
		until = &end
	}
	if until != nil && since == nil && days > 0 {
		start := until.AddDate(0, 0, -days)
		since = &start
	}
	if since != nil && until != nil && !until.After(*since) {
		return nil, nil, fmt.Errorf("-until must be after -since")
	}
	return since, until, nil
}

func parseTimeArg(raw string, loc *time.Location, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if endOfDay {
			return t.AddDate(0, 0, 1), nil
		}
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.In(loc), nil
	}
	return time.Time{}, fmt.Errorf("invalid time %q (want YYYY-MM-DD or RFC3339)", raw)
}

func writeHistoryTable(out io.Writer, items []state.ReportItem, loc *time.Location) {
	tw := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "完成时间\t文件名\t大小\t状态\t耗时\t远程路径\t错误")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			it.FinishedAt.In(loc).Format(timeLayout),
			it.FileName,
			mailer.HumanSize(it.Size),
			it.Status,
			itemDuration(it),
			dash(it.RemotePath),
			dash(it.Error))
	}
	_ = tw.Flush()
}

type historyJSONRow struct {
	Path       string `json:"path"`
	FileName   string `json:"file_name"`
	Size       int64  `json:"size"`
	Status     string `json:"status"`
	RemotePath string `json:"remote_path"`
	Target     string `json:"target"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	DurationMS int64  `json:"duration_ms"`
	Attempts   int    `json:"attempts"`
	Error      string `json:"error"`
}

func writeHistoryJSON(out io.Writer, items []state.ReportItem, loc *time.Location) error {
	rows := make([]historyJSONRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, historyJSONRow{
			Path:       it.Path,
			FileName:   it.FileName,
			Size:       it.Size,
			Status:     string(it.Status),
			RemotePath: it.RemotePath,
			Target:     it.Target,
			StartedAt:  it.StartedAt.In(loc).Format(timeLayout),
			FinishedAt: it.FinishedAt.In(loc).Format(timeLayout),
			DurationMS: itemDurationMS(it),
			Attempts:   it.Attempts,
			Error:      it.Error,
		})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(rows)
}

func writeHistoryCSV(out io.Writer, items []state.ReportItem) error {
	w := csv.NewWriter(out)
	if err := w.Write([]string{"finished_at", "file_name", "size", "status", "duration_ms", "remote_path", "error"}); err != nil {
		return err
	}
	for _, it := range items {
		if err := w.Write([]string{
			it.FinishedAt.Format(time.RFC3339),
			it.FileName,
			strconv.FormatInt(it.Size, 10),
			string(it.Status),
			strconv.FormatInt(itemDurationMS(it), 10),
			it.RemotePath,
			it.Error,
		}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func writeStatsTable(out io.Writer, result state.StatsResult, loc *time.Location) {
	tw := tabwriter.NewWriter(out, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "日期\t文件数\t传输量\t成功\t失败\t跳过")
	for _, day := range result.Days {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t%d\n",
			day.Date.In(loc).Format("2006-01-02"), day.Files,
			mailer.HumanSize(day.Bytes), day.OK, day.Failed, day.Skipped)
	}
	_ = tw.Flush()
	if len(result.Days) == 0 {
		fmt.Fprintln(out, "无记录")
	}
	fmt.Fprintf(out, "合计: 文件 %d / 传输量 %s / 成功 %d / 失败 %d / 跳过 %d\n",
		result.Totals.Files, mailer.HumanSize(result.Totals.Bytes),
		result.Totals.OK, result.Totals.Failed, result.Totals.Skipped)
	fmt.Fprintf(out, "日均传输量: %s（窗口 %d 天）\n",
		mailer.HumanSize(result.AverageBytes), result.WindowDays)
	if result.Peak != nil {
		fmt.Fprintf(out, "峰值日: %s（%d 个文件, %s）\n",
			result.Peak.Date.In(loc).Format("2006-01-02"),
			result.Peak.Files, mailer.HumanSize(result.Peak.Bytes))
	}
}

type statsDayJSON struct {
	Date    string `json:"date,omitempty"`
	Files   int    `json:"files"`
	OK      int    `json:"ok"`
	Failed  int    `json:"failed"`
	Skipped int    `json:"skipped"`
	Bytes   int64  `json:"bytes"`
}

type statsJSON struct {
	Days         []statsDayJSON `json:"days"`
	Totals       statsDayJSON   `json:"totals"`
	AverageBytes int64          `json:"average_bytes"`
	Peak         *statsDayJSON  `json:"peak,omitempty"`
}

func writeStatsJSON(out io.Writer, result state.StatsResult, loc *time.Location) error {
	doc := statsJSON{
		Days:         make([]statsDayJSON, 0, len(result.Days)),
		Totals:       toStatsDayJSON(result.Totals, loc),
		AverageBytes: result.AverageBytes,
	}
	for _, day := range result.Days {
		doc.Days = append(doc.Days, toStatsDayJSON(day, loc))
	}
	if result.Peak != nil {
		peak := toStatsDayJSON(*result.Peak, loc)
		doc.Peak = &peak
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func toStatsDayJSON(day state.DayStat, loc *time.Location) statsDayJSON {
	d := statsDayJSON{
		Files:   day.Files,
		OK:      day.OK,
		Failed:  day.Failed,
		Skipped: day.Skipped,
		Bytes:   day.Bytes,
	}
	if !day.Date.IsZero() {
		d.Date = day.Date.In(loc).Format("2006-01-02")
	}
	return d
}

func writeStatsCSV(out io.Writer, result state.StatsResult) error {
	w := csv.NewWriter(out)
	if err := w.Write([]string{"date", "files", "bytes", "ok", "failed", "skipped"}); err != nil {
		return err
	}
	for _, day := range result.Days {
		if err := w.Write([]string{
			day.Date.Format("2006-01-02"),
			strconv.Itoa(day.Files),
			strconv.FormatInt(day.Bytes, 10),
			strconv.Itoa(day.OK),
			strconv.Itoa(day.Failed),
			strconv.Itoa(day.Skipped),
		}); err != nil {
			return err
		}
	}
	if err := w.Write([]string{
		"TOTAL",
		strconv.Itoa(result.Totals.Files),
		strconv.FormatInt(result.Totals.Bytes, 10),
		strconv.Itoa(result.Totals.OK),
		strconv.Itoa(result.Totals.Failed),
		strconv.Itoa(result.Totals.Skipped),
	}); err != nil {
		return err
	}
	w.Flush()
	return w.Error()
}

func itemDurationMS(it state.ReportItem) int64 {
	if it.StartedAt.IsZero() || it.FinishedAt.IsZero() || it.FinishedAt.Before(it.StartedAt) {
		return 0
	}
	return it.FinishedAt.Sub(it.StartedAt).Milliseconds()
}

func itemDuration(it state.ReportItem) string {
	ms := itemDurationMS(it)
	if ms <= 0 {
		return "-"
	}
	return (time.Duration(ms) * time.Millisecond).Round(100 * time.Millisecond).String()
}

func dash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
