package ytdlp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"sort"
	"strconv"

	"github.com/ballisarium/caxxxd/internal/process"
)

// ErrNoFormats means yt-dlp understood the page but offered nothing to download.
var ErrNoFormats = errors.New("no downloadable formats")

// OutputRunner runs a command and returns its standard output.
type OutputRunner interface {
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecOutputRunner is the real implementation. Arguments are passed as a slice
// so no shell ever sees the URL.
type ExecOutputRunner struct{}

// Output implements OutputRunner.
func (ExecOutputRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	process.ConfigureGroup(cmd)
	finished := make(chan struct{})
	cmd.Cancel = func() error {
		err := process.TerminateGroup(cmd)
		go escalate(cmd, finished)
		return err
	}
	cmd.WaitDelay = waitGrace
	payload, err := cmd.Output()
	close(finished)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return payload, err
}

// Client fetches metadata for one link: a single media item or a playlist.
type Client struct {
	Binary        string
	Runner        OutputRunner
	CookieBrowser string
	ConfigFile    string
}

// NewClient returns a Client that shells out to the given yt-dlp binary.
func NewClient(binary string) Client {
	return Client{Binary: binary, Runner: ExecOutputRunner{}}
}

// Fetch loads and normalizes metadata for rawURL.
func (c Client) Fetch(ctx context.Context, rawURL string) (MediaInfo, error) {
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return MediaInfo{}, errors.New("invalid URL")
	}

	args, err := CookieArgs(c.CookieBrowser)
	if err != nil {
		return MediaInfo{}, err
	}
	if c.ConfigFile != "" {
		args = append(args, "--config-locations", c.ConfigFile)
	}
	args = append(args,
		"--dump-single-json",
		"--no-warnings",
		"--no-playlist",
		"--write-subs",
		"--write-auto-subs",
	)

	// A list is only listed: opening every item in it could take minutes.
	raw, err := c.dump(ctx, append(slices.Clone(args), "--flat-playlist", rawURL))
	if err != nil {
		return MediaInfo{}, err
	}
	if !raw.isList() {
		return describeItem(raw)
	}
	items, nested, err := raw.items()
	if err != nil {
		return MediaInfo{}, err
	}
	if len(items) == 0 {
		return MediaInfo{}, ErrNoFormats
	}

	single := len(items) == 1 && !nested
	if soundSites[raw.site()] && !single {
		return describeList(raw, len(items), nested, true), nil
	}

	// The first item says what the others are likely to be. When it cannot be
	// opened nothing is known of them, but they may still be there.
	position := strconv.Itoa(items[0].position)
	first, err := c.firstItem(ctx, items[0], append(args, "--playlist-items", position, rawURL))
	if ctx.Err() != nil {
		return MediaInfo{}, ctx.Err()
	}
	if single {
		first.ListItem = items[0].within(first.ID)
		return first, err
	}
	return describeList(raw, len(items), nested, first.SoundOnly), nil
}

// soundSites have sound and nothing else, so nothing in a list of theirs has to
// be opened to know it.
var soundSites = map[string]bool{"Soundcloud": true, "Bandcamp": true, "Mixcloud": true, "Audiomack": true}

func (c Client) dump(ctx context.Context, args []string) (RawInfo, error) {
	payload, err := c.Runner.Output(ctx, c.Binary, args...)
	if err != nil {
		return RawInfo{}, fmt.Errorf("fetch metadata: %w", err)
	}
	var raw RawInfo
	if err := json.Unmarshal(payload, &raw); err != nil {
		return RawInfo{}, fmt.Errorf("decode metadata: %w", err)
	}
	return raw, nil
}

// firstItem describes the first item of a list, asking yt-dlp to open it unless
// the list came with everything about it.
func (c Client) firstItem(ctx context.Context, item rawItem, args []string) (MediaInfo, error) {
	var (
		raw RawInfo
		err error
	)
	if item.opened() {
		raw, err = item.info()
	} else {
		raw, err = c.dump(ctx, args)
	}
	for err == nil && raw.isList() {
		var items []rawItem
		if items, _, err = raw.items(); err != nil {
			break
		}
		if len(items) == 0 {
			return MediaInfo{}, ErrNoFormats
		}
		raw, err = items[0].info()
	}
	if err != nil {
		return MediaInfo{}, err
	}
	return describeItem(raw)
}

func describeList(raw RawInfo, items int, nested, soundOnly bool) MediaInfo {
	title := sanitize(raw.Title)
	if title == "" {
		title = "Playlist"
	}
	return MediaInfo{
		ID:           sanitize(raw.ID),
		Title:        title,
		Uploader:     sanitize(raw.author()),
		Platform:     sanitize(raw.site()),
		Duration:     raw.Duration,
		WebpageURL:   raw.WebpageURL,
		ThumbnailURL: raw.Thumbnail,
		SoundOnly:    soundOnly,
		Playlist:     true,
		Items:        items,
		Nested:       nested,
	}
}

func describeItem(raw RawInfo) (MediaInfo, error) {
	if len(raw.Formats) == 0 && raw.URL != "" {
		if raw.RawFormat.ID == "" {
			raw.RawFormat.ID = "http"
		}
		raw.Formats = []RawFormat{raw.RawFormat}
	}
	formats := NormalizeFormats(raw.Formats)
	subtitles := normalizeSubtitles(raw.Subtitles, raw.AutomaticCaptions)
	if len(formats) == 0 && len(subtitles) == 0 {
		return MediaInfo{}, ErrNoFormats
	}

	// Everything below is drawn on a terminal, and all of it was written by
	// whoever uploaded the media.
	return MediaInfo{
		ID:           sanitize(raw.ID),
		Title:        sanitize(raw.Title),
		Uploader:     sanitize(raw.author()),
		Platform:     sanitize(raw.ExtractorKey),
		Duration:     raw.Duration,
		WebpageURL:   raw.WebpageURL,
		ThumbnailURL: raw.Thumbnail,
		Formats:      formats,
		Subtitles:    subtitles,
		SoundOnly: len(formats) > 0 &&
			len(FormatsByKind(formats, FormatKindMuxed, FormatKindVideo)) == 0,
	}, nil
}

func normalizeSubtitles(manual, automatic map[string][]RawSubtitle) []SubtitleTrack {
	tracks := make([]SubtitleTrack, 0, len(manual)+len(automatic))
	appendTracks := func(source map[string][]RawSubtitle, generated bool) {
		languages := make([]string, 0, len(source))
		for language := range source {
			if language != "live_chat" && language != "" && len(source[language]) > 0 {
				languages = append(languages, language)
			}
		}
		sort.Strings(languages)
		for _, language := range languages {
			name := sanitize(source[language][0].Name)
			if name == "" {
				name = sanitize(language)
			}
			tracks = append(tracks, SubtitleTrack{
				Language:  sanitize(language),
				Name:      name,
				Automatic: generated,
			})
		}
	}

	appendTracks(manual, false)
	appendTracks(automatic, true)
	return tracks
}
