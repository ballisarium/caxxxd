package ytdlp_test

import (
	"strings"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestPresetStreamsAreTheOnesTheSelectorTakes(t *testing.T) {
	// The shape YouTube answers with: H.264 ends at 1080p, and the picture
	// above that exists as VP9 and AV1 only. yt-dlp lists the best last.
	site := []ytdlp.Format{
		{ID: "140", VideoCodec: "none", AudioCodec: "mp4a.40.2"},
		{ID: "251", VideoCodec: "none", AudioCodec: "opus"},
		{ID: "18", Extension: "mp4", Height: 360, VideoCodec: "avc1.42001E", AudioCodec: "mp4a.40.2"},
		{ID: "137", Extension: "mp4", Height: 1080, VideoCodec: "avc1.640028", AudioCodec: "none"},
		{ID: "248", Extension: "webm", Height: 1080, VideoCodec: "vp9", AudioCodec: "none"},
		{ID: "313", Extension: "webm", Height: 2160, VideoCodec: "vp9", AudioCodec: "none"},
		{ID: "401", Extension: "mp4", Height: 2160, VideoCodec: "av01.0.12M.08", AudioCodec: "none"},
	}
	combined := []ytdlp.Format{
		{ID: "low", Extension: "mp4", Height: 480},
		{ID: "high", Extension: "mp4", Height: 720},
	}

	// Pictures that come with their sound, spelled the way TikTok does it.
	merged := []ytdlp.Format{
		{ID: "h264", Extension: "mp4", Height: 720, VideoCodec: "h264", AudioCodec: "aac"},
		{ID: "h265", Extension: "mp4", Height: 1080, VideoCodec: "h265", AudioCodec: "aac"},
	}
	// None of these can be put into the file asked for without transcoding.
	misfits := []ytdlp.Format{
		{ID: "vp8", Extension: "webm", Height: 720, VideoCodec: "vp8", AudioCodec: "vorbis"},
		{ID: "opus", VideoCodec: "none", AudioCodec: "opus"},
		{ID: "av1", Extension: "mp4", Height: 1080, VideoCodec: "av01.0.08M.08", AudioCodec: "mp4a.40.2"},
	}
	// The right picture with the wrong sound in it, and the right sound apart.
	wrongSound := []ytdlp.Format{
		{ID: "aac", VideoCodec: "none", AudioCodec: "mp4a.40.2"},
		{ID: "h264+opus", Extension: "mp4", Height: 720, VideoCodec: "avc1.64001F", AudioCodec: "opus"},
	}
	// "mp4a" is more than AAC. This is how a playlist spells MP3.
	mp3 := []ytdlp.Format{{ID: "h264+mp3", Extension: "mp4", Height: 720, VideoCodec: "avc1.64001F", AudioCodec: "mp4a.6B"}}
	// A music site has no picture to put into any of them.
	song := []ytdlp.Format{
		{ID: "mp3", Extension: "mp3", VideoCodec: "none", AudioCodec: "mp3"},
		{ID: "opus", Extension: "webm", VideoCodec: "none", AudioCodec: "opus"},
	}
	// Streams that fit a WebM file and come in another one.
	repacked := []ytdlp.Format{{ID: "mkv", Extension: "mkv", Height: 720, VideoCodec: "vp9", AudioCodec: "opus"}}
	// A phone held upright. 1080p is 1080 across here.
	upright := []ytdlp.Format{
		{ID: "aac", VideoCodec: "none", AudioCodec: "mp4a.40.2"},
		{ID: "608", Extension: "mp4", Width: 608, Height: 1080, VideoCodec: "avc1.640028", AudioCodec: "none"},
		{ID: "1080", Extension: "mp4", Width: 1080, Height: 1920, VideoCodec: "avc1.640028", AudioCodec: "none"},
		{ID: "2160", Extension: "mp4", Width: 2160, Height: 3840, VideoCodec: "avc1.640028", AudioCodec: "none"},
	}
	// A stream nobody says anything about can be sound alone, as one of YouTube's is.
	nameless := []ytdlp.Format{
		{ID: "251", VideoCodec: "none", AudioCodec: "opus"},
		{ID: "160", Extension: "mp4", Height: 144, VideoCodec: "avc1.4d400c", AudioCodec: "none"},
		{ID: "773", Extension: "mp4"},
	}
	// The original in one codec and a dub in the other.
	dubbed := []ytdlp.Format{
		{ID: "dub", VideoCodec: "none", AudioCodec: "mp4a.40.2", Language: "de"},
		{ID: "original", VideoCodec: "none", AudioCodec: "opus", Language: "en"},
		{ID: "137", Extension: "mp4", Height: 1080, VideoCodec: "avc1.640028", AudioCodec: "none"},
	}
	silent := []ytdlp.Format{{ID: "mute", Extension: "mp4", Height: 720, VideoCodec: "vp9", AudioCodec: "none"}}

	tests := []struct {
		name      string
		formats   []ytdlp.Format
		container domain.VideoContainer
		maxHeight int
		want      string
	}{
		{"best in MKV", site, domain.VideoContainerMKV, 0, "401+251"},
		{"best in MP4 is not capped by its codec", site, domain.VideoContainerMP4, 0, "401+140"},
		{"compatible MP4 stays with H.264", site, domain.VideoContainerMP4H264, 0, "137+140"},
		{"a size with a nameless stream around", nameless, domain.VideoContainerMKV, 144, "160+251"},
		{"nothing but a nameless stream", nameless[2:], domain.VideoContainerMKV, 144, "773"},
		{"no dub for the sake of its codec", dubbed, domain.VideoContainerMP4, 0, "137+original"},
		{"a dub where nothing else fits", dubbed, domain.VideoContainerMP4H264, 0, "137+dub"},
		{"best in WebM", site, domain.VideoContainerWebM, 0, "401+251"},
		{"a height limit", site, domain.VideoContainerMP4, 1080, "248+140"},
		{"a limit for an upright picture", upright, domain.VideoContainerMP4, 1080, "1080+aac"},
		{"a limit nothing upright meets", upright, domain.VideoContainerMKV, 480, ""},
		{"MP4 without AAC sound", site[1:], domain.VideoContainerMP4, 1440, "248+251"},
		{"a combined stream keeps its own sound", site[:3], domain.VideoContainerMKV, 0, "18"},
		{"combined streams with unnamed codecs", combined, domain.VideoContainerMP4, 0, "high"},
		{"only H.264 for a WebM file", site[:4], domain.VideoContainerWebM, 0, ""},
		{"a compatible MP4 is not HEVC", merged, domain.VideoContainerMP4H264, 0, "h264"},
		{"VP8 for an MP4 file", misfits[:1], domain.VideoContainerMP4, 0, ""},
		{"AAC merged into the picture for a WebM file", misfits, domain.VideoContainerWebM, 0, "vp8"},
		{"a compatible MP4 has no Opus", wrongSound, domain.VideoContainerMP4H264, 0, ""},
		{"a compatible MP4 is not a guess", combined, domain.VideoContainerMP4H264, 0, ""},
		{"a compatible MP4 has no MP3", mp3, domain.VideoContainerMP4H264, 0, ""},
		{"a WebM file from a combined MKV", repacked, domain.VideoContainerWebM, 0, "mkv"},
		{"a WebM file from a silent MP4", silent, domain.VideoContainerWebM, 0, "mute"},
		{"sound alone is no MKV video", site[:2], domain.VideoContainerMKV, 0, ""},
		{"sound alone is no MP4 video", song, domain.VideoContainerMP4, 0, ""},
		{"sound alone is no compatible MP4 video", song, domain.VideoContainerMP4H264, 0, ""},
		{"sound alone is no WebM video", song, domain.VideoContainerWebM, 0, ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var ids []string
			for _, stream := range ytdlp.PresetStreams(test.formats, test.container, test.maxHeight) {
				ids = append(ids, stream.ID)
			}
			if got := strings.Join(ids, "+"); got != test.want {
				t.Fatalf("streams = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSoundIsNotEncodedAgainWithoutNeed(t *testing.T) {
	aac := ytdlp.Format{ID: "140", Extension: "m4a", VideoCodec: "none", AudioCodec: "mp4a.40.2", AudioBitrate: 128}
	opus := ytdlp.Format{ID: "251", Extension: "webm", VideoCodec: "none", AudioCodec: "opus", AudioBitrate: 160}
	dub, original := aac, opus
	dub.ID, dub.Language, original.Language = "dub", "de", "en"
	poor := ytdlp.Format{ID: "139", Extension: "m4a", VideoCodec: "none", AudioCodec: "mp4a.40.5", AudioBitrate: 48}

	for _, test := range []struct {
		name    string
		formats []ytdlp.Format
		format  domain.AudioFormat
		want    string
		cost    ytdlp.Conversion
	}{
		{"original", []ytdlp.Format{aac, opus}, domain.AudioFormatSource, "251", ytdlp.ConversionNone},
		{"M4A takes the AAC", []ytdlp.Format{aac, opus}, domain.AudioFormatM4A, "140", ytdlp.ConversionNone},
		{"unless it is much poorer", []ytdlp.Format{poor, opus}, domain.AudioFormatM4A, "251", ytdlp.ConversionLossy},
		{"or a dub", []ytdlp.Format{dub, original}, domain.AudioFormatM4A, "251", ytdlp.ConversionLossy},
		{"Opus takes the Opus", []ytdlp.Format{opus, aac}, domain.AudioFormatOpus, "251", ytdlp.ConversionNone},
		{"MP3 has to be made", []ytdlp.Format{aac, opus}, domain.AudioFormatMP3, "251", ytdlp.ConversionLossy},
		{"FLAC from a lossy source", []ytdlp.Format{aac}, domain.AudioFormatFLAC, "140", ytdlp.ConversionPadded},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream, ok := ytdlp.PresetSound(test.formats, test.format)
			if !ok || stream.ID != test.want {
				t.Fatalf("stream = %q, want %q", stream.ID, test.want)
			}
			if cost := ytdlp.ConversionOf(stream, test.format); cost != test.cost {
				t.Fatalf("conversion = %v, want %v", cost, test.cost)
			}
		})
	}
}
