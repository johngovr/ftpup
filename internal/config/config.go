package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// DefaultUIListen binds an ephemeral loopback port for the desktop panel.
const DefaultUIListen = "127.0.0.1:0"

// Duration is a TOML-friendly duration (e.g. "5m").
type Duration time.Duration

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// D returns the wrapped time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// String implements fmt.Stringer.
func (d Duration) String() string { return time.Duration(d).String() }

type Config struct {
	General General `toml:"general"`
	Watch   Watch   `toml:"watch"`
	Remote  Remote  `toml:"remote"`
	Delete  Delete  `toml:"delete"`
	Report  Report  `toml:"report"`
	History History `toml:"history"`
	Notify  Notify  `toml:"notify"`
	UI      UI      `toml:"ui"`
	Control Control `toml:"control"`
	SMTP    SMTP    `toml:"smtp"`

	// Dir is the directory containing the config file. Relative paths are
	// resolved against it.
	Dir string `toml:"-"`

	// failedDirExplicit records whether remote.failed_dir was supplied, so the
	// runtime root resolution can re-derive the default from the effective root.
	failedDirExplicit bool
}

type General struct {
	Timezone   string         `toml:"timezone"`
	LogFile    string         `toml:"log_file"`
	LogLevel   string         `toml:"log_level"`
	LogMaxSize int            `toml:"log_max_size_mb"`
	LogBackups int            `toml:"log_max_backups"`
	StateDB    string         `toml:"state_db"`
	Location   *time.Location `toml:"-"`
}

type Watch struct {
	// Dir is the single-root shorthand. Dirs is the multi-root list and takes
	// precedence at runtime; Dir is used as a fallback when no dirs entry is
	// valid.
	Dir                 string   `toml:"dir"`
	Dirs                []string `toml:"dirs"`
	Recursive           bool     `toml:"recursive"`
	Depth               int      `toml:"depth"`
	IgnorePatterns      []string `toml:"ignore_patterns"`
	IncludeExtensions   []string `toml:"include_extensions"`
	StabilitySeconds    int      `toml:"stability_seconds"`
	MinAgeSeconds       int      `toml:"min_age_seconds"`
	ScanIntervalSeconds int      `toml:"scan_interval_seconds"`
	IncludeExisting     bool     `toml:"include_existing"`
	IgnoreZeroByte      bool     `toml:"ignore_zero_byte"`
}

func (w Watch) Stability() time.Duration { return time.Duration(w.StabilitySeconds) * time.Second }
func (w Watch) MinAge() time.Duration    { return time.Duration(w.MinAgeSeconds) * time.Second }
func (w Watch) ScanInterval() time.Duration {
	return time.Duration(w.ScanIntervalSeconds) * time.Second
}

// Roots returns the syntactic watch roots: Dirs when set, otherwise Dir. It does
// not touch the filesystem; use Config.ResolveWatchRoots for validated roots.
func (w Watch) Roots() []string {
	if len(w.Dirs) > 0 {
		return w.Dirs
	}
	if strings.TrimSpace(w.Dir) != "" {
		return []string{w.Dir}
	}
	return nil
}

// TLS modes for remote.tls.
const (
	TLSExplicit            = "explicit"
	TLSImplicit            = "implicit"
	TLSExplicitIfAvailable = "explicit-if-available"
)

type Remote struct {
	Protocol              string   `toml:"protocol"`
	Host                  string   `toml:"host"`
	Port                  int      `toml:"port"`
	User                  string   `toml:"user"`
	Auth                  string   `toml:"auth"`
	PasswordEnv           string   `toml:"password_env"`
	KeyPath               string   `toml:"key_path"`
	KeyPassphraseEnv      string   `toml:"key_passphrase_env"`
	HostKeyCheck          string   `toml:"host_key_check"`
	BasePath              string   `toml:"base_path"`
	Passive               bool     `toml:"passive"`
	TLS                   string   `toml:"tls"`
	InsecureSkipVerify    bool     `toml:"insecure_skip_verify"`
	ExistPolicy           string   `toml:"exist_policy"`
	PreserveRelativePath  bool     `toml:"preserve_relative_path"`
	AtomicUpload          bool     `toml:"atomic_upload"`
	MTIMEToleranceSeconds int      `toml:"mtime_tolerance_seconds"`
	ConnectTimeoutSeconds int      `toml:"connect_timeout_seconds"`
	StallTimeoutSeconds   int      `toml:"stall_timeout_seconds"`
	Retries               int      `toml:"retries"`
	RetryBackoff          []string `toml:"retry_backoff"`
	Concurrency           int      `toml:"concurrency"`
	VerifyRetries         int      `toml:"verify_retries"`
	FailedDir             string   `toml:"failed_dir"`

	RetryBackoffDurations []time.Duration `toml:"-"`
}

func (r Remote) ConnectTimeout() time.Duration {
	return time.Duration(r.ConnectTimeoutSeconds) * time.Second
}
func (r Remote) StallTimeout() time.Duration {
	return time.Duration(r.StallTimeoutSeconds) * time.Second
}
func (r Remote) MTIMETolerance() time.Duration {
	return time.Duration(r.MTIMEToleranceSeconds) * time.Second
}

// RequiresTLS reports whether the configured protocol mandates TLS.
func (r Remote) RequiresTLS() bool {
	return r.Protocol == "ftps"
}

// OpportunisticTLS reports whether plain FTP should attempt explicit TLS and
// fall back to plaintext only when the server rejects AUTH TLS.
func (r Remote) OpportunisticTLS() bool {
	return r.Protocol == "ftp" && r.TLS == TLSExplicitIfAvailable
}

// UsesTLS reports whether the connection may carry TLS (required or
// opportunistic).
func (r Remote) UsesTLS() bool {
	return r.RequiresTLS() || r.OpportunisticTLS()
}

type Delete struct {
	// Enabled controls whether successfully uploaded local files are deleted
	// after the after_upload delay. false keeps every local file in place.
	Enabled       bool     `toml:"enabled"`
	AfterUpload   Duration `toml:"after_upload"`
	RetryInterval Duration `toml:"retry_interval"`
}

type Report struct {
	BatchSize       int      `toml:"batch_size"`
	IdleFlush       Duration `toml:"idle_flush"`
	FlushOnShutdown bool     `toml:"flush_on_shutdown"`
	CSVAttachment   bool     `toml:"csv_attachment"`
	// Delivery selects how batch summaries leave the daemon:
	// "log" (default) writes the summary body to the log file; "email"
	// sends it over SMTP as before.
	Delivery string `toml:"delivery"`
}

type History struct {
	// RetentionDays <= 0 keeps reported history forever.
	RetentionDays int `toml:"retention_days"`
}

// Notify configures the desktop notifications produced by the daemon and
// shown by the notify agent.
type Notify struct {
	// Enabled turns notification event emission off. It has no effect on
	// platforms without desktop notification support.
	Enabled bool `toml:"enabled"`
	// Events lists the event kinds to emit: "file", "batch".
	Events []string `toml:"events"`
	// IncludeSkipped also notifies skipped_same / skipped_exists results.
	IncludeSkipped bool `toml:"include_skipped"`
	// MinInterval collapses file notifications created within this window.
	MinInterval Duration `toml:"min_interval"`
}

// WantsEvent reports whether the given notification kind is enabled.
func (n Notify) WantsEvent(kind string) bool {
	if !n.Enabled {
		return false
	}
	for _, e := range n.Events {
		if e == kind {
			return true
		}
	}
	return false
}

// UI configures the desktop agent's panel and system tray.
type UI struct {
	// Enabled turns the panel and tray off. It has no effect on notification
	// delivery, which notify.enabled governs.
	Enabled bool `toml:"enabled"`
	// Listen is the panel's bind address. It must be loopback; an ephemeral
	// port (":0") is chosen by the OS.
	Listen string `toml:"listen"`
	// OpenBrowser opens the panel in the default browser when the agent starts.
	OpenBrowser bool `toml:"open_browser"`
	// Tray shows a system tray icon with a menu. Without a tray host the agent
	// degrades to panel-only.
	Tray bool `toml:"tray"`
}

// Control configures the daemon's local control channel.
type Control struct {
	// Enabled makes the daemon listen on the per-user local control channel
	// (a unix socket on Linux, a named pipe on Windows). When false the daemon
	// does not listen and the panel disables its functional-control buttons.
	Enabled bool `toml:"enabled"`
}

type SMTP struct {
	Host          string   `toml:"host"`
	Port          int      `toml:"port"`
	Mode          string   `toml:"mode"`
	User          string   `toml:"user"`
	PasswordEnv   string   `toml:"password_env"`
	From          string   `toml:"from"`
	To            []string `toml:"to"`
	SubjectPrefix string   `toml:"subject_prefix"`
}

// Secrets holds values read from the environment. They are wrapped in Secret
// so they cannot be written to disk, logged or embedded in an error message by
// accident.
type Secrets struct {
	FTPPassword       Secret
	SFTPPassword      Secret
	SFTPKeyPassphrase Secret
	SMTPPassword      Secret
}

// Defaults returns a Config populated with the documented defaults.
func Defaults() *Config {
	return &Config{
		General: General{
			Timezone:   "",
			LogFile:    "logs/ftpup.log",
			LogLevel:   "info",
			LogMaxSize: 10,
			LogBackups: 5,
			StateDB:    "ftpup.state.db",
		},
		Watch: Watch{
			Recursive:           true,
			Depth:               0,
			IgnorePatterns:      []string{".tmp", ".part", ".crdownload", "~$*", ".*"},
			StabilitySeconds:    15,
			MinAgeSeconds:       0,
			ScanIntervalSeconds: 5,
			IncludeExisting:     true,
			IgnoreZeroByte:      true,
		},
		Remote: Remote{
			Protocol:              "ftp",
			Auth:                  "password",
			PasswordEnv:           "FTPUP_FTP_PASSWORD",
			KeyPassphraseEnv:      "FTPUP_SFTP_KEY_PASSPHRASE",
			HostKeyCheck:          "skip",
			BasePath:              "/",
			Passive:               true,
			TLS:                   TLSExplicit,
			InsecureSkipVerify:    true,
			ExistPolicy:           "skip",
			PreserveRelativePath:  false,
			AtomicUpload:          true,
			MTIMEToleranceSeconds: 2,
			ConnectTimeoutSeconds: 15,
			StallTimeoutSeconds:   60,
			Retries:               3,
			RetryBackoff:          []string{"5s", "30s", "2m"},
			Concurrency:           2,
			VerifyRetries:         0,
		},
		Delete: Delete{
			Enabled:       true,
			AfterUpload:   Duration(5 * time.Minute),
			RetryInterval: Duration(time.Minute),
		},
		Report: Report{
			BatchSize:       50,
			IdleFlush:       Duration(30 * time.Minute),
			FlushOnShutdown: true,
			CSVAttachment:   true,
			Delivery:        "log",
		},
		History: History{
			RetentionDays: 0,
		},
		Notify: Notify{
			Enabled:     true,
			Events:      []string{"file", "batch"},
			MinInterval: Duration(5 * time.Second),
		},
		UI: UI{
			Enabled:     true,
			Listen:      DefaultUIListen,
			OpenBrowser: true,
			Tray:        true,
		},
		Control: Control{
			Enabled: true,
		},
		SMTP: SMTP{
			Port:          587,
			Mode:          "starttls",
			PasswordEnv:   "FTPUP_SMTP_PASSWORD",
			SubjectPrefix: "[ftpup]",
		},
	}
}

// Load reads, defaults, validates and normalizes the config at path.
func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	cfg := Defaults()
	md, err := toml.DecodeFile(abs, cfg)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", abs, err)
	}
	cfg.Dir = filepath.Dir(abs)
	if err := finishConfig(cfg, md); err != nil {
		return nil, err
	}
	return cfg, nil
}

// parseConfig validates and normalizes TOML bytes as if they lived in dir. It
// shares every decode-side check with Load, so the panel can validate edits in
// memory without touching disk.
func parseConfig(data []byte, dir string) (*Config, error) {
	cfg := Defaults()
	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, err
	}
	cfg.Dir = dir
	if err := finishConfig(cfg, md); err != nil {
		return nil, err
	}
	return cfg, nil
}

// finishConfig runs the post-decode checks shared by Load and parseConfig:
// reject unknown fields, then normalize and validate.
func finishConfig(cfg *Config, md toml.MetaData) error {
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return fmt.Errorf("unknown config field(s): %s", strings.Join(keys, ", "))
	}
	if err := cfg.normalize(); err != nil {
		return err
	}
	return cfg.validate()
}

func (c *Config) normalize() error {
	// Normalize watch.dir (single-root shorthand). Path existence is checked at
	// startup / validate time so Load stays portable across machines.
	if d := strings.TrimSpace(c.Watch.Dir); d != "" {
		c.Watch.Dir = absWatchPath(d)
	} else {
		c.Watch.Dir = ""
	}

	// Normalize watch.dirs: drop empty entries, resolve absolute paths, dedupe.
	// Invalid paths are kept for ResolveWatchRoots to report and skip.
	dirs := make([]string, 0, len(c.Watch.Dirs))
	seenRoot := make(map[string]bool, len(c.Watch.Dirs))
	for _, d := range c.Watch.Dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		d = absWatchPath(d)
		key := d
		if filepath.Separator == '\\' {
			key = strings.ToLower(key)
		}
		if seenRoot[key] {
			continue
		}
		seenRoot[key] = true
		dirs = append(dirs, d)
	}
	c.Watch.Dirs = dirs

	// Normalize include_extensions: lowercase with a leading dot. An empty
	// list means "no type filter", so every regular file is eligible.
	if len(c.Watch.IncludeExtensions) > 0 {
		exts := make([]string, 0, len(c.Watch.IncludeExtensions))
		seenExt := make(map[string]bool, len(c.Watch.IncludeExtensions))
		for _, e := range c.Watch.IncludeExtensions {
			e = strings.ToLower(strings.TrimSpace(e))
			if e == "" {
				continue
			}
			if !strings.HasPrefix(e, ".") {
				e = "." + e
			}
			if seenExt[e] {
				continue
			}
			seenExt[e] = true
			exts = append(exts, e)
		}
		c.Watch.IncludeExtensions = exts
	}

	// Normalize notify.events: lowercase, drop empty entries, dedupe.
	events := make([]string, 0, len(c.Notify.Events))
	seenEvent := make(map[string]bool, len(c.Notify.Events))
	for _, e := range c.Notify.Events {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seenEvent[e] {
			continue
		}
		seenEvent[e] = true
		events = append(events, e)
	}
	c.Notify.Events = events

	if listen := strings.TrimSpace(c.UI.Listen); listen != "" {
		c.UI.Listen = listen
	} else {
		c.UI.Listen = DefaultUIListen
	}

	c.failedDirExplicit = strings.TrimSpace(c.Remote.FailedDir) != ""
	if c.failedDirExplicit {
		c.Remote.FailedDir = c.resolveRelative(c.Remote.FailedDir)
	} else {
		// Provisional default from the first syntactic candidate; ApplyWatchRoots
		// re-derives it from the first valid root at startup.
		switch {
		case len(c.Watch.Dirs) > 0:
			c.Remote.FailedDir = filepath.Join(filepath.Dir(c.Watch.Dirs[0]), "ftpup-failed")
		case c.Watch.Dir != "":
			c.Remote.FailedDir = filepath.Join(filepath.Dir(c.Watch.Dir), "ftpup-failed")
		}
	}

	c.General.LogFile = c.resolveRelative(c.General.LogFile)
	if strings.TrimSpace(c.General.StateDB) == "" {
		c.General.StateDB = "ftpup.state.db"
	}
	c.General.StateDB = c.resolveRelative(c.General.StateDB)
	if c.Remote.KeyPath != "" {
		c.Remote.KeyPath = c.resolveRelative(c.Remote.KeyPath)
	}

	c.Remote.RetryBackoffDurations = c.Remote.RetryBackoffDurations[:0]
	for _, raw := range c.Remote.RetryBackoff {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("remote.retry_backoff: invalid duration %q: %w", raw, err)
		}
		c.Remote.RetryBackoffDurations = append(c.Remote.RetryBackoffDurations, d)
	}

	if c.General.Timezone != "" {
		loc, err := time.LoadLocation(c.General.Timezone)
		if err != nil {
			return fmt.Errorf("general.timezone: %w", err)
		}
		c.General.Location = loc
	} else {
		c.General.Location = time.Local
	}
	return nil
}

func (c *Config) resolveRelative(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.Dir, p)
}

// absWatchPath resolves a watch path against the process working directory, not
// the config directory, matching the documented behavior.
func absWatchPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func (c *Config) validate() error {
	if len(c.Watch.Roots()) == 0 {
		return fmt.Errorf("watch.dir or watch.dirs is required")
	}
	if c.Watch.StabilitySeconds <= 0 {
		return fmt.Errorf("watch.stability_seconds must be > 0")
	}
	if c.Watch.MinAgeSeconds < 0 {
		return fmt.Errorf("watch.min_age_seconds must be >= 0")
	}
	for _, e := range c.Watch.IncludeExtensions {
		if !strings.HasPrefix(e, ".") || len(e) < 2 {
			return fmt.Errorf("watch.include_extensions: invalid extension %q", e)
		}
	}
	if c.Watch.ScanIntervalSeconds <= 0 {
		return fmt.Errorf("watch.scan_interval_seconds must be > 0")
	}
	if c.Watch.Depth < 0 {
		return fmt.Errorf("watch.depth must be >= 0")
	}

	switch c.Remote.Protocol {
	case "ftp", "ftps", "sftp":
	default:
		return fmt.Errorf("remote.protocol: invalid %q (ftp|ftps|sftp)", c.Remote.Protocol)
	}
	if strings.TrimSpace(c.Remote.Host) == "" {
		return fmt.Errorf("remote.host is required")
	}
	if strings.TrimSpace(c.Remote.User) == "" {
		return fmt.Errorf("remote.user is required")
	}
	if strings.TrimSpace(c.Remote.BasePath) == "" {
		return fmt.Errorf("remote.base_path is required")
	}
	if c.Remote.Port == 0 {
		switch {
		case c.Remote.Protocol == "sftp":
			c.Remote.Port = 22
		case c.Remote.Protocol == "ftps" && c.Remote.TLS == TLSImplicit:
			c.Remote.Port = 990
		default:
			c.Remote.Port = 21
		}
	}
	if c.Remote.Port < 1 || c.Remote.Port > 65535 {
		return fmt.Errorf("remote.port: invalid %d", c.Remote.Port)
	}
	if c.Remote.Auth != "password" && c.Remote.Auth != "key" {
		return fmt.Errorf("remote.auth: invalid %q (password|key)", c.Remote.Auth)
	}
	if c.Remote.Auth == "key" {
		if c.Remote.Protocol != "sftp" {
			return fmt.Errorf("remote.auth=key is only supported for sftp")
		}
		if strings.TrimSpace(c.Remote.KeyPath) == "" {
			return fmt.Errorf("remote.key_path is required when remote.auth=key")
		}
	}
	if c.Remote.Protocol == "sftp" && c.Remote.Auth == "password" && c.Remote.PasswordEnv == "" {
		c.Remote.PasswordEnv = "FTPUP_SFTP_PASSWORD"
	}
	if c.Remote.Protocol == "ftp" || c.Remote.Protocol == "ftps" {
		if c.Remote.PasswordEnv == "" {
			return fmt.Errorf("remote.password_env is required")
		}
	}
	if c.Remote.TLS != TLSExplicit && c.Remote.TLS != TLSImplicit && c.Remote.TLS != TLSExplicitIfAvailable {
		return fmt.Errorf("remote.tls: invalid %q (explicit|implicit|explicit-if-available)", c.Remote.TLS)
	}
	if c.Remote.TLS == TLSExplicitIfAvailable && c.Remote.Protocol != "ftp" {
		return fmt.Errorf("remote.tls=explicit-if-available is only supported for protocol=ftp")
	}
	if c.Remote.ExistPolicy != "skip" && c.Remote.ExistPolicy != "overwrite" {
		return fmt.Errorf("remote.exist_policy: invalid %q (skip|overwrite)", c.Remote.ExistPolicy)
	}
	if c.Remote.MTIMEToleranceSeconds < 0 {
		return fmt.Errorf("remote.mtime_tolerance_seconds must be >= 0")
	}
	if c.Remote.ConnectTimeoutSeconds <= 0 {
		return fmt.Errorf("remote.connect_timeout_seconds must be > 0")
	}
	if c.Remote.StallTimeoutSeconds <= 0 {
		return fmt.Errorf("remote.stall_timeout_seconds must be > 0")
	}
	if c.Remote.Retries < 0 {
		return fmt.Errorf("remote.retries must be >= 0")
	}
	if c.Remote.VerifyRetries < 0 {
		return fmt.Errorf("remote.verify_retries must be >= 0")
	}
	if c.Remote.Concurrency < 1 {
		return fmt.Errorf("remote.concurrency must be >= 1")
	}
	if len(c.Remote.RetryBackoffDurations) < c.Remote.Retries {
		return fmt.Errorf("remote.retry_backoff must provide at least remote.retries entries")
	}

	if c.Delete.AfterUpload.D() < 0 {
		return fmt.Errorf("delete.after_upload must be >= 0")
	}
	if c.Delete.RetryInterval.D() <= 0 {
		return fmt.Errorf("delete.retry_interval must be > 0")
	}
	if c.Report.BatchSize < 1 {
		return fmt.Errorf("report.batch_size must be >= 1")
	}
	if c.Report.IdleFlush.D() <= 0 {
		return fmt.Errorf("report.idle_flush must be > 0")
	}
	switch c.Report.Delivery {
	case "log", "email":
	default:
		return fmt.Errorf("report.delivery: invalid %q (log|email)", c.Report.Delivery)
	}
	if c.History.RetentionDays < 0 {
		return fmt.Errorf("history.retention_days must be >= 0")
	}
	for _, e := range c.Notify.Events {
		if e != "file" && e != "batch" {
			return fmt.Errorf("notify.events: invalid %q (file|batch)", e)
		}
	}
	if c.Notify.MinInterval.D() <= 0 {
		return fmt.Errorf("notify.min_interval must be > 0")
	}
	if err := validateUIListen(c.UI.Listen); err != nil {
		return err
	}

	switch c.General.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("general.log_level: invalid %q (debug|info|warn|error)", c.General.LogLevel)
	}
	if c.General.LogMaxSize < 1 {
		return fmt.Errorf("general.log_max_size_mb must be >= 1")
	}
	if c.General.LogBackups < 0 {
		return fmt.Errorf("general.log_max_backups must be >= 0")
	}

	// SMTP settings are only required when reports are delivered by e-mail.
	if c.Report.Delivery == "email" {
		if strings.TrimSpace(c.SMTP.Host) == "" {
			return fmt.Errorf("smtp.host is required")
		}
		if c.SMTP.Port < 1 || c.SMTP.Port > 65535 {
			return fmt.Errorf("smtp.port: invalid %d", c.SMTP.Port)
		}
		switch c.SMTP.Mode {
		case "starttls", "tls", "plain":
		default:
			return fmt.Errorf("smtp.mode: invalid %q (starttls|tls|plain)", c.SMTP.Mode)
		}
		if len(c.SMTP.To) == 0 {
			return fmt.Errorf("smtp.to must contain at least one address")
		}
	}
	return nil
}

// IsLoopbackHost reports whether host names the loopback interface: the
// literal "localhost" or a loopback IP address. It is the single source of
// truth shared by the config validator and the panel.
func IsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidateLoopbackListen rejects a host:port bind address whose host is not
// loopback, so the panel can never be reachable from the network. Callers add
// their own field prefix ("ui.listen" / "web").
func ValidateLoopbackListen(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if !IsLoopbackHost(host) {
		return fmt.Errorf("%q must bind to the loopback interface", addr)
	}
	return nil
}

// validateUIListen rejects panel bind addresses that are not loopback. The
// panel must never be reachable from the network.
func validateUIListen(addr string) error {
	if err := ValidateLoopbackListen(addr); err != nil {
		return fmt.Errorf("ui.listen: %w", err)
	}
	return nil
}

// ResolveSecrets reads required passwords from the environment. Any missing
// variable is reported by name using EnvError.
func (c *Config) ResolveSecrets() (*Secrets, error) {
	s := &Secrets{}
	missing := func(name, purpose string) error {
		return &EnvError{Variable: name, Purpose: purpose}
	}

	switch c.Remote.Protocol {
	case "ftp", "ftps":
		v, ok := os.LookupEnv(c.Remote.PasswordEnv)
		if !ok || v == "" {
			return nil, missing(c.Remote.PasswordEnv, "FTP password")
		}
		s.FTPPassword = NewSecret(v)
	case "sftp":
		if c.Remote.Auth == "password" {
			name := c.Remote.PasswordEnv
			if name == "" {
				name = "FTPUP_SFTP_PASSWORD"
			}
			v, ok := os.LookupEnv(name)
			if !ok || v == "" {
				return nil, missing(name, "SFTP password")
			}
			s.SFTPPassword = NewSecret(v)
		} else {
			// Passphrase is only required when the key is encrypted; the
			// uploader validates that when it parses the key.
			s.SFTPKeyPassphrase = NewSecret(os.Getenv(c.Remote.KeyPassphraseEnv))
		}
	}

	if c.Report.Delivery == "email" && c.SMTP.User != "" {
		name := c.SMTP.PasswordEnv
		if name == "" {
			name = "FTPUP_SMTP_PASSWORD"
		}
		v, ok := os.LookupEnv(name)
		if !ok || v == "" {
			return nil, missing(name, "SMTP password")
		}
		s.SMTPPassword = NewSecret(v)
	}
	return s, nil
}

// EnvError indicates a required environment variable is missing.
type EnvError struct {
	Variable string
	Purpose  string
}

func (e *EnvError) Error() string {
	return fmt.Sprintf("required environment variable %s is not set (%s)", e.Variable, e.Purpose)
}

// RemoteURL returns a password-free description of the target, suitable for
// logs and e-mail.
func (c *Config) RemoteURL() string {
	scheme := c.Remote.Protocol
	if c.Remote.OpportunisticTLS() {
		scheme = "ftp+tls-if-available"
	}
	return fmt.Sprintf("%s://%s@%s:%s%s",
		scheme, c.Remote.User, c.Remote.Host,
		strconv.Itoa(c.Remote.Port), c.Remote.BasePath)
}
