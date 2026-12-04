//go:build windows

package screencap

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aceaura/tether/internal/hid"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
	procCreateDCW           = gdi32.NewProc("CreateDCW")
	procCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	procBitBlt              = gdi32.NewProc("BitBlt")
	procSelectObject        = gdi32.NewProc("SelectObject")
	procDeleteDC            = gdi32.NewProc("DeleteDC")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
)

type winRect struct{ Left, Top, Right, Bottom int32 }

type monitorInfoExW struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
	SzDevice  [32]uint16
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

func enumMonitors() ([]Monitor, []string) {
	var mons []Monitor
	var devices []string
	cb := syscall.NewCallback(func(hMon, hdc, lpRect, lp uintptr) uintptr {
		var mi monitorInfoExW
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); r != 0 {
			mons = append(mons, Monitor{
				Index:   len(mons),
				X:       int(mi.RcMonitor.Left),
				Y:       int(mi.RcMonitor.Top),
				W:       int(mi.RcMonitor.Right - mi.RcMonitor.Left),
				H:       int(mi.RcMonitor.Bottom - mi.RcMonitor.Top),
				Primary: mi.DwFlags&1 != 0,
			})
			devices = append(devices, syscall.UTF16ToString(mi.SzDevice[:]))
		}
		return 1
	})
	procEnumDisplayMonitors.Call(0, 0, cb, 0)
	return mons, devices
}

type windowsBackend struct{}

func platformDefault() Backend { return windowsBackend{} }

func (windowsBackend) Probe() (hid.Support, []Monitor) {
	mons, _ := enumMonitors()
	if len(mons) == 0 {
		return hid.Support{Supported: false, Backend: "gdi", Reason: "no_monitor"}, nil
	}
	return hid.Support{Supported: true, Backend: "gdi"}, mons
}

func (windowsBackend) Capture(_ context.Context, monitor, _ int) ([]byte, int, int, error) {
	mons, devices := enumMonitors()
	if monitor < 0 || monitor >= len(mons) {
		return nil, 0, 0, ErrUnknownMonitor
	}
	m := mons[monitor]
	src, _, _ := procCreateDCW.Call(uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(devices[monitor]))), 0, 0, 0)
	if src == 0 {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: CreateDC failed")
	}
	defer procDeleteDC.Call(src)
	mem, _, _ := procCreateCompatibleDC.Call(src)
	if mem == 0 {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(mem)

	bmi := bitmapInfoHeader{
		BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:    int32(m.W),
		BiHeight:   -int32(m.H), // top-down rows
		BiPlanes:   1,
		BiBitCount: 32,
	}
	var bits unsafe.Pointer
	hbmp, _, _ := procCreateDIBSection.Call(mem, uintptr(unsafe.Pointer(&bmi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbmp == 0 || bits == nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: CreateDIBSection failed")
	}
	defer procDeleteObject.Call(hbmp)
	old, _, _ := procSelectObject.Call(mem, hbmp)
	defer procSelectObject.Call(mem, old)

	const srccopyCaptureblt = 0x00CC0020 | 0x40000000
	if r, _, _ := procBitBlt.Call(mem, 0, 0, uintptr(m.W), uintptr(m.H), src, uintptr(m.X), uintptr(m.Y), srccopyCaptureblt); r == 0 {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: BitBlt failed")
	}

	// The DIB section maps the pixels directly; no GetDIBits copy needed.
	raw := unsafe.Slice((*byte)(bits), m.W*m.H*4)
	img := image.NewRGBA(image.Rect(0, 0, m.W, m.H))
	for i := 0; i < len(raw); i += 4 {
		img.Pix[i] = raw[i+2]
		img.Pix[i+1] = raw[i+1]
		img.Pix[i+2] = raw[i]
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, fmt.Errorf("screen_unavailable: png encode: %w", err)
	}
	return buf.Bytes(), m.W, m.H, nil
}
