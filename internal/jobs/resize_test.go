package jobs

import (
	"testing"

	"github.com/gwlsn/shrinkray/internal/config"
)

func TestResizeDownNeverCancelsRunningJobs(t *testing.T) {
	queue, err := NewQueue("")
	if err != nil {
		t.Fatal(err)
	}
	pool := NewWorkerPool(queue, &config.Config{Workers: 3, FFmpegPath: "ffmpeg", FFprobePath: "ffprobe"}, nil)
	cancelled := false
	for i := 0; i < 2; i++ {
		pool.workers[i].currentJob = &Job{ID: "running"}
		pool.workers[i].jobCancel = func() { cancelled = true }
	}

	pool.Resize(2)
	if !pool.workers[2].retiring.Load() || pool.workers[0].retiring.Load() || pool.workers[1].retiring.Load() {
		t.Error("the idle worker should be the one to go")
	}
	pool.Resize(1)
	if cancelled {
		t.Error("lowering the workers cancelled a job")
	}
	if pool.WorkerCount() != 1 || len(pool.workers) != 3 {
		t.Errorf("count %d, total %d", pool.WorkerCount(), len(pool.workers))
	}
	// Raising it again keeps the busy worker instead of adding one.
	pool.Resize(2)
	if pool.WorkerCount() != 2 || len(pool.workers) != 3 || pool.workers[1].retiring.Load() {
		t.Errorf("after raising: count %d, total %d", pool.WorkerCount(), len(pool.workers))
	}
}
