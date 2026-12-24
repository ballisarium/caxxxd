package ytdlp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ballisarium/caxxxd/internal/domain"
)

var (
	// ErrNoSpeech means a track is fine but holds no text in the chosen time
	// range or, without a range, no text at all.
	ErrNoSpeech = errors.New("subtitles contain no speech")

	// ErrSubtitleEncoding means the text is in an encoding the file does not name,
	// so saving it would save damaged text.
	ErrSubtitleEncoding = errors.New("subtitles are not in UTF-8 or UTF-16")
)

var (
	// srtTiming is as forgiving as players are about hours, milliseconds and the
	// spaces around the arrow.
	srtTiming = regexp.MustCompile(`^(?:(\d{1,4}):)?(\d{1,2}):(\d{1,2})(?:[,.](\d{1,3})\d*)?\s*-->\s*(?:(\d{1,4}):)?(\d{1,2}):(\d{1,2})(?:[,.](\d{1,3})\d*)?(?:\s.*)?$`)
	// srtTimingAttempt tells a damaged timing line from an arrow in the text.
	srtTimingAttempt = regexp.MustCompile(`^-?\d+:\d.*-->`)

	// ffmpegEscapes undoes what ffmpeg writes for a hard space, a brace and a
	// backslash when it makes SRT from another format.
	ffmpegEscapes = strings.NewReplacer(`\h`, "\u00a0", `\{{}`, "{", "\\\u2060", `\`)
	assOverride   = regexp.MustCompile(`\{\\[^}]*\}`)

	// subtitleTag matches what SRT and WebVTT style text with, and the times
	// WebVTT puts between words. Anything else in angle brackets was said.
	subtitleTag = regexp.MustCompile(`(?i)</?(?:b|i|u|s|c|v|font|lang|ruby|rt)(?:[.\s][^<>]*)?>|<(?:\d+:)?\d{2}:\d{2}[.,]\d{3}>`)
	// plainStyle matches the tags every player and editor reads in SRT.
	plainStyle = regexp.MustCompile(`(?i)</?[biu]>`)
	// A line that only opens or closes a style belongs to the text next to it.
	styleOpening = regexp.MustCompile(`(?m)^\s*((?:<[biu]>)+)\s*\n\s*`)
	styleClosing = regexp.MustCompile(`(?m)\s*\n\s*((?:</[biu]>)+)\s*$`)
)

// maxRepeat is the most lines or words of a caption looked at for a repeat. No
// more than that fits a screen.
const maxRepeat = 100

// TranscriptConverter turns one SRT subtitle file, which yt-dlp's conversion step
// produced, into the file the user asked for.
type TranscriptConverter struct{}

// subtitleCue is what is shown at one time, in milliseconds. It has no empty lines.
type subtitleCue struct {
	start int64
	end   int64
	lines []string
	// continues means the text goes on with the line of the cue before it.
	continues bool
}

// Convert strips subtitle structure and writes a UTF-8 transcript with one line
// per cue. Captions that repeat text while they scroll give it once.
func (TranscriptConverter) Convert(ctx context.Context, source, destination string, automatic bool, section *domain.TimeRange) error {
	cues, err := readCues(ctx, source, automatic, section, false)
	if err != nil {
		return err
	}
	return writeAtomicText(ctx, destination, transcript(cues))
}

// ConvertSRT writes the subtitles as SRT with their line breaks and with bold,
// italic and underlined text. The cues of a section are cut to it and moved, so
// that they match a clip that starts at zero.
func (TranscriptConverter) ConvertSRT(ctx context.Context, source, destination string, automatic bool, section *domain.TimeRange) error {
	cues, err := readCues(ctx, source, automatic, section, true)
	if err != nil {
		return err
	}
	return writeAtomicText(ctx, destination, formatSRT(cues))
}

func transcript(cues []subtitleCue) string {
	var text strings.Builder
	text.Grow(textSize(cues))
	previous := ""
	for index, cue := range cues {
		said := joinLines(cue.lines)
		switch {
		case index == 0:
		case cue.continues:
			text.WriteString(gap(previous, said))
		default:
			text.WriteByte('\n')
		}
		text.WriteString(said)
		previous = said
	}
	text.WriteByte('\n')
	return text.String()
}

func formatSRT(cues []subtitleCue) string {
	const heading = len("\n100000\n00:00:00,000 --> 00:00:00,000\n")
	var text strings.Builder
	text.Grow(textSize(cues) + len(cues)*heading)
	for index, cue := range cues {
		if index > 0 {
			text.WriteByte('\n')
		}
		fmt.Fprintf(&text, "%d\n%s --> %s\n", index+1, srtTime(cue.start), srtTime(cue.end))
		for _, line := range cue.lines {
			text.WriteString(line)
			text.WriteByte('\n')
		}
	}
	return text.String()
}

func textSize(cues []subtitleCue) int {
	size := 0
	for _, cue := range cues {
		for _, line := range cue.lines {
			size += len(line) + 1
		}
	}
	return size
}

// readCues returns what is said in the section, or in the whole file without one.
func readCues(ctx context.Context, source string, automatic bool, section *domain.TimeRange, styled bool) ([]subtitleCue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(source)
	if err != nil {
		return nil, fmt.Errorf("read subtitles: %w", err)
	}
	return selectCues(ctx, payload, automatic, section, styled)
}

func selectCues(ctx context.Context, payload []byte, automatic bool, section *domain.TimeRange, styled bool) ([]subtitleCue, error) {
	text, err := decodeSubtitles(payload)
	if err != nil {
		return nil, err
	}
	cues, err := parseSRT(ctx, text, styled)
	if err != nil {
		return nil, err
	}
	// The whole track shows better than a part of it whether it scrolls.
	if automatic {
		if cues, err = withoutRepeats(ctx, cues); err != nil {
			return nil, err
		}
	}
	if section != nil {
		cues = cutCues(cues, *section)
	}
	if len(cues) == 0 {
		return nil, ErrNoSpeech
	}
	return cues, nil
}

// decodeSubtitles returns the text as UTF-8. A few broken characters among many
// whole ones are damage, not another encoding, and cost only themselves.
func decodeSubtitles(payload []byte) (string, error) {
	switch {
	case bytes.HasPrefix(payload, []byte{0xff, 0xfe}):
		return decodeUTF16(payload[2:], binary.LittleEndian), nil
	case bytes.HasPrefix(payload, []byte{0xfe, 0xff}):
		return decodeUTF16(payload[2:], binary.BigEndian), nil
	}
	text := strings.TrimPrefix(string(payload), "\ufeff")
	if utf8.ValidString(text) {
		return text, nil
	}
	whole, broken := 0, 0
	for index, character := range text {
		if character == utf8.RuneError && !strings.HasPrefix(text[index:], "\ufffd") {
			broken++
		} else if character >= utf8.RuneSelf {
			whole++
		}
	}
	if broken > whole/10 {
		return "", ErrSubtitleEncoding
	}
	return text, nil
}

func decodeUTF16(payload []byte, order binary.ByteOrder) string {
	units := make([]uint16, len(payload)/2)
	for index := range units {
		units[index] = order.Uint16(payload[2*index:])
	}
	return string(utf16.Decode(units))
}

// parseSRT starts a cue at each timing line and goes on to the next one: captions
// hold empty lines of their own, so those do not end it.
func parseSRT(ctx context.Context, payload string, styled bool) ([]subtitleCue, error) {
	payload = strings.ReplaceAll(strings.ReplaceAll(payload, "\r\n", "\n"), "\r", "\n")
	var (
		cues     = make([]subtitleCue, 0, strings.Count(payload, "-->"))
		current  subtitleCue
		text     = -1 // where that of the current cue begins
		number   int
		position int
	)
	finish := func(end int, last bool) {
		if text < 0 {
			return
		}
		current.lines = cleanSubtitleText(cueText(payload[text:end], last), styled)
		// Uploaded tracks clear the screen with a cue that has nothing in it.
		if len(current.lines) > 0 {
			cues = append(cues, current)
		}
	}
	for line := range strings.Lines(payload) {
		begin := position
		position += len(line)
		if !strings.Contains(line, "-->") {
			continue
		}
		line = strings.TrimSpace(line)
		timing := srtTiming.FindStringSubmatch(line)
		if timing == nil && !srtTimingAttempt.MatchString(line) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		number++
		if timing == nil {
			return nil, fmt.Errorf("subtitle cue %d has no valid timing line", number)
		}
		start, startErr := srtMilliseconds(timing[1:5])
		end, endErr := srtMilliseconds(timing[5:9])
		if err := errors.Join(startErr, endErr); err != nil {
			return nil, fmt.Errorf("parse the time of subtitle cue %d: %w", number, err)
		}
		finish(begin, false)
		// Players show a cue that ends before it starts, so its text counts too.
		text, current = position, subtitleCue{start: start, end: max(start, end)}
	}
	if blank(payload) {
		return nil, ErrNoSpeech
	}
	if text < 0 {
		return nil, errors.New("subtitle file has no valid timing line")
	}
	finish(len(payload), true)
	return cues, nil
}

// cueText leaves out the number of the next cue, which stands on the line above
// its time or, apart from the text, after an empty line.
func cueText(text string, last bool) string {
	trimmed := strings.TrimRightFunc(text, unicode.IsSpace)
	cut := strings.LastIndexByte(trimmed, '\n')
	above, number := trimmed[:max(cut, 0)], strings.TrimSpace(trimmed[cut+1:])
	if strings.Trim(number, "0123456789") != "" {
		return trimmed
	}
	adjacent := !last && strings.Count(text[len(trimmed):], "\n") == 1
	apart := !blank(above) && blank(above[strings.LastIndexByte(above, '\n')+1:])
	if adjacent || apart {
		return above
	}
	return trimmed
}

func blank(line string) bool {
	return strings.TrimSpace(line) == ""
}

func srtMilliseconds(parts []string) (int64, error) {
	var values [4]int64
	for index, part := range parts {
		if part == "" {
			continue
		}
		value, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return 0, err
		}
		values[index] = value
	}
	if values[1] > 59 || values[2] > 59 {
		return 0, errors.New("minutes and seconds must be between 00 and 59")
	}
	return ((values[0]*60+values[1])*60+values[2])*1000 + values[3], nil
}

func srtTime(milliseconds int64) string {
	seconds := milliseconds / 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", seconds/3600, seconds/60%60, seconds%60, milliseconds%1000)
}

// cleanSubtitleText returns the lines that have text, without markup. Styled text
// keeps bold, italic and underlined.
func cleanSubtitleText(text string, styled bool) []string {
	if strings.Contains(text, `\`) {
		text = assOverride.ReplaceAllString(html.UnescapeString(ffmpegEscapes.Replace(text)), "")
	} else {
		text = html.UnescapeString(text)
	}
	tagged := strings.Contains(text, "<")
	if tagged && !styled {
		text = subtitleTag.ReplaceAllString(text, "")
	} else if tagged {
		text = subtitleTag.ReplaceAllStringFunc(text, func(tag string) string {
			if plainStyle.MatchString(tag) {
				return strings.ToLower(tag)
			}
			return ""
		})
		text = styleClosing.ReplaceAllString(styleOpening.ReplaceAllString(text, "$1"), "$1")
	}

	cleaned := make([]string, 0, strings.Count(text, "\n")+1)
	for line := range strings.SplitSeq(text, "\n") {
		line = sanitize(line)
		if !styled {
			line = strings.Join(strings.Fields(line), " ")
		} else if strings.Contains(line, "-->") && (srtTiming.MatchString(line) || srtTimingAttempt.MatchString(line)) {
			// A player would take it for the time of another cue.
			line = strings.ReplaceAll(line, "-->", "→")
		}
		if line != "" && (!tagged || !styled || !blank(plainStyle.ReplaceAllString(line, ""))) {
			cleaned = append(cleaned, line)
		}
	}
	return cleaned
}

func joinLines(lines []string) string {
	if len(lines) == 1 {
		return lines[0]
	}
	var text strings.Builder
	for index, line := range lines {
		if index > 0 {
			text.WriteString(gap(lines[index-1], line))
		}
		text.WriteString(line)
	}
	return text.String()
}

// gap is what goes between two pieces of text: Chinese and Japanese put no space
// between words.
func gap(before, after string) string {
	const shared = "…‥—―“”" // written by them as well as by others
	last, _ := utf8.DecodeLastRuneInString(before)
	first, _ := utf8.DecodeRuneInString(after)
	if unspaced(last) && (unspaced(first) || strings.ContainsRune(shared, first)) ||
		unspaced(first) && strings.ContainsRune(shared, last) {
		return ""
	}
	return " "
}

func unspaced(character rune) bool {
	return unicode.Is(unicode.Han, character) ||
		character >= 0x3000 && character <= 0x30ff || // punctuation, Hiragana and Katakana
		character >= 0xff00 && character <= 0xffef // full-width forms
}

// cutCues keeps the cues of a section, cut to it and counted from its start.
func cutCues(cues []subtitleCue, section domain.TimeRange) []subtitleCue {
	// No cue starts later than this, and the end can be any number typed.
	const longest = 10_000 * 3600
	from, to := min(section.Start, longest)*1000, min(section.End, longest)*1000
	kept := cues[:0]
	for _, cue := range cues {
		if cue.start >= to || cue.end < from || cue.end == from && cue.start < from {
			continue
		}
		cue.start, cue.end = max(cue.start, from)-from, min(cue.end, to)-from
		kept = append(kept, cue)
	}
	return kept
}

// repeat says how much of a cue the one before it showed already: whole lines, or
// the words it breaks off with.
type repeat struct {
	lines int
	words int
}

// withoutRepeats leaves what is new in each cue of captions that scroll. Whether
// they do is a matter of the whole track: most cues have to repeat something, and
// at least one of them more than a single word, which can simply be said twice.
func withoutRepeats(ctx context.Context, cues []subtitleCue) ([]subtitleCue, error) {
	repeats := make([]repeat, len(cues))
	neighbours, repeated, certain := 0, 0, 0
	for index := 1; index < len(cues); index++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		previous, cue := cues[index-1], cues[index]
		if cue.start > previous.end || cue.start < previous.start {
			continue
		}
		neighbours++
		found := repeat{lines: overlap(previous.lines, cue.lines)}
		shown := 0
		if found.lines == 0 && cue.start < previous.end {
			words := strings.Fields(joinLines(previous.lines))
			shown = len(words)
			found.words = overlap(words, strings.Fields(joinLines(cue.lines)))
		}
		if found != (repeat{}) {
			repeated++
		}
		if found.lines > 0 || found.words > 1 || found.words == 1 && shown == 1 {
			certain++
		}
		repeats[index] = found
	}
	if certain == 0 || repeated*2 <= neighbours {
		return cues, nil
	}

	kept := cues[:0]
	for index, cue := range cues {
		if found := repeats[index]; found.lines > 0 {
			cue.lines = cue.lines[found.lines:]
		} else if found.words > 0 {
			rest := strings.Fields(joinLines(cue.lines))[found.words:]
			cue.continues, cue.lines = true, nil
			if len(rest) > 0 {
				cue.lines = []string{strings.Join(rest, " ")}
			}
		}
		if len(cue.lines) > 0 {
			kept = append(kept, cue)
		} else if last := len(kept) - 1; last >= 0 {
			// Nothing new was said: the text before it stays on the screen.
			kept[last].end = max(kept[last].end, cue.end)
		}
	}
	return kept, nil
}

// overlap counts how many items at the end of one list open the next one.
func overlap(previous, current []string) int {
	for size := min(len(previous), len(current), maxRepeat); size > 0; size-- {
		if slices.EqualFunc(previous[len(previous)-size:], current[:size], strings.EqualFold) {
			return size
		}
	}
	return 0
}

func writeAtomicText(ctx context.Context, destination, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".caxxxd-transcript-*.tmp")
	if err != nil {
		return fmt.Errorf("create transcript: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)

	if _, err := temporary.WriteString(text); err != nil {
		temporary.Close()
		return fmt.Errorf("write transcript: %w", err)
	}
	if err := ctx.Err(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return fmt.Errorf("set transcript permissions: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync transcript: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close transcript: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, destination); err != nil {
		return fmt.Errorf("finish transcript: %w", err)
	}
	return nil
}
