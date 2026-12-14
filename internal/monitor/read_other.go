//go:build !linux

package monitor

import "runtime"

// Reader takes snapshots. Only the core count is known outside Linux.
type Reader struct{}

// Read returns what can be known on this platform.
func (r *Reader) Read(_, _ string) Snapshot {
	return Snapshot{Cores: runtime.NumCPU()}
}
