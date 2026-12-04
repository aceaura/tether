//go:build windows

package hid

import (
	"testing"
	"unsafe"

	"github.com/aceaura/tether/internal/inputspec"
)

func TestNormalizeCoord(t *testing.T) {
	cases := []struct{ v, origin, extent, want int }{
		{0, 0, 1920, 0},
		{1919, 0, 1920, 65535},
		{-100, -100, 2000, 0},
		{1899, -100, 2000, 65535},
		{960, 0, 1920, 32784},
		{5, 0, 1, 0},
		{-5, 0, 100, 0},
		{500, 0, 100, 65535},
	}
	for _, tc := range cases {
		if got := normalizeCoord(tc.v, tc.origin, tc.extent); int(got) != tc.want {
			t.Fatalf("normalizeCoord(%d,%d,%d)=%d want %d", tc.v, tc.origin, tc.extent, got, tc.want)
		}
	}
}

func TestTextUnits(t *testing.T) {
	if u := textUnits('A'); len(u) != 1 || u[0] != 0x41 {
		t.Fatalf("BMP: %v", u)
	}
	u := textUnits(0x1F600)
	if len(u) != 2 || u[0] != 0xD83D || u[1] != 0xDE00 {
		t.Fatalf("surrogate pair: %v", u)
	}
}

func TestInputStructSize(t *testing.T) {
	// Win32 INPUT is 40 bytes on 64-bit, 28 on 32-bit.
	want := 28
	if unsafe.Sizeof(uintptr(0)) == 8 {
		want = 40
	}
	if got := unsafe.Sizeof(input{}); got != uintptr(want) {
		t.Fatalf("sizeof(input)=%d want %d", got, want)
	}
}

func TestBuildInputsKeyComboAndWheel(t *testing.T) {
	ev, err := inputspec.ParseEvents([]string{"key:ctrl+a", "wheel:-2,1"})
	if err != nil {
		t.Fatal(err)
	}
	ins, err := buildInputs(ev, inputspec.Rect{W: 1920, H: 1080})
	if err != nil {
		t.Fatal(err)
	}
	// ctrl down, a down, a up, ctrl up, wheel vert, wheel horiz
	if len(ins) != 6 {
		t.Fatalf("len=%d want 6", len(ins))
	}
	if ins[0].keybd().WVk != 0x11 || ins[0].keybd().DwFlags != 0 {
		t.Fatalf("ctrl down: %+v", ins[0].keybd())
	}
	if ins[3].keybd().DwFlags&keyeventfKeyup == 0 {
		t.Fatal("ctrl up must carry KEYUP")
	}
	if int32(ins[4].mouse().MouseData) != -240 {
		t.Fatalf("wheel data %d", int32(ins[4].mouse().MouseData))
	}
	if ins[5].mouse().DwFlags != mouseeventfHWheel {
		t.Fatal("horizontal wheel flag")
	}
}
