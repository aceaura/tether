// Package daemon implements tether-control-daemon, the per-user local session daemon.
package daemon

import (
	"regexp"
	"strconv"
	"strings"
)

const (
	NameMaxLen = 24
	HandleLen  = 8
)

var nameInvalid = regexp.MustCompile(`[^a-z0-9-]+`)
var nameDashes = regexp.MustCompile(`-+`)

// DeriveName turns a remote hostname into a local alias: lowercase, non
// [a-z0-9-] replaced by '-', collapsed dashes, truncated to NameMaxLen.
func DeriveName(hostname string) string {
	s := strings.ToLower(hostname)
	s = nameInvalid.ReplaceAllString(s, "-")
	s = nameDashes.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > NameMaxLen {
		s = strings.TrimRight(s[:NameMaxLen], "-")
	}
	if s == "" {
		return "host"
	}
	return s
}

// Uniquify appends -2, -3, … until the name is not taken. A generated name
// never exceeds NameMaxLen: the base is trimmed to make room for the suffix.
func Uniquify(base string, taken map[string]bool) string {
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		suffix := "-" + strconv.Itoa(i)
		stem := base
		if room := NameMaxLen - len(suffix); len(stem) > room {
			stem = strings.TrimRight(stem[:room], "-")
		}
		cand := stem + suffix
		if !taken[cand] {
			return cand
		}
	}
}

// sidHandle is a session's fallback handle: the first HandleLen chars of its
// sid (requirements: sid 的前 HandleLen 位 SHALL 始终可作备用句柄).
func sidHandle(sid string) string {
	if len(sid) > HandleLen {
		return sid[:HandleLen]
	}
	return sid
}
