//go:build linux

package monitor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Reader takes snapshots. CPU and GPU usage are measured between readings.
type Reader struct {
	mu      sync.Mutex
	at      time.Time
	busy    uint64
	total   uint64
	engines map[string]engineSample
	cpu     *float64
	gpu     GPU
}

// Read returns the current state of the machine and of the two folders.
func (r *Reader) Read(mediaPath, tempPath string) Snapshot {
	r.mu.Lock()
	// Several open pages share one measurement.
	if now := time.Now(); now.Sub(r.at) >= time.Second {
		r.measure(now)
	}
	snapshot := Snapshot{CPUPercent: r.cpu, Cores: runtime.NumCPU(), GPU: r.gpu}
	r.mu.Unlock()

	snapshot.Memory = memory()
	snapshot.Media = disk(mediaPath)
	if tempPath != "" && tempPath != mediaPath {
		snapshot.Temp = disk(tempPath)
	}
	return snapshot
}

func (r *Reader) measure(now time.Time) {
	// A reading after a long pause would average over the whole pause.
	fresh := !r.at.IsZero() && now.Sub(r.at) < 30*time.Second

	r.cpu = nil
	if data, err := os.ReadFile("/proc/stat"); err == nil {
		if busy, total, ok := parseCPU(string(data)); ok {
			if fresh && total > r.total && busy >= r.busy {
				percent := float64(busy-r.busy) / float64(total-r.total) * 100
				r.cpu = &percent
			}
			r.busy, r.total = busy, total
		}
	}

	engines := ffmpegEngines()
	r.gpu = gpu()
	if r.gpu.Vendor == "Intel" && fresh {
		// Intel has no device wide counter an unprivileged process can read,
		// so this counts the work of Shrinkray's own ffmpeg processes.
		percent := busiestEngine(r.engines, engines, now.Sub(r.at))
		if len(engines) > 0 {
			r.gpu.BusyPercent, r.gpu.Scope = &percent, "shrinkray"
		}
	}
	r.engines, r.at = engines, now
}

// memory prefers the container's limit over the host's total.
func memory() *Usage {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil
	}
	info := fields(string(data))
	host := &Usage{
		Used:  (info["MemTotal"] - info["MemAvailable"]) * 1024,
		Total: info["MemTotal"] * 1024,
	}
	limit := number("/sys/fs/cgroup/memory.max") // "max" reads as 0
	used := number("/sys/fs/cgroup/memory.current")
	if limit == 0 || limit >= host.Total || used == 0 {
		return host
	}
	// File cache is given back on demand, so it does not count as used.
	if stat, err := os.ReadFile("/sys/fs/cgroup/memory.stat"); err == nil {
		used -= min(used, fields(string(stat))["inactive_file"])
	}
	return &Usage{Used: used, Total: limit}
}

func number(path string) uint64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return v
}

func disk(path string) *Usage {
	var fs syscall.Statfs_t
	if path == "" || syscall.Statfs(path, &fs) != nil || fs.Blocks == 0 {
		return nil
	}
	size := uint64(fs.Bsize)
	total := uint64(fs.Blocks) * size
	return &Usage{Used: total - uint64(fs.Bavail)*size, Total: total}
}

// gpu finds the first render device the process was given.
func gpu() GPU {
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	for _, node := range nodes {
		device := filepath.Join("/sys/class/drm", filepath.Base(node), "device")
		vendor, err := os.ReadFile(filepath.Join(device, "vendor"))
		if err != nil {
			continue
		}
		switch strings.TrimSpace(string(vendor)) {
		case "0x8086":
			return GPU{Vendor: "Intel"}
		case "0x1002":
			g := GPU{Vendor: "AMD"}
			if data, err := os.ReadFile(filepath.Join(device, "gpu_busy_percent")); err == nil {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64); err == nil {
					g.BusyPercent, g.Scope = &v, "device"
				}
			}
			return g
		case "0x10de":
			return nvidia()
		}
	}
	// NVIDIA containers may have no render node.
	if _, err := os.Stat("/dev/nvidia0"); err == nil {
		return nvidia()
	}
	return GPU{}
}

func nvidia() GPU {
	g := GPU{Vendor: "NVIDIA"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=utilization.gpu,utilization.encoder,memory.used,memory.total",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return g
	}
	line, _, _ := strings.Cut(string(out), "\n")
	var values []float64
	for _, part := range strings.Split(line, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return g
		}
		values = append(values, v)
	}
	if len(values) == 4 {
		busy := max(values[0], values[1])
		g.BusyPercent, g.Scope = &busy, "device"
		g.Memory = &Usage{Used: uint64(values[2]) << 20, Total: uint64(values[3]) << 20}
	}
	return g
}

// ffmpegEngines reads the GPU counters of the running ffmpeg processes.
func ffmpegEngines() map[string]engineSample {
	samples := make(map[string]engineSample)
	comms, _ := filepath.Glob("/proc/[0-9]*/comm")
	for _, comm := range comms {
		name, err := os.ReadFile(comm)
		if err != nil || strings.TrimSpace(string(name)) != "ffmpeg" {
			continue
		}
		infos, _ := filepath.Glob(filepath.Join(filepath.Dir(comm), "fdinfo", "*"))
		for _, info := range infos {
			data, err := os.ReadFile(info)
			if err != nil {
				continue
			}
			// The same client shows up once per duplicated descriptor.
			if client, sample, ok := parseFdinfo(string(data)); ok {
				samples[client] = sample
			}
		}
	}
	return samples
}
