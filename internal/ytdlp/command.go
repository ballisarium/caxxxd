package ytdlp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// Marker prefixes let caxxxd read yt-dlp's structured output without ever
// parsing its human-readable console text.
const (
	progressMarker    = "__CAXXXD_PROGRESS__"
	postProcessMarker = "__CAXXXD_POSTPROCESS__"
	fileMarker        = "__CAXXXD_FILE__"
	coverMarker       = "__CAXXXD_COVER__"
	itemMarker        = "__CAXXXD_ITEM__"
	nameMarker        = "__CAXXXD_NAME__"
	seenMarker        = "__CAXXXD_SEEN__"
)

// DownloadRequest is a fully resolved download: what to fetch, how, and where.
// Manual selections take precedence over the preset fields.
type DownloadRequest struct {
	// ConfigFile is private to one captured item and already names its address.
	ConfigFile    string
	CookieBrowser string
	URL           string
	// ID and Site are what the lookup called the item and its extractor.
	ID   string
	Site string
	// Title is what the lookup called it. It tells apart two items that have one ID on
	// different sites. Without one nothing is compared.
	Title string
	// Language is that of the original, as BestLanguage finds it.
	Language string
	// Streams are those the choice below comes down to, as far as the lookup says.
	Streams       []Format
	Mode          domain.MediaMode
	MaxHeight     int
	Container     domain.VideoContainer
	AudioFormat   domain.AudioFormat
	OutputDir     string
	VideoFormatID string
	AudioFormatID string
	MuxedFormatID string
	// Subtitles are the tracks to save. Two of them cannot have one code: yt-dlp
	// would take the uploaded one for both.
	Subtitles      []SubtitleTrack
	SubtitleFormat domain.SubtitleFormat
	Cover          domain.CoverUse
	// ListedCover takes the best cover yt-dlp lists and does not ask for its original.
	ListedCover bool
	Section     *domain.TimeRange
	// Playlist downloads every item the link stands for. What is chosen for them
	// has to make sense for any item, which leaves out a time range, a stream
	// picked by hand, and a subtitle track.
	Playlist bool
	// Items are the entries of the list to download, or nothing for all of them. A
	// list of lists would apply them to each list in it.
	Items []int
	// Archive is a file that names the items yt-dlp has to leave out.
	Archive string
	// Skip are the items to leave out of the lists in a list. Archive knows them by their
	// site, which is not known here, and would leave them out of every list. Only has the
	// IDs of the items to look at, and leaves out all others.
	Skip []InnerFile
	Only []string
	// ListItem downloads one item when the link stands for a list.
	ListItem ListItem
	// Live is a stream that goes on until the user stops it, and StillLive leaves it
	// alone once it has ended.
	Live, StillLive bool
	// Began is when the recording of a live stream starts. It is a part of the name.
	Began time.Time
}

// BuildCommand turns a request into the exact argument slice for yt-dlp. The
// URL is always the final argument and is never rewritten. It is left out when
// ConfigFile names it: arguments can be read by every account on the Mac.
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
	if request.Playlist && (request.Section != nil || manualVideo(request) || request.Mode == domain.MediaModeSubtitles) {
		return nil, errors.New("a time range, a stream, or a subtitle track belongs to one item, not to a playlist")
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
		// yt-dlp would join the parts of one video by itself, remove them, and
		// not say what it made.
		"--concat-playlist", "never",
		"--abort-on-unavailable-fragments",
		// A cover that cannot be put in must not take the file with it. What failed
		// is told by the steps that began and did not finish.
		"--ignore-errors",
		"--continue", "--part",
		"--retries", "5", "--fragment-retries", "5",
		"--retry-sleep", "http:linear=1:5",
		"--retry-sleep", "fragment:linear=1:5",
		"--newline",
		"--progress",
		"--progress-delta", "0.2",
		"--output-na-placeholder", "NA",
		"--progress-template", "download:"+progressMarker+"%(progress.status)s\t%(progress.downloaded_bytes)s\t%(progress.total_bytes)s\t%(progress.total_bytes_estimate)s\t%(progress.speed)s\t%(progress.eta)s",
		"--progress-template", "postprocess:"+postProcessMarker+"%(progress.status)s\t%(progress.postprocessor)s",
		"--print", "before_dl:"+nameMarker+nameField,
		"--print", "after_move:"+fileMarker+"%(filepath)j",
		"-P", request.OutputDir,
		"-o", outputTemplate(request),
		"--parse-metadata", "%(title)s:^"+titlePattern(request, titleRoom(request)),
		// An ID of more than 45 characters takes the room of the title.
		"--parse-metadata", "%(id.45&long|)s %(title)s:^long "+titlePattern(request, leastTitle),
	)
	if request.Live {
		// What ffmpeg still has in memory is lost when it is stopped. And yt-dlp tells it
		// to be quiet, so nobody would learn that it has lost the connection.
		args = append(args, "--downloader-args", "ffmpeg_o:-flush_packets 1 -loglevel warning")
	}
	if sectionDownload {
		// The chapters are those of the whole item, at times a clip does not have.
		args = append(args, "--download-sections", request.Section.Selector(), "--no-embed-chapters")
	}
	if request.anonymous() {
		// Two addresses that end in "/video.mp4" have one title and one ID, and the
		// second file would be taken for the first.
		field := "id"
		if request.Playlist {
			field = "playlist_id"
		}
		args = append(args, "--parse-metadata", "id-"+request.itemID()+":^id-(?P<"+field+">.+)$")
	}
	var filters []string
	if request.StillLive {
		filters = append(filters, "is_live")
	}
	switch {
	case request.Playlist:
		if len(request.Items) > 0 {
			args = append(args, "--playlist-items", ItemRanges(request.Items))
		}
		if request.Archive != "" {
			args = append(args, "--download-archive", request.Archive)
		}
		if len(request.Only) > 0 {
			filters = append(filters, "id ~= "+anyOf(request.Only))
		}
		args = append(args,
			"--parse-metadata", "%(playlist_title|)s:^"+shortName(listField, mostTitle),
			"--parse-metadata", "%(playlist_id.45&long|)s %(playlist_title|)s:^long "+shortName(listField, leastTitle),
			"--parse-metadata", numberRule,
			"--print", "before_dl:"+itemMarker+itemFields,
		)
		if request.Mode == domain.MediaModeVideo || request.Mode == domain.MediaModeAudio {
			// A stream that is live has no end, and the rest of the list would wait for it.
			filters = append(filters, "!is_live")
			args = append(args, "--print", "pre_process:"+seenMarker+itemFields)
		}
	case request.ListItem.ID != "" && !request.anonymous():
		filters = append(filters, "id = '"+inFilter.Replace(request.ListItem.ID)+"'")
	case request.ListItem.Position > 0:
		args = append(args, "--playlist-items", strconv.Itoa(request.ListItem.Position))
	}
	for _, way := range skipping(request.Skip) {
		if all := append(slices.Clone(filters), way...); len(all) > 0 {
			args = append(args, "--match-filters", strings.Join(all, " & "))
		}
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
	case domain.MediaModeCover:
		// ffmpeg cannot open an AVIF the way yt-dlp asks it to. Finder can.
		args = append(args, "--skip-download", "--ignore-no-formats-error", "--write-thumbnail",
			"--print", "after_video:"+coverMarker+coverPath)
		args = append(args, originalArgs(request, 0)...)
		args = append(args, imageArgs("png>png/webp>jpg/gif>jpg")...)
	default:
		return nil, fmt.Errorf("unsupported media mode %q", request.Mode)
	}

	if request.ConfigFile != "" {
		return args, nil
	}
	return append(args, request.URL), nil
}

// skipping are the conditions that leave items out of the lists they have a file in. An
// item has to pass one of the ways: that of its own list, or the last one, which is for
// all others. The question mark lets those pass that have no ID.
func skipping(files []InnerFile) (ways [][]string) {
	ids := map[string][]string{}
	for _, file := range files {
		ids[file.List] = append(ids[file.List], file.ID)
	}
	var everywhere, others []string
	if len(ids[""]) > 0 {
		everywhere = []string{"id !~= " + anyOf(ids[""])}
		delete(ids, "")
	}
	for _, list := range slices.Sorted(maps.Keys(ids)) {
		name := "'" + inFilter.Replace(list) + "'"
		ways = append(ways, append(slices.Clone(everywhere), "playlist_id = "+name, "id !~= "+anyOf(ids[list])))
		others = append(others, "playlist_id !=? "+name)
	}
	return append(ways, append(everywhere, others...))
}

// anyOf is a pattern for --match-filters that fits any of the IDs.
func anyOf(ids []string) string {
	quoted := make([]string, len(ids))
	for index, id := range ids {
		quoted[index] = inFilter.Replace(regexp.QuoteMeta(id))
	}
	return "'^(?:" + strings.Join(quoted, "|") + ")$'"
}

// inFilter writes a text for --match-filters, where these end it even inside quotes.
var inFilter = strings.NewReplacer("&", `\&`, "'", `\'`)

// nameField is the name of the file that is about to be downloaded.
const nameField = "%(filename)j"

// itemFields is what parseItem reads.
const itemFields = "%(.{playlist_autonumber,playlist_index,n_entries,playlist_title,playlist_id,format_id,id,extractor_key,title,is_live})j"

// anonymous reports whether the item has no page of its own that yt-dlp knows. Its
// title and ID are then the last part of the address.
func (request DownloadRequest) anonymous() bool {
	return request.Site == "Generic" && request.ConfigFile == ""
}

// itemID is the ID the files are named after.
func (request DownloadRequest) itemID() string {
	if request.anonymous() {
		return fmt.Sprintf("%x", sha256.Sum256([]byte(request.URL)))[:12]
	}
	return request.ID
}

// soundCodec is what the site calls the sound that is taken, or nothing.
func (request DownloadRequest) soundCodec() string {
	for _, stream := range request.Streams {
		if codecNamed(stream.AudioCodec) {
			return stream.AudioCodec
		}
	}
	return ""
}

// ItemRanges writes numbers the way yt-dlp reads them: "1-3,9".
func ItemRanges(items []int) string {
	items = slices.Compact(slices.Sorted(slices.Values(items)))
	var ranges []string
	for start := 0; start < len(items); {
		end := start
		for end+1 < len(items) && items[end+1] == items[end]+1 {
			end++
		}
		text := strconv.Itoa(items[start])
		if end > start {
			text += "-" + strconv.Itoa(items[end])
		}
		ranges, start = append(ranges, text), end+1
	}
	return strings.Join(ranges, ",")
}

// What yt-dlp is told to call the parts of a file name that are made from what a
// site says.
const (
	titleField   = "caxxxd_title"
	listField    = "caxxxd_list"
	linesField   = "caxxxd_lines"
	previewField = "caxxxd_preview"
	numberField  = "caxxxd_number"
)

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
	return shortNameOf(field, units, `[\x00-\uFFFF]`)
}

func shortNameOf(field string, units int, plain string) string {
	return `[\s.]*(?P<` + field + `>[^\s.](?:[\U00010000-\U0010FFFF]|` + plain + `{1,2}){0,` + strconv.Itoa(units/2-1) + `})`
}

// recordedAt is how the name of a recording says when it began.
const recordedAt = " 2006-01-02 15_04_05"

// titlePattern is shortName for the title of the item. yt-dlp ends the title of a live
// one with the date and the time, but for the seconds. They are left out here, so that a
// long title does not cost any of it.
func titlePattern(request DownloadRequest, units int) string {
	if !request.Live {
		return shortName(titleField, units)
	}
	return shortNameOf(titleField, max(units-len(recordedAt), 4), `(?:(?! \d{4}-\d\d-\d\d \d\d:\d\d$)[\x00-\uFFFF])`)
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
	name := "%(" + titleField + "|Untitled)s"
	if request.Live {
		// A second recording must not be taken for the first, so the seconds count too.
		name += request.Began.Local().Format(recordedAt)
	}
	name += " [%(id)s]"
	switch request.Mode {
	case domain.MediaModeVideo:
		name += " [" + videoChoice(request) + "]"
	case domain.MediaModeAudio:
		name += " [" + audioChoice(request) + "]"
	case domain.MediaModeSubtitles:
		if request.automaticOnly() {
			name += automaticMark
		}
	case domain.MediaModeCover:
		name += " [cover]"
	}
	name += request.sectionMark()
	if request.Playlist {
		// The place in the list is no part of the name: a list that has changed
		// since would give the items other names, and download them again. The
		// number a track has on its album stays. What is in the brackets sets lists
		// with one title apart, and the brackets keep a list called ".." from
		// leading out of the destination.
		if request.Mode == domain.MediaModeAudio {
			name = "%(" + numberField + "&{} |)s" + name
		}
		name = "%(" + listField + "|Playlist)s [%(playlist_id|list)s]/" + name
	}
	return name + ".%(ext)s"
}

// numberRule takes the number a track has on its album, when the list is that album.
// Of an album on several discs a number alone says little.
const numberRule = `%(album|)s|%(playlist_title|)s|%(disc_number|)s|%(track_number&{\:02d}|)s:^(.+)\|(?:Album - )?\1\|\|(?P<` + numberField + `>\d+)$`

func videoChoice(request DownloadRequest) string {
	if manualVideo(request) {
		return streamLabel(request)
	}
	const height = "%(" + linesField + "&{}p|video)s"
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
	// The full track must not be taken for downloaded because a preview is there.
	return choice + "%(" + previewField + "& preview|)s"
}

func buildSubtitleArgs(request DownloadRequest) ([]string, error) {
	if len(request.Subtitles) == 0 {
		return nil, errors.New("a subtitle track is required")
	}
	var codes []string
	uploaded, automatic := "--no-write-subs", "--no-write-auto-subs"
	for _, track := range request.Subtitles {
		if track.Language == "" {
			return nil, errors.New("a subtitle track needs a language")
		}
		codes = append(codes, "^"+regexp.QuoteMeta(track.Language)+"$")
		if track.Automatic {
			automatic = "--write-auto-subs"
		} else {
			uploaded = "--write-subs"
		}
	}
	return append([]string{"--skip-download", "--ignore-no-formats-error", uploaded, automatic},
		"--sub-langs", strings.Join(codes, ","),
		"--sub-format", strings.Join(textFormats, "/")+"/best",
		"--convert-subs", "srt",
		"--extractor-args", noTranslations,
	), nil
}

// automaticMark tells a file with automatic captions from one with uploaded ones.
const automaticMark = " [automatic]"

func (request DownloadRequest) automaticOnly() bool {
	return len(request.Subtitles) > 0 && !slices.ContainsFunc(request.Subtitles, func(track SubtitleTrack) bool { return !track.Automatic })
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
			return append(args, tagArgs("")...), nil
		}
		container, err := containerName(request.Container)
		if err != nil {
			return nil, err
		}
		args = append(args, "--merge-output-format", container, "--remux-video", container)
		return append(args, tagArgs(container)...), nil
	}

	container := request.Container
	if container == "" {
		container = domain.VideoContainerMKV
	}
	name, err := containerName(container)
	if err != nil {
		return nil, err
	}

	args := append(linesArgs(),
		"-f", presetVideoSelector(container, request.MaxHeight, request.Language, request.Playlist),
		"--merge-output-format", name,
		// The merge option alone does nothing for an already combined stream.
		"--remux-video", name,
	)
	return append(args, tagArgs(name)...), nil
}

// linesArgs names a picture by its shorter side, like the menu does: a video filmed
// upright in 1080x1920 is one of 1080p.
func linesArgs() []string {
	return []string{
		"--parse-metadata", "video:%(height|)s:^(?P<" + linesField + `>[1-9]\d*)$`,
		"--parse-metadata", "video:%(aspect_ratio|)s|%(width|)s:^0[.]\\d+\\|(?P<" + linesField + `>[1-9]\d*)$`,
	}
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

	format := request.AudioFormat
	if format == "" {
		format = domain.AudioFormatSource
	}
	selector := presetAudioSelector(format, request.Language)
	if request.AudioFormatID != "" {
		selector = request.AudioFormatID
	}

	args := []string{
		"--parse-metadata", "video:%(format_id)s:(?P<" + previewField + `>_preview)(?:-[0-9]+)?$`,
		"-f", selector,
	}
	conversion, err := conversionArgs(format, request.soundCodec())
	if err != nil {
		return nil, err
	}
	args = append(args, conversion...)
	args = append(args, tagArgs(tagContainer(format))...)
	return append(args, coverArgs(request, format)...), nil
}

// conversionArgs makes a sound file out of what was downloaded. codec is what the
// site calls the sound that is taken, or nothing where that is not known.
func conversionArgs(format domain.AudioFormat, codec string) ([]string, error) {
	source := Format{AudioCodec: codec}
	switch format {
	case domain.AudioFormatSource:
		if !extractable(codec) {
			// yt-dlp would make a small MP3 out of any other codec.
			return []string{"--remux-video", "mka", "--ppa", "VideoRemuxer+ffmpeg_o:-vn"}, nil
		}
		// "best" means as it is. The quality counts only for a codec nobody named.
		return []string{"-x", "--audio-format", "best", "--audio-quality", "0"}, nil
	case domain.AudioFormatMP3:
		return []string{"-x", "--audio-format", "mp3", "--audio-quality", "0"}, nil
	case domain.AudioFormatOpus:
		// The encoder's own choice of 96k is low for stereo.
		args := []string{"-x", "--audio-format", "opus", "--audio-quality", "160K"}
		if codec != "" && !isOpus.holds(source) {
			// It refuses the way Dolby orders six channels.
			args = append(args, "--ppa", "ExtractAudio+ffmpeg_o:-af aformat=channel_layouts=7.1|5.1|stereo|mono")
		}
		return args, nil
	case domain.AudioFormatWAV:
		args := []string{"-x", "--audio-format", "wav"}
		if codec != "" && isLossless.holds(source) {
			// 16 bits would cut a recording of 24 short.
			args = append(args, "--ppa", "ExtractAudio+ffmpeg_o:-c:a pcm_s24le")
		}
		return args, nil
	case domain.AudioFormatM4A, domain.AudioFormatFLAC:
		return []string{"-x", "--audio-format", string(format)}, nil
	default:
		return nil, fmt.Errorf("unsupported audio format %q", format)
	}
}

// coverPath is where yt-dlp has put the picture. It tries the best one first and
// drops those that would not load, so the one it saved is the last of the list.
const coverPath = "%(thumbnails.-1.filepath)j"

// coverArgs puts the picture into the sound file, next to it, or both. One that
// does not load costs a warning and never the sound.
func coverArgs(request DownloadRequest, format domain.AudioFormat) []string {
	var args []string
	use := request.Cover
	if use != domain.CoverNone && format != domain.AudioFormatWAV {
		// WAV has no place for a picture.
		args = append(args, "--embed-thumbnail")
	}
	if use == domain.CoverBoth {
		args = append(args, "--write-thumbnail")
	}
	if len(args) == 0 {
		return nil
	}
	args = append(args, originalArgs(request, largestInside)...)
	args = append(args, "--print", "after_move:"+coverMarker+coverPath)
	// A PNG can be too large for a FLAC file, and players differ in what they show.
	return append(args, imageArgs("jpg")...)
}

// imageArgs turns the picture into a format every player and Finder can show. One
// that has it already is not touched.
func imageArgs(formats string) []string {
	return []string{
		"--convert-thumbnails", formats,
		// ffmpeg's own default for JPEG is visibly poor.
		"--ppa", "ThumbnailsConvertor+ffmpeg_o:-q:v 2",
	}
}
