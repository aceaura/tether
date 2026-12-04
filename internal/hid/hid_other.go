//go:build !windows && !darwin && !linux

package hid

import (
	"context"
	"fmt"
	"runtime"

	"github.com/aceaura/tether/internal/inputspec"
	"github.com/aceaura/tether/internal/proto"
)

type unsupportedBackend struct{}

func Default() Backend { return unsupportedBackend{} }

func (unsupportedBackend) Probe() Support {
	return Support{Supported: false, Backend: "none", Reason: "no_backend:" + runtime.GOOS}
}

func (unsupportedBackend) Inject(context.Context, []proto.InputEvent, inputspec.Rect) (int, error) {
	return 0, fmt.Errorf("no_backend:%s", runtime.GOOS)
}
