package ytdlp_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestTranscriptConverterWritesPlainUTF8Text(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.ru.srt")
	destination := filepath.Join(dir, "captions.ru.txt")
	input := "\ufeff1\r\n00:00:00,000 --> 00:00:02,000\r\n<i>Привет</i>, мир!\r\n\r\n" +
		"2\r\n00:00:02,500 --> 00:00:04,000\r\nTom &amp; Jerry\r\n[Музыка]\r\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err != nil {
		t.Fatalf("Convert: %v", err)
	}

	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	want := "Привет, мир!\nTom & Jerry [Музыка]\n"
	if string(got) != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

func TestTranscriptConverterKeepsOnlyCuesInTheSelectedRange(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	input := "1\n00:00:00,000 --> 00:00:02,000\nBefore\n\n" +
		"2\n00:00:02,000 --> 00:00:03,000\nInside\n\n" +
		"3\n00:00:04,000 --> 00:00:05,000\nAfter\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	section := domain.TimeRange{Start: 2, End: 4}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, &section); err != nil {
		t.Fatalf("Convert: %v", err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "Inside\n" {
		t.Fatalf("transcript = %q, want only the overlapping cue", got)
	}
}

func TestInvalidSubtitlesLeaveAnExistingTranscriptIntact(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	if err := os.WriteFile(source, []byte("not an SRT file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err == nil {
		t.Fatal("Convert accepted an invalid subtitle file")
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep me\n" {
		t.Fatalf("existing transcript was changed to %q", got)
	}
}

func TestAutomaticTranscriptRemovesRollingCaptionRepeats(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.en.srt")
	destination := filepath.Join(dir, "captions.en.txt")
	input := "1\n00:00:00,000 --> 00:00:01,000\nHello\n\n" +
		"2\n00:00:00,500 --> 00:00:02,000\nHello world\n\n" +
		"3\n00:00:01,500 --> 00:00:03,000\nworld again.\n\n" +
		"4\n00:00:04,000 --> 00:00:05,000\nA new thought.\n\n" +
		"5\n00:00:05,000 --> 00:00:06,000\nthought. Still here.\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, true, nil); err != nil {
		t.Fatalf("Convert: %v", err)
	}

	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	want := "Hello world again.\nA new thought.\nthought. Still here.\n"
	if string(got) != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}
}

func TestTranscriptConverterRejectsPartiallyMalformedSRT(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	input := "1\n00:00:00,000 --> 00:00:01,000\nValid\n\n" +
		"2\n00:61:00,000 --> 00:61:01,000\nInvalid timestamp\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err == nil {
		t.Fatal("Convert accepted a partially malformed subtitle file")
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("partial transcript exists: %v", err)
	}
}

func TestTranscriptConverterRemovesDecodedMarkupAndTerminalEscapes(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	input := "1\n00:00:00,000 --> 00:00:01,000\n&lt;i&gt;Safe&lt;/i&gt; &#x1b;[2J text\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err != nil {
		t.Fatalf("Convert: %v", err)
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "Safe text\n" {
		t.Fatalf("sanitized transcript = %q", payload)
	}
}

func TestACueWithoutTextDoesNotCostTheTranscript(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	input := "1\n00:00:00,000 --> 00:00:01,000\nFirst\n\n" +
		"2\n00:00:01,000 --> 00:00:02,000\n\n" +
		"3\n00:00:02,000 --> 00:00:03,000\n<i></i>\n\n" +
		"4\n00:00:03,000 --> 00:00:04,000\nLast\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err != nil {
		t.Fatalf("Convert: %v", err)
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "First\nLast\n" {
		t.Fatalf("transcript = %q, want both spoken cues", payload)
	}
}

func TestSpokenAngleBracketsStayInTheTranscript(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	input := "1\n00:00:00,000 --> 00:00:01,000\nUse &lt;div&gt; now\n\n" +
		"2\n00:00:01,000 --> 00:00:02,000\nor <section> with <font color=\"#fff\"><b>care</b></font>\n\n" +
		"3\n00:00:02,000 --> 00:00:03,000\n<v Anna>one<00:00:02.500><c.yellow> two</c></v>\n"
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := (ytdlp.TranscriptConverter{}).Convert(context.Background(), source, destination, false, nil); err != nil {
		t.Fatalf("Convert: %v", err)
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Use <div> now\nor <section> with care\none two\n"; string(payload) != want {
		t.Fatalf("transcript = %q, want %q", payload, want)
	}
}

func TestCancelledConversionLeavesAnExistingTranscriptIntact(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "captions.srt")
	destination := filepath.Join(dir, "captions.txt")
	if err := os.WriteFile(source, []byte("1\n00:00:00,000 --> 00:00:01,000\nNew\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := (ytdlp.TranscriptConverter{}).Convert(ctx, source, destination, false, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Convert error = %v, want context.Canceled", err)
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if string(payload) != "Old\n" {
		t.Fatalf("cancelled conversion replaced transcript with %q", payload)
	}
}

type convertFunc func(ctx context.Context, source, destination string, automatic bool, section *domain.TimeRange) error

func converted(t *testing.T, convert convertFunc, input string, automatic bool, section *domain.TimeRange) (string, error) {
	t.Helper()
	dir := t.TempDir()
	source, destination := filepath.Join(dir, "captions.srt"), filepath.Join(dir, "result")
	if err := os.WriteFile(source, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := convert(context.Background(), source, destination, automatic, section); err != nil {
		if _, statErr := os.Stat(destination); !os.IsNotExist(statErr) {
			t.Fatalf("a failed conversion left a file: %v", statErr)
		}
		return "", err
	}
	payload, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload), nil
}

func TestAnUnusualCueDoesNotCostTheTranscript(t *testing.T) {
	const last = "2\n00:00:04,000 --> 00:00:05,000\nLast\n"
	for name, test := range map[string]struct{ input, want string }{
		"empty line inside":   {"1\n00:00:01,000 --> 00:00:03,000\nOne\n\ntwo\n\n" + last, "One two\nLast\n"},
		"blank first line":    {"1\n00:00:01,000 --> 00:00:03,000\n \nOne\n\n" + last, "One\nLast\n"},
		"no time on screen":   {"1\n00:00:01,000 --> 00:00:01,000\nOne\n\n" + last, "One\nLast\n"},
		"end before start":    {"1\n00:00:03,000 --> 00:00:01,000\nOne\n\n" + last, "One\nLast\n"},
		"no hours":            {"1\n00:01,000 --> 00:03,000\nOne\n\n" + last, "One\nLast\n"},
		"short milliseconds":  {"1\n00:00:01,0 --> 00:00:03,50\nOne\n\n" + last, "One\nLast\n"},
		"no spaces at arrow":  {"1\n00:00:01,000-->00:00:03,000\nOne\n\n" + last, "One\nLast\n"},
		"number at the end":   {"1\n00:00:01,000 --> 00:00:03,000\nOne\n\n" + last + "\n3\n", "One\nLast\n"},
		"no line in between":  {"1\n00:00:01,000 --> 00:00:03,000\nOne\n" + last, "One\nLast\n"},
		"every line followed": {"1\n\n00:00:01,000 --> 00:00:03,000\n\nOne\n\n2\n\n00:00:04,000 --> 00:00:05,000\n\nLast\n", "One\nLast\n"},
		"spoken numbers":      {"1\n00:00:01,000 --> 00:00:03,000\n10\n9\n\n2\n00:00:04,000 --> 00:00:05,000\n8\n", "10 9\n8\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, test.input, false, nil)
			if err != nil || got != test.want {
				t.Fatalf("transcript = %q, %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestTranscriptUndoesWhatFFmpegEscapes(t *testing.T) {
	input := "1\n00:00:01,000 --> 00:00:03,000\n10\\h000 \\{{}euros} in C:\\\u2060new\n"
	got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, input, false, nil)
	if want := "10 000 {euros} in C:\\new\n"; err != nil || got != want {
		t.Fatalf("transcript = %q, %v, want %q", got, err, want)
	}
}

func TestARangeWithoutSpeechIsNamed(t *testing.T) {
	const input = "1\n00:00:10,000 --> 00:00:12,000\nLater\n"
	converter := ytdlp.TranscriptConverter{}
	for name, convert := range map[string]convertFunc{"text": converter.Convert, "SRT": converter.ConvertSRT} {
		if _, err := converted(t, convert, input, false, &domain.TimeRange{Start: 1, End: 5}); !errors.Is(err, ytdlp.ErrNoSpeech) {
			t.Fatalf("%s error = %v, want ErrNoSpeech", name, err)
		}
	}
}

// scrolling is how YouTube writes automatic captions as WebVTT: a line comes in
// at the bottom, and shows once more above the next one.
const scrolling = "1\n00:00:05,800 --> 00:00:08,790\n\nwe never cease\n\n" +
	"2\n00:00:08,790 --> 00:00:08,800\nwe never cease\n \n\n" +
	"3\n00:00:08,800 --> 00:00:12,290\nwe never cease\nto explore\n\n" +
	"4\n00:00:12,290 --> 00:00:12,300\nto explore\n \n\n" +
	"5\n00:00:12,300 --> 00:00:15,000\nto explore\nto explore\n"

func TestScrollingCaptionsGiveEachLineOnce(t *testing.T) {
	got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, scrolling, true, nil)
	if want := "we never cease\nto explore\nto explore\n"; err != nil || got != want {
		t.Fatalf("transcript = %q, %v, want %q", got, err, want)
	}
}

func TestAWordSaidTwiceStaysInCaptionsThatDoNotScroll(t *testing.T) {
	input := "1\n00:02:21,000 --> 00:02:25,000\nI'm searching for someone\n\n" +
		"2\n00:02:23,000 --> 00:02:28,000\nsomeone very dear\n"
	got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, input, true, nil)
	if want := "I'm searching for someone\nsomeone very dear\n"; err != nil || got != want {
		t.Fatalf("transcript = %q, %v, want %q", got, err, want)
	}
}

func TestLinesJoinTheWayTheirLanguageIsWritten(t *testing.T) {
	input := "1\n00:00:01,000 --> 00:00:02,000\n今これの真っ最中なんだ、\n邪魔しないでくれ…\nもう\n\n" +
		"2\n00:00:02,000 --> 00:00:03,000\n지금 한창\n바빠요\n\n" +
		"3\n00:00:03,000 --> 00:00:04,000\nこれは\nBlender です\n"
	got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, input, false, nil)
	want := "今これの真っ最中なんだ、邪魔しないでくれ…もう\n지금 한창 바빠요\nこれは Blender です\n"
	if err != nil || got != want {
		t.Fatalf("transcript = %q, %v, want %q", got, err, want)
	}
}

func TestSubtitleEncodingIsReadOrRefused(t *testing.T) {
	const cue = "1\n00:00:01,000 --> 00:00:03,000\n"
	utf16 := "\xff\xfe"
	for _, character := range cue + "Привет\n" {
		utf16 += string([]byte{byte(character), byte(character >> 8)})
	}
	if got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, utf16, false, nil); err != nil || got != "Привет\n" {
		t.Fatalf("UTF-16 transcript = %q, %v", got, err)
	}
	if got, err := converted(t, ytdlp.TranscriptConverter{}.Convert, cue+"Caf\xe9 cr\xe8me\n", false, nil); !errors.Is(err, ytdlp.ErrSubtitleEncoding) {
		t.Fatalf("Latin-1 transcript = %q, %v, want ErrSubtitleEncoding", got, err)
	}
}

func TestSRTKeepsLinesStylesAndTimes(t *testing.T) {
	input := "\ufeff7\r\n00:01,000 --> 00:03,500\r\n<i>One</i> <font color=\"#fff\">line</font>\r\n\r\n{\\an8}and two\r\n\r\n" +
		"8\r\n00:00:03,500 --> 00:00:04,000\r\n<i></i>\r\n\r\n" +
		"9\r\n00:00:04,000 --> 00:00:06,000\r\nTom &amp; Jerry\r\n"
	converter := ytdlp.TranscriptConverter{}
	got, err := converted(t, converter.ConvertSRT, input, false, nil)
	want := "1\n00:00:01,000 --> 00:00:03,500\n<i>One</i> line\nand two\n\n" +
		"2\n00:00:04,000 --> 00:00:06,000\nTom & Jerry\n"
	if err != nil || got != want {
		t.Fatalf("SRT = %q, %v, want %q", got, err, want)
	}

	got, err = converted(t, converter.ConvertSRT, input, false, &domain.TimeRange{Start: 3, End: 5})
	want = "1\n00:00:00,000 --> 00:00:00,500\n<i>One</i> line\nand two\n\n" +
		"2\n00:00:01,000 --> 00:00:02,000\nTom & Jerry\n"
	if err != nil || got != want {
		t.Fatalf("SRT of the section = %q, %v, want %q", got, err, want)
	}
}

func TestSRTOfScrollingCaptionsKeepsTheTimeOfEachLine(t *testing.T) {
	got, err := converted(t, ytdlp.TranscriptConverter{}.ConvertSRT, scrolling, true, nil)
	want := "1\n00:00:05,800 --> 00:00:08,800\nwe never cease\n\n" +
		"2\n00:00:08,800 --> 00:00:12,300\nto explore\n\n" +
		"3\n00:00:12,300 --> 00:00:15,000\nto explore\n"
	if err != nil || got != want {
		t.Fatalf("SRT = %q, %v, want %q", got, err, want)
	}
}
