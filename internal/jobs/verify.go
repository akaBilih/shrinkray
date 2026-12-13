package jobs

import (
	"errors"
	"fmt"
	"time"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

// checkOutput decides whether a transcoded file is good enough to replace the
// original: it must have video and, when the source length is known, match it.
func checkOutput(probe *ffmpeg.ProbeResult, want time.Duration, wantAudio bool) error {
	if probe.VideoCodec == "" {
		return errors.New("output has no video stream")
	}
	if wantAudio && probe.AudioCodec == "" {
		return errors.New("output has no audio stream")
	}
	if want <= 0 {
		return nil
	}
	// Containers round differently, so allow 1% with a floor of 2 seconds.
	tolerance := want / 100
	if tolerance < 2*time.Second {
		tolerance = 2 * time.Second
	}
	if diff := probe.Duration - want; diff > tolerance || diff < -tolerance {
		return fmt.Errorf("output lasts %s, original %s", probe.Duration.Round(time.Second), want.Round(time.Second))
	}
	return nil
}
