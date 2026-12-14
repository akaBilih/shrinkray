package jobs

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/gwlsn/shrinkray/internal/config"
)

func TestScheduleOverride(t *testing.T) {
	file := filepath.Join(t.TempDir(), "queue.json")
	q, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	q.jobs["a"] = &Job{ID: "a", Status: StatusPending}
	q.order = []string{"a"}

	// A window that never opens, so only the override can let jobs start.
	w := &Worker{queue: q, cfg: &config.Config{ScheduleEnabled: true}}
	if w.isScheduleAllowed() {
		t.Fatal("allowed without an override")
	}

	q.SetScheduleOverride(&ScheduleOverride{UntilEmpty: true})
	if !w.isScheduleAllowed() {
		t.Fatal("not allowed while the queue has work")
	}

	// It survives a restart.
	time.Sleep(300 * time.Millisecond)
	reloaded, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	if o := reloaded.ScheduleOverride(); o == nil || !o.UntilEmpty {
		t.Fatalf("after reload: %+v", o)
	}

	// It ends with the queue and does not return with the next job.
	q.jobs["a"].Status = StatusComplete
	if w.isScheduleAllowed() {
		t.Fatal("allowed after the queue finished")
	}
	q.jobs["a"].Status = StatusPending
	if w.isScheduleAllowed() {
		t.Fatal("the override came back")
	}

	later, past := time.Now().Add(time.Hour), time.Now().Add(-time.Minute)
	q.SetScheduleOverride(&ScheduleOverride{Until: &later})
	if !w.isScheduleAllowed() {
		t.Fatal("not allowed before the date")
	}
	q.SetScheduleOverride(&ScheduleOverride{Until: &past})
	if w.isScheduleAllowed() || q.ScheduleOverride() != nil {
		t.Fatal("still allowed after the date")
	}
}
