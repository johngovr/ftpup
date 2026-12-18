//go:build !windows && !linux

package service

import (
	"context"
	"fmt"
	"runtime"
)

// unsupportedController is the process-control controller for platforms
// without a supported service manager. It reports its state as unknown with a
// reason and rejects Start/Stop with a clear error, so a panel button never
// fails silently.
type unsupportedController struct{}

func newController() Controller { return unsupportedController{} }

const unsupportedReason = "进程级控制仅支持 Windows 与 Linux"

func (unsupportedController) Status(context.Context) Status {
	return Status{State: StateUnknown, Controllable: false, Reason: unsupportedReason}
}

func (unsupportedController) Start(context.Context) error {
	return fmt.Errorf("start service: %s (running on %s)", unsupportedReason, runtime.GOOS)
}

func (unsupportedController) Stop(context.Context) error {
	return fmt.Errorf("stop service: %s (running on %s)", unsupportedReason, runtime.GOOS)
}
