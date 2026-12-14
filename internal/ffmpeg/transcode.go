package ffmpeg

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Progress represents the current transcoding progress
type Progress struct {
	Frame   int64         `json:"frame"`
	FPS     float64       `json:"fps"`
	Size    int64         `json:"size"`    // Current output size in bytes
	Time    time.Duration `json:"time"`    // Current position in video
	Bitrate float64       `json:"bitrate"` // Current bitrate in kbits/s
	Speed   float64       `json:"speed"`   // Encoding speed (1.0 = realtime)
	Percent float64       `json:"percent"` // Progress percentage (0-100)
	ETA     time.Duration `json:"eta"`     // Estimated time remaining
}

// TranscodeResult contains the result of a transcode operation
type TranscodeResult struct {
	InputPath  string        `json:"input_path"`
	OutputPath string        `json:"output_path"`
	InputSize  int64         `json:"input_size"`
	OutputSize int64         `json:"output_size"`
	SpaceSaved int64         `json:"space_saved"`
	Duration   time.Duration `json:"duration"` // How long the transcode took
}

// TranscodeError contains detailed error information from a failed transcode
type TranscodeError struct {
	Message  string   // The error message
	Stderr   string   // Bounded stderr output (last ~64KB)
	ExitCode int      // FFmpeg exit code
	Args     []string // FFmpeg command arguments
}

func (e *TranscodeError) Error() string {
	return e.Message
}

func parseFFmpegOutTime(value string) (time.Duration, error) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0, fmt.Errorf("invalid out_time format: %s", value)
	}

	hours, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}

	minutes, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, err
	}

	secondsPart := parts[2]
	seconds, nanos := int64(0), int64(0)
	if strings.Contains(secondsPart, ".") {
		secParts := strings.SplitN(secondsPart, ".", 2)
		seconds, err = strconv.ParseInt(secParts[0], 10, 64)
		if err != nil {
			return 0, err
		}

		fraction := secParts[1]
		if len(fraction) > 9 {
			fraction = fraction[:9]
		}
		for len(fraction) < 9 {
			fraction += "0"
		}
		nanos, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, err
		}
	} else {
		seconds, err = strconv.ParseInt(secondsPart, 10, 64)
		if err != nil {
			return 0, err
		}
	}

	return time.Duration(hours)*time.Hour +
		time.Duration(minutes)*time.Minute +
		time.Duration(seconds)*time.Second +
		time.Duration(nanos), nil
}

func parseFFmpegStatsLine(line string) (time.Duration, float64, bool) {
	timeIdx := strings.Index(line, "time=")
	if timeIdx == -1 {
		return 0, 0, false
	}

	rest := line[timeIdx+len("time="):]
	timeField := rest
	if end := strings.IndexByte(rest, ' '); end != -1 {
		timeField = rest[:end]
	}
	if timeField == "" || timeField == "N/A" {
		return 0, 0, false
	}

	parsedTime, err := parseFFmpegOutTime(timeField)
	if err != nil {
		return 0, 0, false
	}

	speed := 0.0
	if speedIdx := strings.Index(line, "speed="); speedIdx != -1 {
		speedPart := line[speedIdx+len("speed="):]
		if end := strings.IndexByte(speedPart, ' '); end != -1 {
			speedPart = speedPart[:end]
		}
		speedPart = strings.TrimSuffix(speedPart, "x")
		if speedPart != "N/A" && speedPart != "" {
			if parsedSpeed, err := strconv.ParseFloat(speedPart, 64); err == nil {
				speed = parsedSpeed
			}
		}
	}

	return parsedTime, speed, true
}

func scanCRLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	for i, b := range data {
		if b == '\n' || b == '\r' {
			return i + 1, data[:i], nil
		}
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// IsVAAPIFormatError checks if the error is specifically a VAAPI pixel format
// compatibility issue (exit code 218 or format mismatch errors).
func (e *TranscodeError) IsVAAPIFormatError() bool {
	stderr := strings.ToLower(e.Stderr)

	// Exit code 218 often indicates VAAPI format issues
	if e.ExitCode == 218 {
		return true
	}

	// Known VAAPI format-related error patterns
	formatPatterns := []string{
		"impossible to convert between the formats",
		"auto_scale",
		"format not supported",
		"vaapi surface format",
		"hwupload",
	}

	for _, pattern := range formatPatterns {
		if strings.Contains(stderr, pattern) {
			return true
		}
	}

	return false
}

// DiagnoseVAAPIError provides detailed diagnostic information for VAAPI failures.
// Returns a human-readable diagnosis and suggested fixes.
func (e *TranscodeError) DiagnoseVAAPIError() (diagnosis string, suggestions []string) {
	stderr := strings.ToLower(e.Stderr)

	// Exit code 218 - usually format mismatch
	if e.ExitCode == 218 {
		diagnosis = "VAAPI encoding failed mid-stream (exit 218) - likely pixel format mismatch"
		suggestions = append(suggestions, "10-bit content may require p010 format instead of nv12")
		suggestions = append(suggestions, "Check if source is HDR/10-bit content")
		return
	}

	// Filter graph errors
	if strings.Contains(stderr, "impossible to convert between the formats") {
		diagnosis = "VAAPI filter graph format incompatibility"
		suggestions = append(suggestions, "Explicit scale_vaapi filter with format= is required")
		suggestions = append(suggestions, "Frames must stay in VAAPI memory throughout the pipeline")
		return
	}

	// Device access errors
	if strings.Contains(stderr, "cannot open drm render node") ||
		strings.Contains(stderr, "permission denied") {
		diagnosis = "Cannot access VAAPI device"
		suggestions = append(suggestions, "Ensure /dev/dri is passed to container: --device=/dev/dri")
		suggestions = append(suggestions, "Add container user to 'render' group")
		return
	}

	// Driver initialization errors
	if strings.Contains(stderr, "vainitialize failed") ||
		strings.Contains(stderr, "failed to initialise vaapi") {
		diagnosis = "VAAPI driver initialization failed"
		suggestions = append(suggestions, "Run vainfo to check that a VAAPI driver loads for this GPU")
		suggestions = append(suggestions, "For Intel Arc, ensure LIBVA_DRIVER_NAME is unset or set to iHD")
		return
	}

	diagnosis = "Unknown VAAPI error"
	suggestions = append(suggestions, "Check ffmpeg stderr for details")
	return
}

// IsHardwareEncoderFailure checks if the error indicates a hardware encoder failure
// that might succeed with a software encoder retry. Only returns true for errors
// that are specifically related to hardware encoding initialization or execution,
// not for general errors like corrupt input or missing files.
func (e *TranscodeError) IsHardwareEncoderFailure() bool {
	stderr := strings.ToLower(e.Stderr)

	// Strong patterns: definitively indicate HW encoder failure (match immediately)
	strongPatterns := []string{
		// NVENC specific failures
		"openencodesessionex failed",
		"cannot load nvcuda",
		"cannot load cuda",
		"failed to open nvenc",
		"no capable devices found",
		// VAAPI specific failures
		"failed to initialise vaapi",
		"vainitialize failed",
		"cannot open drm render node",
		// QSV specific failures
		"mfxsession could not be created",
		"error initializing qsv",
		// VideoToolbox specific failures
		"vt compression session",
		"videotoolbox encode failed",
		"error in vt_encode",
		// Generic HW encoder failures
		"encoder initialization failed",
		"hardware encoder init failed",
		"device setup failed",
		"no encode device",
	}

	for _, pattern := range strongPatterns {
		if strings.Contains(stderr, pattern) {
			return true
		}
	}

	// Weak patterns: vendor/technology keywords that only indicate HW failure
	// when combined with failure indicators
	weakPatterns := []string{
		"nvenc", "cuda", "nvidia",
		"vaapi", "va-api",
		"qsv", "quick sync",
		"videotoolbox",
		"hwaccel", "hw accel",
		"hardware encoder", "hardware acceleration",
	}

	failureIndicators := []string{
		"failed", "error", "cannot", "unable", "no device", "not found",
		"could not", "initialization", "unavailable",
	}

	// Check if any weak pattern appears alongside a failure indicator
	for _, weak := range weakPatterns {
		if strings.Contains(stderr, weak) {
			for _, fail := range failureIndicators {
				if strings.Contains(stderr, fail) {
					return true
				}
			}
		}
	}

	return false
}

// maxStderrSize is the maximum amount of stderr to capture (64KB)
const maxStderrSize = 64 * 1024

// boundedBuffer is a ring buffer that keeps only the last N bytes
type boundedBuffer struct {
	buf   []byte
	size  int
	start int
}

func newBoundedBuffer(size int) *boundedBuffer {
	return &boundedBuffer{
		buf:  make([]byte, size),
		size: 0,
	}
}

func (b *boundedBuffer) Write(p []byte) (n int, err error) {
	n = len(p)
	if n >= len(b.buf) {
		// If input is larger than buffer, just keep the end
		copy(b.buf, p[n-len(b.buf):])
		b.size = len(b.buf)
		b.start = 0
	} else if b.size < len(b.buf) {
		// Buffer not yet full
		space := len(b.buf) - b.size
		if n <= space {
			copy(b.buf[b.size:], p)
			b.size += n
		} else {
			// Fill remaining space, then wrap
			copy(b.buf[b.size:], p[:space])
			copy(b.buf, p[space:])
			b.size = len(b.buf)
			b.start = n - space
		}
	} else {
		// Buffer is full, overwrite from start
		end := b.start + n
		if end <= len(b.buf) {
			copy(b.buf[b.start:], p)
		} else {
			firstPart := len(b.buf) - b.start
			copy(b.buf[b.start:], p[:firstPart])
			copy(b.buf, p[firstPart:])
		}
		b.start = end % len(b.buf)
	}
	return n, nil
}

func (b *boundedBuffer) String() string {
	if b.size < len(b.buf) {
		return string(b.buf[:b.size])
	}
	// Reorder circular buffer
	result := make([]byte, len(b.buf))
	copy(result, b.buf[b.start:])
	copy(result[len(b.buf)-b.start:], b.buf[:b.start])
	return string(result)
}

// TranscodeExtras are optional settings for a transcode.
type TranscodeExtras struct {
	ExcludeStreams []int     // input stream indexes to leave out
	Log            io.Writer // also receives ffmpeg's messages
	Start          time.Duration // skip this much of the input
	Length         time.Duration // encode only this much
}

// Transcoder wraps ffmpeg transcoding functionality
type Transcoder struct {
	ffmpegPath string

	// Process control for pause/resume
	mu      sync.Mutex
	process *os.Process
	paused  bool
}

// NewTranscoder creates a new Transcoder with the given ffmpeg path
func NewTranscoder(ffmpegPath string) *Transcoder {
	return &Transcoder{ffmpegPath: ffmpegPath}
}

// Pause sends SIGSTOP to the ffmpeg process to pause transcoding.
// Returns true if the process was paused, false if there's no process running.
func (t *Transcoder) Pause() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.process == nil || t.paused {
		return false
	}

	if err := t.process.Signal(syscall.SIGSTOP); err != nil {
		log.Printf("[transcode] Failed to pause process: %v", err)
		return false
	}

	t.paused = true
	log.Printf("[transcode] Process paused (PID %d)", t.process.Pid)
	return true
}

// Resume sends SIGCONT to the ffmpeg process to resume transcoding.
// Returns true if the process was resumed, false if there's no process paused.
func (t *Transcoder) Resume() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.process == nil || !t.paused {
		return false
	}

	if err := t.process.Signal(syscall.SIGCONT); err != nil {
		log.Printf("[transcode] Failed to resume process: %v", err)
		return false
	}

	t.paused = false
	log.Printf("[transcode] Process resumed (PID %d)", t.process.Pid)
	return true
}

// IsPaused returns true if the transcoder is currently paused
func (t *Transcoder) IsPaused() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.paused
}

// Transcode transcodes a video file using the given preset
// It sends progress updates to the progress channel and returns the result
// sourceBitrate is the source video bitrate in bits/second (for dynamic bitrate calculation)
// bitDepth is the source video bit depth (8, 10, 12) - used for VAAPI format selection
func (t *Transcoder) Transcode(
	ctx context.Context,
	inputPath string,
	outputPath string,
	preset *Preset,
	duration time.Duration,
	sourceBitrate int64,
	subtitleCodecs []string,
	subtitleHandling string,
	bitDepth int,
	pixFmt string,
	videoCodec string,
	qualityHEVC int,
	qualityAV1 int,
	progressCh chan<- Progress,
	extras ...TranscodeExtras,
) (*TranscodeResult, error) {
	var extra TranscodeExtras
	if len(extras) > 0 {
		extra = extras[0]
	}

	startTime := time.Now()

	// Get input file size
	inputInfo, err := os.Stat(inputPath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat input file: %w", err)
	}
	inputSize := inputInfo.Size()

	inputArgs, outputArgs := BuildPresetArgs(preset, sourceBitrate, subtitleCodecs, subtitleHandling, bitDepth, pixFmt, videoCodec, qualityHEVC, qualityAV1)

	// Build ffmpeg command
	// Structure: ffmpeg [inputArgs] -f format -i input [outputArgs] output
	args := []string{}
	args = append(args, inputArgs...)

	// Force format detection for container files to prevent misdetection
	// FFmpeg sometimes misdetects MKV files as EAC3 audio when probing fails
	ext := strings.ToLower(filepath.Ext(inputPath))
	switch ext {
	case ".mkv", ".mka", ".mks":
		args = append(args, "-f", "matroska")
	case ".mp4", ".m4v", ".m4a":
		args = append(args, "-f", "mp4")
	case ".avi":
		args = append(args, "-f", "avi")
	case ".mov":
		args = append(args, "-f", "mov")
	case ".ts", ".m2ts", ".mts":
		args = append(args, "-f", "mpegts")
	}

	if extra.Start > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", extra.Start.Seconds()))
	}

	args = append(args,
		"-i", inputPath,
		"-y",                  // Overwrite output without asking
		"-progress", "pipe:1", // Output progress to stdout
	)
	args = append(args, outputArgs...)
	// Negative maps go after the "map everything" ones they subtract from.
	for _, index := range extra.ExcludeStreams {
		args = append(args, "-map", fmt.Sprintf("-0:%d", index))
	}
	if extra.Length > 0 {
		args = append(args, "-t", fmt.Sprintf("%.3f", extra.Length.Seconds()))
	}
	args = append(args, outputPath)

	// Log the ffmpeg command for debugging
	log.Printf("[transcode] Running: ffmpeg %s", strings.Join(args, " "))
	if extra.Log != nil {
		fmt.Fprintf(extra.Log, "ffmpeg %s\n", strings.Join(args, " "))
	}

	cmd := exec.CommandContext(ctx, t.ffmpegPath, args...)

	// Capture stdout for progress
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	// Capture stderr for error diagnostics (bounded to prevent memory issues)
	stderrBuf := newBoundedBuffer(maxStderrSize)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	// Start the command
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start ffmpeg: %w", err)
	}

	// Store process reference for pause/resume
	t.mu.Lock()
	t.process = cmd.Process
	t.paused = false
	t.mu.Unlock()

	// Ensure we clear the process reference when done
	defer func() {
		t.mu.Lock()
		t.process = nil
		t.paused = false
		t.mu.Unlock()
	}()

	// Parse progress from stdout
	go func() {
		defer close(progressCh)
		scanner := bufio.NewScanner(stdout)
		var currentProgress Progress
		progressUpdateCount := 0
		sawOutTimeUS := false

		for scanner.Scan() {
			line := scanner.Text()
			// Progress output format: key=value
			if idx := strings.Index(line, "="); idx > 0 {
				key := line[:idx]
				value := line[idx+1:]

				switch key {
				case "frame":
					currentProgress.Frame, _ = strconv.ParseInt(value, 10, 64)
				case "fps":
					currentProgress.FPS, _ = strconv.ParseFloat(value, 64)
				case "total_size":
					currentProgress.Size, _ = strconv.ParseInt(value, 10, 64)
				case "out_time_us":
					// Use out_time_us when available - it's the most precise.
					// Some ffmpeg builds only emit out_time_ms/out_time, so handle those too.
					us, _ := strconv.ParseInt(value, 10, 64)
					currentProgress.Time = time.Duration(us) * time.Microsecond
					sawOutTimeUS = true
				case "out_time_ms":
					if !sawOutTimeUS {
						ms, _ := strconv.ParseInt(value, 10, 64)
						currentProgress.Time = time.Duration(ms) * time.Millisecond
					}
				case "out_time":
					if !sawOutTimeUS && value != "N/A" {
						if parsed, err := parseFFmpegOutTime(value); err == nil {
							currentProgress.Time = parsed
						}
					}
				case "bitrate":
					// Format: "1234.5kbits/s" or "N/A"
					if value != "N/A" {
						value = strings.TrimSuffix(value, "kbits/s")
						currentProgress.Bitrate, _ = strconv.ParseFloat(value, 64)
					}
				case "speed":
					// Format: "1.5x" or "N/A"
					if value != "N/A" {
						value = strings.TrimSuffix(value, "x")
						currentProgress.Speed, _ = strconv.ParseFloat(value, 64)
					}
				case "progress":
					// "continue" or "end"
					if value == "continue" || value == "end" {
						progressUpdateCount++
						// Calculate percent and ETA
						if duration > 0 {
							currentProgress.Percent = float64(currentProgress.Time) / float64(duration) * 100
							if currentProgress.Percent > 100 {
								currentProgress.Percent = 100
							}

							// Calculate ETA based on speed
							if currentProgress.Speed > 0 {
								remaining := duration - currentProgress.Time
								currentProgress.ETA = time.Duration(float64(remaining) / currentProgress.Speed)
							}
						} else {
							// Log when duration is 0 - this would cause 0% progress
							if progressUpdateCount == 1 {
								log.Printf("[transcode] Warning: duration is 0, progress will always be 0%%")
							}
						}

						// Send progress update (non-blocking)
						select {
						case progressCh <- currentProgress:
						default:
							// Channel full, skip this update
						}
						sawOutTimeUS = false
					}
				}
			}
		}
		if err := scanner.Err(); err != nil {
			log.Printf("[transcode] Scanner error: %v", err)
		}
	}()

	// Parse stderr stats output as a fallback (some ffmpeg builds don't emit -progress)
	go func() {
		scanner := bufio.NewScanner(stderr)
		scanner.Split(scanCRLF)
		var lastStatsTime time.Duration
		statsLine := false // the job log's current line is a progress line

		for scanner.Scan() {
			line := scanner.Text()
			if line != "" {
				_, _ = stderrBuf.Write(append([]byte(line), '\n'))
			}
			if extra.Log != nil && line != "" {
				// Progress lines overwrite each other instead of piling up.
				if _, _, isStats := parseFFmpegStatsLine(line); isStats {
					fmt.Fprintf(extra.Log, "\r%s", line)
					statsLine = true
				} else {
					if statsLine {
						fmt.Fprintln(extra.Log)
						statsLine = false
					}
					fmt.Fprintln(extra.Log, line)
				}
			}

			statsTime, statsSpeed, ok := parseFFmpegStatsLine(line)
			if !ok || statsTime == lastStatsTime {
				continue
			}

			progress := Progress{
				Time:  statsTime,
				Speed: statsSpeed,
			}

			if duration > 0 {
				progress.Percent = float64(progress.Time) / float64(duration) * 100
				if progress.Percent > 100 {
					progress.Percent = 100
				}
				if progress.Speed > 0 {
					remaining := duration - progress.Time
					progress.ETA = time.Duration(float64(remaining) / progress.Speed)
				}
			}

			lastStatsTime = statsTime

			select {
			case progressCh <- progress:
			default:
			}
		}

		if err := scanner.Err(); err != nil {
			log.Printf("[transcode] Stderr scanner error: %v", err)
		}
	}()

	// Wait for ffmpeg to complete
	if err := cmd.Wait(); err != nil {
		// Clean up partial output file
		os.Remove(outputPath)

		// Extract exit code if available
		exitCode := 1
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		}

		// Return detailed error for diagnostics
		return nil, &TranscodeError{
			Message:  fmt.Sprintf("ffmpeg failed: %v", err),
			Stderr:   stderrBuf.String(),
			ExitCode: exitCode,
			Args:     args,
		}
	}

	// Get output file size
	outputInfo, err := os.Stat(outputPath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat output file: %w", err)
	}
	outputSize := outputInfo.Size()

	return &TranscodeResult{
		InputPath:  inputPath,
		OutputPath: outputPath,
		InputSize:  inputSize,
		OutputSize: outputSize,
		SpaceSaved: inputSize - outputSize,
		Duration:   time.Since(startTime),
	}, nil
}

// BuildTempPath generates a temporary output path for transcoding
func BuildTempPath(inputPath, tempDir string) string {
	base := filepath.Base(inputPath)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	tempName := fmt.Sprintf("%s.shrinkray.tmp.mkv", name)
	return filepath.Join(tempDir, tempName)
}

// copyFile copies a file from src to dst.
// Works across filesystems unlike os.Rename.
func copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	dstFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return err
	}
	// Make sure the data is on disk before the caller deletes anything.
	if err := dstFile.Sync(); err != nil {
		return err
	}

	return dstFile.Close()
}

// moveFile renames src to dst, copying instead when they are on different filesystems.
func moveFile(src, dst string) error {
	if os.Rename(src, dst) == nil {
		return nil
	}
	return copyFile(src, dst)
}

// FinalizeTranscode handles the original file based on the configured behavior
// If replace=true, the output takes the original's place and the original is deleted
// If replace=false (keep), the original is renamed to .old
// The output is first staged next to its destination, so a failed copy leaves
// the original untouched. It never overwrites another file.
// Preserves the original file's modification time on the output.
func FinalizeTranscode(inputPath, tempPath string, replace bool) (finalPath string, err error) {
	dir := filepath.Dir(inputPath)
	base := filepath.Base(inputPath)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	finalPath = filepath.Join(dir, name+".mkv")

	// Get original file's modification time before we do anything
	inputInfo, err := os.Stat(inputPath)
	if err != nil {
		return "", fmt.Errorf("failed to stat input file: %w", err)
	}
	originalModTime := inputInfo.ModTime()

	// inPlace means the original itself is at the destination (mkv in, mkv out).
	// On case-insensitive filesystems video.MKV and video.mkv are one file.
	inPlace := finalPath == inputPath
	if !inPlace {
		if info, err := os.Stat(finalPath); err == nil {
			if !strings.EqualFold(finalPath, inputPath) || !os.SameFile(inputInfo, info) {
				return "", fmt.Errorf("%s already exists, not overwriting it", finalPath)
			}
			inPlace = true
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("failed to check destination: %w", err)
		}
	}

	oldPath := inputPath + ".old"
	if !replace {
		if _, err := os.Lstat(oldPath); !os.IsNotExist(err) {
			return "", fmt.Errorf("%s already exists, not overwriting it", oldPath)
		}
	}

	staged := finalPath + ".partial"
	if err := moveFile(tempPath, staged); err != nil {
		_ = os.Remove(staged)
		return "", fmt.Errorf("failed to copy temp to final location: %w", err)
	}
	// Gone already once renamed into place; this cleans up after an error.
	defer os.Remove(staged)

	_ = os.Chtimes(staged, originalModTime, originalModTime)

	if !replace {
		if err := os.Rename(inputPath, oldPath); err != nil {
			return "", fmt.Errorf("failed to rename original to .old: %w", err)
		}
	}

	if err := os.Rename(staged, finalPath); err != nil {
		if !replace {
			_ = os.Rename(oldPath, inputPath)
		}
		return "", fmt.Errorf("failed to move output into place: %w", err)
	}

	if replace && !inPlace {
		if err := os.Remove(inputPath); err != nil {
			_ = os.Remove(finalPath)
			return "", fmt.Errorf("failed to remove original file: %w", err)
		}
	}

	os.Remove(tempPath)
	return finalPath, nil
}
