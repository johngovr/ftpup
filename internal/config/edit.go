package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ValidationError reports that an edited configuration is invalid. The panel
// maps it to a 400 (a client error) instead of a 500, so an operator who typed
// a bad value sees why rather than a generic failure.
type ValidationError struct{ err error }

func (e *ValidationError) Error() string { return e.err.Error() }
func (e *ValidationError) Unwrap() error { return e.err }

// IsValidationError reports whether err is a config validation failure.
func IsValidationError(err error) bool {
	var e *ValidationError
	return errors.As(err, &e)
}

// writeError wraps a failure in ApplyEdits' write stage: creating the sibling
// temporary file, writing or closing it, setting its mode, or renaming it into
// place. Marking those lets the panel tell a write-privilege failure (403) from
// a read failure (500), so a file it can read but not replace is not reported
// as a missing write privilege with the wrong reason.
type writeError struct{ err error }

func (e *writeError) Error() string { return e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// IsWriteError reports whether err came from ApplyEdits' write stage. The panel
// maps a write-stage permission error to 403 and leaves every other failure 500.
func IsWriteError(err error) bool {
	var e *writeError
	return errors.As(err, &e)
}

// preparedEdits is a validated, comment-preserving rewrite that has not touched
// the target file yet: the new bytes, the parsed config for soft warnings and
// the original file's permission bits.
type preparedEdits struct {
	edited []byte
	cfg    *Config
	mode   os.FileMode
}

// prepareEdits reads path, applies the point edits and validates the result with
// the full Load rules, all in memory. It creates, writes and renames nothing, so
// ValidateEdits can give immediate feedback even when the config's directory is
// not writable.
func prepareEdits(path string, edits map[string]string) (*preparedEdits, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}

	edited, err := applyEditsToText(src, edits)
	if err != nil {
		return nil, err
	}

	// Validate before the result ever reaches the target. parseConfig reuses
	// Load's syntax, unknown-field and validate() rules, so the panel cannot
	// accept a value the daemon would refuse.
	cfg, err := parseConfig(edited, filepath.Dir(path))
	if err != nil {
		return nil, &ValidationError{err: err}
	}
	return &preparedEdits{edited: edited, cfg: cfg, mode: fi.Mode().Perm()}, nil
}

// Warning is an advisory message about a machine fact (a watch root that does
// not exist, a missing archive parent). It never blocks a save; the panel shows
// it so the operator is not surprised when the daemon starts.
type Warning struct {
	// Key is the config field the warning is about, when it is field-scoped.
	Key string `json:"key,omitempty"`
	// Message is a human-readable explanation.
	Message string `json:"message"`
}

// Fingerprint returns a content hash of the file at path, used to detect an
// external edit between the panel's read and its write. A missing file is
// reported as a plain error.
func Fingerprint(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ApplyEdits rewrites path by point-editing only the named keys, preserving
// every other byte: comments, alignment, blank lines and untouched values all
// survive. Only the changed keys' values are replaced; a key that is absent is
// appended to its section, and a missing section is created.
//
// The edit is validated with the full Load rules before any rename, and written
// through a sibling temporary file plus an atomic rename, so a validation
// failure or an I/O error leaves the original file byte-for-byte unchanged.
// A validation failure is returned as *ValidationError; a write-stage failure
// (create/write/chmod/rename) is returned as a *writeError, which IsWriteError
// recognises.
func ApplyEdits(path string, edits map[string]string) error {
	prep, err := prepareEdits(path, edits)
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".ftpup-edit-*.toml")
	if err != nil {
		return &writeError{err: fmt.Errorf("create temp config in %s: %w", dir, err)}
	}
	tmpName := tmp.Name()
	// After a successful rename the temp name no longer exists; the deferred
	// remove is then a harmless no-op.
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(prep.edited); err != nil {
		_ = tmp.Close()
		return &writeError{err: fmt.Errorf("write temp config %s: %w", tmpName, err)}
	}
	if err := tmp.Close(); err != nil {
		return &writeError{err: fmt.Errorf("close temp config %s: %w", tmpName, err)}
	}
	if err := os.Chmod(tmpName, prep.mode); err != nil {
		return &writeError{err: fmt.Errorf("set mode on %s: %w", tmpName, err)}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return &writeError{err: fmt.Errorf("replace %s: %w", path, err)}
	}
	return nil
}

// ValidateEdits runs exactly the same hard checks as ApplyEdits but never
// touches the target: it lets the panel give immediate feedback while the
// operator types, even when the config's directory is read-only. On success it
// returns the soft warnings of the edited configuration; on a hard failure it
// returns the reason (and no warnings, since an invalid edit has no
// configuration to inspect).
func ValidateEdits(path string, edits map[string]string) ([]Warning, error) {
	prep, err := prepareEdits(path, edits)
	if err != nil {
		return nil, err
	}
	return prep.cfg.Warnings(), nil
}

// Warnings reports machine facts the daemon would discover at startup: watch
// roots that do not exist or are not directories, and an archive directory
// whose parent is missing. They are advisory and never block a save, matching
// the existing validate / ResolveWatchRoots「warn 不 fail」semantics.
func (c *Config) Warnings() []Warning {
	out := []Warning{}
	if _, issues, err := c.ResolveWatchRoots(); err != nil || len(issues) > 0 {
		for _, iss := range issues {
			out = append(out, Warning{
				Key:     "watch.dir",
				Message: fmt.Sprintf("监控目录 %q 不可用（%s）", iss.Value, rootReasonText(iss.Reason)),
			})
		}
		if err != nil && len(issues) == 0 {
			out = append(out, Warning{Key: "watch.dir", Message: err.Error()})
		}
	}
	if dir := strings.TrimSpace(c.Remote.FailedDir); dir != "" {
		parent := filepath.Dir(dir)
		if fi, err := os.Stat(parent); err != nil {
			out = append(out, Warning{
				Key:     "remote.failed_dir",
				Message: fmt.Sprintf("归档目录的父目录 %q 不存在，上传失败的文件将无处归档", parent),
			})
		} else if !fi.IsDir() {
			out = append(out, Warning{
				Key:     "remote.failed_dir",
				Message: fmt.Sprintf("归档目录的父路径 %q 不是目录", parent),
			})
		}
	}
	return out
}

// rootReasonText translates the root checker's short English reason for the
// panel. The reason strings are the contract shared with ResolveWatchRoots in
// roots.go (checkRoot); if that vocabulary changes, this switch must follow.
func rootReasonText(reason string) string {
	switch reason {
	case "does not exist":
		return "不存在"
	case "not a directory":
		return "不是目录"
	case "empty":
		return "为空"
	case "duplicate":
		return "重复"
	default:
		return reason
	}
}

// editLiteral is one formatted value to write into a section.
type editLiteral struct {
	key   string
	value string
}

// applyEditsToText is the comment-preserving point replacement: it locates each
// edited key's line and swaps only its value, leaving the key spacing and any
// inline comment intact. Missing keys are appended to their section and missing
// sections are created at the end.
func applyEditsToText(src []byte, edits map[string]string) ([]byte, error) {
	if len(edits) == 0 {
		return src, nil
	}

	// Format every value up front so a bad value fails before any text munging.
	formatted := make(map[string]string, len(edits))
	for key, raw := range edits {
		lit, err := formatTOMLValue(key, raw)
		if err != nil {
			return nil, &ValidationError{err: err}
		}
		formatted[key] = lit
	}

	// Preserve CRLF: split on "\n" and rejoin, keeping any trailing "\r".
	hadTrailingNL := len(src) > 0 && src[len(src)-1] == '\n'
	lines := strings.Split(string(src), "\n")
	if hadTrailingNL {
		lines = lines[:len(lines)-1]
	}

	// Group edits by section, in schema order, so appended fields stay ordered.
	bySection := make(map[string][]editLiteral)
	var sectionOrder []string
	for _, sec := range schemaSections {
		var lits []editLiteral
		for _, f := range sec.fields {
			lit, ok := formatted[sec.name+"."+f.name]
			if !ok {
				continue
			}
			lits = append(lits, editLiteral{key: f.name, value: lit})
		}
		if len(lits) > 0 {
			bySection[sec.name] = lits
			sectionOrder = append(sectionOrder, sec.name)
		}
	}

	for _, section := range sectionOrder {
		lits := bySection[section]
		start, end := findSection(lines, section)
		if start < 0 {
			lines = appendSection(lines, section, lits)
			continue
		}
		missing := replaceInSection(lines, start, end, lits)
		if len(missing) > 0 {
			lines = insertInSection(lines, start, end, missing)
		}
	}

	out := strings.Join(lines, "\n")
	if hadTrailingNL {
		out += "\n"
	}
	return []byte(out), nil
}

// findSection returns the line index of the [name] header and the exclusive end
// of its body. It returns (-1, -1) when the section is absent.
func findSection(lines []string, name string) (int, int) {
	for i, line := range lines {
		if sectionHeaderName(line) != name {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if sectionHeaderName(lines[j]) != "" {
				return i, j
			}
		}
		return i, len(lines)
	}
	return -1, -1
}

// sectionHeaderName returns the table name of a `[name]` line, or "" when the
// line is not an active section header.
func sectionHeaderName(line string) string {
	t := strings.TrimSpace(stripCR(line))
	if !strings.HasPrefix(t, "[") || !strings.HasSuffix(t, "]") {
		return ""
	}
	return strings.TrimSpace(t[1 : len(t)-1])
}

// replaceInSection rewrites the value of each literal found in lines[start+1:end]
// and returns the literals that had no line (to be appended).
func replaceInSection(lines []string, start, end int, lits []editLiteral) []editLiteral {
	var missing []editLiteral
	for _, lit := range lits {
		replaced := false
		for i := start + 1; i < end; i++ {
			if lineKey(lines[i]) != lit.key {
				continue
			}
			lines[i] = replaceLineValue(lines[i], lit.value)
			replaced = true
			break
		}
		if !replaced {
			missing = append(missing, lit)
		}
	}
	return missing
}

// lineKey returns the bare key of a `key = value` line, or "" for comments,
// blank lines and anything without an '='.
func lineKey(line string) string {
	t := strings.TrimSpace(stripCR(line))
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") {
		return ""
	}
	eq := strings.IndexByte(t, '=')
	if eq < 0 {
		return ""
	}
	return strings.TrimSpace(t[:eq])
}

// replaceLineValue swaps the value token of a key line with value, keeping the
// key spacing, any inline comment and the line ending untouched.
func replaceLineValue(line, value string) string {
	cr := ""
	if strings.HasSuffix(line, "\r") {
		cr = "\r"
		line = strings.TrimSuffix(line, "\r")
	}
	eq := strings.IndexByte(line, '=')
	if eq < 0 {
		return line + cr
	}
	prefix := line[:eq+1]
	rest := line[eq+1:]
	body := strings.TrimLeft(rest, " \t")
	space := rest[:len(rest)-len(body)]
	end := scanValueEnd(body)
	suffix := body[end:]
	return prefix + space + value + suffix + cr
}

// scanValueEnd returns the index just past the TOML value at the start of s,
// stopping before an inline comment or trailing whitespace.
func scanValueEnd(s string) int {
	if s == "" {
		return 0
	}
	switch s[0] {
	case '"', '\'':
		quote := s[0]
		i := 1
		for i < len(s) {
			if quote == '"' && s[i] == '\\' {
				i += 2
				continue
			}
			if s[i] == quote {
				return i + 1
			}
			i++
		}
		return len(s)
	case '[':
		depth := 0
		i := 0
		for i < len(s) {
			switch s[i] {
			case '"', '\'':
				i = skipQuoted(s, i)
				continue
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return len(s)
	default:
		i := 0
		for i < len(s) && s[i] != '#' {
			i++
		}
		for i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
			i--
		}
		return i
	}
}

// skipQuoted returns the index just past the quoted string starting at s[i].
func skipQuoted(s string, i int) int {
	quote := s[i]
	i++
	for i < len(s) {
		if quote == '"' && s[i] == '\\' {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return len(s)
}

// insertInSection appends the missing literals to the end of a section, before
// its trailing blank lines and the next header.
func insertInSection(lines []string, start, end int, missing []editLiteral) []string {
	at := end
	for at > start+1 && strings.TrimSpace(stripCR(lines[at-1])) == "" {
		at--
	}
	added := make([]string, 0, len(missing))
	for _, lit := range missing {
		added = append(added, lit.key+" = "+lit.value)
	}
	out := make([]string, 0, len(lines)+len(added))
	out = append(out, lines[:at]...)
	out = append(out, added...)
	out = append(out, lines[at:]...)
	return out
}

// appendSection adds a new `[name]` block at the end of the file.
func appendSection(lines []string, name string, lits []editLiteral) []string {
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		lines = append(lines, "")
	}
	lines = append(lines, "["+name+"]")
	for _, lit := range lits {
		lines = append(lines, lit.key+" = "+lit.value)
	}
	return lines
}

// formatTOMLValue renders a raw panel string as a TOML literal for the field's
// schema type, rejecting unknown keys and malformed values. It is the single
// place the panel's JSON payload is turned into TOML text.
func formatTOMLValue(key, raw string) (string, error) {
	fs, ok := lookupField(key)
	if !ok {
		return "", fmt.Errorf("unknown config field %q", key)
	}
	switch fs.typ {
	case TypeEnum:
		if !containsString(fs.options, raw) {
			return "", fmt.Errorf("%s: invalid value %q (want %s)", key, raw, strings.Join(fs.options, "|"))
		}
		return tomlString(raw), nil
	case TypeString:
		return tomlString(raw), nil
	case TypeInt:
		v := strings.TrimSpace(raw)
		if _, err := strconv.Atoi(v); err != nil {
			return "", fmt.Errorf("%s: %w", key, err)
		}
		return v, nil
	case TypeBool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf("%s: %w", key, err)
		}
		return strconv.FormatBool(b), nil
	case TypeDuration:
		v := strings.TrimSpace(raw)
		if _, err := time.ParseDuration(v); err != nil {
			return "", fmt.Errorf("%s: %w", key, err)
		}
		return tomlString(v), nil
	case TypeStringList:
		return tomlStringArray(splitList(raw)), nil
	default:
		return "", fmt.Errorf("unknown field type %q for %s", fs.typ, key)
	}
}

// splitList parses the panel's comma-separated list input, also accepting a
// pasted TOML array, and drops empties.
func splitList(raw string) []string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, `"'`)
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// tomlString renders a TOML basic string with the minimal escaping needed to
// round-trip through the parser.
func tomlString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// tomlStringArray renders a slice as a TOML array of strings.
func tomlStringArray(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = tomlString(it)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func stripCR(line string) string { return strings.TrimSuffix(line, "\r") }
