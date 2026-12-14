package jobs

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// DayStats adds up what finished on one day. It is kept apart from the job
// list, so clearing the history does not empty the charts.
type DayStats struct {
	Date       string  `json:"date"` // YYYY-MM-DD, server time
	Encoded    int     `json:"encoded"`
	NoGain     int     `json:"no_gain"`
	Failed     int     `json:"failed"`
	Saved      int64   `json:"saved"`
	InputBytes int64   `json:"input_bytes"` // of the encoded files
	EncodeSecs int64   `json:"encode_secs"`
	VideoSecs  float64 `json:"video_secs"`
	// SavedByCodec splits Saved by the codec of the original.
	SavedByCodec map[string]int64 `json:"saved_by_codec,omitempty"`
}

// History returns one entry for each day on which something finished, oldest
// first.
func (q *Queue) History() []DayStats {
	q.mu.RLock()
	defer q.mu.RUnlock()

	days := make([]DayStats, 0, len(q.history))
	for _, day := range q.history {
		copied := *day
		copied.SavedByCodec = maps.Clone(day.SavedByCodec)
		days = append(days, copied)
	}
	slices.SortFunc(days, func(a, b DayStats) int { return strings.Compare(a.Date, b.Date) })
	return days
}

func (q *Queue) hasFallbackLocked(id string) bool {
	for _, job := range q.jobs {
		if job.OriginalJobID == id {
			return true
		}
	}
	return false
}

// recordStatsLocked counts a job that has just finished.
func (q *Queue) recordStatsLocked(job *Job) {
	switch job.Status {
	case StatusComplete, StatusNoGain, StatusFailed:
	default:
		return
	}
	at := job.CompletedAt
	if at.IsZero() {
		at = time.Now()
	}
	date := at.Local().Format("2006-01-02")
	if q.history == nil {
		q.history = make(map[string]*DayStats)
	}
	day := q.history[date]
	if day == nil {
		day = &DayStats{Date: date}
		q.history[date] = day
	}

	switch job.Status {
	case StatusNoGain:
		day.NoGain++
	case StatusFailed:
		day.Failed++
	case StatusComplete:
		day.Encoded++
		day.Saved += job.SpaceSaved
		day.InputBytes += job.InputSize
		// Speed needs both figures, so count them together or not at all.
		if job.TranscodeTime > 0 && job.Duration > 0 {
			day.EncodeSecs += job.TranscodeTime
			day.VideoSecs += float64(job.Duration) / 1000
		}
		codec := job.VideoCodec
		if codec == "" {
			codec = "unknown"
		}
		if day.SavedByCodec == nil {
			day.SavedByCodec = make(map[string]int64)
		}
		day.SavedByCodec[codec] += job.SpaceSaved
	}
}
