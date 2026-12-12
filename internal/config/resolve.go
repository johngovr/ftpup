package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultConfigName is the file name searched when -config is not supplied.
const DefaultConfigName = "ftpup.toml"

// ConfigSource identifies where the resolved config path came from.
type ConfigSource string

const (
	// SourceFlag means the path came from an explicit -config value.
	SourceFlag ConfigSource = "flag"
	// SourceCWD means the path was found in the current working directory.
	SourceCWD ConfigSource = "cwd"
	// SourceExe means the path was found next to the executable.
	SourceExe ConfigSource = "exe"
)

// ResolveConfigPath returns the absolute path of the config file to load and
// where it came from. An explicit path must exist as a regular file. When it
// is empty, the current working directory and then the executable's directory
// are searched for DefaultConfigName.
func ResolveConfigPath(explicit string) (string, ConfigSource, error) {
	return resolveConfigPath(explicit, os.Getwd, os.Executable)
}

func resolveConfigPath(explicit string, cwd, exe func() (string, error)) (string, ConfigSource, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", SourceFlag, fmt.Errorf("resolve config path %q: %w", explicit, err)
		}
		if err := requireRegularFile(abs); err != nil {
			return "", SourceFlag, fmt.Errorf("config file %q: %w", explicit, err)
		}
		return abs, SourceFlag, nil
	}

	type candidate struct {
		path   string
		source ConfigSource
	}
	var candidates []candidate
	seen := make(map[string]bool)
	add := func(dir string, source ConfigSource) {
		if dir == "" {
			return
		}
		p := filepath.Join(dir, DefaultConfigName)
		key := p
		if filepath.Separator == '\\' {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, candidate{path: p, source: source})
	}
	if dir, err := cwd(); err == nil {
		add(dir, SourceCWD)
	}
	if exePath, err := exe(); err == nil {
		add(filepath.Dir(exePath), SourceExe)
	}

	tried := make([]string, 0, len(candidates))
	for _, c := range candidates {
		tried = append(tried, c.path)
		if err := requireRegularFile(c.path); err != nil {
			continue
		}
		abs, err := filepath.Abs(c.path)
		if err != nil {
			return "", c.source, fmt.Errorf("resolve config path %q: %w", c.path, err)
		}
		return abs, c.source, nil
	}
	if len(tried) == 0 {
		return "", "", fmt.Errorf("config file not found: could not determine a search directory")
	}
	return "", "", fmt.Errorf("config file not found; tried: %s", strings.Join(tried, ", "))
}

func requireRegularFile(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("not a regular file")
	}
	return nil
}
