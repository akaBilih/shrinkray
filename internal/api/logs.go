package api

import (
	"io"
	"net/http"

	"github.com/gwlsn/shrinkray/internal/logbuf"
)

func writeText(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, text)
}

// ServerLog returns the recent application log.
func (h *Handler) ServerLog(w http.ResponseWriter, r *http.Request) {
	writeText(w, logbuf.Server.String())
}

// JobLog returns what was logged for one job. The buffers live in memory, so
// after a restart only the error output stored with a failed job is left.
func (h *Handler) JobLog(w http.ResponseWriter, r *http.Request) {
	job := h.queue.Get(r.PathValue("id"))
	if job == nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	text, ok := logbuf.Tasks.Get(job.ID)
	if !ok {
		text = job.Stderr
		if job.Error != "" {
			text += "\n" + job.Error
		}
	}
	writeText(w, text)
}
