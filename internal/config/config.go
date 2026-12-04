// Package config loads tether settings from a local KEY=VALUE file
// (~/.tether/config by default). Environment variables always take
// precedence over file values.
package config

import (
	"os"
	"strings"
)

// File holds parsed KEY=VALUE settings.
type File map[string]string

// Path returns the config file location.
func Path() string { return ConfigPath() }

// Load reads the config file. A missing file yields an empty (valid) File.
func Load() (File, error) {
	f := File{}
	b, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		f[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return f, nil
}

// Get returns the first non-empty value for keys: environment first, then file.
func (f File) Get(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	for _, k := range keys {
		if v := f[k]; v != "" {
			return v
		}
	}
	return ""
}

// GetOr is Get with a fallback when nothing is configured.
func (f File) GetOr(def string, keys ...string) string {
	if v := f.Get(keys...); v != "" {
		return v
	}
	return def
}
