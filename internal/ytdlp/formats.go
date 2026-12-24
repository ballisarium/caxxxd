package ytdlp

import (
	"math"
	"regexp"
	"strings"
)

// FormatKind says whether a stream carries picture, sound, or both.
type FormatKind string

const (
	FormatKindMuxed FormatKind = "muxed"
	FormatKindVideo FormatKind = "video"
	FormatKindAudio FormatKind = "audio"
)

// Format is a normalized downloadable stream.
type Format struct {
	ID        string
	Kind      FormatKind
	Extension string
	Width     int
	Height    int
	FPS       float64
	// DynamicRange is "SDR", or a kind of HDR such as "HDR10" or "DV".
	DynamicRange    string
	VideoCodec      string
	AudioCodec      string
	TotalBitrate    float64
	VideoBitrate    float64
	AudioBitrate    float64
	AudioSampleRate int
	AudioChannels   int
	// Language is the language of the sound, where a site says.
	Language       string
	FileSize       int64
	ApproxFileSize int64
	// Preview is a short excerpt the site gives instead of the whole item.
	Preview bool
	// WholeOnly means that no part of it can be asked for. Its pieces are listed in
	// a DASH manifest, and Homebrew's ffmpeg cannot read one.
	WholeOnly bool
	// Note is what a site says about the stream, such as "English original".
	Note string
}

// previewID matches how yt-dlp names the formats of a SoundCloud preview. It
// adds a number when two formats would have the same name.
var previewID = regexp.MustCompile(`_preview(-[0-9]+)?$`)

// Lines is how a picture is called, such as 1080 for 1080p: its shorter side, so
// that a video filmed upright goes by the same name as one filmed sideways.
func (f Format) Lines() int {
	if f.upright() {
		return f.Width
	}
	return f.Height
}

// upright is told by the ratio yt-dlp works out, which has two digits.
func (f Format) upright() bool {
	return f.Width > 0 && f.Height > 0 && math.Round(100*float64(f.Width)/float64(f.Height)) < 100
}

// soundFiles are the extensions of files that hold sound alone.
var soundFiles = map[string]bool{
	"mp3": true, "m4a": true, "m4b": true, "aac": true, "ogg": true, "oga": true, "opus": true, "flac": true,
	"wav": true, "aif": true, "aiff": true, "wma": true, "mka": true, "weba": true, "amr": true,
}

// EffectiveSize returns the best known size in bytes and whether it is only an
// estimate. A zero size means yt-dlp did not report one.
func (f Format) EffectiveSize() (int64, bool) {
	if f.FileSize > 0 {
		return f.FileSize, false
	}
	if f.ApproxFileSize > 0 {
		return f.ApproxFileSize, true
	}
	return 0, false
}

// NormalizeFormats classifies raw formats and drops entries that carry no
// media at all, such as YouTube's storyboard images.
func NormalizeFormats(raw []RawFormat) []Format {
	result := make([]Format, 0, len(raw))
	for _, item := range raw {
		// yt-dlp writes "none" when a stream is absent and leaves the field
		// out when it does not know. Absent rules a stream out, which leaves the
		// other one; unknown only means the answer has to come from the numbers
		// next to it.
		videoAbsent := item.VideoCodec == "none"
		audioAbsent := item.AudioCodec == "none"
		if videoAbsent && audioAbsent {
			continue
		}

		hasVideo := !videoAbsent &&
			(audioAbsent || codecNamed(item.VideoCodec) || item.Height > 0 || item.Width > 0 || item.VideoBitrate > 0)
		hasAudio := !audioAbsent &&
			(videoAbsent || codecNamed(item.AudioCodec) || item.AudioBitrate > 0 || item.AudioSampleRate > 0)

		// A file made for sound has no picture, even where a site names no codec.
		if !hasVideo && !hasAudio && soundFiles[strings.ToLower(item.Extension)] {
			hasAudio = true
		}

		// Nothing said either way — a direct file link, say — stays a combined
		// stream, because that is the only claim that cannot be wrong twice.
		kind := FormatKindMuxed
		switch {
		case hasVideo && !hasAudio:
			kind = FormatKindVideo
		case hasAudio && !hasVideo:
			kind = FormatKindAudio
		}

		result = append(result, Format{
			ID:              sanitize(item.ID),
			Kind:            kind,
			Extension:       sanitize(item.Extension),
			Width:           whole(item.Width),
			Height:          whole(item.Height),
			FPS:             item.FPS,
			DynamicRange:    sanitize(item.DynamicRange),
			VideoCodec:      sanitize(item.VideoCodec),
			AudioCodec:      sanitize(item.AudioCodec),
			TotalBitrate:    item.TotalBitrate,
			VideoBitrate:    item.VideoBitrate,
			AudioBitrate:    item.AudioBitrate,
			AudioSampleRate: whole(item.AudioSampleRate),
			AudioChannels:   whole(item.AudioChannels),
			Language:        sanitize(item.Language),
			FileSize:        int64(max(0, item.FileSize)),
			ApproxFileSize:  int64(max(0, item.ApproxFileSize)),
			Preview:         previewID.MatchString(item.ID),
			WholeOnly:       strings.HasPrefix(item.Protocol, "http_dash_segments"),
			Note:            sanitize(item.Note),
		})
	}

	return result
}

// LanguageName is the language of the sound in words.
func (f Format) LanguageName() string { return languageName(f.Language) }

// whole is a number of things, of which there cannot be a part or less than none.
func whole(number float64) int { return int(max(0, number)) }

// codecNamed reports whether a codec field actually names a codec.
func codecNamed(codec string) bool {
	return codec != "" && codec != "none"
}

// FormatsByKind keeps the formats matching any of the requested kinds, in the
// order yt-dlp reported them.
func FormatsByKind(formats []Format, kinds ...FormatKind) []Format {
	wanted := make(map[FormatKind]bool, len(kinds))
	for _, kind := range kinds {
		wanted[kind] = true
	}

	result := make([]Format, 0, len(formats))
	for _, format := range formats {
		if wanted[format.Kind] {
			result = append(result, format)
		}
	}
	return result
}
