package ffmpeg

import "strings"

// Track filter modes. Anything else leaves every track in place.
const (
	FilterKeep   = "keep"   // keep only the listed languages
	FilterRemove = "remove" // drop the listed languages
)

// TrackFilter selects audio or subtitle tracks by language.
type TrackFilter struct {
	Mode      string
	Languages string // comma separated, e.g. "spa, eng"
}

// TrackOptions is the pair of filters applied to a transcode.
type TrackOptions struct {
	Audio     TrackFilter
	Subtitles TrackFilter
}

// Active reports whether any filter would look at the tracks.
func (o TrackOptions) Active() bool {
	return o.Audio.active() || o.Subtitles.active()
}

func (f TrackFilter) active() bool {
	return (f.Mode == FilterKeep || f.Mode == FilterRemove) && len(f.set()) > 0
}

// languageAliases maps two letter and alternative codes to the ISO 639-2 code
// that Matroska files usually carry.
var languageAliases = map[string]string{
	"es": "spa", "en": "eng", "fr": "fre", "fra": "fre", "de": "ger", "deu": "ger",
	"it": "ita", "pt": "por", "ja": "jpn", "zh": "chi", "zho": "chi", "ko": "kor",
	"ru": "rus", "ca": "cat", "eu": "baq", "eus": "baq", "gl": "glg", "nl": "dut",
	"nld": "dut", "sv": "swe", "no": "nor", "da": "dan", "fi": "fin", "pl": "pol",
	"el": "gre", "ell": "gre", "cs": "cze", "ces": "cze", "ro": "rum", "ron": "rum",
	"ar": "ara", "hi": "hin", "tr": "tur", "he": "heb", "hu": "hun",
}

func normalizeLanguage(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		return "und"
	}
	if alias, ok := languageAliases[code]; ok {
		return alias
	}
	return code
}

func (f TrackFilter) set() map[string]bool {
	set := make(map[string]bool)
	for _, code := range strings.Split(f.Languages, ",") {
		if strings.TrimSpace(code) != "" {
			set[normalizeLanguage(code)] = true
		}
	}
	return set
}

// drops reports whether a track in this language is filtered out. Tracks with
// no known language are only dropped when "und" is explicitly removed.
func (f TrackFilter) drops(language string) bool {
	if !f.active() {
		return false
	}
	language = normalizeLanguage(language)
	listed := f.set()[language]
	if f.Mode == FilterRemove {
		return listed
	}
	return !listed && language != "und"
}

// ExcludedStreams returns the input stream indexes to leave out. A filter that
// would leave a file with no audio is ignored for audio.
func ExcludedStreams(streams []ProbeStream, options TrackOptions) []int {
	var audio, subtitles []int
	audioTotal := 0
	for _, s := range streams {
		switch s.Type {
		case "audio":
			audioTotal++
			if options.Audio.drops(s.Language) {
				audio = append(audio, s.Index)
			}
		case "subtitle":
			if options.Subtitles.drops(s.Language) {
				subtitles = append(subtitles, s.Index)
			}
		}
	}
	if len(audio) == audioTotal {
		audio = nil
	}
	return append(audio, subtitles...)
}
