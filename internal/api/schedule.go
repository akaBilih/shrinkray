package api

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/gwlsn/shrinkray/internal/jobs"
)

// SetScheduleOverride handles POST /api/schedule/override, which ignores the
// schedule window until the queue is finished or until a date.
func (h *Handler) SetScheduleOverride(w http.ResponseWriter, r *http.Request) {
	var req jobs.ScheduleOverride
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: until must be an RFC 3339 date")
		return
	}
	switch {
	case !h.cfg.ScheduleEnabled:
		writeError(w, http.StatusBadRequest, "scheduling is not enabled")
		return
	case req.UntilEmpty == (req.Until != nil):
		writeError(w, http.StatusBadRequest, "set either until_empty or until")
		return
	case req.UntilEmpty && !h.queue.HasWork():
		writeError(w, http.StatusBadRequest, "the queue is empty")
		return
	case req.Until != nil && !req.Until.After(time.Now()):
		writeError(w, http.StatusBadRequest, "that date has already passed")
		return
	}

	h.queue.SetScheduleOverride(&req)
	if req.UntilEmpty {
		log.Printf("[api] Ignoring the schedule window until the queue is finished")
	} else {
		log.Printf("[api] Ignoring the schedule window until %s", req.Until.Local().Format("2006-01-02 15:04 MST"))
	}
	writeJSON(w, http.StatusOK, req)
}

// ClearScheduleOverride handles DELETE /api/schedule/override.
func (h *Handler) ClearScheduleOverride(w http.ResponseWriter, r *http.Request) {
	h.queue.SetScheduleOverride(nil)
	log.Printf("[api] The schedule window applies again")
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}
