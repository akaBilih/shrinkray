package jobs

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gwlsn/shrinkray/internal/config"
	"github.com/gwlsn/shrinkray/internal/estimate"
	"github.com/gwlsn/shrinkray/internal/ffmpeg"
	"github.com/gwlsn/shrinkray/internal/logbuf"
)

// CacheInvalidator is called when a file is transcoded to invalidate cached probe data
type CacheInvalidator func(path string)

// Worker processes transcoding jobs from the queue
type Worker struct {
	id              int
	queue           *Queue
	transcoder      *ffmpeg.Transcoder
	prober          *ffmpeg.Prober
	cfg             *config.Config
	invalidateCache CacheInvalidator

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Currently running job (for cancellation)
	currentJobMu sync.Mutex
	currentJob   *Job
	jobCancel    context.CancelFunc

	// retiring marks a worker the pool no longer wants: it finishes its job
	// and then exits if leave agrees.
	retiring atomic.Bool
	leave    func() bool
}

// WorkerPool manages multiple workers
type WorkerPool struct {
	mu              sync.Mutex
	workers         []*Worker
	queue           *Queue
	cfg             *config.Config
	invalidateCache CacheInvalidator
	nextWorkerID    int

	ctx    context.Context
	cancel context.CancelFunc
}

// NewWorkerPool creates a new worker pool
func NewWorkerPool(queue *Queue, cfg *config.Config, invalidateCache CacheInvalidator) *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())

	pool := &WorkerPool{
		workers:         make([]*Worker, 0, cfg.Workers),
		queue:           queue,
		cfg:             cfg,
		invalidateCache: invalidateCache,
		nextWorkerID:    0,
		ctx:             ctx,
		cancel:          cancel,
	}

	// Create workers
	for i := 0; i < cfg.Workers; i++ {
		pool.workers = append(pool.workers, pool.createWorker())
	}

	return pool
}

// createWorker creates a new worker with the next available ID
func (p *WorkerPool) createWorker() *Worker {
	worker := &Worker{
		id:              p.nextWorkerID,
		queue:           p.queue,
		transcoder:      ffmpeg.NewTranscoder(p.cfg.FFmpegPath),
		prober:          ffmpeg.NewProber(p.cfg.FFprobePath),
		cfg:             p.cfg,
		invalidateCache: p.invalidateCache,
	}
	p.nextWorkerID++
	worker.leave = func() bool { return p.remove(worker) }
	return worker
}

// Start starts all workers
func (p *WorkerPool) Start() {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, w := range p.workers {
		w.Start(p.ctx)
	}

	go sweepLoop(p.ctx, p.queue.Retained(), func() int { return p.cfg.OriginalRetentionDays })
}

// Stop stops all workers gracefully
func (p *WorkerPool) Stop() {
	p.cancel()

	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		w.Stop()
	}
}

// CancelJob cancels a specific job if it's currently running
func (p *WorkerPool) CancelJob(jobID string) bool {
	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		if w.CancelCurrentJob(jobID) {
			return true
		}
	}
	return false
}

// PauseJob pauses a specific job if it's currently running
func (p *WorkerPool) PauseJob(jobID string) bool {
	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		if w.PauseCurrentJob(jobID) {
			return true
		}
	}
	return false
}

// ResumeJob resumes a specific job if it's currently paused
func (p *WorkerPool) ResumeJob(jobID string) bool {
	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		if w.ResumeCurrentJob(jobID) {
			return true
		}
	}
	return false
}

// IsJobPaused returns true if a specific job is currently paused
func (p *WorkerPool) IsJobPaused(jobID string) bool {
	p.mu.Lock()
	workers := make([]*Worker, len(p.workers))
	copy(workers, p.workers)
	p.mu.Unlock()

	for _, w := range workers {
		if w.IsCurrentJobPaused(jobID) {
			return true
		}
	}
	return false
}

// Resize changes the number of workers in the pool. Lowering it never cancels
// a running job: surplus workers stop once they are free.
func (p *WorkerPool) Resize(n int) {
	if n < 1 {
		n = 1
	}
	if n > 6 {
		n = 6 // reasonable upper limit
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	var active, retiring []*Worker
	for _, w := range p.workers {
		if w.retiring.Load() {
			retiring = append(retiring, w)
		} else {
			active = append(active, w)
		}
	}

	// Raising the number first keeps the workers that were about to leave.
	for ; len(active) < n && len(retiring) > 0; retiring = retiring[1:] {
		retiring[0].retiring.Store(false)
		active = append(active, retiring[0])
	}
	for i := len(active); i < n; i++ {
		worker := p.createWorker()
		worker.Start(p.ctx)
		p.workers = append(p.workers, worker)
	}

	// Retire idle workers first, then the most recently added busy ones.
	surplus := len(active) - n
	for _, wantBusy := range []bool{false, true} {
		for i := len(active) - 1; i >= 0 && surplus > 0; i-- {
			w := active[i]
			if !w.retiring.Load() && w.busy() == wantBusy {
				w.retiring.Store(true)
				surplus--
			}
		}
	}

	// Update config
	p.cfg.Workers = n
}

// WorkerCount returns the number of workers that will keep taking jobs
func (p *WorkerPool) WorkerCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	count := 0
	for _, w := range p.workers {
		if !w.retiring.Load() {
			count++
		}
	}
	return count
}

// remove drops a retiring worker, unless a later resize wants it again.
func (p *WorkerPool) remove(worker *Worker) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !worker.retiring.Load() {
		return false
	}
	p.workers = slices.DeleteFunc(p.workers, func(w *Worker) bool { return w == worker })
	worker.cancel()
	return true
}

func (w *Worker) busy() bool {
	w.currentJobMu.Lock()
	defer w.currentJobMu.Unlock()
	return w.currentJob != nil
}

// Start starts the worker's processing loop
func (w *Worker) Start(parentCtx context.Context) {
	w.ctx, w.cancel = context.WithCancel(parentCtx)
	w.wg.Add(1)

	go w.run()
}

// Stop stops the worker
func (w *Worker) Stop() {
	w.cancel()
	w.wg.Wait()
}

// run is the main worker loop
func (w *Worker) run() {
	defer w.wg.Done()

	for {
		select {
		case <-w.ctx.Done():
			return
		default:
			if w.retiring.Load() && w.leave != nil && w.leave() {
				return
			}

			if !w.isScheduleAllowed() {
				select {
				case <-w.ctx.Done():
					return
				case <-time.After(2 * time.Second):
					continue
				}
			}

			job := w.queue.GetNext()
			if job == nil {
				select {
				case <-w.ctx.Done():
					return
				case <-time.After(500 * time.Millisecond):
					continue
				}
			}

			w.processJob(job)
		}
	}
}

func (w *Worker) isScheduleAllowed() bool {
	if !w.cfg.ScheduleEnabled || w.queue.ScheduleOverride() != nil {
		return true
	}

	hour := time.Now().Hour()
	start := w.cfg.ScheduleStartHour
	end := w.cfg.ScheduleEndHour

	if start > end {
		return hour >= start || hour < end
	}

	return hour >= start && hour < end
}

// processJob handles a single transcoding job
func (w *Worker) processJob(job *Job) {
	// Create a cancellable context for this job
	jobCtx, jobCancel := context.WithCancel(w.ctx)
	defer jobCancel()

	w.currentJobMu.Lock()
	w.currentJob = job
	w.jobCancel = jobCancel
	w.currentJobMu.Unlock()

	defer func() {
		w.currentJobMu.Lock()
		w.currentJob = nil
		w.jobCancel = nil
		w.currentJobMu.Unlock()
	}()

	// If job needs probing (deferred probing mode), probe it first
	if job.NeedsProbe() {
		log.Printf("[worker-%d] Probing pending_probe job %s: %s", w.id, job.ID, job.InputPath)

		probe, err := w.prober.Probe(jobCtx, job.InputPath)
		if err != nil {
			w.queue.FailJob(job.ID, fmt.Sprintf("probe failed: %v", err))
			return
		}

		// Update job with probe results (this may fail the job if skip reason found)
		if err := w.queue.UpdateJobAfterProbe(job.ID, probe); err != nil {
			log.Printf("[worker-%d] Failed to update job after probe: %v", w.id, err)
			return
		}

		// Re-fetch the job to get updated state
		job = w.queue.Get(job.ID)
		if job == nil || job.Status != StatusPending {
			// Job was skipped or no longer workable
			return
		}

		// Update local job reference with probe data
		log.Printf("[worker-%d] Job %s probed successfully: duration=%dms bitrate=%d",
			w.id, job.ID, job.Duration, job.Bitrate)
	}

	// Get the preset
	preset := ffmpeg.GetPreset(job.PresetID)
	if preset == nil {
		w.queue.FailJob(job.ID, fmt.Sprintf("unknown preset: %s", job.PresetID))
		return
	}

	// For software fallback jobs, override the preset to use software encoding
	if job.IsSoftwareFallback {
		softwarePreset := *preset
		softwarePreset.Encoder = ffmpeg.HWAccelNone
		preset = &softwarePreset
		log.Printf("[worker-%d] Starting job %s with SOFTWARE fallback for: %s", w.id, job.ID, job.InputPath)
	} else {
		log.Printf("[worker-%d] Starting job %s with encoder=%s codec=%s for: %s",
			w.id, job.ID, preset.Encoder, preset.Codec, job.InputPath)
	}

	// Log duration for debugging progress issues
	log.Printf("[worker-%d] Job %s duration: %dms (%.1f minutes)",
		w.id, job.ID, job.Duration, float64(job.Duration)/60000.0)

	// Build temp output path
	tempDir := w.cfg.GetTempDir(job.InputPath)
	tempPath := ffmpeg.BuildTempPath(job.InputPath, tempDir)

	// Determine the hardware path (decode→encode pipeline)
	hardwarePath := ffmpeg.GetHardwarePath(preset.Encoder, job.PixFmt, job.VideoCodec)

	// Mark job as started
	if err := w.queue.StartJob(job.ID, tempPath, hardwarePath); err != nil {
		// Job might have been cancelled or already started
		return
	}

	// Create progress channel
	progressCh := make(chan ffmpeg.Progress, 10)

	// Start progress forwarding
	go func() {
		for progress := range progressCh {
			eta := formatDuration(progress.ETA)
			w.queue.UpdateProgress(job.ID, progress.Percent, progress.Speed, eta)
		}
	}()

	duration := time.Duration(job.Duration) * time.Millisecond
	jobLog := logbuf.Tasks.Start(job.ID)
	fmt.Fprintf(jobLog, "%s %s\npreset: %s, encoder: %s\n", time.Now().Format(time.RFC3339), job.InputPath, preset.Name, preset.Encoder)
	defer func() {
		if done := w.queue.Get(job.ID); done != nil {
			fmt.Fprintf(jobLog, "\n%s result: %s %s\n", time.Now().Format(time.RFC3339), done.Status, done.Error)
			log.Printf("[worker] %s: %s %s", done.InputPath, done.Status, done.Error)
		}
	}()
	excluded, hasAudio, keptSubtitles, predicted, work, class := w.inspectTracks(jobCtx, job.InputPath, preset, jobLog)
	encodeStart := time.Now()
	// Subtitle handling must judge only the tracks that stay.
	subtitleCodecs := job.SubtitleCodecs
	if len(excluded) > 0 {
		subtitleCodecs = keptSubtitles
	}
	result, err := w.transcoder.Transcode(jobCtx, job.InputPath, tempPath, preset, duration, job.Bitrate, subtitleCodecs, w.cfg.SubtitleHandling, job.BitDepth, job.PixFmt, job.VideoCodec, w.cfg.QualityHEVC, w.cfg.QualityAV1, progressCh, ffmpeg.TranscodeExtras{ExcludeStreams: excluded, Log: jobLog})

	if err != nil {
		// Check if it was cancelled
		if jobCtx.Err() == context.Canceled {
			// Clean up temp file
			os.Remove(tempPath)
			w.interrupted(job.ID)
			return
		}

		// Clean up temp file on failure
		os.Remove(tempPath)

		// Check if we have detailed error info from the transcoder
		if te, ok := err.(*ffmpeg.TranscodeError); ok {
			// Check if this is a hardware encoder failure
			if job.IsHardware && !job.IsSoftwareFallback && te.IsHardwareEncoderFailure() {
				// Only attempt software fallback if explicitly enabled in config
				if w.cfg.AllowSoftwareFallback {
					// Create a software fallback job
					fallbackJob := w.queue.AddSoftwareFallback(job, "GPU encode failed, retried with CPU encode")
					if fallbackJob != nil {
						// Mark original job as failed but note the auto-retry
						w.queue.FailJobWithDetails(job.ID, te.Message+" (auto-retrying with CPU encoder)", &FailJobDetails{
							Stderr:     te.Stderr,
							ExitCode:   te.ExitCode,
							FFmpegArgs: te.Args,
						})
						return
					}
					// Fallback creation failed (rate limited), fall through to normal failure
				} else {
					// Software fallback disabled - fail with clear message and guidance
					failureMsg := te.Message + " (GPU encode failed and CPU fallback is disabled)"
					w.queue.FailJobWithDetails(job.ID, failureMsg, &FailJobDetails{
						Stderr:         te.Stderr,
						ExitCode:       te.ExitCode,
						FFmpegArgs:     te.Args,
						FallbackReason: "Enable 'Allow CPU encode fallback' in Settings to retry on CPU",
					})
					return
				}
			}

			w.queue.FailJobWithDetails(job.ID, te.Message, &FailJobDetails{
				Stderr:     te.Stderr,
				ExitCode:   te.ExitCode,
				FFmpegArgs: te.Args,
			})
		} else {
			w.queue.FailJob(job.ID, err.Error())
		}
		return
	}

	if result.OutputSize >= job.InputSize && !job.ForceTranscode && !w.cfg.KeepLargerFiles {
		os.Remove(tempPath)
		w.queue.NoGainJob(job.ID, fmt.Sprintf("Transcoded file (%s) is larger than original (%s). File skipped.",
			formatBytes(result.OutputSize), formatBytes(job.InputSize)))
		return
	}

	// Make sure the output is readable and complete before touching the original
	output, err := w.prober.Probe(jobCtx, tempPath)
	if err == nil {
		err = checkOutput(output, duration, hasAudio)
	}
	if err != nil {
		os.Remove(tempPath)
		if jobCtx.Err() == context.Canceled {
			w.interrupted(job.ID)
			return
		}
		w.queue.FailJob(job.ID, fmt.Sprintf("output check failed, original kept: %v", err))
		return
	}

	// Finalize the transcode (handle original file)
	replace := w.cfg.OriginalHandling == "replace"
	finalPath, err := ffmpeg.FinalizeTranscode(job.InputPath, tempPath, replace)
	if err != nil {
		// Try to clean up
		os.Remove(tempPath)
		w.queue.FailJob(job.ID, fmt.Sprintf("failed to finalize: %v", err))
		return
	}

	if !replace {
		w.queue.Retained().Add(job.InputPath+".old", finalPath, time.Now())
	}

	// Invalidate cache for the output file so browser shows updated metadata
	if w.invalidateCache != nil {
		w.invalidateCache(finalPath)
		// Also invalidate the original path in case it was cached
		w.invalidateCache(job.InputPath)
	}

	if seconds := time.Since(encodeStart).Seconds(); work > 0 && seconds > 0 {
		key := preset.ID + "/" + string(preset.Encoder)
		// Kept per kind of source, and overall for kinds not seen yet.
		w.queue.RecordRate(key+"/"+class, work/seconds)
		w.queue.RecordRate(key, work/seconds)
	}

	// Learn from the real size for later estimates.
	if predicted > 0 {
		w.queue.Calibrate(preset.ID+"/"+string(preset.Encoder), float64(result.OutputSize)/float64(predicted))
	}

	// Mark job complete
	w.queue.CompleteJob(job.ID, finalPath, result.OutputSize)
}

// inspectTracks applies the track filters and reports whether the source has
// audio. If the file cannot be inspected, every track is kept.
func (w *Worker) inspectTracks(ctx context.Context, path string, preset *ffmpeg.Preset, jobLog io.Writer) (excluded []int, hasAudio bool, keptSubtitles []string, predicted int64, work float64, class string) {
	options := ffmpeg.TrackOptions{
		Audio:     ffmpeg.TrackFilter{Mode: w.cfg.AudioFilter, Languages: w.cfg.AudioLanguages},
		Subtitles: ffmpeg.TrackFilter{Mode: w.cfg.SubtitleFilter, Languages: w.cfg.SubtitleLanguages},
	}
	probe, err := w.prober.Probe(ctx, path)
	if err != nil {
		fmt.Fprintf(jobLog, "cannot read the tracks, keeping all of them: %v\n", err)
		return nil, false, nil, 0, 0, ""
	}
	excluded = ffmpeg.ExcludedStreams(probe.Streams, options)
	for _, s := range probe.Streams {
		if slices.Contains(excluded, s.Index) {
			fmt.Fprintf(jobLog, "leaving out %s track %d (%s, %s)\n", s.Type, s.Index, s.Language, s.Codec)
		} else if s.Type == "subtitle" && s.Codec != "" {
			keptSubtitles = append(keptSubtitles, strings.ToLower(s.Codec))
		}
	}
	return excluded, probe.AudioCodec != "", keptSubtitles, estimate.Output(probe, preset, excluded), estimate.Work(probe), estimate.SourceClass(probe)
}

// interrupted settles a job whose context was cancelled: by the user, or by
// Shrinkray shutting down, in which case it goes back to the queue.
func (w *Worker) interrupted(id string) {
	if w.ctx != nil && w.ctx.Err() != nil {
		w.queue.Requeue(id)
		return
	}
	w.queue.CancelJob(id)
}

// CancelCurrentJob cancels the job if it matches the given ID
func (w *Worker) CancelCurrentJob(jobID string) bool {
	w.currentJobMu.Lock()
	defer w.currentJobMu.Unlock()

	if w.currentJob != nil && w.currentJob.ID == jobID && w.jobCancel != nil {
		w.jobCancel()
		return true
	}
	return false
}

// PauseCurrentJob pauses the job if it matches the given ID
func (w *Worker) PauseCurrentJob(jobID string) bool {
	w.currentJobMu.Lock()
	defer w.currentJobMu.Unlock()

	if w.currentJob != nil && w.currentJob.ID == jobID {
		return w.transcoder.Pause()
	}
	return false
}

// ResumeCurrentJob resumes the job if it matches the given ID
func (w *Worker) ResumeCurrentJob(jobID string) bool {
	w.currentJobMu.Lock()
	defer w.currentJobMu.Unlock()

	if w.currentJob != nil && w.currentJob.ID == jobID {
		return w.transcoder.Resume()
	}
	return false
}

// IsCurrentJobPaused returns true if the current job is paused
func (w *Worker) IsCurrentJobPaused(jobID string) bool {
	w.currentJobMu.Lock()
	defer w.currentJobMu.Unlock()

	if w.currentJob != nil && w.currentJob.ID == jobID {
		return w.transcoder.IsPaused()
	}
	return false
}

// formatDuration formats a duration as a human-readable string
func formatDuration(d time.Duration) string {
	if d < 0 {
		return ""
	}

	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	s := int(d.Seconds()) % 60

	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// formatBytes formats bytes as a human-readable string
func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
