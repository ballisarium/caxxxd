package ytdlp_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestBuildBestVideoMKV(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeVideo,
		MaxHeight: 0,
		Container: domain.VideoContainerMKV,
		OutputDir: "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-f", "bv*+ba/b[vcodec!~=?'^none']")
	assertContainsSequence(t, args, "--merge-output-format", "mkv")
	assertContainsSequence(t, args, "--remux-video", "mkv")
	assertContainsSequence(t, args, "-P", "/tmp/out")
}

func TestBuildDownloadResumesWithBoundedNetworkRetries(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL: "https://example.test/video", Mode: domain.MediaModeVideo,
		Container: domain.VideoContainerMKV, OutputDir: "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--continue", "--part")
	assertContainsSequence(t, args, "--retries", "5", "--fragment-retries", "5")
	assertContainsSequence(t, args, "--retry-sleep", "http:linear=1:5", "--retry-sleep", "fragment:linear=1:5")
}

func TestBuildMP3Audio(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:         "https://example.test/video",
		Mode:        domain.MediaModeAudio,
		AudioFormat: domain.AudioFormatMP3,
		OutputDir:   "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-x", "--audio-format", "mp3", "--audio-quality", "0")
}

func TestBuildManualSubtitleDownloadSkipsTheMedia(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeSubtitles,
		OutputDir: "/tmp/out",
		Subtitles: []ytdlp.SubtitleTrack{{Language: "ru"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	assertContainsSequence(t, args, "--skip-download")
	assertContainsSequence(t, args, "--ignore-no-formats-error")
	assertContainsSequence(t, args, "--write-subs", "--no-write-auto-subs")
	assertContainsSequence(t, args, "--sub-langs", "^ru$")
	assertContainsSequence(t, args, "--sub-format", "srt/vtt/ass/ssa/ttml/dfxp/tt/lrc/scc/sbv/sami/unknown_video/best", "--convert-subs", "srt")
	assertLacks(t, args, "-f")
}

func TestBuildAutomaticSubtitleDownloadUsesOnlyAutomaticCaptions(t *testing.T) {
	section := domain.TimeRange{Start: 30, End: 80}
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeSubtitles,
		OutputDir: "/tmp/out",
		Subtitles: []ytdlp.SubtitleTrack{{Language: "en-US", Automatic: true}},
		Section:   &section,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertContainsSequence(t, args, "--no-write-subs", "--write-auto-subs")
	assertContainsSequence(t, args, "--sub-langs", "^en-US$")
	assertLacks(t, args, "--download-sections")
}

func TestBuildSectionDownloadUsesTheTimeRangeAndDistinctOutputName(t *testing.T) {
	section := domain.TimeRange{Start: 330, End: 380}
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeVideo,
		Container: domain.VideoContainerMKV,
		OutputDir: "/tmp/out",
		Section:   &section,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertContainsSequence(t, args, "--download-sections", "*5:30-6:20", "--no-embed-chapters")
	assertContainsSequence(t, args, "-o", itemName+" [%(caxxxd_lines&{}p|video)s%(requested_formats&| MKV)s] [330-380].%(ext)s")
	assertLacks(t, args, "--force-keyframes-at-cuts")
}

// itemName is what every file name starts with.
const itemName = "%(caxxxd_title|Untitled)s [%(id)s]"

// shortTitle is the pattern that keeps the start of a title. It is for Python,
// which has no other way to count the units macOS counts: a character outside the
// basic plane takes two.
func shortTitle(field, pairs string) string {
	return `[\s.]*(?P<` + field + `>[^\s.](?:[\U00010000-\U0010FFFF]|[\x00-\uFFFF]{1,2}){0,` + pairs + `})`
}

func TestATitleIsMadeFitForAFileName(t *testing.T) {
	// The title gives way. An ID cut short could be that of another file.
	for name, test := range map[string]struct {
		request ytdlp.DownloadRequest
		pairs   string
	}{
		"a preset":              {ytdlp.DownloadRequest{Container: domain.VideoContainerMKV}, "49"},
		"streams":               {ytdlp.DownloadRequest{VideoFormatID: "137", AudioFormatID: "251"}, "49"},
		"a stream with a name":  {ytdlp.DownloadRequest{MuxedFormatID: strings.Repeat("x", 40)}, "33"},
		"a long one of two":     {ytdlp.DownloadRequest{VideoFormatID: strings.Repeat("x", 100), AudioFormatID: "140"}, "9"},
		"one with a whole tale": {ytdlp.DownloadRequest{MuxedFormatID: strings.Repeat("x", 170)}, "9"},
	} {
		request := test.request
		request.URL, request.OutputDir, request.Mode = "https://example.test/video", "/tmp/out", domain.MediaModeVideo
		args, err := ytdlp.BuildCommand(request)
		if err != nil {
			t.Fatal(err)
		}
		if want := "%(title)s:^" + shortTitle("caxxxd_title", test.pairs); !slices.Contains(args, want) {
			t.Fatalf("%s: no %q in %q", name, want, args)
		}
		assertContainsSequence(t, args, "--parse-metadata", "%(id.45&long|)s %(title)s:^long "+shortTitle("caxxxd_title", "9"))
	}
}

func TestTheTracksOfAnAlbumAreNumbered(t *testing.T) {
	const number = "%(caxxxd_number&{} |)s"
	build := func(mode domain.MediaMode, playlist bool) (args []string, name string) {
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: "https://example.test/album", OutputDir: "/tmp/out", Mode: mode, Playlist: playlist, Container: domain.VideoContainerMKV,
		})
		if err != nil {
			t.Fatal(err)
		}
		return args, args[slices.Index(args, "-o")+1]
	}

	args, name := build(domain.MediaModeAudio, true)
	if !strings.Contains(name, "]/"+number+"%(caxxxd_title") {
		t.Fatalf("a track is saved as %q, want its number first", name)
	}
	// Python's pattern has Go's meaning but for the reference back to the album.
	rule := args[slices.IndexFunc(args, func(arg string) bool { return strings.Contains(arg, "<caxxxd_number>") })]
	for _, wanted := range []string{"%(album|)s|%(playlist_title|)s|%(disc_number|)s|%(track_number&{\\:02d}|)s:", `\1`} {
		if !strings.Contains(rule, wanted) {
			t.Errorf("the number is taken by %q, want %q in it", rule, wanted)
		}
	}
	for _, other := range []struct {
		mode     domain.MediaMode
		playlist bool
	}{{domain.MediaModeAudio, false}, {domain.MediaModeVideo, true}} {
		if _, name := build(other.mode, other.playlist); strings.Contains(name, number) {
			t.Errorf("%s, a list %t: saved as %q, want no number", other.mode, other.playlist, name)
		}
	}
}

func TestALongFormatHasAShortNameOfItsOwn(t *testing.T) {
	long := strings.Repeat("x", 100)
	named := regexp.MustCompile(` \[format [0-9a-f]{12} audio\]\.%\(ext\)s$`)
	taken := map[string]bool{}
	for _, id := range []string{long + "1", long + "2"} {
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: "https://example.test/video", OutputDir: "/tmp/out", Mode: domain.MediaModeAudio, AudioFormatID: id,
		})
		if err != nil {
			t.Fatal(err)
		}
		assertContainsSequence(t, args, "-f", id)
		name := args[slices.Index(args, "-o")+1]
		if !named.MatchString(name) || taken[name] {
			t.Fatalf("a format of %d characters is saved as %q, want a short name no other has", len(id), name)
		}
		taken[name] = true
	}
}

func TestDownloadsOfOneVideoDoNotShareAFileName(t *testing.T) {
	// yt-dlp takes a file that is already there for the one it was asked for, or
	// for the one to convert, and then removes it. A transcript replaces one that
	// has its name.
	section := &domain.TimeRange{Start: 2, End: 4}
	tests := []struct {
		request ytdlp.DownloadRequest
		want    string
	}{
		{ytdlp.DownloadRequest{Container: domain.VideoContainerMKV}, " [%(caxxxd_lines&{}p|video)s%(requested_formats&| MKV)s]"},
		{ytdlp.DownloadRequest{Container: domain.VideoContainerMP4}, " [%(caxxxd_lines&{}p|video)s%(requested_formats&| MP4)s]"},
		{ytdlp.DownloadRequest{Container: domain.VideoContainerWebM}, " [%(caxxxd_lines&{}p|video)s%(requested_formats&| WEBM)s]"},
		{ytdlp.DownloadRequest{Container: domain.VideoContainerMP4H264}, " [%(caxxxd_lines&{}p|video)s H.264]"},
		{ytdlp.DownloadRequest{MuxedFormatID: "18"}, " [format %(format_id)s]"},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeAudio}, " [audio%(caxxxd_preview& preview|)s]"},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatMP3}, " [MP3%(caxxxd_preview& preview|)s]"},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeAudio, AudioFormatID: "251"}, " [format %(format_id)s audio]"},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeSubtitles, Subtitles: []ytdlp.SubtitleTrack{{Language: "ru"}}}, ""},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeSubtitles, Subtitles: []ytdlp.SubtitleTrack{{Language: "ru", Automatic: true}}}, " [automatic]"},
		{ytdlp.DownloadRequest{Mode: domain.MediaModeSubtitles, Subtitles: []ytdlp.SubtitleTrack{{Language: "ru"}}, Section: section}, " [2-4]"},
	}

	taken := map[string]bool{}
	for _, test := range tests {
		request := test.request
		request.URL, request.OutputDir = "https://example.test/video", "/tmp/out"
		if request.Mode == "" {
			request.Mode = domain.MediaModeVideo
		}
		args, err := ytdlp.BuildCommand(request)
		if err != nil {
			t.Fatal(err)
		}
		assertContainsSequence(t, args, "-o", itemName+test.want+".%(ext)s")
		if taken[test.want] {
			t.Fatalf("two downloads are saved as %q", test.want)
		}
		taken[test.want] = true
	}
}

func TestBuildAlwaysSetsStructuredOutputContract(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeVideo,
		Container: domain.VideoContainerMKV,
		OutputDir: "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}

	assertContainsSequence(t, args, "--no-playlist")
	assertContainsSequence(t, args, "--abort-on-unavailable-fragments")
	assertContainsSequence(t, args, "--newline")
	assertContainsSequence(t, args, "--progress-delta", "0.2")
	assertContainsSequence(t, args, "--output-na-placeholder", "NA")
	assertContainsSequence(t, args, "--print", "after_move:__CAXXXD_FILE__%(filepath)j")

	var templates []string
	for index, arg := range args {
		if arg == "--progress-template" {
			templates = append(templates, args[index+1])
		}
	}
	if len(templates) != 2 {
		t.Fatalf("progress templates = %q, want two", templates)
	}
	if !strings.HasPrefix(templates[0], "download:__CAXXXD_PROGRESS__") {
		t.Fatalf("download template = %q", templates[0])
	}
	if !strings.HasPrefix(templates[1], "postprocess:__CAXXXD_POSTPROCESS__") {
		t.Fatalf("postprocess template = %q", templates[1])
	}
}

func TestBuildVideoSelectors(t *testing.T) {
	tests := []struct {
		name      string
		request   ytdlp.DownloadRequest
		selector  string
		container string
	}{
		{
			name:      "best mkv",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMKV},
			selector:  "bv*+ba/b[vcodec!~=?'^none']",
			container: "mkv",
		},
		{
			name:      "1080p mkv",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMKV, MaxHeight: 1080},
			selector:  "(bv*[aspect_ratio<1][width<=1080]/bv*[height<=1080])+ba/(b[vcodec!~=?'^none'][aspect_ratio<1][width<=1080]/b[vcodec!~=?'^none'][height<=1080])/bv*[height<=?1080]+ba/b[vcodec!~=?'^none'][height<=?1080]",
			container: "mkv",
		},
		{
			name:      "best mp4",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMP4},
			selector:  "bv*[vcodec!~=?'^(none|vp0?8)']+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/bv*[vcodec!~=?'^(none|vp0?8)']+ba/b[vcodec!~=?'^(none|vp0?8)']",
			container: "mp4",
		},
		{
			name:      "720p mp4",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMP4, MaxHeight: 720},
			selector:  "(bv*[vcodec!~=?'^(none|vp0?8)'][aspect_ratio<1][width<=720]/bv*[vcodec!~=?'^(none|vp0?8)'][height<=720])+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/(bv*[vcodec!~=?'^(none|vp0?8)'][aspect_ratio<1][width<=720]/bv*[vcodec!~=?'^(none|vp0?8)'][height<=720])+ba/(b[vcodec!~=?'^(none|vp0?8)'][aspect_ratio<1][width<=720]/b[vcodec!~=?'^(none|vp0?8)'][height<=720])/bv*[vcodec!~=?'^(none|vp0?8)'][height<=?720]+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/bv*[vcodec!~=?'^(none|vp0?8)'][height<=?720]+ba/b[vcodec!~=?'^(none|vp0?8)'][height<=?720]",
			container: "mp4",
		},
		{
			name:      "compatible mp4",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMP4H264},
			selector:  "bv*[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/b[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']",
			container: "mp4",
		},
		{
			name:      "720p compatible mp4",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerMP4H264, MaxHeight: 720},
			selector:  "(bv*[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][aspect_ratio<1][width<=720]/bv*[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][height<=720])+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/(b[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][aspect_ratio<1][width<=720]/b[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][height<=720])/bv*[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][height<=?720]+ba[acodec~='^(aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)']/b[vcodec~='^(avc|[hx]264)'][acodec~='^(none|aac|mp4a([.]67|[.]40([.](0?[1-5]|29|42))?)?$)'][height<=?720]",
			container: "mp4",
		},
		{
			name:      "best webm",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerWebM},
			selector:  "bv*[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)']+ba[acodec~='^(opus|vorbis)']/b[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)']/b[ext=webm][vcodec!~=?'^none']",
			container: "webm",
		},
		{
			name:      "1440p webm",
			request:   ytdlp.DownloadRequest{Container: domain.VideoContainerWebM, MaxHeight: 1440},
			selector:  "(bv*[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][aspect_ratio<1][width<=1440]/bv*[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=1440])+ba[acodec~='^(opus|vorbis)']/(b[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][aspect_ratio<1][width<=1440]/b[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=1440])/(b[ext=webm][vcodec!~=?'^none'][aspect_ratio<1][width<=1440]/b[ext=webm][vcodec!~=?'^none'][height<=1440])/bv*[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=?1440]+ba[acodec~='^(opus|vorbis)']/b[vcodec~='^(av0?1|vp0?[89])'][acodec~=?'^(none|opus|vorbis)'][height<=?1440]/b[ext=webm][vcodec!~=?'^none'][height<=?1440]",
			container: "webm",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := test.request
			request.URL = "https://example.test/video"
			request.Mode = domain.MediaModeVideo
			request.OutputDir = "/tmp/out"

			args, err := ytdlp.BuildCommand(request)
			if err != nil {
				t.Fatal(err)
			}
			assertContainsSequence(t, args, "-f", test.selector)
			assertContainsSequence(t, args, "--merge-output-format", test.container)
		})
	}
}

func TestBuildVideoDefaultsToMKV(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeVideo,
		OutputDir: "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--merge-output-format", "mkv")
}

func TestBuildManualMuxedFormat(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:           "https://example.test/video",
		Mode:          domain.MediaModeVideo,
		OutputDir:     "/tmp/out",
		MuxedFormatID: "18",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-f", "18")
	assertLacks(t, args, "--merge-output-format")
}

func TestBuildManualSplitFormat(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:           "https://example.test/video",
		Mode:          domain.MediaModeVideo,
		OutputDir:     "/tmp/out",
		VideoFormatID: "137",
		AudioFormatID: "140",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-f", "137+140")
}

func TestBuildManualSplitHonoursExplicitContainer(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:           "https://example.test/video",
		Mode:          domain.MediaModeVideo,
		OutputDir:     "/tmp/out",
		VideoFormatID: "137",
		AudioFormatID: "140",
		Container:     domain.VideoContainerMKV,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--merge-output-format", "mkv")
	assertContainsSequence(t, args, "--remux-video", "mkv")
}

func TestBuildRejectsIncompleteManualSelection(t *testing.T) {
	base := ytdlp.DownloadRequest{
		URL:       "https://example.test/video",
		Mode:      domain.MediaModeVideo,
		OutputDir: "/tmp/out",
	}

	onlyVideo := base
	onlyVideo.VideoFormatID = "137"
	if _, err := ytdlp.BuildCommand(onlyVideo); err == nil {
		t.Fatal("a video-only manual selection needs an audio stream")
	}

	onlyAudio := base
	onlyAudio.AudioFormatID = "140"
	if _, err := ytdlp.BuildCommand(onlyAudio); err == nil {
		t.Fatal("a manual audio stream alone is not a video selection")
	}

	conflicting := base
	conflicting.MuxedFormatID = "18"
	conflicting.VideoFormatID = "137"
	conflicting.AudioFormatID = "140"
	if _, err := ytdlp.BuildCommand(conflicting); err == nil {
		t.Fatal("muxed and split selections must not be combined")
	}
}

func TestBuildAudioSelectors(t *testing.T) {
	tests := []struct {
		name     string
		format   domain.AudioFormat
		expected []string
		lacks    string
	}{
		{
			name:     "source",
			format:   domain.AudioFormatSource,
			expected: []string{"-x", "--audio-format", "best"},
		},
		{
			name:     "empty defaults to source",
			format:   "",
			expected: []string{"-x", "--audio-format", "best"},
		},
		{
			name:     "opus",
			format:   domain.AudioFormatOpus,
			expected: []string{"-x", "--audio-format", "opus"},
		},
		{
			name:     "m4a",
			format:   domain.AudioFormatM4A,
			expected: []string{"-x", "--audio-format", "m4a"},
		},
		{
			name:     "flac",
			format:   domain.AudioFormatFLAC,
			expected: []string{"-x", "--audio-format", "flac"},
		},
		{
			name:     "wav skips thumbnail embedding",
			format:   domain.AudioFormatWAV,
			expected: []string{"-x", "--audio-format", "wav", "--embed-metadata"},
			lacks:    "--embed-thumbnail",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
				URL:         "https://example.test/video",
				Mode:        domain.MediaModeAudio,
				AudioFormat: test.format,
				OutputDir:   "/tmp/out",
			})
			if err != nil {
				t.Fatal(err)
			}
			// Sound that is in the format already comes first: it is copied, not encoded again.
			selector := args[slices.Index(args, "-f")+1]
			prefers := test.format != domain.AudioFormatSource && test.format != ""
			if !strings.HasSuffix(selector, "ba/b") || strings.HasPrefix(selector, "ba[acodec") != prefers {
				t.Fatalf("selector for %s = %q", test.format, selector)
			}
			assertContainsSequence(t, args, test.expected...)
			if test.lacks != "" {
				assertLacks(t, args, test.lacks)
			}
		})
	}
}

func TestBuildManualAudioStream(t *testing.T) {
	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:           "https://example.test/video",
		Mode:          domain.MediaModeAudio,
		OutputDir:     "/tmp/out",
		AudioFormatID: "251",
	})
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-f", "251")
	assertContainsSequence(t, args, "-x", "--audio-format", "best")
	assertContainsSequence(t, args, "--embed-metadata")
	assertContainsSequence(t, args, "--embed-thumbnail")
	assertContainsSequence(t, args, "--convert-thumbnails", "jpg", "--ppa", "ThumbnailsConvertor+ffmpeg_o:-q:v 2")
}

func TestSoundIsConvertedWithoutHiddenLosses(t *testing.T) {
	build := func(format domain.AudioFormat, codec string) []string {
		t.Helper()
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: "https://example.test/track", Mode: domain.MediaModeAudio, OutputDir: "/tmp/out", AudioFormat: format,
			Streams: []ytdlp.Format{{AudioCodec: codec}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return args
	}

	// yt-dlp would make a small MP3 out of Dolby sound and call it the best.
	dolby := build(domain.AudioFormatSource, "ec-3")
	assertContainsSequence(t, dolby, "--remux-video", "mka", "--ppa", "VideoRemuxer+ffmpeg_o:-vn")
	assertLacks(t, dolby, "-x")
	for _, codec := range []string{"mp4a.40.2", "opus", "flac", ""} {
		assertContainsSequence(t, build(domain.AudioFormatSource, codec), "-x", "--audio-format", "best", "--audio-quality", "0")
	}

	assertContainsSequence(t, build(domain.AudioFormatOpus, "ec-3"), "--audio-quality", "160K", "--ppa", "ExtractAudio+ffmpeg_o:-af aformat=channel_layouts=7.1|5.1|stereo|mono")
	assertContainsSequence(t, build(domain.AudioFormatWAV, "flac"), "--ppa", "ExtractAudio+ffmpeg_o:-c:a pcm_s24le")
	if slices.Contains(build(domain.AudioFormatWAV, "opus"), "ExtractAudio+ffmpeg_o:-c:a pcm_s24le") {
		t.Fatal("lossy sound gains nothing from 24 bits")
	}
}

func TestAnAddressIsWrittenOnlyWhenItIsThatOfAPage(t *testing.T) {
	for _, request := range []ytdlp.DownloadRequest{
		{Mode: domain.MediaModeAudio}, {Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatM4A},
		{Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatMP3}, {Mode: domain.MediaModeVideo, Container: domain.VideoContainerMP4},
		{Mode: domain.MediaModeVideo, MuxedFormatID: "18"},
	} {
		request.URL, request.OutputDir = "https://example.test/a.m3u8?token=secret", "/tmp/out"
		args, err := ytdlp.BuildCommand(request)
		if err != nil {
			t.Fatal(err)
		}
		rules, last := 0, ""
		for index, arg := range args {
			if arg != "--parse-metadata" {
				continue
			}
			last = args[index+1]
			if strings.Contains(last, "%(webpage_url") {
				rules++
				if !strings.Contains(last, `^(?!Generic\|)`) || !strings.Contains(last, `(?!\S*/s-\w{8,})`) {
					t.Fatalf("the rule %q lets an address through that opens the media for anyone", last)
				}
			}
		}
		if rules != 1 || !strings.HasPrefix(last, ":(?P<webpage_url>)") {
			t.Fatalf("%d rules read the address, and the last rule is %q", rules, last)
		}
	}
}

func TestPlainLinksDoNotShareAName(t *testing.T) {
	id := func(url, site string) string {
		t.Helper()
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: url, ID: "video", Site: site, Mode: domain.MediaModeVideo, Container: domain.VideoContainerMKV, OutputDir: "/tmp/out",
		})
		if err != nil {
			t.Fatal(err)
		}
		for index, arg := range args {
			if arg == "--parse-metadata" && strings.HasPrefix(args[index+1], "id-") {
				return args[index+1]
			}
		}
		return ""
	}
	first, second := id("https://example.test/ep1/video.mp4", "Generic"), id("https://example.test/ep2/video.mp4", "Generic")
	if first == "" || first == second || first != id("https://example.test/ep1/video.mp4", "Generic") {
		t.Fatalf("two films behind two links are named by %q and %q", first, second)
	}
	if other := id("https://example.test/ep1/video", "Example"); other != "" {
		t.Fatalf("an item with an ID of its own is named by %q", other)
	}
}

func TestACoverGoesWhereItWasAskedFor(t *testing.T) {
	build := func(mode domain.MediaMode, use domain.CoverUse, format domain.AudioFormat) []string {
		t.Helper()
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: "https://example.test/track", Mode: mode, OutputDir: "/tmp/out", AudioFormat: format, Cover: use,
		})
		if err != nil {
			t.Fatal(err)
		}
		return args
	}
	const both = "after_move:__CAXXXD_COVER__%(thumbnails.-1.filepath)j"

	for _, test := range []struct {
		name          string
		use           domain.CoverUse
		format        domain.AudioFormat
		inside, apart bool
	}{
		{"inside", domain.CoverInside, domain.AudioFormatSource, true, false},
		{"both", domain.CoverBoth, domain.AudioFormatMP3, true, true},
		{"none", domain.CoverNone, domain.AudioFormatM4A, false, false},
		{"beside a WAV, which cannot hold one", domain.CoverBoth, domain.AudioFormatWAV, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := build(domain.MediaModeAudio, test.use, test.format)
			if slices.Contains(args, "--embed-thumbnail") != test.inside {
				t.Fatalf("inside is %v, want %v: %q", !test.inside, test.inside, args)
			}
			if slices.Contains(args, "--write-thumbnail") != test.apart || slices.Contains(args, both) != (test.inside || test.apart) {
				t.Fatalf("as a file is not %v: %q", test.apart, args)
			}
		})
	}

	alone := build(domain.MediaModeCover, "", "")
	assertContainsSequence(t, alone, "--skip-download", "--ignore-no-formats-error", "--write-thumbnail")
	assertContainsSequence(t, alone, "--print", "after_video:__CAXXXD_COVER__%(thumbnails.-1.filepath)j")
	if output := alone[slices.Index(alone, "-o")+1]; !strings.Contains(output, "[cover]") {
		t.Fatalf("a cover is named like the file it belongs to: %q", output)
	}
}

func TestTheOriginalOfACoverIsAskedForWhereASiteKeepsIt(t *testing.T) {
	helper := func(site string, mode domain.MediaMode, use domain.CoverUse, listed bool) string {
		t.Helper()
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: "https://example.test/track", Site: site, Mode: mode, OutputDir: "/tmp/out",
			AudioFormat: domain.AudioFormatMP3, Container: domain.VideoContainerMKV, Cover: use, ListedCover: listed,
		})
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(args, "--use-postprocessor"); at >= 0 {
			return args[at+1]
		}
		return ""
	}
	for _, test := range []struct {
		name   string
		got    string
		wanted string
	}{
		{"alone, of any size", helper("Bandcamp", domain.MediaModeCover, "", false), "CaxxxdCover:when=pre_process;limit=0"},
		{"inside a song, of a size it can carry", helper("BandcampAlbum", domain.MediaModeAudio, domain.CoverInside, false), "CaxxxdCover:when=pre_process;limit=10485760"},
		{"a song without a cover", helper("Youtube", domain.MediaModeAudio, domain.CoverNone, false), ""},
		{"a video", helper("Youtube", domain.MediaModeVideo, "", false), ""},
		{"another site", helper("Soundcloud", domain.MediaModeCover, "", false), ""},
		{"a yt-dlp that cannot take the helper", helper("Youtube", domain.MediaModeCover, "", true), ""},
	} {
		if test.got != test.wanted {
			t.Errorf("%s: %q, want %q", test.name, test.got, test.wanted)
		}
	}
}

func TestBuildRejectsInvalidRequests(t *testing.T) {
	tests := []struct {
		name    string
		request ytdlp.DownloadRequest
	}{
		{"missing URL", ytdlp.DownloadRequest{Mode: domain.MediaModeVideo, OutputDir: "/tmp/out"}},
		{"missing output dir", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: domain.MediaModeVideo}},
		{"unknown mode", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: "photo", OutputDir: "/tmp/out"}},
		{"unknown container", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: domain.MediaModeVideo, Container: "avi", OutputDir: "/tmp/out"}},
		{"unknown audio format", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: domain.MediaModeAudio, AudioFormat: "aiff", OutputDir: "/tmp/out"}},
		{"negative height", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: domain.MediaModeVideo, MaxHeight: -1, OutputDir: "/tmp/out"}},
		{"invalid section", ytdlp.DownloadRequest{URL: "https://example.test/v", Mode: domain.MediaModeVideo, OutputDir: "/tmp/out", Section: &domain.TimeRange{Start: 10, End: 10}}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ytdlp.BuildCommand(test.request); err == nil {
				t.Fatalf("BuildCommand(%#v) succeeded, want error", test.request)
			}
		})
	}
}

func TestBuildKeepsURLIntactAsSingleArgument(t *testing.T) {
	rawURL := `https://example.test/watch?v=a%20b&list=$(rm -rf /);echo 'x'&t=1|2`

	args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
		URL:       rawURL,
		Mode:      domain.MediaModeVideo,
		Container: domain.VideoContainerMKV,
		OutputDir: "/tmp/out",
	})
	if err != nil {
		t.Fatal(err)
	}

	if args[len(args)-1] != rawURL {
		t.Fatalf("final argument = %q, want the URL unchanged", args[len(args)-1])
	}
	occurrences := 0
	for _, arg := range args {
		if arg == rawURL {
			occurrences++
		}
	}
	if occurrences != 1 {
		t.Fatalf("URL appears %d times, want exactly once", occurrences)
	}
}

func TestAPlaylistItemWithNothingSmallEnoughIsStillSaved(t *testing.T) {
	request := ytdlp.DownloadRequest{
		URL: "https://example.test/list", OutputDir: "/tmp/out", Playlist: true,
		Mode: domain.MediaModeVideo, Container: domain.VideoContainerMKV, MaxHeight: 720,
	}
	args, err := ytdlp.BuildCommand(request)
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "-f", "(bv*[aspect_ratio<1][width<=720]/bv*[height<=720])+ba"+
		"/(b[vcodec!~=?'^none'][aspect_ratio<1][width<=720]/b[vcodec!~=?'^none'][height<=720])"+
		"/bv*[height<=?720]+ba/b[vcodec!~=?'^none'][height<=?720]"+
		"/wv*+ba/w[vcodec!~=?'^none']")
}

func TestALiveStreamIsWrittenAsItArrives(t *testing.T) {
	request := ytdlp.DownloadRequest{URL: "https://a.test/live", ID: "abc", OutputDir: t.TempDir(), Mode: domain.MediaModeVideo,
		Container: domain.VideoContainerMKV, Live: true, Began: time.Date(2026, 12, 24, 10, 5, 9, 0, time.Local)}
	args, err := ytdlp.BuildCommand(request)
	if err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--downloader-args", "ffmpeg_o:-flush_packets 1 -loglevel warning")
	if name := args[slices.Index(args, "-o")+1]; !strings.Contains(name, " 2026-12-24 10_05_09 [") {
		t.Fatalf("two recordings of one minute would share the name %q", name)
	}
	if strings.Contains(strings.Join(args, " "), "--match-filters") {
		t.Fatalf("a recording has a condition: %q", args)
	}
	request.StillLive = true
	if args, err = ytdlp.BuildCommand(request); err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--match-filters", "is_live")
}

// The rules for the title are read by yt-dlp, so they are tried with the real one.
func TestTheNameOfARecordingAlwaysSaysWhenItBegan(t *testing.T) {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		t.Skip("yt-dlp is not installed")
	}
	for _, title := range []string{"A talk", strings.Repeat("Прямой эфир ", 20), strings.Repeat("🎵", 120), "In 2026-12-24 10:05 and later"} {
		folder := t.TempDir()
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{URL: "https://a.test/live", ID: "abc", OutputDir: folder,
			Mode: domain.MediaModeAudio, Live: true, Began: time.Date(2026, 12, 24, 10, 5, 9, 0, time.Local)})
		if err != nil {
			t.Fatal(err)
		}
		item, err := json.Marshal(map[string]any{"id": "abc", "title": title, "extractor": "x", "extractor_key": "X", "is_live": true, "url": "https://a.test/x.m4a", "ext": "m4a", "vcodec": "none"})
		if err != nil {
			t.Fatal(err)
		}
		saved := filepath.Join(t.TempDir(), "item.json")
		if err := os.WriteFile(saved, item, 0o600); err != nil {
			t.Fatal(err)
		}
		said, err := exec.Command("yt-dlp", append(args[:len(args)-1], "--simulate", "--quiet", "--print", "NAME%(filename)s", "--load-info-json", saved)...).Output()
		if err != nil {
			t.Fatal(err)
		}
		_, name, _ := strings.Cut(string(said), "NAME")
		name = filepath.Base(strings.TrimSpace(name))
		start, rest, dated := strings.Cut(name, " 2026-12-24 10_05_09 [abc] [audio].")
		if !dated || rest != "m4a" || start == "" || !strings.HasPrefix(strings.ReplaceAll(title, ":", "_"), start) {
			t.Errorf("%q is recorded as %q", title, name)
		}
		if units := len(utf16.Encode([]rune(name))); units > 230 {
			t.Errorf("%d units leave no room for what yt-dlp adds to %q", units, name)
		}
	}
}
