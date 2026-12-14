// Package monitor reports what the machine has against what is in use.
package monitor

import (
	"strconv"
	"strings"
	"time"
)

// Usage is an amount in use out of a total, in bytes.
type Usage struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

// GPU describes the graphics device the process can reach.
type GPU struct {
	// Vendor is empty when no device is available to the process.
	Vendor string `json:"vendor,omitempty"`
	// BusyPercent is nil when usage cannot be measured.
	BusyPercent *float64 `json:"busy_percent,omitempty"`
	// Scope says whose work BusyPercent counts: "device" or "shrinkray".
	Scope  string `json:"scope,omitempty"`
	Memory *Usage `json:"memory,omitempty"`
}

// Snapshot is one reading. Values that cannot be read are omitted.
type Snapshot struct {
	CPUPercent *float64 `json:"cpu_percent,omitempty"`
	Cores      int      `json:"cores"`
	Memory     *Usage   `json:"memory,omitempty"`
	Media      *Usage   `json:"media,omitempty"`
	Temp       *Usage   `json:"temp,omitempty"`
	GPU        GPU      `json:"gpu"`
}

// parseCPU returns the busy and total ticks of the first line of /proc/stat.
func parseCPU(stat string) (busy, total uint64, ok bool) {
	line, _, _ := strings.Cut(stat, "\n")
	fields := strings.Fields(line)
	if len(fields) < 6 || fields[0] != "cpu" {
		return 0, 0, false
	}
	var idle uint64
	// guest time (fields 9 and 10) is already counted in user time.
	for i, field := range fields[1:min(len(fields), 9)] {
		v, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += v
		if i == 3 || i == 4 { // idle and iowait
			idle += v
		}
	}
	return total - idle, total, true
}

// fields reads "name: value [unit]" or "name value" lines into numbers.
func fields(text string) map[string]uint64 {
	out := make(map[string]uint64)
	for _, line := range strings.Split(text, "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		if v, err := strconv.ParseUint(parts[1], 10, 64); err == nil {
			out[strings.TrimSuffix(parts[0], ":")] = v
		}
	}
	return out
}

// engineSample holds the counters one DRM client reports in its fdinfo.
type engineSample struct {
	// busy is nanoseconds (i915) or cycles (xe) per engine.
	busy map[string]uint64
	// total is the matching cycle counter (xe only).
	total    map[string]uint64
	capacity map[string]uint64
}

// parseFdinfo reads a DRM fdinfo file. ok is false for other files.
func parseFdinfo(text string) (client string, sample engineSample, ok bool) {
	sample = engineSample{map[string]uint64{}, map[string]uint64{}, map[string]uint64{}}
	for name, value := range fields(text) {
		switch {
		case strings.HasPrefix(name, "drm-engine-capacity-"):
			sample.capacity[strings.TrimPrefix(name, "drm-engine-capacity-")] = value
		case strings.HasPrefix(name, "drm-engine-"):
			sample.busy[strings.TrimPrefix(name, "drm-engine-")] = value
		case strings.HasPrefix(name, "drm-total-cycles-"):
			sample.total[strings.TrimPrefix(name, "drm-total-cycles-")] = value
		case strings.HasPrefix(name, "drm-cycles-"):
			sample.busy[strings.TrimPrefix(name, "drm-cycles-")] = value
		case name == "drm-client-id":
			client = strconv.FormatUint(value, 10)
		}
	}
	return client, sample, client != ""
}

// busiestEngine returns the usage of the most loaded engine between two
// readings of the same clients, as a percentage.
func busiestEngine(before, after map[string]engineSample, elapsed time.Duration) float64 {
	sums := map[string]float64{}
	for client, now := range after {
		old, ok := before[client]
		if !ok {
			continue
		}
		for engine, value := range now.busy {
			if value < old.busy[engine] {
				continue
			}
			delta := float64(value - old.busy[engine])
			span := float64(elapsed.Nanoseconds())
			if total, cycles := now.total[engine]; cycles {
				span = float64(total) - float64(old.total[engine])
			}
			if span <= 0 {
				continue
			}
			sums[engine] += delta / span / float64(max(now.capacity[engine], 1))
		}
	}
	busiest := 0.0
	for _, v := range sums {
		busiest = max(busiest, v)
	}
	return min(busiest*100, 100)
}
