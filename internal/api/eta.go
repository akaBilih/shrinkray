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
	Seconds int `json:"seconds"` // until the queue is empty, pauses included
	Jobs    int `json:"jobs"`    // running and waiting
	// Unknown is how many of them could not be timed. When it equals Jobs
	// there is no prediction yet.
	Unknown  int        `json:"unknown"`
	FinishAt *time.Time `json:"finish_at,omitempty"`
	// ResumesAt is when processing starts again, if the schedule is holding
	// every job back right now.
	ResumesAt *time.Time `json:"resumes_at,omitempty"`
	// Never is set when the schedule window is empty, so nothing will start.
	Never bool `json:"never,omitempty"`
	// Scheduled says whether a schedule window is set at all, and Override
	// whether it is being ignored.
	Scheduled bool                   `json:"scheduled"`
	Override  *jobs.ScheduleOverride `json:"schedule_override,omitempty"`
}

// window is the daily schedule. Jobs only start inside it, but one already
// running is left to finish.
type window struct {
	enabled    bool
	start, end int // hours
	// Until then jobs may start at any time; ignored does so with no end.
	until   time.Time
	ignored bool
}

// opens returns the first moment from t on at which a job may start, and false
// if there is none. It follows the same rule as the workers.
func (w window) opens(t time.Time) (time.Time, bool) {
	if !w.enabled || w.ignored || t.Before(w.until) {
		return t, true
	}
	hour := t.Hour()
	if w.start > w.end && (hour >= w.start || hour < w.end) || hour >= w.start && hour < w.end {
		return t, true
	}
	if w.start == w.end {
		return t, false
	}
	// Built from the date, so clock changes do not move the hour.
	next := time.Date(t.Year(), t.Month(), t.Day(), w.start, 0, 0, 0, t.Location())
	if !next.After(t) {
		next = time.Date(t.Year(), t.Month(), t.Day()+1, w.start, 0, 0, 0, t.Location())
	}
	return next, true
}

// finishTime spreads the waiting jobs, in order, over the workers. busy holds
// the seconds each running job still needs. It returns false if the schedule
// never lets the waiting ones start.
func finishTime(now time.Time, busy, waiting []float64, workers int, schedule window) (time.Time, bool) {
	after := func(t time.Time, seconds float64) time.Time {
		return t.Add(time.Duration(seconds * float64(time.Second)))
	}
	var free []time.Time // when each worker can take another job
	for _, seconds := range busy {
		free = append(free, after(now, seconds))
	}
	for len(free) < max(workers, 1) {
		free = append(free, now)
	}
	for _, seconds := range waiting {
		next := 0
		for i := range free {
			if free[i].Before(free[next]) {
				next = i
			}
		}
		start, ok := schedule.opens(free[next])
		if !ok {
			return now, false
		}
		free[next] = after(start, seconds)
	}
	return slices.MaxFunc(free, time.Time.Compare), true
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

	result := queueETA{Jobs: len(queue), Scheduled: h.cfg.ScheduleEnabled}
	if result.Scheduled {
		result.Override = h.queue.ScheduleOverride()
	}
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
		now := time.Now()
		schedule := window{enabled: h.cfg.ScheduleEnabled, start: h.cfg.ScheduleStartHour, end: h.cfg.ScheduleEndHour}
		if o := result.Override; o != nil {
			schedule.ignored = o.UntilEmpty
			if o.Until != nil {
				schedule.until = *o.Until
			}
		}
		if opens, ok := schedule.opens(now); ok && len(busy) == 0 && opens.After(now) {
			result.ResumesAt = &opens
		}
		if finish, ok := finishTime(now, busy, waiting, h.cfg.Workers, schedule); ok {
			result.Seconds = int(finish.Sub(now).Seconds())
			result.FinishAt = &finish
		} else {
			result.Never = true
		}
	}
	writeJSON(w, http.StatusOK, result)
}
