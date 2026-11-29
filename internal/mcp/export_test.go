package mcp

import "time"

// SetDrainTimeout overrides the stdin-EOF drain cap and returns a restore func.
func SetDrainTimeout(d time.Duration) func() {
	old := drainTimeout
	drainTimeout = d
	return func() { drainTimeout = old }
}
