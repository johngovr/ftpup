package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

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
	SMTP    SMTP    `toml:"smtp"`

	// Dir is the directory containing the config file. Relative paths are
	// resolved against it.
	Dir string `toml:"-"`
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
	Dir                 string   `toml:"dir"`
	Recursive           bool     `toml:"recursive"`
	Depth               int      `toml:"depth"`
	IgnorePatterns      []string `toml:"ignore_patterns"`
	StabilitySeconds    int      `toml:"stability_seconds"`
	ScanIntervalSeconds int      `toml:"scan_interval_seconds"`
	IncludeExisting     bool     `toml:"include_existing"`
	IgnoreZeroByte      bool     `toml:"ignore_zero_byte"`
}

func (w Watch) Stability() time.Duration { return time.Duration(w.StabilitySeconds) * time.Second }
func (w Watch) ScanInterval() time.Duration {
	return time.Duration(w.ScanIntervalSeconds) * time.Second
}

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

type Delete struct {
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

// Secrets holds values read from the environment. They are never written to
// disk or logged.
type Secrets struct {
	FTPPassword       string
	SFTPPassword      string
	SFTPKeyPassphrase string
	SMTPPassword      string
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
			TLS:                   "explicit",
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
		},
		Delete: Delete{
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
	cfg.Dir = filepath.Dir(abs)

	md, err := toml.DecodeFile(abs, cfg)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", abs, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown config field(s): %s", strings.Join(keys, ", "))
	}

	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) normalize() error {
	// Failed dir default: sibling of watch dir.
	watchAbs := c.Watch.Dir
	if watchAbs != "" && !filepath.IsAbs(watchAbs) {
		// Watch dir is documented as a normal filesystem path; resolve against
		// the process working directory, not the config dir.
		if a, err := filepath.Abs(watchAbs); err == nil {
			watchAbs = a
		}
	}
	c.Watch.Dir = watchAbs

	if c.Remote.FailedDir == "" {
		if c.Watch.Dir != "" {
			c.Remote.FailedDir = filepath.Join(filepath.Dir(c.Watch.Dir), "ftpup-failed")
		}
	} else {
		c.Remote.FailedDir = c.resolveRelative(c.Remote.FailedDir)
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

func (c *Config) validate() error {
	if strings.TrimSpace(c.Watch.Dir) == "" {
		return fmt.Errorf("watch.dir is required")
	}
	if c.Watch.StabilitySeconds <= 0 {
		return fmt.Errorf("watch.stability_seconds must be > 0")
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
		case c.Remote.Protocol == "ftps" && c.Remote.TLS == "implicit":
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
	if c.Remote.TLS != "explicit" && c.Remote.TLS != "implicit" {
		return fmt.Errorf("remote.tls: invalid %q (explicit|implicit)", c.Remote.TLS)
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
		s.FTPPassword = v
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
			s.SFTPPassword = v
		} else {
			// Passphrase is only required when the key is encrypted; the
			// uploader validates that when it parses the key.
			s.SFTPKeyPassphrase = os.Getenv(c.Remote.KeyPassphraseEnv)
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
		s.SMTPPassword = v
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
	return fmt.Sprintf("%s://%s@%s:%s%s",
		c.Remote.Protocol, c.Remote.User, c.Remote.Host,
		strconv.Itoa(c.Remote.Port), c.Remote.BasePath)
}
