//go:build !windows && !linux

package main

import "errors"

// startAgentDetached is unsupported on platforms without a desktop agent.
func startAgentDetached(string) error {
	return errors.New("desktop agent is not supported on this platform")
}
