// Package domain holds the vocabulary caxxxd uses to describe a download:
// what kind of media the user wants and which container or codec it lands in.
package domain

// MediaMode is the top-level choice between media streams and plain subtitles.
type MediaMode string

const (
	MediaModeVideo     MediaMode = "video"
	MediaModeAudio     MediaMode = "audio"
	MediaModeSubtitles MediaMode = "subtitles"
	// MediaModeCover saves the picture that comes with the media and nothing else.
	MediaModeCover MediaMode = "cover"
)

// CoverUse is what happens to the cover of an audio file. The zero value puts it
// inside the file.
type CoverUse string

const (
	CoverInside CoverUse = ""
	// CoverBoth also saves the cover as an image next to the file.
	CoverBoth CoverUse = "both"
	CoverNone CoverUse = "none"
)

// SubtitleFormat is what subtitles are saved as. The zero value is plain text.
type SubtitleFormat string

const (
	SubtitleFormatText SubtitleFormat = ""
	// SubtitleFormatSRT keeps the times, for players and editors.
	SubtitleFormatSRT SubtitleFormat = "srt"
)

// Extension is that of the file, with its dot.
func (f SubtitleFormat) Extension() string {
	if f == SubtitleFormatSRT {
		return ".srt"
	}
	return ".txt"
}

// VideoContainer is the container caxxxd asks yt-dlp to merge streams into.
type VideoContainer string

const (
	VideoContainerMKV  VideoContainer = "mkv"
	VideoContainerMP4  VideoContainer = "mp4"
	VideoContainerWebM VideoContainer = "webm"

	// VideoContainerMP4H264 is an MP4 file that also stays with H.264 and AAC,
	// trading the best picture for one that QuickTime and older devices open.
	VideoContainerMP4H264 VideoContainer = "mp4-h264"
)

// AudioFormat is the audio output format. AudioFormatSource keeps whatever the
// site already serves so nothing is re-encoded.
type AudioFormat string

const (
	AudioFormatSource AudioFormat = "source"
	AudioFormatOpus   AudioFormat = "opus"
	AudioFormatM4A    AudioFormat = "m4a"
	AudioFormatMP3    AudioFormat = "mp3"
	AudioFormatFLAC   AudioFormat = "flac"
	AudioFormatWAV    AudioFormat = "wav"
)
