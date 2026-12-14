package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gwlsn/shrinkray/internal/estimate"
	"github.com/gwlsn/shrinkray/internal/ffmpeg"
	"github.com/gwlsn/shrinkray/internal/jobs"
	"github.com/gwlsn/shrinkray/internal/logbuf"
)

// How long one estimates request may spend reading files. What is left over is
// read by the next request, from the probe cache.
const estimateBudget = 20 * time.Second

type entryEstimate struct {
	Saving   int64 `json:"saving"`
	Files    int   `json:"files"`
	Measured int   `json:"measured"` // files sized from real samples
	Partial  bool  `json:"partial,omitempty"`
}

// analysis is one sample encode, requested or finished.
type analysis struct {
	State  string `json:"state"` // queued, running, done or failed
	Output int64  `json:"output,omitempty"`
	Saving int64  `json:"saving"`
	Error  string `json:"error,omitempty"`
}

type analyses struct {
	mu      sync.Mutex
	results map[string]analysis // by preset and file
	turn    sync.Mutex          // one sample encode at a time
}

func (a *analyses) get(key string) (analysis, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	result, ok := a.results[key]
	return result, ok
}

func (a *analyses) set(key string, result analysis) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.results == nil {
		a.results = make(map[string]analysis)
	}
	a.results[key] = result
}

func calibrationKey(preset *ffmpeg.Preset) string {
	return fmt.Sprintf("%s/%s", preset.ID, preset.Encoder)
}

func (h *Handler) trackOptions() ffmpeg.TrackOptions {
	return ffmpeg.TrackOptions{
		Audio:     ffmpeg.TrackFilter{Mode: h.cfg.AudioFilter, Languages: h.cfg.AudioLanguages},
		Subtitles: ffmpeg.TrackFilter{Mode: h.cfg.SubtitleFilter, Languages: h.cfg.SubtitleLanguages},
	}
}

// fileSaving returns the expected saving for one file and whether it was measured.
func (h *Handler) fileSaving(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset) (int64, bool) {
	if jobs.SkipReason(probe, preset) != "" {
		return 0, false
	}
	if result, ok := h.analyses.get(preset.ID + "|" + probe.Path); ok && result.State == "done" {
		return result.Saving, true
	}
	predicted := estimate.Output(probe, preset, ffmpeg.ExcludedStreams(probe.Streams, h.trackOptions()))
	if predicted == 0 {
		return 0, false
	}
	predicted = int64(float64(predicted) * h.queue.Calibration(calibrationKey(preset)))
	return max(probe.Size-predicted, 0), false
}

// Estimates handles GET /api/estimates: the expected saving of each entry of a
// folder with a preset.
func (h *Handler) Estimates(w http.ResponseWriter, r *http.Request) {
	preset := ffmpeg.GetPreset(r.URL.Query().Get("preset"))
	if preset == nil {
		writeError(w, http.StatusBadRequest, "unknown preset")
		return
	}
	listing, err := h.browser.Browse(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), estimateBudget)
	defer cancel()
	done := h.queue.ProcessedPaths()
	result := make(map[string]entryEstimate, len(listing.Entries))
	partial := false

	for _, entry := range listing.Entries {
		files, err := h.browser.DiscoverVideoFiles(ctx, []string{entry.Path}, browseRecursive)
		if err != nil || len(files) == 0 {
			continue
		}
		e := entryEstimate{Files: len(files)}
		for _, file := range files {
			if _, ok := done[file.Path]; ok {
				continue
			}
			probe := h.browser.Probe(ctx, file.Path)
			if probe == nil {
				if ctx.Err() != nil {
					e.Partial, partial = true, true
					break
				}
				continue
			}
			saving, measured := h.fileSaving(probe, preset)
			e.Saving += saving
			if measured {
				e.Measured++
			}
		}
		result[entry.Path] = e
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"entries": result, "partial": partial})
}

// analyzeTarget resolves a file, or a folder holding a single video.
func (h *Handler) analyzeTarget(ctx context.Context, path string) (*ffmpeg.ProbeResult, error) {
	files, err := h.browser.DiscoverVideoFiles(ctx, []string{path}, browseRecursive)
	if err != nil {
		return nil, err
	}
	if len(files) != 1 {
		return nil, errors.New("pick a single video file")
	}
	probe := h.browser.Probe(ctx, files[0].Path)
	if probe == nil {
		return nil, errors.New("the file cannot be read")
	}
	return probe, nil
}

// Analyze handles POST /api/analyze (start) and GET /api/analyze (progress).
func (h *Handler) Analyze(w http.ResponseWriter, r *http.Request) {
	path, presetID := r.URL.Query().Get("path"), r.URL.Query().Get("preset")
	if r.Method == http.MethodPost {
		var req struct {
			Path     string `json:"path"`
			PresetID string `json:"preset_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
		path, presetID = req.Path, req.PresetID
	}
	preset := ffmpeg.GetPreset(presetID)
	if preset == nil {
		writeError(w, http.StatusBadRequest, "unknown preset")
		return
	}
	probe, err := h.analyzeTarget(r.Context(), path)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	key := preset.ID + "|" + probe.Path

	current, ok := h.analyses.get(key)
	if r.Method == http.MethodPost && (!ok || current.State == "failed" || current.State == "done") {
		current = analysis{State: "queued"}
		h.analyses.set(key, current)
		go h.runAnalysis(key, probe, preset)
	} else if !ok {
		writeError(w, http.StatusNotFound, "not analyzed")
		return
	}
	writeJSON(w, http.StatusOK, current)
}

// samples picks what to encode: three short cuts, or all of a short file.
func samples(duration time.Duration) (starts []time.Duration, length time.Duration) {
	if duration <= time.Minute {
		return []time.Duration{0}, duration
	}
	return []time.Duration{duration / 5, duration / 2, duration * 4 / 5}, 10 * time.Second
}

func (h *Handler) runAnalysis(key string, probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset) {
	h.analyses.turn.Lock()
	defer h.analyses.turn.Unlock()
	h.analyses.set(key, analysis{State: "running"})

	output, err := h.encodeSamples(probe, preset)
	if err != nil {
		h.analyses.set(key, analysis{State: "failed", Error: err.Error()})
		return
	}
	h.analyses.set(key, analysis{State: "done", Output: output, Saving: max(probe.Size-output, 0)})
}

func (h *Handler) encodeSamples(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	dir, err := os.MkdirTemp(h.cfg.GetTempDir(probe.Path), "analyze-*.shrinkray.tmp")
	if err != nil {
		return 0, fmt.Errorf("cannot create a temporary folder: %w", err)
	}
	defer os.RemoveAll(dir)

	transcoder := ffmpeg.NewTranscoder(h.cfg.FFmpegPath)
	excluded := ffmpeg.ExcludedStreams(probe.Streams, h.trackOptions())
	starts, length := samples(probe.Duration)
	log := logbuf.Server

	var bytes int64
	for i, start := range starts {
		progress := make(chan ffmpeg.Progress, 10)
		go func() {
			for range progress {
			}
		}()
		out := filepath.Join(dir, fmt.Sprintf("sample%d.mkv", i))
		result, err := transcoder.Transcode(ctx, probe.Path, out, preset, length, probe.Bitrate,
			probe.SubtitleCodecs, h.cfg.SubtitleHandling, probe.BitDepth, probe.PixFmt, probe.VideoCodec,
			h.cfg.QualityHEVC, h.cfg.QualityAV1, progress,
			ffmpeg.TranscodeExtras{ExcludeStreams: excluded, Start: start, Length: length})
		if err != nil {
			fmt.Fprintf(log, "analysis of %s failed: %v\n", probe.Path, err)
			message, _, _ := strings.Cut(err.Error(), "\n")
			return 0, errors.New(message)
		}
		bytes += result.OutputSize
		os.Remove(out)
	}
	sampled := time.Duration(len(starts)) * length
	return int64(float64(bytes) * float64(probe.Duration) / float64(sampled)), nil
}
