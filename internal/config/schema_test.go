package config

import (
	"reflect"
	"strings"
	"testing"
)

// groupOneSections is the set of config tables ticket 01 exposes to the panel.
// Ticket 02 extends the schema to the remaining tables and turns the
// completeness check below into a whole-Config one.
var groupOneSections = map[string]any{
	"general": General{},
	"watch":   Watch{},
	"remote":  Remote{},
}

// groupOneTiers records the effective tier of every field in the exposed tables,
// transcribed from the spec's per-field classification
// (`.scratch/panel-config/spec.md`, "Implementation Decisions"), whose underlying
// evidence is the per-field table in `.scratch/panel-config/material.md`. It is an
// independent source of truth: if the schema table drifts from the spec, this test
// disagrees.
//
// Note: material.md records `general.*` as read by *both* the daemon and the agent,
// but the spec resolves them to daemon-restart; this table follows the spec.
var groupOneTiers = map[string]Tier{
	"general.timezone":        TierDaemonRestart,
	"general.log_file":        TierDaemonRestart,
	"general.log_level":       TierDaemonRestart,
	"general.log_max_size_mb": TierDaemonRestart,
	"general.log_max_backups": TierDaemonRestart,
	"general.state_db":        TierDaemonRestart,

	"watch.dir":                   TierDaemonRestart,
	"watch.dirs":                  TierDaemonRestart,
	"watch.recursive":             TierDaemonRestart,
	"watch.depth":                 TierDaemonRestart,
	"watch.ignore_patterns":       TierDaemonRestart,
	"watch.include_extensions":    TierDaemonRestart,
	"watch.stability_seconds":     TierDaemonRestart,
	"watch.min_age_seconds":       TierDaemonRestart,
	"watch.scan_interval_seconds": TierDaemonRestart,
	"watch.include_existing":      TierDaemonRestart,
	"watch.ignore_zero_byte":      TierDaemonRestart,

	"remote.protocol":                TierDaemonRestart,
	"remote.host":                    TierDaemonRestart,
	"remote.port":                    TierDaemonRestart,
	"remote.user":                    TierDaemonRestart,
	"remote.auth":                    TierDaemonRestart,
	"remote.password_env":            TierDaemonRestart,
	"remote.key_path":                TierDaemonRestart,
	"remote.key_passphrase_env":      TierDaemonRestart,
	"remote.host_key_check":          TierNoOp,
	"remote.base_path":               TierHot,
	"remote.passive":                 TierNoOp,
	"remote.tls":                     TierDaemonRestart,
	"remote.insecure_skip_verify":    TierDaemonRestart,
	"remote.exist_policy":            TierHot,
	"remote.preserve_relative_path":  TierHot,
	"remote.atomic_upload":           TierHot,
	"remote.mtime_tolerance_seconds": TierHot,
	"remote.connect_timeout_seconds": TierDaemonRestart,
	"remote.stall_timeout_seconds":   TierHot,
	"remote.retries":                 TierHot,
	"remote.retry_backoff":           TierHot,
	"remote.concurrency":             TierDaemonRestart,
	"remote.verify_retries":          TierDaemonRestart,
	"remote.failed_dir":              TierDaemonRestart,
}

// tomlFieldNames returns the toml field names of a config table struct,
// skipping fields that are not part of the on-disk schema (toml "-").
func tomlFieldNames(v any) []string {
	typ := reflect.TypeOf(v)
	var out []string
	for i := 0; i < typ.NumField(); i++ {
		tag := typ.Field(i).Tag.Get("toml")
		if tag == "" || tag == "-" {
			continue
		}
		out = append(out, strings.Split(tag, ",")[0])
	}
	return out
}

// schemaByName indexes the described fields section by section.
func schemaByName(t *testing.T, cfg *Config) map[string]map[string]Field {
	t.Helper()
	out := map[string]map[string]Field{}
	for _, s := range Describe(cfg) {
		m := map[string]Field{}
		for _, f := range s.Fields {
			m[f.Name] = f
		}
		out[s.Name] = m
	}
	return out
}

// TestSchemaCoversEveryGroupOneField pins the schema to the config structs: a
// toml field with no schema entry, or a section the panel cannot render, both
// fail. This is the drift guard the spec calls for.
func TestSchemaCoversEveryGroupOneField(t *testing.T) {
	fields := schemaByName(t, Defaults())
	for section, sample := range groupOneSections {
		got, ok := fields[section]
		if !ok {
			t.Fatalf("schema is missing section %q", section)
		}
		for _, name := range tomlFieldNames(sample) {
			f, ok := got[name]
			if !ok {
				t.Errorf("schema is missing %s.%s", section, name)
				continue
			}
			if f.Key != section+"."+name {
				t.Errorf("%s.%s: key = %q", section, name, f.Key)
			}
		}
		// No extra entries beyond the struct's fields.
		for name := range got {
			found := false
			for _, want := range tomlFieldNames(sample) {
				if want == name {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("schema has unknown field %s.%s", section, name)
			}
		}
	}
}

// TestSchemaTiersMatchSpec asserts each field's effective tier equals the
// per-field classification recorded in the feature material.
func TestSchemaTiersMatchSpec(t *testing.T) {
	seen := 0
	for _, s := range Describe(Defaults()) {
		for _, f := range s.Fields {
			want, ok := groupOneTiers[f.Key]
			if !ok {
				t.Errorf("unclassified schema field %s", f.Key)
				continue
			}
			if f.Tier != want {
				t.Errorf("%s: tier = %q, want %q", f.Key, f.Tier, want)
			}
			seen++
		}
	}
	if seen != len(groupOneTiers) {
		t.Errorf("schema exposes %d fields, want %d", seen, len(groupOneTiers))
	}
}

// TestSchemaDefaultsAndTypes pins a sample of defaults and types against the
// example configuration, so a schema table edit cannot silently change the
// documented defaults.
func TestSchemaDefaultsAndTypes(t *testing.T) {
	fields := map[string]Field{}
	for _, s := range Describe(Defaults()) {
		for _, f := range s.Fields {
			fields[f.Key] = f
		}
	}
	cases := []struct {
		key string
		typ FieldType
		def string
	}{
		{"general.log_level", TypeEnum, "info"},
		{"watch.stability_seconds", TypeInt, "15"},
		{"watch.include_existing", TypeBool, "true"},
		{"remote.protocol", TypeEnum, "ftp"},
		{"remote.base_path", TypeString, "/"},
		{"remote.exist_policy", TypeEnum, "skip"},
		{"remote.retry_backoff", TypeStringList, "5s, 30s, 2m"},
	}
	for _, tc := range cases {
		f, ok := fields[tc.key]
		if !ok {
			t.Errorf("missing field %s", tc.key)
			continue
		}
		if f.Type != tc.typ {
			t.Errorf("%s: type = %q, want %q", tc.key, f.Type, tc.typ)
		}
		if f.Default != tc.def {
			t.Errorf("%s: default = %q, want %q", tc.key, f.Default, tc.def)
		}
	}
	// An enum without options cannot validate; an enum field must carry them.
	for _, key := range []string{"general.log_level", "remote.protocol", "remote.auth", "remote.exist_policy", "remote.tls"} {
		if len(fields[key].Options) == 0 {
			t.Errorf("%s: enum has no options", key)
		}
	}
	// host_key_check / passive are the documented no-op fields.
	if !fields["remote.host_key_check"].NoOp() || !fields["remote.passive"].NoOp() {
		t.Error("host_key_check / passive must be marked no-op (未生效)")
	}
}

// TestSecretVariablesMirrorConfiguredNames proves the daemon reports presence
// under the configured variable names, so the panel's set/unset fact matches
// what ResolveSecrets actually reads.
func TestSecretVariablesMirrorConfiguredNames(t *testing.T) {
	cfg := Defaults()
	cfg.Remote.PasswordEnv = "ACME_FTP_PASSWORD"
	cfg.Remote.KeyPassphraseEnv = "ACME_KEY_PASS"
	vars := cfg.SecretVariables()

	byField := map[string]string{}
	for _, v := range vars {
		byField[v.Field] = v.Name
	}
	if byField["remote.password_env"] != "ACME_FTP_PASSWORD" {
		t.Errorf("password_env = %q, want ACME_FTP_PASSWORD", byField["remote.password_env"])
	}
	if byField["remote.key_passphrase_env"] != "ACME_KEY_PASS" {
		t.Errorf("key_passphrase_env = %q, want ACME_KEY_PASS", byField["remote.key_passphrase_env"])
	}
}
