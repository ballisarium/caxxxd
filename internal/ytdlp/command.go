package ytdlp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// Marker prefixes let caxxxd read yt-dlp's structured output without ever
// parsing its human-readable console text.
const (
	progressMarker    = "__CAXXXD_PROGRESS__"
	postProcessMarker = "__CAXXXD_POSTPROCESS__"
	fileMarker        = "__CAXXXD_FILE__"
)

// DownloadRequest is a fully resolved download: what to fetch, how, and where.
// Manual selections take precedence over the preset fields.
type DownloadRequest struct {
	ConfigFile        string
	CookieBrowser     string
	URL               string
	Mode              domain.MediaMode
	MaxHeight         int
	Container         domain.VideoContainer
	AudioFormat       domain.AudioFormat
	OutputDir         string
	VideoFormatID     string
	AudioFormatID     string
	MuxedFormatID     string
	SubtitleLanguage  string
	SubtitleAutomatic bool
	Section           *domain.TimeRange
}

// BuildCommand turns a request into the exact argument slice for yt-dlp. The
// URL is always the final argument and is never rewritten.
func BuildCommand(request DownloadRequest) ([]string, error) {
	if request.URL == "" {
		return nil, errors.New("URL is required")
	}
	if request.OutputDir == "" {
		return nil, errors.New("output directory is required")
	}
	if request.MaxHeight < 0 {
		return nil, fmt.Errorf("invalid maximum height %d", request.MaxHeight)
	}
	if request.Section != nil {
		if err := request.Section.Validate(); err != nil {
			return nil, fmt.Errorf("invalid section: %w", err)
		}
	}
	sectionDownload := request.Section != nil && request.Mode != domain.MediaModeSubtitles

	args, err := CookieArgs(request.CookieBrowser)
	if err != nil {
		return nil, err
	}
	if request.ConfigFile != "" {
		args = append(args, "--config-locations", request.ConfigFile)
	}
	args = append(args,
		"--no-playlist",
		"--abort-on-unavailable-fragments",
		"--continue", "--part",
		"--retries", "5", "--fragment-retries", "5",
		"--retry-sleep", "http:linear=1:5",
		"--retry-sleep", "fragment:linear=1:5",
		"--newline",
		"--progress",
		"--progress-delta", "0.2",
		"--output-na-placeholder", "NA",
		"--progress-template", "download:"+progressMarker+"%(progress.status)s\t%(progress.downloaded_bytes)s\t%(progress.total_bytes)s\t%(progress.total_bytes_estimate)s\t%(progress.speed)s\t%(progress.eta)s",
		"--progress-template", "postprocess:"+postProcessMarker+"%(progress.status)s",
		"--print", "after_move:"+fileMarker+"%(filepath)s",
		"-P", request.OutputDir,
		"-o", outputTemplate(request),
		"--parse-metadata", "%(title)s:^"+shortName(titleField, titleRoom(request)),
		// An ID of more than 45 characters takes the room of the title.
		"--parse-metadata", "%(id.45&long|)s %(title)s:^long "+shortName(titleField, leastTitle),
	)
	if sectionDownload {
		args = append(args, "--download-sections", request.Section.Selector())
	}

	switch request.Mode {
	case domain.MediaModeVideo:
		videoArgs, err := buildVideoArgs(request)
		if err != nil {
			return nil, err
		}
		args = append(args, videoArgs...)
	case domain.MediaModeAudio:
		audioArgs, err := buildAudioArgs(request)
		if err != nil {
			return nil, err
		}
		args = append(args, audioArgs...)
	case domain.MediaModeSubtitles:
		subtitleArgs, err := buildSubtitleArgs(request)
		if err != nil {
			return nil, err
		}
		args = append(args, subtitleArgs...)
	default:
		return nil, fmt.Errorf("unsupported media mode %q", request.Mode)
	}

	return append(args, request.URL), nil
}

// titleField is what yt-dlp is told to call the title in a file name.
const titleField = "caxxxd_title"

// Some sites use a whole description as the title, and macOS allows a name 255
// UTF-16 units, which yt-dlp needs a part of for its temporary files. These are
// the units a title gets when there is room, and when there is not. An ID is never
// cut: a part of one could pass for another.
const (
	mostTitle  = 100
	leastTitle = 20
)

// titleRoom is how long a title may be next to the streams picked by hand. yt-dlp
// repeats the ID of each in the name of a temporary file.
func titleRoom(request DownloadRequest) int {
	// What is left of 255 after an ID of 45, a streamLabel, a section, and what
	// yt-dlp adds.
	const room = 109
	longest := max(len(request.VideoFormatID), len(request.AudioFormatID), len(request.MuxedFormatID))
	return min(mostTitle, max(leastTitle, room-longest))
}

// streamLabel tells the streams picked by hand from any others. Some sites make
// the ID of a stream out of a description, and a digest stands in for that.
func streamLabel(request DownloadRequest) string {
	ids := request.MuxedFormatID + request.VideoFormatID + "+" + request.AudioFormatID
	if len(ids) > 40 {
		return fmt.Sprintf("format %x", sha256.Sum256([]byte(ids)))[:len("format ")+12]
	}
	return "format %(format_id)s"
}

// shortName is a pattern for the start of a title, up to a number of UTF-16
// units. A character outside the basic plane, such as an emoji, takes two, and
// the pattern counts it as such. It is written for Python.
//
// The dots a title starts with are left out, because Finder hides such a file.
func shortName(field string, units int) string {
	return `[\s.]*(?P<` + field + `>[^\s.](?:[\U00010000-\U0010FFFF]|[\x00-\uFFFF]{1,2}){0,` + strconv.Itoa(units/2-1) + `})`
}

// outputTemplate names a file after its title and what was chosen for it.
//
// yt-dlp takes a file that already has the name for the one it was asked for,
// and reports success. It does the same with a file it is about to convert, and
// removes that one afterwards. So a choice has a name of its own wherever one
// could pass for another or be lost to it. Separate streams merged into MKV, MP4,
// or WebM differ by extension alone, which is enough: yt-dlp writes each straight
// into its container.
//
// A transcript is named after the subtitles it is made from, and replaces one
// that has its name. yt-dlp adds the language and always fetches the whole track,
// so the section is spelled out here.
func outputTemplate(request DownloadRequest) string {
	name := "%(" + titleField + "|Untitled)s [%(id)s]"
	switch request.Mode {
	case domain.MediaModeVideo:
		name += " [" + videoChoice(request) + "]"
	case domain.MediaModeAudio:
		name += " [" + audioChoice(request) + "]"
	case domain.MediaModeSubtitles:
		if request.SubtitleAutomatic {
			name += " [automatic]"
		}
	}
	if request.Section != nil {
		name += fmt.Sprintf(" [%d-%d]", request.Section.Start, request.Section.End)
	}
	return name + ".%(ext)s"
}

func videoChoice(request DownloadRequest) string {
	if manualVideo(request) {
		return streamLabel(request)
	}
	const height = "%(height&{}p|video)s"
	switch request.Container {
	case domain.VideoContainerMP4H264:
		return height + " H.264"
	case "":
		return height
	default:
		// Separate streams are merged into the container they are for. A combined
		// one is saved in its own first, and has to name the one it is to become.
		return height + "%(requested_formats&| " + strings.ToUpper(string(request.Container)) + ")s"
	}
}

func audioChoice(request DownloadRequest) string {
	choice := strings.ToUpper(string(request.AudioFormat))
	if request.AudioFormat == "" || request.AudioFormat == domain.AudioFormatSource {
		choice = "audio"
	}
	if request.AudioFormatID != "" {
		return streamLabel(request) + " " + choice
	}
	return choice
}

func buildSubtitleArgs(request DownloadRequest) ([]string, error) {
	if request.SubtitleLanguage == "" {
		return nil, errors.New("subtitle language is required")
	}

	args := []string{"--skip-download", "--ignore-no-formats-error"}
	if request.SubtitleAutomatic {
		args = append(args, "--no-write-subs", "--write-auto-subs")
	} else {
		args = append(args, "--write-subs", "--no-write-auto-subs")
	}
	return append(args,
		"--sub-langs", "^"+regexp.QuoteMeta(request.SubtitleLanguage)+"$",
		"--sub-format", "srt/vtt/best",
		"--convert-subs", "srt",
	), nil
}

// manualVideo reports whether the streams were picked by hand.
func manualVideo(request DownloadRequest) bool {
	return request.MuxedFormatID != "" || request.VideoFormatID != "" || request.AudioFormatID != ""
}

func buildVideoArgs(request DownloadRequest) ([]string, error) {
	if manualVideo(request) {
		selector, err := manualVideoSelector(request)
		if err != nil {
			return nil, err
		}

		args := []string{"-f", selector}
		if request.Container == "" {
			return args, nil
		}
		container, err := containerName(request.Container)
		if err != nil {
			return nil, err
		}
		return append(args, "--merge-output-format", container, "--remux-video", container), nil
	}

	container := request.Container
	if container == "" {
		container = domain.VideoContainerMKV
	}
	name, err := containerName(container)
	if err != nil {
		return nil, err
	}

	return []string{
		"-f", presetVideoSelector(container, request.MaxHeight),
		"--merge-output-format", name,
		// The merge option alone does nothing for an already combined stream.
		"--remux-video", name,
	}, nil
}

func manualVideoSelector(request DownloadRequest) (string, error) {
	if request.MuxedFormatID != "" {
		if request.VideoFormatID != "" || request.AudioFormatID != "" {
			return "", errors.New("choose either one combined stream or a video and audio pair")
		}
		return request.MuxedFormatID, nil
	}
	if request.VideoFormatID == "" || request.AudioFormatID == "" {
		return "", errors.New("a manual video selection needs both a video and an audio stream")
	}
	return request.VideoFormatID + "+" + request.AudioFormatID, nil
}

func containerName(container domain.VideoContainer) (string, error) {
	switch container {
	case domain.VideoContainerMKV, domain.VideoContainerMP4, domain.VideoContainerWebM:
		return string(container), nil
	case domain.VideoContainerMP4H264:
		return string(domain.VideoContainerMP4), nil
	default:
		return "", fmt.Errorf("unsupported container %q", container)
	}
}

func buildAudioArgs(request DownloadRequest) ([]string, error) {
	if request.VideoFormatID != "" || request.MuxedFormatID != "" {
		return nil, errors.New("audio downloads cannot use a video stream selection")
	}

	selector := "ba/b"
	if request.AudioFormatID != "" {
		selector = request.AudioFormatID
	}

	format := request.AudioFormat
	if format == "" {
		format = domain.AudioFormatSource
	}

	// "source" means "keep whatever the site served"; yt-dlp spells that "best".
	name := string(format)
	if format == domain.AudioFormatSource {
		name = "best"
	}

	args := []string{"-f", selector, "-x", "--audio-format", name}
	switch format {
	case domain.AudioFormatMP3:
		args = append(args, "--audio-quality", "0")
	case domain.AudioFormatWAV:
		// WAV carries no cover art, so thumbnail embedding is skipped.
		return append(args, "--embed-metadata"), nil
	case domain.AudioFormatSource, domain.AudioFormatOpus, domain.AudioFormatM4A, domain.AudioFormatFLAC:
	default:
		return nil, fmt.Errorf("unsupported audio format %q", format)
	}

	return append(args, "--embed-metadata", "--embed-thumbnail", "--convert-thumbnails", "jpg"), nil
}
