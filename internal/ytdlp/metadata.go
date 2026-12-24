// Package ytdlp is the only place in caxxxd that knows how to talk to yt-dlp.
// Everything it learns arrives as structured output: JSON metadata and
// prefixed progress templates. Human-readable console text is never parsed.
package ytdlp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// decode reads what yt-dlp says. A site can put anything into a field, and one
// that makes no sense is left out rather than taking the rest down with it.
func decode(payload []byte, into any) error {
	err := json.Unmarshal(payload, into)
	var mismatch *json.UnmarshalTypeError
	if err != nil && !errors.As(err, &mismatch) {
		return fmt.Errorf("decode metadata: %w", err)
	}
	return nil
}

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
	Thumbnails        []RawThumbnail           `json:"thumbnails"`
	LiveStatus        string                   `json:"live_status"`
	IsLive            bool                     `json:"is_live"`
	StartTime         float64                  `json:"start_time"`
	Artist            string                   `json:"artist"`
	Album             string                   `json:"album"`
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
	ID           json.RawMessage `json:"id"`
	URL          string          `json:"url"`
	Title        string          `json:"title"`
	ExtractorKey string          `json:"extractor_key"`
	Duration     float64         `json:"duration"`
	position     int
	payload      json.RawMessage
}

// idText reads an ID, which some sites write as a number.
func idText(raw json.RawMessage) string {
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		id = string(raw)
	}
	if id == "null" {
		return ""
	}
	return id
}

// entry is what is known of an item before it is opened.
func (r rawItem) entry() Entry {
	site := r.IEKey
	if site == "" {
		site = r.ExtractorKey
	}
	title := sanitize(r.Title)
	page := ""
	if address, err := url.Parse(r.URL); err == nil && idText(r.ID) == "" {
		page = path.Base(address.Path)
	}
	return Entry{
		Position: r.position, ID: idText(r.ID), Page: page, Site: site, Title: title, Duration: r.Duration,
		Gone: title == "[Private video]" || title == "[Deleted video]",
	}
}

// within says how to ask yt-dlp for this one item of the list. It checks the ID
// before it opens an item, so one that opened under another ID has only its place
// to go by.
func (r rawItem) within(opened string) ListItem {
	item := ListItem{Position: r.position}
	if idText(r.ID) == opened {
		item.ID = opened
	}
	return item
}

// opened reports whether an entry came with everything about it, rather than
// as an address or as another list.
func (r rawItem) opened() bool {
	return r.Type == "" || r.Type == "video"
}

// listSite is an extractor that opens lists, by the way yt-dlp names them.
var listSite = regexp.MustCompile(`(Tab|Playlists?|Set|Albums?|User|Channel|Series|Season|Collections?|List|Category|Course|Search|Artist|Folder)$`)

// items returns what a list holds, without the gaps yt-dlp leaves for items it
// could not read, and whether any of them may be a list as well: yt-dlp names
// the extractor of an address it knows, and most often that of a single item. A podcast feed names
// none, but it gives the length of an episode, which no list has. AsobiChannel, for all
// its name, opens single videos.
func (r RawInfo) items() (items []rawItem, nested bool, err error) {
	for index, payload := range r.Entries {
		item := &rawItem{position: index + 1, payload: payload}
		if err := decode(payload, &item); err != nil {
			return nil, false, err
		}
		if item == nil {
			continue
		}
		items = append(items, *item)
		nested = nested || !item.opened() && item.Duration <= 0 && item.IEKey != "AsobiChannel" && (item.IEKey == "" || listSite.MatchString(item.IEKey))
	}
	return items, nested, nil
}

func (r rawItem) info() (RawInfo, error) {
	var raw RawInfo
	err := decode(r.payload, &raw)
	return raw, err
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

// author is who the item is from. An archive names its uploaders by their e-mail
// address, which is nobody's business.
func (r RawInfo) author() string {
	for _, name := range []string{r.Uploader, r.Channel} {
		if _, err := mail.ParseAddress(name); name != "" && err != nil {
			return name
		}
	}
	return ""
}

// RawThumbnail is an image a site gives with an item, without its address.
type RawThumbnail struct {
	Width  float64
	Height float64
	// Original is the picture as it was uploaded, and Known one that has its original
	// on the same server.
	Original, Known bool
}

// UnmarshalJSON looks at the address and does not keep it.
func (t *RawThumbnail) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID            string `json:"id"`
		URL           string `json:"url"`
		Width, Height float64
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if strings.HasPrefix(raw.URL, "https://i.ytimg.com/") {
		// YouTube says 1920 by 1080 of a still that is 1280 by 720.
		raw.Width, raw.Height = 0, 0
	}
	*t = RawThumbnail{Width: raw.Width, Height: raw.Height, Original: raw.ID == "original", Known: hasOriginal(raw.URL)}
	return nil
}

// RawSubtitle is deliberately limited to public display metadata. Subtitle
// URLs can be signed credentials and must never leave yt-dlp's JSON payload.
type RawSubtitle struct {
	Extension string `json:"ext"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
}

// RawFormat mirrors one entry of the JSON `formats` array. Whole numbers are read
// as fractions, because some sites write them as such.
type RawFormat struct {
	ID              string  `json:"format_id"`
	Extension       string  `json:"ext"`
	Width           float64 `json:"width"`
	Height          float64 `json:"height"`
	FPS             float64 `json:"fps"`
	DynamicRange    string  `json:"dynamic_range"`
	VideoCodec      string  `json:"vcodec"`
	AudioCodec      string  `json:"acodec"`
	Language        string  `json:"language"`
	Protocol        string  `json:"protocol"`
	Note            string  `json:"format_note"`
	TotalBitrate    float64 `json:"tbr"`
	VideoBitrate    float64 `json:"vbr"`
	AudioBitrate    float64 `json:"abr"`
	AudioSampleRate float64 `json:"asr"`
	AudioChannels   float64 `json:"audio_channels"`
	FileSize        float64 `json:"filesize"`
	ApproxFileSize  float64 `json:"filesize_approx"`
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

	// Live means the item is still being broadcast, so it has no end yet.
	Live bool
	// StartTime is the moment the link points at, in seconds.
	StartTime float64
	// Artist and Album are set when the site names them. The uploader is not
	// taken for the artist.
	Artist string
	Album  string
	// Cover is the best image the site gives, when there is one.
	Cover Cover

	// SoundOnly means there is no picture to be had. For a playlist it is a guess
	// from the site or from the first item.
	SoundOnly bool

	Playlist bool
	// Items is how many entries the playlist has, and Nested whether some of
	// them may be playlists themselves, with a number of their own.
	Items  int
	Nested bool
	// Entries are the items as the list names them.
	Entries []Entry

	// ListItem is set for a single item whose link is that of a list.
	ListItem ListItem
}

// Entry is an item of a list that has not been opened.
type Entry struct {
	Position int
	ID       string
	// Page is the end of the address of an entry without an ID. The list it opens may
	// have that for an ID.
	Page     string
	Site     string
	Title    string
	Duration float64
	// Gone means the list itself says the item cannot be had any more.
	Gone bool
}

// Cover is an image that comes with an item. The size is zero when the site does
// not say, as it does not of an original.
type Cover struct {
	Found, Original bool
	Width           int
	Height          int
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
	// Language is the code yt-dlp knows the track by.
	Language  string
	Name      string
	Automatic bool
	// Original captions are made from what is said, and Translated ones by a
	// machine from another track. Both are set only when that is known.
	Original   bool
	Translated bool
}
