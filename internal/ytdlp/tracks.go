package ytdlp

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// textFormats are the subtitle formats yt-dlp fetches and turns into SRT, best
// first. The last one is what it calls a file whose format nobody named.
var textFormats = []string{
	"srt", "vtt", "ass", "ssa", "ttml", "dfxp", "tt", "lrc", "scc", "sbv", "sami", "unknown_video",
}

// noTranslations keeps YouTube from offering each track in every language it can
// translate to, which makes thousands. Those it makes of what is said remain.
const noTranslations = "youtube:skip=translated_subs"

// originalMark ends the code of the captions YouTube made from what is said. The
// other automatic captions of the same video are translations of them.
const originalMark = "-orig"

// normalizeSubtitles lists the tracks that can become text, the most useful
// first: in the language of the item, uploaded before automatic, then the other
// uploaded ones, and machine translations last.
func normalizeSubtitles(manual, automatic map[string][]RawSubtitle, language string) []SubtitleTrack {
	tracks := make([]SubtitleTrack, 0, len(manual)+len(automatic))
	for code, formats := range manual {
		if offersText(code, formats) {
			tracks = append(tracks, newTrack(code, formats, false))
		}
	}
	var originals []string
	for code, formats := range automatic {
		if !offersText(code, formats) || offersText(code+originalMark, automatic[code+originalMark]) || repeatsUploaded(code, formats, manual) {
			continue
		}
		track := newTrack(code, formats, true)
		if track.Original {
			originals = append(originals, track.code())
		}
		tracks = append(tracks, track)
	}
	if language == "" && len(originals) > 0 {
		language = slices.Min(originals)
	}

	for index := range tracks {
		track := &tracks[index]
		foreign := language != "" && !sameLanguage(track.code(), language)
		track.Translated = track.Automatic && !track.Original && (len(originals) > 0 || foreign)
	}
	slices.SortFunc(tracks, func(a, b SubtitleTrack) int {
		return cmp.Or(
			cmp.Compare(a.rank(language), b.rank(language)),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(a.Language, b.Language),
		)
	})
	return tracks
}

// offersText reports whether a track can be saved as text. Chat and comments come
// as subtitles too, in formats of their own.
func offersText(code string, formats []RawSubtitle) bool {
	return code != "" && code != "live_chat" && slices.ContainsFunc(formats, func(format RawSubtitle) bool {
		return format.Extension == "" || slices.Contains(textFormats, strings.ToLower(format.Extension))
	})
}

// repeatsUploaded reports whether an automatic track is an uploaded one under
// another name. YouTube lists those once more in the playlist of the video, and
// yt-dlp puts what it finds there among the automatic captions.
func repeatsUploaded(code string, formats []RawSubtitle, manual map[string][]RawSubtitle) bool {
	if slices.ContainsFunc(formats, func(format RawSubtitle) bool { return !strings.HasPrefix(format.Protocol, "m3u8") }) {
		return false
	}
	for uploaded, formats := range manual {
		if (uploaded == code || strings.HasPrefix(uploaded, code+"-")) && offersText(uploaded, formats) {
			return true
		}
	}
	return false
}

func newTrack(code string, formats []RawSubtitle, automatic bool) SubtitleTrack {
	track := SubtitleTrack{
		Language:  sanitize(code),
		Automatic: automatic,
		Original:  automatic && strings.HasSuffix(code, originalMark),
	}
	// Some formats of a track can come without the name the others have.
	for _, format := range formats {
		if track.Name = sanitize(format.Name); track.Name != "" {
			break
		}
	}
	if track.Original {
		track.Name = strings.TrimSuffix(track.Name, " (Original)")
	}
	if track.Name == "" || strings.EqualFold(track.Name, track.code()) {
		track.Name = languageName(track.code())
	}
	return track
}

// code is the language of the track without the mark of the original.
func (t SubtitleTrack) code() string {
	if t.Original {
		return strings.TrimSuffix(t.Language, originalMark)
	}
	return t.Language
}

func (t SubtitleTrack) rank(language string) int {
	native := language != "" && sameLanguage(t.code(), language)
	switch {
	case t.Translated:
		return 6
	case !t.Automatic && native && strings.EqualFold(t.code(), language):
		return 0
	case !t.Automatic && native:
		return 1
	case native:
		return 2
	case t.Original:
		return 3
	case !t.Automatic:
		return 4
	default:
		return 5
	}
}

// Kind says where the text of the track comes from, in the words of the menus.
func (t SubtitleTrack) Kind() string {
	switch {
	case !t.Automatic:
		return "uploaded"
	case t.Original:
		return "automatic · original"
	case t.Translated:
		return "automatic translation"
	default:
		return "automatic"
	}
}

// Label is the row of the track in a menu.
func (t SubtitleTrack) Label() string {
	return t.Name + " · " + t.Kind()
}

// Search is what the track can be found by: its code, the other codes of its
// language, old ones included, the English name, and the name the site gives.
// Every code stands between spaces.
func (t SubtitleTrack) Search() string {
	words := []string{t.code()}
	known := languages[primaryCode(t.code())]
	for _, word := range append(slices.Clone(known.codes), known.name, t.Name) {
		if word != "" && !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	return strings.Join(words, " ")
}

// primaryCode is the language in a code such as pt-BR or en_US.
func primaryCode(code string) string {
	end := strings.IndexFunc(code, func(r rune) bool { return !unicode.IsLetter(r) })
	if end >= 0 {
		code = code[:end]
	}
	return strings.ToLower(code)
}

func sameLanguage(a, b string) bool {
	a, b = primaryCode(a), primaryCode(b)
	return a == b || languages[a].name != "" && languages[a].name == languages[b].name
}

// languageName is the English name of a code, or the code when it is not known.
func languageName(code string) string {
	primary := primaryCode(code)
	name := languages[primary].name
	if name == "" {
		return code
	}
	rest := strings.TrimLeft(code[len(primary):], "-_")
	if variant, ok := variants[strings.ToLower(rest)]; ok {
		return name + " (" + variant + ")"
	}
	if len(rest) == 2 {
		return name + " (" + strings.ToUpper(rest) + ")"
	}
	return name
}

// variants are the countries and scripts that languages are often split by.
var variants = map[string]string{
	"hans": "Simplified", "hant": "Traditional", "cn": "China", "tw": "Taiwan", "hk": "Hong Kong",
	"us": "United States", "gb": "United Kingdom", "br": "Brazil", "pt": "Portugal",
	"es": "Spain", "mx": "Mexico", "419": "Latin America", "ca": "Canada", "fr": "France",
	"latn": "Latin", "cyrl": "Cyrillic",
}

type language struct {
	name  string
	codes []string
}

// languages finds a language by any of its codes.
var languages = func() map[string]language {
	index := make(map[string]language)
	for line := range strings.Lines(languageCodes) {
		codes, name, _ := strings.Cut(strings.TrimSpace(line), "  ")
		known := language{name: name, codes: strings.Fields(codes)}
		for _, code := range known.codes {
			index[code] = known
		}
	}
	return index
}()

// languageCodes names the languages sites offer most, because many give a code
// alone. The code in use comes first, then old ones such as iw, in and ji, and
// those of three letters.
const languageCodes = `af afr  Afrikaans
ar ara  Arabic
az aze  Azerbaijani
be bel  Belarusian
bg bul  Bulgarian
bn ben  Bengali
bs bos  Bosnian
ca cat  Catalan
cs ces cze  Czech
cy cym wel  Welsh
da dan  Danish
de deu ger  German
el ell gre  Greek
en eng  English
es spa  Spanish
et est  Estonian
eu eus baq  Basque
fa fas per  Persian
fi fin  Finnish
fil tl tgl  Filipino
fr fra fre  French
ga gle  Irish
gl glg  Galician
he iw heb  Hebrew
hi hin  Hindi
hr hrv  Croatian
hu hun  Hungarian
hy hye arm  Armenian
id in ind  Indonesian
is isl ice  Icelandic
it ita  Italian
ja jpn  Japanese
jv jw jav  Javanese
ka kat geo  Georgian
kk kaz  Kazakh
km khm  Khmer
ko kor  Korean
lt lit  Lithuanian
lv lav  Latvian
mk mkd mac  Macedonian
ml mal  Malayalam
mr mar  Marathi
ms msa may  Malay
my mya bur  Burmese
nb nob  Norwegian Bokmål
nl nld dut  Dutch
nn nno  Norwegian Nynorsk
no nor  Norwegian
pa pan  Punjabi
pl pol  Polish
pt por  Portuguese
ro mo ron rum  Romanian
ru rus  Russian
sk slk slo  Slovak
sl slv  Slovenian
sq sqi alb  Albanian
sr srp  Serbian
sv swe  Swedish
sw swa  Swahili
ta tam  Tamil
te tel  Telugu
th tha  Thai
tr tur  Turkish
uk ukr  Ukrainian
und  Unknown language
ur urd  Urdu
uz uzb  Uzbek
vi vie  Vietnamese
yi ji yid  Yiddish
yue  Cantonese
zh zho chi cmn  Chinese`
