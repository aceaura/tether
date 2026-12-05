package main

import (
	"os"
	"testing"
)

func TestParseFlags(t *testing.T) {
	t.Setenv("TETHER_DEBUG", "")
	o, err := parseFlags(nil)
	if err != nil || o.debug {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	o, err = parseFlags([]string{"-v"})
	if err != nil || !o.debug {
		t.Fatalf("-v: %+v %v", o, err)
	}
	if os.Getenv("TETHER_DEBUG") != "1" {
		t.Fatal("-v must set TETHER_DEBUG=1")
	}
	if _, err := parseFlags([]string{"-bogus"}); err == nil {
		t.Fatal("unknown flag accepted")
	}
}
