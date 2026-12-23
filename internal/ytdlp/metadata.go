// Package ytdlp is the only place in caxxxd that knows how to talk to yt-dlp.
// Everything it learns arrives as structured output: JSON metadata and
// prefixed progress templates. Human-readable console text is never parsed.
package ytdlp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// RawInfo mirrors the subset of `yt-dlp --dump-single-json` caxxxd needs.
type RawInfo struct {
	RawFormat
	Type              string                   `json:"_type"`
	Entries           []json.RawMessage        `json:"entries"`
	URL               string                   `json:"url"`
	ID                string                   `json:"id"`
	Title             string                   `json:"title"`
	Uploader          string                   `json:"uploader"`
	Channel           string                   `json:"channel"`
	Extractor         string                   `json:"extractor"`
	ExtractorKey      string                   `json:"extractor_key"`
	Duration          float64                  `json:"duration"`
	WebpageURL        string                   `json:"webpage_url"`
	Thumbnail         string                   `json:"thumbnail"`
	Formats           []RawFormat              `json:"formats"`
	Subtitles         map[string][]RawSubtitle `json:"subtitles"`
	AutomaticCaptions map[string][]RawSubtitle `json:"automatic_captions"`
}

// isList reports whether the link stands for several items.
func (r RawInfo) isList() bool {
	return r.Type == "playlist" || r.Type == "multi_video"
}

// rawItem is an entry of a list. Only what tells entries apart is read at once:
// yt-dlp does not check the rest of an entry it has not opened.
type rawItem struct {
	Type  string `json:"_type"`
	IEKey string `json:"ie_key"`
	// ID is a number on some sites.
	ID       json.RawMessage `json:"id"`
	position int
	payload  json.RawMessage
}

// within says how to ask yt-dlp for this one item of the list. It checks the ID
// before it opens an item, so one that opened under another ID has only its place
// to go by.
func (r rawItem) within(opened string) ListItem {
	item := ListItem{Position: r.position}
	var id string
	if err := json.Unmarshal(r.ID, &id); err != nil {
		id = string(r.ID)
	}
	if id == opened {
		item.ID = opened
	}
	return item
}

// opened reports whether an entry came with everything about it, rather than
// as an address or as another list.
func (r rawItem) opened() bool {
	return r.Type == "" || r.Type == "video"
}

// items returns what a list holds, without the gaps yt-dlp leaves for items it
// could not read, and whether any of them may be a list as well: yt-dlp names
// the extractor of an address it knows to be a single item.
func (r RawInfo) items() (items []rawItem, nested bool, err error) {
	for index, payload := range r.Entries {
		item := &rawItem{position: index + 1, payload: payload}
		if err := json.Unmarshal(payload, &item); err != nil {
			return nil, false, fmt.Errorf("decode metadata: %w", err)
		}
		if item == nil {
			continue
		}
		items = append(items, *item)
		nested = nested || !item.opened() && item.IEKey == ""
	}
	return items, nested, nil
}

func (r rawItem) info() (RawInfo, error) {
	var raw RawInfo
	if err := json.Unmarshal(r.payload, &raw); err != nil {
		return RawInfo{}, fmt.Errorf("decode metadata: %w", err)
	}
	return raw, nil
}

// site names the site of a list. Its extractor is called after the kind of page
// as well, such as "soundcloud:set".
func (r RawInfo) site() string {
	name, _, _ := strings.Cut(r.Extractor, ":")
	if name == "" {
		return r.ExtractorKey
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

func (r RawInfo) author() string {
	if r.Uploader != "" {
		return r.Uploader
	}
	return r.Channel
}

// RawSubtitle is deliberately limited to public display metadata. Subtitle
// URLs can be signed credentials and must never leave yt-dlp's JSON payload.
type RawSubtitle struct {
	Extension string `json:"ext"`
	Name      string `json:"name"`
}

// RawFormat mirrors one entry of the JSON `formats` array.
type RawFormat struct {
	ID              string  `json:"format_id"`
	Extension       string  `json:"ext"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	FPS             float64 `json:"fps"`
	VideoCodec      string  `json:"vcodec"`
	AudioCodec      string  `json:"acodec"`
	TotalBitrate    float64 `json:"tbr"`
	VideoBitrate    float64 `json:"vbr"`
	AudioBitrate    float64 `json:"abr"`
	AudioSampleRate int     `json:"asr"`
	FileSize        int64   `json:"filesize"`
	ApproxFileSize  int64   `json:"filesize_approx"`
}

// MediaInfo is the normalized description of one media item or of a playlist. A
// playlist has no formats or subtitles: every item in it has its own.
type MediaInfo struct {
	ID           string
	Title        string
	Uploader     string
	Platform     string
	Duration     float64
	WebpageURL   string
	ThumbnailURL string
	Formats      []Format
	Subtitles    []SubtitleTrack

	// SoundOnly means there is no picture to be had. For a playlist it is a guess
	// from the site or from the first item.
	SoundOnly bool

	Playlist bool
	// Items is how many entries the playlist has, and Nested whether some of
	// them may be playlists themselves, with a number of their own.
	Items  int
	Nested bool

	// ListItem is set for a single item whose link is that of a list.
	ListItem ListItem
}

// ListItem picks one item out of the list a link stands for. The list can grow
// between the lookup and the download, so the ID says which item is meant where
// it can, and the place from one, as yt-dlp counts, where it cannot.
type ListItem struct {
	Position int
	ID       string
}

// SubtitleTrack is one language/source choice offered to the user.
type SubtitleTrack struct {
	Language  string
	Name      string
	Automatic bool
}
