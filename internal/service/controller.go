package service

import "context"

// State is the process-level lifecycle state of the daemon service as reported
// by the platform service manager.
type State string

const (
	// StateRunning means the platform service manager reports the daemon
	// service as up.
	StateRunning State = "running"
	// StateStopped means the service exists but is not running.
	StateStopped State = "stopped"
	// StateUnknown means the state could not be determined: the service is not
	// installed, the platform is unsupported, or the manager is unreachable.
	StateUnknown State = "unknown"
)

// Status is a process-control capability probe. State is the current service
// state; Controllable says whether this process may start or stop the service;
// Reason explains why it may not (empty when controllable).
type Status struct {
	State        State  `json:"state"`
	Controllable bool   `json:"controllable"`
	Reason       string `json:"reason,omitempty"`
}

// Controller performs process-level control of the daemon service: querying,
// starting and stopping it through the operating system's service manager
// (Windows SCM, Linux systemctl). It never touches the daemon's upload, delete
// or batch paths, and it never fails silently: an unsupported platform or a
// missing privilege is reported through Status.Reason and a Start/Stop error.
type Controller interface {
	// Status probes the current service state and whether this process is
	// allowed to control it.
	Status(ctx context.Context) Status
	// Start asks the platform service manager to start the service.
	Start(ctx context.Context) error
	// Stop asks the platform service manager to stop the service.
	Stop(ctx context.Context) error
}

// NewController returns the process-control implementation for the current
// platform. Unsupported platforms return a controller whose Status reports
// StateUnknown with a reason and whose Start/Stop return a clear error.
func NewController() Controller { return newController() }
