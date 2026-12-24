package ytdlp

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// condition narrows a choice of streams. It is kept in both forms, as yt-dlp
// spells it and as caxxxd checks it, so that what the user is told before a
// download is what the download then does.
type condition struct {
	filter string
	holds  func(Format) bool
}

// aac is every name AAC goes by. "mp4a" alone is not enough: what follows it
// tells AAC from the MP3 and others that are spelled the same way.
const aac = `aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$`

// Sites and yt-dlp spell a codec in more than one way, such as avc1 and h264.
var (
	isH264 = codec("vcodec", "~=", `^(avc|[hx]264)`)
	isAAC  = codec("acodec", "~=", `^(`+aac+`)`)

	// Sound that is already merged with the picture has to belong in the file
	// as much as the picture does.
	mergedAAC  = codec("acodec", "~=", `^(none|`+aac+`)`)
	mergedOpus = codec("acodec", "~=?", `^(none|opus|vorbis)`)

	// A combined stream is taken without the names of its codecs, but where a
	// site says there is no picture, the sound left over is not a video.
	hasPicture = codec("vcodec", "!~=?", `^none`)

	// MP4 holds every picture codec sites still serve except VP8.
	fitsMP4 = codec("vcodec", "!~=?", `^(none|vp0?8)`)

	// WebM goes by codec, not by the extension a stream is served with: AV1
	// comes in MP4 files and belongs in WebM all the same.
	webmPicture = codec("vcodec", "~=", `^(av0?1|vp0?[89])`)
	webmSound   = codec("acodec", "~=", `^(opus|vorbis)`)

	isOpus     = codec("acodec", "~=", `^[Oo]pus`)
	isMP3      = codec("acodec", "~=", `^(mp3|mp4a([.]6[9bB]|[.]40[.]34)$)`)
	isLossless = codec("acodec", "~=", `^(flac|alac|wav|pcm|aiff)`)

	isWebM = condition{"[ext=webm]", func(f Format) bool { return f.Extension == "webm" }}
)

// codec compares the name of a codec with a pattern. The operator is yt-dlp's:
// "~=" wants a match, "!~=" wants none, and a "?" at the end also takes a codec
// that is not named.
func codec(key, operator, pattern string) condition {
	expression := regexp.MustCompile(pattern)
	return condition{
		filter: "[" + key + operator + "'" + pattern + "']",
		holds: func(f Format) bool {
			name := f.VideoCodec
			if key == "acodec" {
				name = f.AudioCodec
			}
			if name == "" {
				return strings.HasSuffix(operator, "?")
			}
			return expression.MatchString(name) != strings.HasPrefix(operator, "!")
		},
	}
}

// IsAAC reports whether a codec a site names is AAC.
func IsAAC(name string) bool {
	return isAAC.holds(Format{AudioCodec: name})
}

// limit keeps a picture to a number of lines, counted on its shorter side: 1080
// lines are 1920x1080 and 1080x1920 alike. yt-dlp has no name for that side, so
// upright pictures are asked for first and in their own words.
type limit struct {
	filter string
	holds  func(Format) bool
}

func limits(lines int, orUnknown bool) []limit {
	number := strconv.Itoa(lines)
	switch {
	case lines <= 0:
		return []limit{{"", func(Format) bool { return true }}}
	case orUnknown:
		return []limit{{"[height<=?" + number + "]", func(f Format) bool { return f.Height <= lines }}}
	}
	return []limit{
		{"[aspect_ratio<1][width<=" + number + "]", func(f Format) bool { return f.upright() && f.Width <= lines }},
		{"[height<=" + number + "]", func(f Format) bool { return f.Height > 0 && f.Height <= lines }},
	}
}

// pick is the best stream of one kind that meets every condition. The kinds
// are yt-dlp's: "bv*" has a picture, "ba" is sound alone, "b" has both.
type pick struct {
	kind       string
	conditions []condition
	lines      int
	// orUnknown also takes a picture nobody says the size of.
	orUnknown bool
}

func (p pick) selector() string {
	text := p.kind
	for _, condition := range p.conditions {
		text += condition.filter
	}
	if p.lines <= 0 {
		return text
	}
	var alternatives []string
	for _, limit := range limits(p.lines, p.orUnknown) {
		alternatives = append(alternatives, text+limit.filter)
	}
	if len(alternatives) == 1 {
		return alternatives[0]
	}
	return "(" + strings.Join(alternatives, "/") + ")"
}

// from finds the stream among formats, which yt-dlp lists worst to best.
func (p pick) from(formats []Format) (Format, bool) {
	for _, limit := range limits(p.lines, p.orUnknown) {
		if format, ok := p.within(formats, limit); ok {
			return format, true
		}
	}
	return Format{}, false
}

// within is one of the alternatives. A codec yt-dlp does not know is not the same
// to it as one that is absent.
func (p pick) within(formats []Format, limit limit) (Format, bool) {
	var best, last Format
	found, fallback := false, false
	pictures, sounds := false, false

	for _, format := range formats {
		picture, sound := format.VideoCodec != "none", format.AudioCodec != "none"
		pictures, sounds = pictures || picture, sounds || sound

		fits := limit.holds(format)
		for _, condition := range p.conditions {
			fits = fits && condition.holds(format)
		}
		if !fits {
			continue
		}
		last, fallback = format, true
		switch p.kind {
		case "bv*":
			fits = picture
		case "ba":
			fits = sound && !picture
		default:
			fits = picture && sound
		}
		if fits {
			best, found = format, true
		}
	}

	// Where a site has only pictures or only sound, "b" settles for that.
	if !found && p.kind == "b" && !(pictures && sounds) {
		return last, fallback
	}
	return best, found
}

// presetPicks is how a preset chooses, as alternatives in order of preference.
// Each is either a picture with sound to go with it, or one combined stream.
//
// A stream without a size can be anything, also sound alone under another name. It
// is taken only where no other is small enough.
func presetPicks(container domain.VideoContainer, maxLines int, language string) [][]pick {
	picks := containerPicks(container, maxLines, false, language)
	if maxLines > 0 {
		picks = append(picks, containerPicks(container, maxLines, true, language)...)
	}
	return picks
}

func containerPicks(container domain.VideoContainer, maxLines int, orUnknown bool, language string) [][]pick {
	picture := func(conditions ...condition) pick { return pick{"bv*", conditions, maxLines, orUnknown} }
	combined := func(conditions ...condition) pick { return pick{"b", conditions, maxLines, orUnknown} }
	sound := func(conditions ...condition) pick { return pick{kind: "ba", conditions: conditions} }

	switch container {
	case domain.VideoContainerMP4:
		// The picture matters more than the sound here. Where the best one comes
		// with sound of its own, that sound stays, AAC or not.
		return [][]pick{
			{picture(fitsMP4), sound(isAAC, spoken(language))},
			{picture(fitsMP4), sound()},
			{combined(fitsMP4)},
		}
	case domain.VideoContainerMP4H264:
		// The codecs are what this choice is about, so a stream that comes
		// without their names, as many combined ones do, is not a guess to make.
		return [][]pick{
			{picture(isH264, mergedAAC), sound(isAAC, spoken(language))},
			{picture(isH264, mergedAAC), sound(isAAC)},
			{combined(isH264, mergedAAC)},
		}
	case domain.VideoContainerWebM:
		return [][]pick{
			{picture(webmPicture, mergedOpus), sound(webmSound, spoken(language))},
			{picture(webmPicture, mergedOpus), sound(webmSound)},
			{combined(webmPicture, mergedOpus)},
			{combined(isWebM, hasPicture)},
		}
	default:
		return [][]pick{{picture(), sound()}, {combined(hasPicture)}}
	}

}

// presetVideoSelector is a preset as yt-dlp's format selector.
//
// Nobody has seen what every item of a playlist offers. One with nothing small
// enough is saved in the smallest size there is, rather than not at all.
func presetVideoSelector(container domain.VideoContainer, maxLines int, language string, playlist bool) string {
	alternatives := presetPicks(container, maxLines, language)
	if playlist && maxLines > 0 {
		for _, picks := range presetPicks(container, 0, language) {
			picks[0].kind = "w" + strings.TrimPrefix(picks[0].kind, "b")
			alternatives = append(alternatives, picks)
		}
	}

	var selectors []string
	for _, picks := range alternatives {
		var parts []string
		for _, pick := range picks {
			parts = append(parts, pick.selector())
		}
		selectors = append(selectors, strings.Join(parts, "+"))
	}
	return strings.Join(slices.Compact(selectors), "/")
}

// PresetStreams reports which of formats a preset ends up with: one combined
// stream, or a picture and its sound. It is empty when nothing fits.
func PresetStreams(formats []Format, container domain.VideoContainer, maxLines int) []Format {
	for _, picks := range presetPicks(container, maxLines, BestLanguage(formats)) {
		var streams []Format
		for _, pick := range picks {
			if stream, ok := pick.from(formats); ok {
				streams = append(streams, stream)
			}
		}
		if len(streams) < len(picks) {
			continue
		}
		if len(streams) > 1 && streams[0].AudioCodec != "none" {
			// The picture brought its own sound, and yt-dlp keeps one of each.
			streams = streams[:1]
		}
		return streams
	}
	return nil
}

// PictureSizes lists the sizes the pictures come in, largest first, as the lines
// of the shorter side.
func PictureSizes(formats []Format) []int {
	var sizes []int
	for _, format := range formats {
		if lines := format.Lines(); lines > 0 {
			sizes = append(sizes, lines)
		}
	}
	slices.SortFunc(sizes, func(a, b int) int { return b - a })
	return slices.Compact(sizes)
}

// audioPicks is how the sound for a file is chosen. A stream that already has the
// codec asked for is copied, and any other is encoded once more, which costs
// quality. So the first is worth having, unless it is much the poorer of the two.
// Lossless sound is better than either: made from it, a file is encoded once, as
// the one of the site was, and at a higher rate.
func audioPicks(format domain.AudioFormat, language string) []pick {
	picks := []pick{{kind: "ba"}, {kind: "b"}}
	lossless := pick{kind: "ba", conditions: []condition{isLossless, spoken(language)}}
	var same []condition
	switch format {
	case domain.AudioFormatFLAC, domain.AudioFormatWAV:
		return append([]pick{lossless}, picks...)
	case domain.AudioFormatM4A:
		same = []condition{isAAC, atLeast(96, true)}
	case domain.AudioFormatOpus:
		same = []condition{isOpus, atLeast(96, true)}
	case domain.AudioFormatMP3:
		same = []condition{isMP3, atLeast(192, false)}
	default:
		return picks
	}
	return append([]pick{lossless, {kind: "ba", conditions: append(same, spoken(language))}}, picks...)
}

// spoken keeps to one language, so that no dub is taken for the sake of its codec. A
// site need not say which it is.
func spoken(language string) condition {
	if !plainLanguage.MatchString(language) {
		return condition{"", func(Format) bool { return true }}
	}
	return condition{"[language=?" + language + "]", func(f Format) bool { return f.Language == "" || f.Language == language }}
}

var plainLanguage = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// BestLanguage is the one yt-dlp puts first, which is that of the original.
func BestLanguage(formats []Format) string {
	stream, _ := pick{kind: "ba"}.from(formats)
	return stream.Language
}

// atLeast wants a bitrate in kbps. orUnknown also takes a stream without one.
func atLeast(bitrate int, orUnknown bool) condition {
	operator := ">="
	if orUnknown {
		operator = ">=?"
	}
	return condition{
		filter: "[abr" + operator + strconv.Itoa(bitrate) + "]",
		holds: func(f Format) bool {
			if f.AudioBitrate <= 0 {
				return orUnknown
			}
			return f.AudioBitrate >= float64(bitrate)
		},
	}
}

// copyable are the codecs yt-dlp takes out of a file as they are.
var copyable = regexp.MustCompile(`(?i)^(aac|mp4a($|[.]40|[.]67|[.]69|[.]6b)|opus|mp3|vorbis|flac|alac)`)

// extractable reports whether sound can be saved on its own without being encoded.
// A codec nobody named is taken for one that can.
func extractable(codec string) bool {
	return codec == "" || copyable.MatchString(codec)
}

func presetAudioSelector(format domain.AudioFormat, language string) string {
	var selectors []string
	for _, pick := range audioPicks(format, language) {
		selectors = append(selectors, pick.selector())
	}
	return strings.Join(selectors, "/")
}

// PresetSound reports which of formats an audio file is made from.
func PresetSound(formats []Format, format domain.AudioFormat) (Format, bool) {
	for _, pick := range audioPicks(format, BestLanguage(formats)) {
		if stream, ok := pick.from(formats); ok {
			return stream, true
		}
	}
	return Format{}, false
}

// Conversion is what making an audio file does to the sound.
type Conversion int

const (
	// ConversionUnknown is for a source that does not name its codec.
	ConversionUnknown Conversion = iota
	// ConversionNone copies the sound as it is.
	ConversionNone
	// ConversionLossless writes the same sound in another way.
	ConversionLossless
	// ConversionLossy encodes it once more and loses some of it.
	ConversionLossy
	// ConversionPadded puts lossy sound into a lossless file: larger, no better.
	ConversionPadded
)

// ConversionOf tells what becomes of a stream in a file of the given format.
func ConversionOf(stream Format, format domain.AudioFormat) Conversion {
	if format == domain.AudioFormatSource || format == "" {
		return ConversionNone
	}
	if !codecNamed(stream.AudioCodec) {
		return ConversionUnknown
	}
	lossless := isLossless.holds(stream)
	switch format {
	case domain.AudioFormatFLAC, domain.AudioFormatWAV:
		switch {
		case !lossless:
			return ConversionPadded
		case format == domain.AudioFormatFLAC && strings.HasPrefix(strings.ToLower(stream.AudioCodec), "flac"):
			return ConversionNone
		default:
			return ConversionLossless
		}
	case domain.AudioFormatM4A:
		if isAAC.holds(stream) {
			return ConversionNone
		}
	case domain.AudioFormatOpus:
		if isOpus.holds(stream) {
			return ConversionNone
		}
	case domain.AudioFormatMP3:
		if isMP3.holds(stream) {
			return ConversionNone
		}
	}
	return ConversionLossy
}
