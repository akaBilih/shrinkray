// Package estimate guesses how large a file would be after transcoding. It is a
// rule of thumb for ordering a library, not a promise: grain and picture
// content change the result a lot.
package estimate

import (
	"fmt"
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

	// An efficient source must exceed the target by this much to be redone.
	worthwhileMargin = 1.5
)

func audioRate(codec string) float64 {
	codec = strings.ToLower(codec)
	if codec == "truehd" || codec == "dts" || codec == "flac" || strings.HasPrefix(codec, "pcm") {
		return losslessAudio
	}
	return lossyAudio
}

// videoRate is what the source's video stream uses, in bits per second.
func videoRate(probe *ffmpeg.ProbeResult) (video, audio float64) {
	total := float64(probe.Size) * 8 / probe.Duration.Seconds()
	for _, s := range probe.Streams {
		if s.Type == "audio" {
			audio += audioRate(s.Codec)
		}
	}
	return max(total-audio, total*0.5), audio
}

// targetVideoRate is what the preset typically produces for this picture.
func targetVideoRate(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset) float64 {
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
	return pixels * fps * bpp
}

// Worthwhile reports whether re-encoding a picture that needs no scaling can be
// expected to save space. Older codecs always can; HEVC and AV1 only when their
// bitrate is well above what the preset would use.
func Worthwhile(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset) bool {
	if !probe.IsHEVC && !probe.IsAV1 {
		return true
	}
	if probe.Width <= 0 || probe.Height <= 0 || probe.Duration <= 0 || probe.Size <= 0 {
		return false
	}
	video, _ := videoRate(probe)
	return video > targetVideoRate(probe, preset)*worthwhileMargin
}

// Work measures how much there is to encode, in millions of pixels of video.
// Encoding time is roughly proportional to it for one preset and machine.
func Work(probe *ffmpeg.ProbeResult) float64 {
	fps := probe.FrameRate
	if fps <= 0 {
		fps = 24
	}
	return probe.Duration.Seconds() * fps * float64(probe.Width) * float64(probe.Height) / 1e6
}

// SourceClass groups files that tend to encode at a similar speed: the codec
// and bit depth decide whether the GPU can decode them.
func SourceClass(probe *ffmpeg.ProbeResult) string {
	size := "hd"
	if probe.Width*probe.Height >= largePicture {
		size = "4k"
	}
	return fmt.Sprintf("%s-%d-%s", probe.VideoCodec, probe.BitDepth, size)
}

// Output returns the expected size in bytes of the transcoded file, or 0 when
// there is not enough information. excluded lists stream indexes left out.
func Output(probe *ffmpeg.ProbeResult, preset *ffmpeg.Preset, excluded []int) int64 {
	seconds := probe.Duration.Seconds()
	if probe.Width <= 0 || probe.Height <= 0 || seconds <= 0 || probe.Size <= 0 {
		return 0
	}
	videoIn, audioIn := videoRate(probe)
	audioOut := audioIn
	for _, s := range probe.Streams {
		if s.Type == "audio" && slices.Contains(excluded, s.Index) {
			audioOut -= audioRate(s.Codec)
		}
	}
	target := targetVideoRate(probe, preset)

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
	videoOut := min(target, videoIn*share)

	return int64((videoOut + audioOut) * seconds / 8)
}
