//go:build windows

package service

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// windowsController drives the daemon service through the Windows service
// control manager. Starting and stopping a service requires an elevated
// process, so an unelevated agent reports the service as uncontrollable with a
// clear reason instead of letting a click fail in the background.
type windowsController struct{}

func newController() Controller { return windowsController{} }

// notElevatedReason explains why the panel's process-control buttons are
// greyed out. The agent runs in the interactive user session and is not
// elevated by default.
const notElevatedReason = "需要管理员权限：请以管理员身份运行 ftpup agent 后再试"

// elevated reports whether the current process token is elevated.
func elevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func (windowsController) Status(context.Context) Status {
	st := Status{State: StateUnknown, Controllable: elevated()}
	if !st.Controllable {
		st.Reason = notElevatedReason
	}

	m, err := mgr.Connect()
	if err != nil {
		if st.Reason == "" {
			st.Reason = fmt.Sprintf("无法连接服务管理器：%v", err)
		}
		return st
	}
	defer m.Disconnect()

	// Query the state with a read-only handle: the default service ACL lets
	// any authenticated user read a service's status, even when starting and
	// stopping it requires elevation (mgr.OpenService asks for ALL_ACCESS).
	namePtr, err := windows.UTF16PtrFromString(Name)
	if err != nil {
		if st.Reason == "" {
			st.Reason = fmt.Sprintf("服务名无效：%v", err)
		}
		return st
	}
	h, err := windows.OpenService(m.Handle, namePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			if st.Reason == "" {
				st.Reason = fmt.Sprintf("服务未安装（%s）", Name)
			}
		} else if st.Reason == "" {
			st.Reason = fmt.Sprintf("无法打开服务 %s：%v", Name, err)
		}
		return st
	}
	defer windows.CloseServiceHandle(h)

	var sst windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &sst); err != nil {
		if st.Reason == "" {
			st.Reason = fmt.Sprintf("无法查询服务状态：%v", err)
		}
		return st
	}
	st.State = mapWindowsState(svc.State(sst.CurrentState))
	return st
}

func (windowsController) Start(context.Context) error {
	if !elevated() {
		return fmt.Errorf("start service: %s", notElevatedReason)
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("start service: connect service manager: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	defer s.Close()

	if err := s.Start(); err != nil {
		return fmt.Errorf("start service: %w", err)
	}
	return nil
}

func (windowsController) Stop(context.Context) error {
	if !elevated() {
		return fmt.Errorf("stop service: %s", notElevatedReason)
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("stop service: connect service manager: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	defer s.Close()

	if _, err := s.Control(svc.Stop); err != nil {
		return fmt.Errorf("stop service: %w", err)
	}
	return nil
}

// mapWindowsState folds the SCM's detailed states into the three states the
// panel shows. Pending transitions report the state they are heading to.
func mapWindowsState(s svc.State) State {
	switch s {
	case svc.Running, svc.StartPending, svc.ContinuePending, svc.Paused, svc.PausePending:
		return StateRunning
	case svc.Stopped, svc.StopPending:
		return StateStopped
	default:
		return StateUnknown
	}
}
