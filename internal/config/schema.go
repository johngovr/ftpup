package config

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Tier classifies how a config field takes effect once the daemon or the
// desktop agent is already running. It is the single source of truth behind the
// panel's 「配置」field badges.
type Tier string

const (
	// TierHot fields are read live by the running daemon, so a reload applies
	// them immediately. The panel labels them 「普通」.
	TierHot Tier = "hot"
	// TierDaemonRestart fields are snapshotted into an object at daemon start,
	// so a change only takes effect after the daemon service restarts. The panel
	// labels them 「需重启守护进程」.
	TierDaemonRestart Tier = "daemon-restart"
	// TierAgentRestart fields govern the desktop agent itself, so a change only
	// takes effect after the agent restarts. The panel labels them 「需重启代理」.
	TierAgentRestart Tier = "agent-restart"
	// TierNoOp fields exist in the config and example but have no runtime effect
	// today. The panel labels them 「未生效」 so they do not mislead.
	TierNoOp Tier = "no-op"
)

// FieldType is the editing control the panel should use for a field.
type FieldType string

const (
	TypeString     FieldType = "string"
	TypeInt        FieldType = "int"
	TypeBool       FieldType = "bool"
	TypeDuration   FieldType = "duration"
	TypeStringList FieldType = "string-list"
	TypeEnum       FieldType = "enum"
)

// Field is one config field as the panel sees it: its identity, editing
// metadata and how the running processes pick it up, plus the current and
// default values formatted for display. Values are strings so the panel renders
// text uniformly; secret values never appear here.
type Field struct {
	// Key is the dotted config key, e.g. "remote.host".
	Key string `json:"key"`
	// Name is the field name within its section, e.g. "host".
	Name string `json:"name"`
	// Type selects the panel's editing control.
	Type FieldType `json:"type"`
	// Tier is the field's effective tier.
	Tier Tier `json:"tier"`
	// Options lists the allowed values for an enum field.
	Options []string `json:"options,omitempty"`
	// Secret marks a field that names an environment variable holding a secret.
	// The value is a variable name; the password itself is never shown, only its
	// set/unset status.
	Secret bool `json:"secret,omitempty"`
	// Hint is a short input hint for the operator.
	Hint string `json:"hint,omitempty"`
	// Value is the current value, formatted for display.
	Value string `json:"value"`
	// Default is the documented default, formatted for display.
	Default string `json:"default"`
}

// NoOp reports whether the field has no runtime effect today.
func (f Field) NoOp() bool { return f.Tier == TierNoOp }

// Section groups fields by the config table they belong to.
type Section struct {
	// Name is the toml table name, e.g. "remote".
	Name string `json:"name"`
	// Title is the Chinese label shown in the panel.
	Title string `json:"title"`
	// Fields are the section's fields, in schema order.
	Fields []Field `json:"fields"`
}

// fieldSchema is the static metadata for one field: everything except the
// current and default values, which Describe derives from the live and default
// Config.
type fieldSchema struct {
	name    string
	typ     FieldType
	tier    Tier
	options []string
	secret  bool
	hint    string
}

type sectionSchema struct {
	name   string
	title  string
	fields []fieldSchema
}

// schemaSections is the single source of truth the panel renders. It covers
// every ftpup.toml table; every field must have a toml counterpart and the tiers
// must match the spec, both of which schema_test.go guards.
var schemaSections = []sectionSchema{
	{
		name:  "general",
		title: "常规",
		fields: []fieldSchema{
			{name: "timezone", typ: TypeString, tier: TierDaemonRestart, hint: "空 = 系统本地时区，如 Asia/Shanghai"},
			{name: "log_file", typ: TypeString, tier: TierDaemonRestart, hint: "相对配置文件所在目录"},
			{name: "log_level", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"debug", "info", "warn", "error"}},
			{name: "log_max_size_mb", typ: TypeInt, tier: TierDaemonRestart, hint: "单个日志文件的最大大小（MB）"},
			{name: "log_max_backups", typ: TypeInt, tier: TierDaemonRestart, hint: "保留的滚动日志份数"},
			{name: "state_db", typ: TypeString, tier: TierDaemonRestart, hint: "SQLite 状态 / 历史数据库路径"},
		},
	},
	{
		name:  "watch",
		title: "监控",
		fields: []fieldSchema{
			{name: "dir", typ: TypeString, tier: TierDaemonRestart, hint: "单根目录简写；dirs 全部无效时回退到它"},
			{name: "dirs", typ: TypeStringList, tier: TierDaemonRestart, hint: "优先使用的监控根目录列表；无效项会被跳过"},
			{name: "recursive", typ: TypeBool, tier: TierDaemonRestart, hint: "是否递归扫描子目录"},
			{name: "depth", typ: TypeInt, tier: TierDaemonRestart, hint: "递归深度；0 = 不限"},
			{name: "ignore_patterns", typ: TypeStringList, tier: TierDaemonRestart, hint: "忽略的文件名通配模式"},
			{name: "include_extensions", typ: TypeStringList, tier: TierDaemonRestart, hint: "扩展名白名单，如 .csv；空 = 不过滤"},
			{name: "stability_seconds", typ: TypeInt, tier: TierDaemonRestart, hint: "文件 size 与 mtime 保持稳定多少秒后视为完整"},
			{name: "min_age_seconds", typ: TypeInt, tier: TierDaemonRestart, hint: "文件最小年龄；0 = 仅用稳定性窗口"},
			{name: "scan_interval_seconds", typ: TypeInt, tier: TierDaemonRestart, hint: "两轮扫描之间的间隔"},
			{name: "include_existing", typ: TypeBool, tier: TierDaemonRestart, hint: "启动时是否纳入已存在的文件"},
			{name: "ignore_zero_byte", typ: TypeBool, tier: TierDaemonRestart, hint: "是否忽略零字节文件"},
		},
	},
	{
		name:  "remote",
		title: "远程",
		fields: []fieldSchema{
			{name: "protocol", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"ftp", "ftps", "sftp"}},
			{name: "host", typ: TypeString, tier: TierDaemonRestart},
			{name: "port", typ: TypeInt, tier: TierDaemonRestart, hint: "0 = 按协议取默认端口（ftp/ftps 21、ftps 隐式 990、sftp 22）"},
			{name: "user", typ: TypeString, tier: TierDaemonRestart},
			{name: "auth", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"password", "key"}, hint: "auth=key 仅支持 sftp"},
			{name: "password_env", typ: TypeString, tier: TierDaemonRestart, secret: true, hint: "保存口令的环境变量名；口令值只读"},
			{name: "key_path", typ: TypeString, tier: TierDaemonRestart, hint: "sftp 私钥路径（auth=key 时必填）"},
			{name: "key_passphrase_env", typ: TypeString, tier: TierDaemonRestart, secret: true, hint: "保存私钥口令的环境变量名；口令值只读"},
			{name: "host_key_check", typ: TypeString, tier: TierNoOp, hint: "当前无运行时效果（sftp 固定跳过主机密钥校验）"},
			{name: "base_path", typ: TypeString, tier: TierHot, hint: "远程上传基路径；必填"},
			{name: "passive", typ: TypeBool, tier: TierNoOp, hint: "当前无运行时效果（仅测试读取）"},
			{name: "tls", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"explicit", "implicit", "explicit-if-available"}, hint: "explicit-if-available 仅用于 protocol=ftp"},
			{name: "insecure_skip_verify", typ: TypeBool, tier: TierDaemonRestart, hint: "是否跳过 TLS 证书校验"},
			{name: "exist_policy", typ: TypeEnum, tier: TierHot, options: []string{"skip", "overwrite"}, hint: "远程已存在时的策略"},
			{name: "preserve_relative_path", typ: TypeBool, tier: TierHot, hint: "true = 保留本地子目录层级"},
			{name: "atomic_upload", typ: TypeBool, tier: TierHot, hint: "先写临时文件再改名，避免半截文件"},
			{name: "mtime_tolerance_seconds", typ: TypeInt, tier: TierHot, hint: "判定 skipped_same 的 mtime 容差"},
			{name: "connect_timeout_seconds", typ: TypeInt, tier: TierDaemonRestart, hint: "连接超时"},
			{name: "stall_timeout_seconds", typ: TypeInt, tier: TierHot, hint: "连续多久无进度即判定停滞并断连"},
			{name: "retries", typ: TypeInt, tier: TierHot, hint: "失败后的额外重试次数"},
			{name: "retry_backoff", typ: TypeStringList, tier: TierHot, hint: "每次重试前的等待时长，如 5s / 30s / 2m；至少 retries 项"},
			{name: "concurrency", typ: TypeInt, tier: TierDaemonRestart, hint: "并发上传的 worker 数"},
			{name: "verify_retries", typ: TypeInt, tier: TierDaemonRestart, hint: "上传后 size 校验失败时的额外重试次数"},
			{name: "failed_dir", typ: TypeString, tier: TierDaemonRestart, hint: "重试耗尽后的归档目录；空 = watch 根的兄弟目录 ftpup-failed"},
		},
	},
	{
		name:  "delete",
		title: "删除",
		fields: []fieldSchema{
			{name: "enabled", typ: TypeBool, tier: TierHot, hint: "上传成功后是否删除本地文件；false = 保留全部本地文件"},
			{name: "after_upload", typ: TypeDuration, tier: TierHot, hint: "上传成功后延时删除（delete.enabled = true 时生效）"},
			{name: "retry_interval", typ: TypeDuration, tier: TierHot, hint: "删除失败后的重试间隔"},
		},
	},
	{
		name:  "report",
		title: "报告",
		fields: []fieldSchema{
			{name: "batch_size", typ: TypeInt, tier: TierHot, hint: "批次达到该条数即上报"},
			{name: "idle_flush", typ: TypeDuration, tier: TierHot, hint: "空闲兜底：超过该时长即上报当前批次"},
			{name: "flush_on_shutdown", typ: TypeBool, tier: TierHot, hint: "关闭时是否上报未满批次"},
			{name: "csv_attachment", typ: TypeBool, tier: TierHot, hint: "邮件附件 CSV（仅 delivery = email 生效）"},
			{name: "delivery", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"log", "email"}, hint: "批次汇总的输出去向：log 写日志；email 走 SMTP"},
		},
	},
	{
		name:  "history",
		title: "历史",
		fields: []fieldSchema{
			{name: "retention_days", typ: TypeInt, tier: TierHot, hint: "已上报历史的保留天数；0 = 永久"},
		},
	},
	{
		name:  "notify",
		title: "通知",
		fields: []fieldSchema{
			{name: "enabled", typ: TypeBool, tier: TierHot, hint: "是否产生通知事件（Windows/Linux 有显示效果，其他平台静默）"},
			{name: "events", typ: TypeStringList, tier: TierHot, options: []string{"file", "batch"}, hint: "通知事件类型：file 单文件完成 / batch 批次发送成功"},
			{name: "include_skipped", typ: TypeBool, tier: TierHot, hint: "skipped_same / skipped_exists 是否也通知"},
			{name: "min_interval", typ: TypeDuration, tier: TierAgentRestart, hint: "窗口内的单文件通知合并为一条汇总；失败与批次不合并"},
		},
	},
	{
		name:  "ui",
		title: "界面",
		fields: []fieldSchema{
			{name: "enabled", typ: TypeBool, tier: TierAgentRestart, hint: "桌面代理是否提供面板与系统托盘；false = 仅显示通知"},
			{name: "listen", typ: TypeString, tier: TierAgentRestart, hint: "面板监听地址；必须为回环，0 = 随机端口"},
			{name: "open_browser", typ: TypeBool, tier: TierAgentRestart, hint: "启动代理时自动在默认浏览器打开面板"},
			{name: "tray", typ: TypeBool, tier: TierAgentRestart, hint: "系统托盘图标；Linux 无托盘宿主时自动降级"},
		},
	},
	{
		name:  "control",
		title: "控制",
		fields: []fieldSchema{
			{name: "enabled", typ: TypeBool, tier: TierDaemonRestart, hint: "daemon 本地控制通道；false = 面板控制按钮置灰"},
		},
	},
	{
		name:  "smtp",
		title: "邮件",
		fields: []fieldSchema{
			{name: "host", typ: TypeString, tier: TierDaemonRestart, hint: "SMTP 服务器地址（仅 delivery = email 时必填）"},
			{name: "port", typ: TypeInt, tier: TierDaemonRestart, hint: "SMTP 端口"},
			{name: "mode", typ: TypeEnum, tier: TierDaemonRestart, options: []string{"starttls", "tls", "plain"}},
			{name: "user", typ: TypeString, tier: TierDaemonRestart, hint: "SMTP 用户名；为空则不使用口令"},
			{name: "password_env", typ: TypeString, tier: TierDaemonRestart, secret: true, hint: "保存 SMTP 口令的环境变量名；口令值只读"},
			{name: "from", typ: TypeString, tier: TierDaemonRestart, hint: "发件人地址"},
			{name: "to", typ: TypeStringList, tier: TierDaemonRestart, hint: "收件人地址列表"},
			{name: "subject_prefix", typ: TypeString, tier: TierDaemonRestart, hint: "邮件主题前缀"},
		},
	},
}

// Describe returns the current and default values of every exposed schema
// field, grouped by section, for the panel's 「配置」page. It derives the values
// from the given live Config and from Defaults(), so the panel metadata has a
// single source of truth and cannot drift from the config structs.
func Describe(cfg *Config) []Section {
	defaults := Defaults()
	sections := make([]Section, 0, len(schemaSections))
	for _, sec := range schemaSections {
		out := Section{Name: sec.name, Title: sec.title, Fields: make([]Field, 0, len(sec.fields))}
		for _, fs := range sec.fields {
			out.Fields = append(out.Fields, Field{
				Key:     sec.name + "." + fs.name,
				Name:    fs.name,
				Type:    fs.typ,
				Tier:    fs.tier,
				Options: fs.options,
				Secret:  fs.secret,
				Hint:    fs.hint,
				Value:   formatFieldValue(cfg, sec.name+"."+fs.name),
				Default: formatFieldValue(defaults, sec.name+"."+fs.name),
			})
		}
		sections = append(sections, out)
	}
	return sections
}

// SecretVar names one secret-bearing environment variable the running daemon
// reads and the config field it is derived from. Only the presence of the
// variable is ever reported; its value is never exposed.
type SecretVar struct {
	// Field is the config field key that names the variable.
	Field string
	// Name is the environment variable name.
	Name string
}

// SecretVariables returns the secret-bearing environment variables the daemon
// reads for the current configuration. It walks every secret-marked schema
// field and reads its (variable-name) value, mirroring ResolveSecrets so the
// panel's 「已设置 / 未设置」 fact matches what the daemon actually consumes.
func (c *Config) SecretVariables() []SecretVar {
	var out []SecretVar
	for _, sec := range schemaSections {
		for _, fs := range sec.fields {
			if !fs.secret {
				continue
			}
			name := formatFieldValue(c, sec.name+"."+fs.name)
			if name == "" {
				continue
			}
			out = append(out, SecretVar{Field: sec.name + "." + fs.name, Name: name})
		}
	}
	return out
}

// lookupField returns the static schema entry for a dotted config key, so the
// panel's write path can format a value by its declared type without a second
// field table.
func lookupField(key string) (fieldSchema, bool) {
	section, name, ok := strings.Cut(key, ".")
	if !ok {
		return fieldSchema{}, false
	}
	for _, sec := range schemaSections {
		if sec.name != section {
			continue
		}
		for _, fs := range sec.fields {
			if fs.name == name {
				return fs, true
			}
		}
	}
	return fieldSchema{}, false
}

// formatFieldValue resolves a dotted config key (e.g. "remote.host") to the
// field's value and formats it for display. An unknown key yields "".
func formatFieldValue(cfg *Config, key string) string {
	section, name, ok := strings.Cut(key, ".")
	if !ok {
		return ""
	}
	v := reflectField(reflect.ValueOf(cfg).Elem(), section)
	if !v.IsValid() {
		return ""
	}
	return formatReflect(reflectField(v, name))
}

// reflectField returns the struct field whose toml tag equals name, or an
// invalid Value when there is none. It lets the schema reference fields by their
// on-disk name without a hand-written getter per field.
func reflectField(v reflect.Value, name string) reflect.Value {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("toml")
		if tag == "" || tag == "-" {
			continue
		}
		if strings.Split(tag, ",")[0] == name {
			return v.Field(i)
		}
	}
	return reflect.Value{}
}

// formatReflect renders a config value as the panel's display string.
func formatReflect(v reflect.Value) string {
	if !v.IsValid() {
		return ""
	}
	if v.Type() == reflect.TypeOf(Duration(0)) {
		return Duration(v.Int()).String()
	}
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Slice:
		parts := make([]string, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			parts = append(parts, formatReflect(v.Index(i)))
		}
		return strings.Join(parts, ", ")
	default:
		return fmt.Sprintf("%v", v.Interface())
	}
}
