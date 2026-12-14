package api

import (
	"net/http"
	"path/filepath"
	"time"

	"github.com/gwlsn/shrinkray/internal/jobs"
)

// StatsHistory handles GET /api/stats/history: the figures behind the charts.
func (h *Handler) StatsHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"days":        h.queue.History(),
		"today":       time.Now().Format("2006-01-02"),
		"total_saved": h.queue.Stats().TotalSaved,
	})
}

// Summary handles GET /api/summary: what someone who rarely opens the page
// needs to know.
func (h *Handler) Summary(w http.ResponseWriter, r *http.Request) {
	var lastName string
	var lastAt time.Time
	failed := []string{}
	all := h.queue.GetAll()
	retried := replacedByRetry(all)
	for _, job := range all {
		switch job.Status {
		case jobs.StatusFailed:
			if !retried[job.ID] {
				failed = append(failed, filepath.Base(job.InputPath))
			}
		case jobs.StatusComplete:
			if job.CompletedAt.After(lastAt) {
				lastAt, lastName = job.CompletedAt, filepath.Base(job.InputPath)
			}
		}
	}

	keptCount, keptBytes := h.queue.Retained().Totals()
	summary := map[string]interface{}{
		"total_saved":    h.queue.Stats().TotalSaved,
		"failed":         failed,
		"kept_originals": keptCount,
		"kept_bytes":     keptBytes,
		"retention_days": h.cfg.OriginalRetentionDays,
	}
	if !lastAt.IsZero() {
		summary["last_name"] = lastName
		summary["last_at"] = lastAt
	}
	writeJSON(w, http.StatusOK, summary)
}
