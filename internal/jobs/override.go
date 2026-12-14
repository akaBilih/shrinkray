package jobs

import (
	"log"
	"time"
)

// ScheduleOverride lets jobs start outside the schedule window, either until
// the queue is finished or until a given moment.
type ScheduleOverride struct {
	UntilEmpty bool       `json:"until_empty,omitempty"`
	Until      *time.Time `json:"until,omitempty"`
}

// SetScheduleOverride replaces the override; nil removes it.
func (q *Queue) SetScheduleOverride(o *ScheduleOverride) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if o == nil && q.override == nil {
		return
	}
	q.override = o
	q.scheduleSave()
}

// ScheduleOverride returns the override in force, or nil. One that has run out
// is removed here, so it does not come back with the next job added.
func (q *Queue) ScheduleOverride() *ScheduleOverride {
	q.mu.Lock()
	defer q.mu.Unlock()

	o := q.override
	if o == nil {
		return nil
	}
	expired := o.Until != nil && !time.Now().Before(*o.Until)
	if expired || o.UntilEmpty && !q.hasWorkLocked() {
		log.Printf("[queue] The schedule window applies again")
		q.override = nil
		q.scheduleSave()
		return nil
	}
	copied := *o
	return &copied
}

// HasWork reports whether any job is running or waiting to.
func (q *Queue) HasWork() bool {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.hasWorkLocked()
}

func (q *Queue) hasWorkLocked() bool {
	for _, job := range q.jobs {
		switch job.Status {
		case StatusPending, StatusPendingProbe, StatusRunning:
			return true
		}
	}
	return false
}
