package config

import "testing"

func TestParseRelayTokenExpands(t *testing.T) {
	got, err := ParseRelayURL("tether1:us-east-1:abc")
	if err != nil {
		t.Fatal(err)
	}
	want := "wss://abc.execute-api.us-east-1.amazonaws.com/prod"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseRelayURLPassthrough(t *testing.T) {
	u := "wss://x.execute-api.us-east-1.amazonaws.com/prod"
	got, err := ParseRelayURL(u)
	if err != nil || got != u {
		t.Fatalf("got %q err %v, want passthrough", got, err)
	}
}

func TestParseRelayURLRejectsHTTP(t *testing.T) {
	for _, s := range []string{"http://x", "https://x", "", "tether1:onlyregion", "ftp://x"} {
		if _, err := ParseRelayURL(s); err == nil {
			t.Errorf("ParseRelayURL(%q) accepted, want error", s)
		}
	}
}

func TestFormatRelayToken(t *testing.T) {
	tok := FormatRelayToken("ap-east-1", "a1b2c3")
	if tok != "tether1:ap-east-1:a1b2c3" {
		t.Fatalf("got %q", tok)
	}
	if _, err := ParseRelayURL(tok); err != nil {
		t.Fatal(err)
	}
}

func TestLoadAndGet(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TETHER_HOME", dir)
	f, err := Load()
	if err != nil || len(f) != 0 {
		t.Fatalf("missing file should yield empty valid File, got %v err %v", f, err)
	}
	t.Setenv("TETHER_RELAY_URL", "wss://env")
	if got := f.GetOr("wss://default", "TETHER_RELAY_URL"); got != "wss://env" {
		t.Fatalf("env should win, got %q", got)
	}
}
