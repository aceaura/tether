package main

import (
	"flag"
	"testing"
)

func TestHoistConnectCode(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		code  string
		extra bool
		wantN string
	}{
		{"code first", []string{"ABCD-EFGH", "--name", "lab"}, "ABCD-EFGH", false, "lab"},
		{"flags first", []string{"--name", "lab", "ABCD-EFGH"}, "ABCD-EFGH", false, "lab"},
		{"equals form", []string{"--name=lab", "ABCD-EFGH"}, "ABCD-EFGH", false, "lab"},
		{"relay flag", []string{"ABCD-EFGH", "--relay", "ws://x"}, "ABCD-EFGH", false, ""},
		{"two positionals", []string{"ABCD-EFGH", "WXYZ-2345"}, "ABCD-EFGH", true, ""},
		{"no code", []string{"--name", "lab"}, "", false, "lab"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, flagArgs, extra := hoistConnectCode(tc.args)
			if code != tc.code || extra != tc.extra {
				t.Fatalf("code=%q extra=%v, want %q/%v", code, extra, tc.code, tc.extra)
			}
			fs := flag.NewFlagSet("connect", flag.ContinueOnError)
			n := fs.String("name", "", "")
			fs.String("relay", "", "")
			if err := fs.Parse(flagArgs); err != nil {
				t.Fatalf("parse flagArgs: %v", err)
			}
			if *n != tc.wantN {
				t.Fatalf("name=%q want %q", *n, tc.wantN)
			}
			if len(fs.Args()) != 0 {
				t.Fatalf("leftover positionals: %v", fs.Args())
			}
		})
	}
}
