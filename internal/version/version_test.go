package version

import "testing"

func TestVersionDefault(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must have a non-empty default (ldflags may override it)")
	}
}
