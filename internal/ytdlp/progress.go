package ytdlp

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// EventKind identifies which structured marker a line carried.
type EventKind int

const (
	EventProgress EventKind = iota
	EventPostProcess
	EventCompletedFile
	EventCover
	EventItem
	// EventName is the name yt-dlp gives the file it is about to download.
	EventName
	// EventLive is an item of a list that is left out because it is live.
	EventLive
)

const progressFieldCount = 6

// Progress is one download progress sample. ETAKnown separates "no estimate
// yet" from "about to finish": yt-dlp reports the first as NA and the second
// as a plain 0, and they mean very different things to someone watching.
type Progress struct {
	Status              string
	DownloadedBytes     int64
	TotalBytes          int64
	EstimatedTotalBytes int64
	SpeedBytes          float64
	ETASeconds          int64
	ETAKnown            bool
}

// Total returns the best known total size and whether one is known at all.
func (p Progress) Total() (int64, bool) {
	if p.TotalBytes > 0 {
		return p.TotalBytes, true
	}
	if p.EstimatedTotalBytes > 0 {
		return p.EstimatedTotalBytes, true
	}
	return 0, false
}

// Fraction returns completion between 0 and 1, or 0 when the total is unknown.
func (p Progress) Fraction() float64 {
	total, known := p.Total()
	if !known || p.DownloadedBytes <= 0 {
		return 0
	}
	if p.DownloadedBytes >= total {
		return 1
	}
	return float64(p.DownloadedBytes) / float64(total)
}

// Event is a recognized line of yt-dlp output.
type Event struct {
	Kind     EventKind
	Progress Progress
	// Stage is what a step of post-processing does, such as "started", and Step
	// its name.
	Stage    string
	Step     string
	FilePath string
	Item     Item
}

// Item is the entry of a playlist that is about to be downloaded. Index counts
// from one. Total is zero when yt-dlp does not know it.
type Item struct {
	Index int
	Total int
	// Position is the place in the list, which stays the same when only a part of
	// the list is downloaded.
	Position int
	ID       string
	Site     string
	Title    string
	// List is the name of the list it is in, which can be one inside another. Two of them
	// can have one name.
	List    string
	ListID  string
	Preview bool
	Live    bool
}

// parseItem reads the JSON behind itemMarker. The title is quoted in it, so one
// with a line break cannot pass for another marker.
func parseItem(payload string) (Item, error) {
	var raw struct {
		Index    int             `json:"playlist_autonumber"`
		Position int             `json:"playlist_index"`
		Total    int             `json:"n_entries"`
		List     string          `json:"playlist_title"`
		ListID   json.RawMessage `json:"playlist_id"`
		FormatID string          `json:"format_id"`
		ID       json.RawMessage `json:"id"`
		Site     string          `json:"extractor_key"`
		Title    string          `json:"title"`
		Live     bool            `json:"is_live"`
	}
	if err := decode([]byte(payload), &raw); err != nil {
		return Item{}, err
	}
	return Item{
		Index: raw.Index, Position: raw.Position, Total: raw.Total,
		ID: idText(raw.ID), Site: raw.Site, Title: sanitize(raw.Title), List: sanitize(raw.List), ListID: idText(raw.ListID),
		Preview: previewID.MatchString(raw.FormatID), Live: raw.Live,
	}, nil
}

// ParseOutputLine recognizes only caxxxd's own markers. Anything else, including
// yt-dlp's regular progress text, is reported as unrecognized.
func ParseOutputLine(line string) (Event, bool) {
	switch {
	case strings.HasPrefix(line, progressMarker):
		fields := strings.Split(strings.TrimPrefix(line, progressMarker), "\t")
		if len(fields) != progressFieldCount {
			return Event{}, false
		}
		eta, etaKnown := parseOptionalInt(fields[5])
		return Event{
			Kind: EventProgress,
			Progress: Progress{
				Status:              fields[0],
				DownloadedBytes:     parseInt(fields[1]),
				TotalBytes:          parseInt(fields[2]),
				EstimatedTotalBytes: parseInt(fields[3]),
				SpeedBytes:          parseFloat(fields[4]),
				ETASeconds:          eta,
				ETAKnown:            etaKnown,
			},
		}, true
	case strings.HasPrefix(line, postProcessMarker):
		stage, step, _ := strings.Cut(strings.TrimPrefix(line, postProcessMarker), "\t")
		return Event{Kind: EventPostProcess, Stage: stage, Step: step}, true
	case strings.HasPrefix(line, fileMarker):
		return pathEvent(EventCompletedFile, strings.TrimPrefix(line, fileMarker))
	case strings.HasPrefix(line, coverMarker):
		// Without a path it says that there is no picture.
		event, _ := pathEvent(EventCover, strings.TrimPrefix(line, coverMarker))
		return event, true
	case strings.HasPrefix(line, itemMarker):
		item, err := parseItem(strings.TrimPrefix(line, itemMarker))
		if err != nil {
			return Event{}, false
		}
		return Event{Kind: EventItem, Item: item}, true
	case strings.HasPrefix(line, nameMarker):
		return pathEvent(EventName, strings.TrimPrefix(line, nameMarker))
	case strings.HasPrefix(line, seenMarker):
		item, err := parseItem(strings.TrimPrefix(line, seenMarker))
		return Event{Kind: EventLive, Item: item}, err == nil && item.Live
	default:
		return Event{}, false
	}
}

// pathEvent reads a path, which comes as a JSON string. It is kept to the letter,
// because it has to find the file: whatever draws it has to clean it first.
func pathEvent(kind EventKind, payload string) (Event, bool) {
	var path string
	if err := json.Unmarshal([]byte(payload), &path); err != nil || path == "NA" {
		path = ""
	}
	return Event{Kind: kind, FilePath: path}, path != ""
}

// parseInt treats missing and malformed values as zero: a bad progress sample
// must never stop a download that is otherwise fine.
func parseInt(value string) int64 {
	parsed, _ := parseOptionalInt(value)
	return parsed
}

// parseOptionalInt also reports whether the field carried a real number. What
// yt-dlp estimates comes with a fraction, which is dropped.
func parseOptionalInt(value string) (int64, bool) {
	if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
		return parsed, true
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(parsed) || math.Abs(parsed) >= math.MaxInt64 {
		return 0, false
	}
	return int64(parsed), true
}

func parseFloat(value string) float64 {
	if value == "" || value == "NA" {
		return 0
	}
	parsed, _ := strconv.ParseFloat(value, 64)
	return parsed
}
