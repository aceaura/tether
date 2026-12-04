//go:build !windows && !darwin && !linux

package screencap

import (
	"context"
	"fmt"
	"runtime"

	"github.com/aceaura/tether/internal/hid"
)

type unsupportedBackend struct{}

func platformDefault() Backend { return unsupportedBackend{} }

func (unsupportedBackend) Probe() (hid.Support, []Monitor) {
	return hid.Support{Supported: false, Backend: "none", Reason: "no_backend:" + runtime.GOOS}, nil
}

func (unsupportedBackend) Capture(context.Context, int, int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("screen_unavailable: no_backend:%s", runtime.GOOS)
}
