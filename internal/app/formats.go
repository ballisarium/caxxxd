package app

import (
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// streamTable is the shape of the stream table at a given width.
//
// The rows are menu options, and a menu option that does not fit wraps. That
// breaks the menu rather than merely looking untidy: pterm redraws it by
// counting newlines, not by asking where the terminal folded a line, so a
// wrapped row leaves its overflow on screen as the selection moves.
type streamTable struct {
	headings []string
	widths   []int
	compact  bool
	hideKind bool
}

// The widest layout, and what it needs: seven padded columns, one separator
// between each pair, the extension at the end, and the two columns the menu
// spends on its selector.
var fullTable = streamTable{
	headings: []string{"ID", "TYPE", "RESOLUTION", "FPS", "CODEC", "BITRATE", "SIZE", "EXT"},
	widths:   []int{8, 6, 11, 4, 12, 11, 10, 0},
}

// The narrow layout keeps what identifies a stream and what it costs, and
// drops what can be inferred or lived without.
var compactTable = streamTable{
	headings: []string{"ID", "TYPE", "RESOLUTION", "SIZE", "EXT"},
	widths:   []int{8, 6, 11, 10, 0},
	compact:  true,
}

var narrowTable = streamTable{
	headings: []string{"ID", "RESOLUTION", "SIZE", "EXT"},
	widths:   []int{8, 10, 10, 0},
	compact:  true,
	hideKind: true,
}

// selectorRoom is the two columns the menu draws its selector in, plus the one
// the heading is indented by.
const selectorRoom = 3

// tableFor picks the widest layout that fits.
func tableFor(width int) streamTable {
	if width >= fullTable.minimumWidth() {
		return fullTable
	}
	if width >= compactTable.minimumWidth() {
		return compactTable
	}
	return narrowTable
}

// minimumWidth is the narrowest terminal this layout can be drawn in without
// a row wrapping.
func (t streamTable) minimumWidth() int {
	total := selectorRoom + len(t.widths) - 1
	for _, width := range t.widths {
		total += width
	}
	// The last column carries no width of its own; four is enough for "webm".
	return total + 4
}

// streamHeader labels the columns of the stream table.
//
// The menu prefixes every row with two columns, either its selector or the
// blank that stands in for it, and Accent adds one column of its own, so the
// heading carries a single space to land under the same letters.
func (t streamTable) header() string {
	return " " + ui.Cells(t.headings, t.widths)
}

// row describes one stream in the columns this layout has.
func (t streamTable) row(format ytdlp.Format) string {
	size, approximate := format.EffectiveSize()

	cells := []string{ui.Truncate(format.ID, 8)}
	if !t.hideKind {
		cells = append(cells, kindLabel(format.Kind))
	}
	picture := 0
	if !t.hideKind {
		picture = 1
	}
	cells = append(cells, ui.Truncate(resolutionLabel(format), t.widths[picture+1]))
	if !t.compact {
		cells = append(cells,
			fpsLabel(format),
			ui.Truncate(codecLabel(format), 12),
			bitrateLabel(format),
		)
	}
	cells = append(cells, ui.FormatSize(size, approximate), format.Extension)

	return ui.Cells(cells, t.widths)
}

// streamChoices turns streams into menu rows whose columns line up.
// Type-to-search matches against every column, including the ones the window has
// no room for, so what it finds does not depend on the width.
func streamChoices(formats []ytdlp.Format, table streamTable) []Choice {
	choices := make([]Choice, 0, len(formats)+1)
	for _, format := range formats {
		choices = append(choices, Choice{Label: table.row(format), Search: fullTable.row(format) + " " + spokenCodecs(format) + " " + format.Note})
	}
	return choices
}

// spokenCodecs are the names people type for the codecs of a stream: H.264 is
// "avc1" in the table, and "h264" as often as not.
func spokenCodecs(format ytdlp.Format) string {
	names := codecName(format.VideoCodec) + " " + codecName(format.AudioCodec)
	return names + " " + strings.ReplaceAll(names, ".", "")
}

func resolutionLabel(format ytdlp.Format) string {
	if format.Height <= 0 {
		// A row has no room for the end of the ID, which is what tells them apart.
		switch {
		case format.Preview:
			return "preview"
		case format.Language != "":
			return "audio " + format.Language
		default:
			return "audio only"
		}
	}
	if format.Width <= 0 {
		return strconv.Itoa(format.Height) + "p"
	}
	return strconv.Itoa(format.Width) + "x" + strconv.Itoa(format.Height)
}

func fpsLabel(format ytdlp.Format) string {
	if format.FPS <= 0 {
		return "—"
	}
	return strconv.FormatFloat(format.FPS, 'f', 0, 64)
}

func kindLabel(kind ytdlp.FormatKind) string {
	if kind == ytdlp.FormatKindMuxed {
		return "both"
	}
	return string(kind)
}

func codecLabel(format ytdlp.Format) string {
	switch format.Kind {
	case ytdlp.FormatKindAudio:
		return shortCodec(format.AudioCodec)
	case ytdlp.FormatKindVideo:
		if isHDR(format) {
			return shortCodec(format.VideoCodec) + " HDR"
		}
		return shortCodec(format.VideoCodec)
	default:
		return shortCodec(format.VideoCodec) + "+" + shortCodec(format.AudioCodec)
	}
}

func isHDR(format ytdlp.Format) bool {
	return format.DynamicRange != "" && format.DynamicRange != "SDR"
}

// shortCodec keeps codec names readable: avc1.640028 is just avc1 to a human.
func shortCodec(codec string) string {
	if codec == "" || codec == "none" {
		return "—"
	}
	if base, _, found := strings.Cut(codec, "."); found {
		return base
	}
	return codec
}

// streamSummary is what a file made of streams will hold, or nothing when the
// site does not say how tall the picture is. The sizes a site reports are for
// the whole item, so a clip goes without.
func streamSummary(streams []ytdlp.Format, whole bool) string {
	var (
		picture     ytdlp.Format
		codecs      []string
		total       int64
		approximate bool
	)
	silent := true
	for _, stream := range streams {
		silent = silent && stream.AudioCodec == "none"
		if stream.Lines() > picture.Lines() {
			picture = stream
		}
		for _, codec := range []string{stream.VideoCodec, stream.AudioCodec} {
			if name := codecName(codec); name != "" {
				codecs = append(codecs, name)
			}
		}
		size, estimate := stream.EffectiveSize()
		whole = whole && size > 0
		total += size
		approximate = approximate || estimate
	}
	if picture.Lines() == 0 {
		return ""
	}

	resolution := strconv.Itoa(picture.Lines()) + "p"
	if picture.FPS > 30.5 {
		resolution += fpsLabel(picture)
	}
	parts := []string{resolution}
	if isHDR(picture) {
		parts = append(parts, "HDR")
	}
	if len(codecs) > 0 {
		parts = append(parts, strings.Join(codecs, " + "))
	}
	if silent {
		parts = append(parts, "no sound")
	}
	if whole {
		parts = append(parts, ui.FormatSize(total, approximate))
	}
	return strings.Join(parts, " · ")
}

// soundSummary is what a site says about its sound: enough to tell how good it is.
func soundSummary(stream ytdlp.Format, whole bool) string {
	var parts []string
	if name := codecName(stream.AudioCodec); name != "" {
		parts = append(parts, name)
	}
	if bitrate := stream.AudioBitrate; bitrate > 0 {
		parts = append(parts, strconv.FormatFloat(bitrate, 'f', 0, 64)+" kbps")
	}
	if rate := stream.AudioSampleRate; rate > 0 {
		parts = append(parts, strconv.FormatFloat(float64(rate)/1000, 'f', -1, 64)+" kHz")
	}
	switch stream.AudioChannels {
	case 0, 2:
		// Two is what everyone expects.
	case 1:
		parts = append(parts, "mono")
	default:
		parts = append(parts, strconv.Itoa(stream.AudioChannels)+" channels")
	}
	// The size of a stream that has a picture in it is not that of the sound.
	if size, approximate := stream.EffectiveSize(); whole && size > 0 && stream.Kind == ytdlp.FormatKindAudio {
		parts = append(parts, ui.FormatSize(size, approximate))
	}
	return strings.Join(parts, " · ")
}

// codecNames are the codecs people know by another name than the one a file
// carries.
var codecNames = map[string]string{
	"avc1": "H.264", "avc3": "H.264", "h264": "H.264", "x264": "H.264",
	"hev1": "HEVC", "hvc1": "HEVC", "h265": "HEVC", "x265": "HEVC", "hevc": "HEVC",
	"av01": "AV1", "av1": "AV1",
	"vp09": "VP9", "vp9": "VP9", "vp08": "VP8", "vp8": "VP8",
	"opus": "Opus", "vorbis": "Vorbis", "flac": "FLAC", "alac": "ALAC",
	"ec-3": "Dolby Digital Plus", "ac-3": "Dolby Digital",
	"mp3": "MP3", "mp4a.6b": "MP3", "mp4a.69": "MP3", "mp4a.40.34": "MP3",
}

// codecName is a codec as people call it, or nothing when it is absent or
// unknown.
func codecName(codec string) string {
	if codec == "" || codec == "none" {
		return ""
	}
	if ytdlp.IsAAC(codec) {
		return "AAC"
	}
	short := strings.ToLower(shortCodec(codec))
	for _, spelling := range []string{strings.ToLower(codec), short} {
		if name, known := codecNames[spelling]; known {
			return name
		}
	}
	return short
}

func bitrateLabel(format ytdlp.Format) string {
	bitrate := format.TotalBitrate
	if bitrate <= 0 {
		bitrate = format.VideoBitrate
	}
	if bitrate <= 0 {
		bitrate = format.AudioBitrate
	}
	if bitrate <= 0 {
		return "—"
	}
	return strconv.FormatFloat(bitrate, 'f', 0, 64) + " kbps"
}
