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

// Uniquify appends -2, -3, … until the name is not taken.
func Uniquify(base string, taken map[string]bool) string {
	if !taken[base] {
		return base
	}
	for i := 2; ; i++ {
		cand := base + "-" + strconv.Itoa(i)
		if !taken[cand] {
			return cand
		}
	}
}
