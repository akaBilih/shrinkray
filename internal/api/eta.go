package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/gwlsn/shrinkray/internal/estimate"
	"github.com/gwlsn/shrinkray/internal/ffmpeg"
	"github.com/gwlsn/shrinkray/internal/jobs"
)

// How long one request may spend reading queued files not seen before.
const etaBudget = 5 * time.Second

type queueETA struct {
	Seconds int `json:"seconds"` // until the queue is empty
	Jobs    int `json:"jobs"`    // running and waiting
	// Unknown is how many of them could not be timed. When it equals Jobs
	// there is no prediction yet.
	Unknown int `json:"unknown"`
}

// finishTime spreads the waiting jobs, in order, over the workers. busy holds
// the time each running job still needs.
func finishTime(busy, waiting []float64, workers int) float64 {
	load := slices.Clone(busy)
	for len(load) < max(workers, 1) {
		load = append(load, 0)
	}
	for _, t := range waiting {
		next := 0
		for i := range load {
			if load[i] < load[next] {
				next = i
			}
		}
		load[next] += t
	}
	return slices.Max(load)
}

// QueueETA handles GET /api/queue/eta.
func (h *Handler) QueueETA(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), etaBudget)
	defer cancel()

	type timed struct {
		job    *jobs.Job
		preset *ffmpeg.Preset
		work   float64
		key    string // preset and encoder
		class  string // key plus the kind of source
	}
	var queue []timed
	seen := map[string]float64{} // speed of the jobs running right now
	var latest float64

	for _, job := range h.queue.GetAll() {
		running := job.Status == jobs.StatusRunning
		if !running && job.Status != jobs.StatusPending && job.Status != jobs.StatusPendingProbe {
			continue
		}
		item := timed{job: job, preset: ffmpeg.GetPreset(job.PresetID)}
		if item.preset != nil {
			encoder := item.preset.Encoder
			if job.IsSoftwareFallback {
				encoder = ffmpeg.HWAccelNone
			}
			item.key = item.preset.ID + "/" + string(encoder)
			if probe := h.browser.Probe(ctx, job.InputPath); probe != nil {
				if !running && jobs.SkipReason(probe, item.preset) != "" {
					continue // it will be skipped at once
				}
				item.work = estimate.Work(probe)
				item.class = item.key + "/" + estimate.SourceClass(probe)
				if running && job.Speed > 0 && probe.Duration > 0 {
					// Speed is seconds of video per second.
					rate := job.Speed * item.work / probe.Duration.Seconds()
					seen[item.key], seen[item.class] = rate, rate
					latest = rate
				}
			}
		}
		queue = append(queue, item)
	}

	result := queueETA{Jobs: len(queue)}
	var busy, waiting []float64
	for _, item := range queue {
		var rate float64
		// The same kind of source first, then any file with this preset.
		for _, key := range []string{item.class, item.key} {
			if key == "" || rate != 0 {
				continue
			}
			if rate = seen[key]; rate == 0 {
				rate = h.queue.Rate(key)
			}
		}
		if rate == 0 {
			rate = latest // another preset is better than nothing
		}
		if rate <= 0 || item.work <= 0 {
			result.Unknown++
			continue
		}
		if item.job.Status == jobs.StatusRunning {
			busy = append(busy, item.work*max(1-item.job.Progress/100, 0)/rate)
		} else {
			waiting = append(waiting, item.work/rate)
		}
	}

	// Jobs that cannot be timed are assumed to take as long as the average one.
	if known := len(busy) + len(waiting); known > 0 && result.Unknown > 0 {
		var sum float64
		for _, t := range append(slices.Clone(busy), waiting...) {
			sum += t
		}
		for range result.Unknown {
			waiting = append(waiting, sum/float64(known))
		}
	}
	if len(busy)+len(waiting) > 0 {
		result.Seconds = int(finishTime(busy, waiting, h.cfg.Workers))
	}
	writeJSON(w, http.StatusOK, result)
}
