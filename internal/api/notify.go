package api

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/gwlsn/shrinkray/internal/jobs"
)

// How often to look for a drained queue. It also batches jobs that finish close
// together into one notification.
const notifyInterval = 30 * time.Second

// StartNotifier sends notifications from the server, so they do not depend on
// anyone having the page open. It stops when ctx is cancelled.
func (h *Handler) StartNotifier(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(notifyInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.notifyIfIdle()
			}
		}
	}()
}

// markFinishedReported remembers jobs that are already over, so a restart does
// not announce them again.
func (h *Handler) markFinishedReported() {
	for _, job := range h.queue.GetAll() {
		if job.IsTerminal() {
			h.reported[job.ID] = true
		}
	}
}

// replacedByRetry returns the failed jobs that a CPU retry took over, which
// nobody needs to act on.
func replacedByRetry(all []*jobs.Job) map[string]bool {
	retried := make(map[string]bool)
	for _, job := range all {
		if job.OriginalJobID != "" {
			retried[job.OriginalJobID] = true
		}
	}
	return retried
}

// notifyIfIdle reports the jobs finished since the last notification once
// nothing is left to do.
func (h *Handler) notifyIfIdle() {
	h.notifyMu.Lock()
	defer h.notifyMu.Unlock()

	all := h.queue.GetAll()
	var fresh []*jobs.Job
	for _, job := range all {
		if !job.IsTerminal() {
			return // still working
		}
		if !h.reported[job.ID] {
			fresh = append(fresh, job)
		}
	}

	retried := replacedByRetry(all)
	var done int
	var saved int64
	var failed []string
	for _, job := range fresh {
		switch {
		case job.Status == jobs.StatusComplete:
			done++
			saved += job.SpaceSaved
		case job.Status == jobs.StatusFailed && !retried[job.ID]:
			failed = append(failed, filepath.Base(job.InputPath))
		}
	}

	wanted := h.cfg.NotifyOnComplete && (done > 0 || len(failed) > 0) &&
		(!h.cfg.NotifyOnlyFailures || len(failed) > 0)
	if wanted && (h.pushover.IsConfigured() || h.ntfy.IsConfigured()) {
		title := "Shrinkray Complete"
		message := fmt.Sprintf("%d jobs complete, %d failed\nSaved %s", done, len(failed), formatBytes(saved))
		if len(failed) > 0 {
			title = "Shrinkray: needs attention"
			names := failed
			if len(names) > 3 {
				names = append(names[:3:3], "...")
			}
			message += "\nFailed: " + strings.Join(names, ", ")
		}

		// Retry on the next tick only if nothing got through, so a single broken
		// provider does not repeat the message on the working one.
		sent := false
		if h.pushover.IsConfigured() {
			if err := h.pushover.Send(title, message); err != nil {
				log.Printf("[notify] Pushover failed: %v", err)
			} else {
				sent = true
			}
		}
		if h.ntfy.IsConfigured() {
			if err := h.ntfy.Send(title, message); err != nil {
				log.Printf("[notify] ntfy failed: %v", err)
			} else {
				sent = true
			}
		}
		if !sent {
			return
		}
	}

	for _, job := range fresh {
		h.reported[job.ID] = true
	}
}
