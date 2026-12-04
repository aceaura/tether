//go:build windows

package hid

import (
	"context"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

var (
	user32dll            = windows.NewLazySystemDLL("user32.dll")
	procSendInput        = user32dll.NewProc("SendInput")
	procGetSystemMetrics = user32dll.NewProc("GetSystemMetrics")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseeventfMove        = 0x0001
	mouseeventfLeftDown    = 0x0002
	mouseeventfLeftUp      = 0x0004
	mouseeventfRightDown   = 0x0008
	mouseeventfRightUp     = 0x0010
	mouseeventfMiddleDown  = 0x0020
	mouseeventfMiddleUp    = 0x0040
	mouseeventfWheel       = 0x0800
	mouseeventfHWheel      = 0x1000
	mouseeventfAbsolute    = 0x8000
	mouseeventfVirtualdesk = 0x4000

	keyeventfExtendedkey = 0x0001
	keyeventfKeyup       = 0x0002
	keyeventfUnicode     = 0x0004
)

type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// inputUnion is sized by its largest member (mouseInput); the uintptr field
// forces the 8-byte alignment Win32 INPUT expects on 64-bit builds.
type inputUnion struct{ Mi mouseInput }

type input struct {
	Type  uint32
	Union inputUnion
}

func (i *input) mouse() *mouseInput { return (*mouseInput)(unsafe.Pointer(&i.Union)) }
func (i *input) keybd() *keybdInput { return (*keybdInput)(unsafe.Pointer(&i.Union)) }

// normalizeCoord maps an absolute virtual-screen pixel onto 0..65535.
func normalizeCoord(v, origin, extent int) int32 {
	if extent <= 1 {
		return 0
	}
	n := int64(v-origin) * 65535 / int64(extent-1)
	if n < 0 {
		n = 0
	}
	if n > 65535 {
		n = 65535
	}
	return int32(n)
}

func buttonFlags(button, action string) (uint32, error) {
	var down, up uint32
	switch button {
	case "left":
		down, up = mouseeventfLeftDown, mouseeventfLeftUp
	case "right":
		down, up = mouseeventfRightDown, mouseeventfRightUp
	case "middle":
		down, up = mouseeventfMiddleDown, mouseeventfMiddleUp
	default:
		return 0, fmt.Errorf("unknown button %q", button)
	}
	if action == "down" {
		return down, nil
	}
	return up, nil
}

// textUnits splits a rune into UTF-16 code units (surrogate pair beyond BMP).
func textUnits(r rune) []uint16 {
	if r <= 0xFFFF {
		return []uint16{uint16(r)}
	}
	r -= 0x10000
	return []uint16{uint16(0xD800 + (r >> 10)), uint16(0xDC00 + (r & 0x3FF))}
}

var extendedKeys = map[string]bool{
	"up": true, "down": true, "left": true, "right": true,
	"home": true, "end": true, "pageup": true, "pagedown": true, "insert": true, "delete": true,
}

func keyDef(name string) (inputspec.KeyDef, bool) {
	if d, ok := inputspec.LookupKey(name); ok {
		return d, true
	}
	return inputspec.LookupMod(name)
}

func buildInputs(ev []proto.InputEvent, vr inputspec.Rect) ([]input, error) {
	var ins []input
	for _, e := range ev {
		switch e.Type {
		case "key":
			d, ok := keyDef(e.Key)
			if !ok {
				return nil, fmt.Errorf("unknown key %q", e.Key)
			}
			var flags uint32
			if e.Action == "up" {
				flags |= keyeventfKeyup
			}
			if extendedKeys[e.Key] {
				flags |= keyeventfExtendedkey
			}
			var in input
			in.Type = inputKeyboard
			k := in.keybd()
			k.WVk = d.VK
			k.DwFlags = flags
			ins = append(ins, in)
		case "text":
			for _, r := range e.Text {
				units := textUnits(r)
				for _, u := range units {
					var in input
					in.Type = inputKeyboard
					k := in.keybd()
					k.WScan = u
					k.DwFlags = keyeventfUnicode
					ins = append(ins, in)
				}
				for i := len(units) - 1; i >= 0; i-- {
					var in input
					in.Type = inputKeyboard
					k := in.keybd()
					k.WScan = units[i]
					k.DwFlags = keyeventfUnicode | keyeventfKeyup
					ins = append(ins, in)
				}
			}
		case "mouse_move":
			var in input
			in.Type = inputMouse
			m := in.mouse()
			m.Dx = normalizeCoord(e.X, vr.X, vr.W)
			m.Dy = normalizeCoord(e.Y, vr.Y, vr.H)
			m.DwFlags = mouseeventfMove | mouseeventfAbsolute | mouseeventfVirtualdesk
			ins = append(ins, in)
		case "mouse_button":
			flags, err := buttonFlags(e.Button, e.Action)
			if err != nil {
				return nil, err
			}
			var in input
			in.Type = inputMouse
			in.mouse().DwFlags = flags
			ins = append(ins, in)
		case "wheel":
			if e.DY != 0 {
				var in input
				in.Type = inputMouse
				m := in.mouse()
				m.DwFlags = mouseeventfWheel
				m.MouseData = uint32(int32(e.DY * 120))
				ins = append(ins, in)
			}
			if e.DX != 0 {
				var in input
				in.Type = inputMouse
				m := in.mouse()
				m.DwFlags = mouseeventfHWheel
				m.MouseData = uint32(int32(e.DX * 120))
				ins = append(ins, in)
			}
		default:
			return nil, fmt.Errorf("unknown event type %q", e.Type)
		}
	}
	return ins, nil
}

func virtualRect() inputspec.Rect {
	m := func(i int) int {
		r, _, _ := procGetSystemMetrics.Call(uintptr(i))
		return int(int32(r))
	}
	return inputspec.Rect{X: m(76), Y: m(77), W: m(78), H: m(79)}
}

type windowsBackend struct{}

func Default() Backend { return windowsBackend{} }

func (windowsBackend) Probe() Support {
	return Support{Supported: true, Backend: "sendinput"}
}

func (windowsBackend) Inject(_ context.Context, ev []proto.InputEvent, vr inputspec.Rect) (int, error) {
	if vr.W <= 0 || vr.H <= 0 {
		vr = virtualRect()
	}
	ins, err := buildInputs(ev, vr)
	if err != nil {
		return 0, err
	}
	if len(ins) == 0 {
		return 0, nil
	}
	n, _, _ := procSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), uintptr(unsafe.Sizeof(input{})))
	if n == 0 {
		return 0, ErrBlocked
	}
	if int(n) < len(ins) {
		return int(n), fmt.Errorf("inject_failed:%d: SendInput inserted %d of %d", n, n, len(ins))
	}
	return int(n), nil
}
