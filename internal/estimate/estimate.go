// Package estimate guesses how large a file would be after transcoding. It is a
// rule of thumb for ordering a library, not a promise: grain and picture
// content change the result a lot.
package estimate

import (
	"slices"
	"strings"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

// Typical video bits per pixel per frame at the default quality.
const (
	hevcBPP, hevcLargeBPP = 0.075, 0.060
	av1BPP, av1LargeBPP   = 0.050, 0.040
	largePicture          = 4_000_000 // pixels
	hardwarePenalty       = 1.35      // GPU encoders need more bits

	lossyAudio    = 450_000   // bits per second per track
	losslessAudio = 3_000_000 // TrueHD, DTS, FLAC, PCM
)

func audioRate(codec string) float64 {
	codec = strings.ToLower(codec)
	if codec == "truehd" || codec == "dts" || codec == "flac" || strings.HasPrefix(codec, "pcm") {
		return losslessAudio
	}
	return lossyAudio
}

// Output returns the expected size in bytes of the transcoded file, or 0 when
// there is not enough information. excluded lists stream indexes left out.
func Output(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset, excluded []int) int64 {
	seconds := probe.Duration.Seconds()
	if probe.Width <= 0 || probe.Height <= 0 || seconds <= 0 || probe.Size <= 0 {
		return 0
	}
	total := float64(probe.Size) * 8 / seconds

	var audioIn, audioOut float64
	for _, s := range probe.Streams {
		if s.Type != "audio" {
			continue
		}
		rate := audioRate(s.Codec)
		audioIn += rate
		if !slices.Contains(excluded, s.Index) {
			audioOut += rate
		}
	}
	videoIn := max(total-audioIn, total*0.5)

	pixels := float64(probe.Width) * float64(probe.Height)
	if preset.MaxHeight > 0 {
		scale := min(float64(ffmpeg.MaxWidth(preset.MaxHeight))/float64(probe.Width),
			float64(preset.MaxHeight)/float64(probe.Height))
		if scale < 1 {
			pixels *= scale * scale
		}
	}
	bpp := hevcBPP
	if pixels >= largePicture {
		bpp = hevcLargeBPP
	}
	if preset.Codec == ffmpeg.CodecAV1 {
		bpp = av1BPP
		if pixels >= largePicture {
			bpp = av1LargeBPP
		}
	}
	if preset.Encoder != ffmpeg.HWAccelNone {
		bpp *= hardwarePenalty
	}
	fps := probe.FrameRate
	if fps <= 0 {
		fps = 24
	}

	// An encoder rarely does better than this share of the source's video.
	share := 0.65
	switch {
	case probe.IsAV1:
		share = 1
	case probe.IsHEVC:
		share = 0.85
	case preset.Codec == ffmpeg.CodecAV1:
		share = 0.5
	}
	videoOut := min(pixels*fps*bpp, videoIn*share)

	return int64((videoOut + audioOut) * seconds / 8)
}
