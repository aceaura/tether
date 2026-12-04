//go:build linux

package guimode

import "testing"

func TestDetectLinuxEnv(t *testing.T) {
	cases := []struct {
		display, wayland, want string
	}{
		{"", "", Shell},
		{":0", "", GUI},
		{"", "wayland-0", GUI},
		{":1", "wayland-0", GUI},
	}
	for _, c := range cases {
		t.Setenv("DISPLAY", c.display)
		t.Setenv("WAYLAND_DISPLAY", c.wayland)
		if got := Detect(); got != c.want {
			t.Errorf("DISPLAY=%q WAYLAND_DISPLAY=%q: got %s want %s", c.display, c.wayland, got, c.want)
		}
	}
}
