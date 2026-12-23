package ytdlp

import (
	"regexp"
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

func noTallerThan(height int) condition {
	return condition{
		filter: "[height<=" + strconv.Itoa(height) + "]",
		holds:  func(f Format) bool { return f.Height > 0 && f.Height <= height },
	}
}

// pick is the best stream of one kind that meets every condition. The kinds
// are yt-dlp's: "bv*" has a picture, "ba" is sound alone, "b" has both.
type pick struct {
	kind       string
	conditions []condition
}

func (p pick) selector() string {
	text := p.kind
	for _, condition := range p.conditions {
		text += condition.filter
	}
	return text
}

// from finds the stream among formats, which yt-dlp lists worst to best. A
// codec it does not know is not the same to it as one that is absent.
func (p pick) from(formats []Format) (Format, bool) {
	var best, last Format
	found, fallback := false, false
	pictures, sounds := false, false

	for _, format := range formats {
		picture, sound := format.VideoCodec != "none", format.AudioCodec != "none"
		pictures, sounds = pictures || picture, sounds || sound

		fits := true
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
func presetPicks(container domain.VideoContainer, maxHeight int) [][]pick {
	picture := func(conditions ...condition) pick { return pick{"bv*", conditions} }
	combined := func(conditions ...condition) pick { return pick{"b", conditions} }
	sound := func(conditions ...condition) pick { return pick{"ba", conditions} }

	var alternatives [][]pick
	switch container {
	case domain.VideoContainerMP4:
		// The picture matters more than the sound here. Where the best one comes
		// with sound of its own, that sound stays, AAC or not.
		alternatives = [][]pick{
			{picture(fitsMP4), sound(isAAC)},
			{picture(fitsMP4), sound()},
			{combined(fitsMP4)},
		}
	case domain.VideoContainerMP4H264:
		// The codecs are what this choice is about, so a stream that comes
		// without their names, as many combined ones do, is not a guess to make.
		alternatives = [][]pick{
			{picture(isH264, mergedAAC), sound(isAAC)},
			{combined(isH264, mergedAAC)},
		}
	case domain.VideoContainerWebM:
		alternatives = [][]pick{
			{picture(webmPicture, mergedOpus), sound(webmSound)},
			{combined(webmPicture, mergedOpus)},
			{combined(isWebM, hasPicture)},
		}
	default:
		alternatives = [][]pick{{picture(), sound()}, {combined(hasPicture)}}
	}

	if maxHeight > 0 {
		for _, picks := range alternatives {
			picks[0].conditions = append(picks[0].conditions, noTallerThan(maxHeight))
		}
	}
	return alternatives
}

// presetVideoSelector is a preset as yt-dlp's format selector.
func presetVideoSelector(container domain.VideoContainer, maxHeight int) string {
	var alternatives []string
	for _, picks := range presetPicks(container, maxHeight) {
		var parts []string
		for _, pick := range picks {
			parts = append(parts, pick.selector())
		}
		alternatives = append(alternatives, strings.Join(parts, "+"))
	}
	return strings.Join(alternatives, "/")
}

// PresetStreams reports which of formats a preset ends up with: one combined
// stream, or a picture and its sound. It is empty when nothing fits.
func PresetStreams(formats []Format, container domain.VideoContainer, maxHeight int) []Format {
	for _, picks := range presetPicks(container, maxHeight) {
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
