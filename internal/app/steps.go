package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// stage is one place the conversation can be. Unlike a screen, a stage is only
// ever entered by finishing the one before it or by going back to it.
type stage int

const (
	stageLink stage = iota
	stageRange
	stageRangeStart
	stageRangeEnd
	stageRangeConfirm
	stageMode
	stageVideoQuality
	stageVideoContainer
	stageAudioFormat
	stageSubtitleTrack
	stageManualVideo
	stageManualAudio
	stageReview
	stageDownload
	stageSource
	stageSources
	stageBrowserPage
	stageCapture
	stageQueue
	stageHistory
	stageFolder
	stageCookies
	// stageResult is the finished download on the same screen as its progress. It
	// is a way out of a playlist saved in part, never a step of its own.
	stageResult
)

// stepTitles are the steps the status bar counts. Several stages share one
// step: choosing a container is still choosing a format.
var stepTitles = []string{"Link", "Media", "Format", "Review", "Download"}

// stepOf maps a stage onto its step number.
func stepOf(current stage) int {
	switch current {
	case stageLink, stageBrowserPage, stageCapture:
		return 1
	case stageRange, stageRangeStart, stageRangeEnd, stageRangeConfirm, stageMode:
		return 2
	case stageReview:
		return 4
	case stageDownload:
		return 5
	default:
		return 3
	}
}

// placeOf names the stages beside the flow, which are not a step toward a file.
func placeOf(current stage) string {
	switch current {
	case stageSources:
		return "Supported sources"
	case stageQueue:
		return "Queue"
	case stageHistory:
		return "History"
	case stageFolder:
		return "Download folder"
	case stageCookies:
		return "Browser cookies"
	default:
		return ""
	}
}

// screen starts the display for a stage: a cleared terminal, where it stands,
// whatever the previous screen left to say, and the media being decided about.
//
// Everything a step draws is drawn again here, every time, which is what makes
// a step a screen rather than another entry in a growing transcript.
func (a *App) screen(current stage) {
	a.current = current

	a.console.Screen()
	switch place := placeOf(current); {
	case current == stageSource:
		// The opening menu is the only screen with room for the logo:
		// everywhere else that space belongs to the media.
		a.console.Logo(a.banner())
	case place != "":
		a.console.Place(place)
	default:
		a.console.Step(stepOf(current))
	}
	a.deliver()

	if a.info.Title != "" && showsMedia(current) {
		a.showMedia()
	}
}

// showsMedia reports whether a stage is a decision about the media itself and
// should keep it in view. The review draws its own summary, and the link step
// is where a new item is chosen.
func showsMedia(current stage) bool {
	switch current {
	case stageRange, stageRangeStart, stageRangeEnd, stageRangeConfirm, stageMode, stageVideoQuality, stageVideoContainer,
		stageAudioFormat, stageSubtitleTrack, stageManualVideo, stageManualAudio:
		return true
	default:
		return false
	}
}

// step runs one stage and reports which stage comes next.
func (a *App) step(ctx context.Context, current stage) (stage, error) {
	a.screen(current)

	switch current {
	case stageSource:
		return a.askSource(ctx)
	case stageSources:
		return a.showSources()
	case stageBrowserPage:
		return a.askBrowserPage(ctx)
	case stageCapture:
		return a.askCapture(ctx)
	case stageQueue:
		return a.askQueue()
	case stageHistory:
		return a.askHistory()
	case stageFolder:
		return a.changeFolder()
	case stageCookies:
		return a.changeCookies()
	case stageLink:
		return a.askLink(ctx)
	case stageRange:
		return a.askRange()
	case stageRangeStart:
		return a.askRangeStart()
	case stageRangeEnd:
		return a.askRangeEnd()
	case stageRangeConfirm:
		return a.confirmRange()
	case stageMode:
		return a.askMode()
	case stageVideoQuality:
		return a.askVideoQuality()
	case stageVideoContainer:
		return a.askContainer()
	case stageAudioFormat:
		return a.askAudioFormat()
	case stageSubtitleTrack:
		return a.askSubtitleTrack()
	case stageManualVideo:
		return a.askManualVideo()
	case stageManualAudio:
		return a.askManualAudio()
	case stageReview:
		return a.askReview()
	case stageDownload:
		return a.runDownload(ctx)
	default:
		return stageLink, nil
	}
}

// askLink takes a URL and turns it into media the rest of the flow can talk
// about. It is also where a failed lookup comes back to.
func (a *App) askLink(ctx context.Context) (stage, error) {
	browser := a.preferences.CookieBrowser
	if browser == "" {
		browser = "off"
	}
	// A URL from the command line is offered as a prefilled answer, and so is
	// the one already loaded: coming back to this step to fix a typo should
	// not mean typing the whole link again.
	prefill := a.initialURL
	if prefill == "" {
		prefill = a.url
	}

	typed, err := a.prompt.Text(
		"Paste a media URL",
		"One item or a playlist · Browser cookies: "+browser,
		prefill,
	)
	if errors.Is(err, ErrBack) {
		a.resetForNextDownload()
		return stageSource, nil
	}
	if err != nil {
		return stageLink, err
	}
	a.initialURL = ""

	value := strings.TrimSpace(typed)
	if value == "" {
		a.resetForNextDownload()
		return stageSource, nil
	}

	return a.openLink(ctx, value)
}

// openLink starts over with a new item.
func (a *App) openLink(ctx context.Context, link string) (stage, error) {
	a.url = link
	if !a.sectionFixed {
		a.options.Section = nil
	}
	return a.fetchMetadata(ctx)
}

// fetchMetadata asks yt-dlp what the link actually is.
func (a *App) fetchMetadata(ctx context.Context) (stage, error) {
	if err := a.confirmTools(ctx); err != nil {
		return stageLink, err
	}
	// The link is on the line right above this one; repeating it here would
	// only push the title that comes next further down.
	spinner := a.console.Spinner("Asking yt-dlp what this is")
	defer spinner.Stop()

	var (
		info ytdlp.MediaInfo
		err  error
	)
	if interrupted(ctx, func(runCtx context.Context) {
		client := a.options.Client
		client.ConfigFile = a.captureConfig
		if a.capture != nil {
			client.CookieBrowser = ""
		}
		info, err = client.Fetch(runCtx, a.url)
	}) {
		return stageLink, errQuit
	}

	if err != nil {
		spinner.Fail("That link did not resolve")
		// The rejected URL is not a loaded item. Do not offer it as the next
		// answer when the user chooses to try another link.
		a.url = ""
		if a.capture != nil {
			return a.reportFailure(classifyMetadataError(err),
				recovery{"Choose another stream", "refresh the page or select another resource", stageCapture})
		}
		return a.reportFailure(classifyMetadataError(err),
			recovery{"Try another link", "start again from the URL", stageLink},
			recovery{"Choose a source", "try browser capture or another source", stageSource},
		)
	}

	if info.Duration <= 0 {
		// A bare media file does not say how long it is. The player that was
		// watched playing it did.
		info.Duration = a.capturedDuration()
	}
	if a.options.Section != nil {
		if info.Playlist {
			spinner.Fail("That is a playlist")
			return stageLink, errors.New("--section is for a single item, and this link is a playlist")
		}
		if err := a.options.Section.ValidateDuration(info.Duration); err != nil {
			spinner.Fail("That time range is not valid")
			return stageLink, fmt.Errorf("invalid --section %q: %w", a.options.Section.String(), err)
		}
	}

	spinner.Done("Found " + info.Title)
	a.info = info
	a.clearManualSelection()
	if previewOnly(info.Formats) {
		a.carry("Only a preview is available", previewReason)
	}
	if a.rangeOffered() {
		return stageRange, nil
	}
	return stageMode, nil
}

// rangeOffered reports whether a part of the item can be chosen here. A range
// given with --section is chosen already, and a playlist has no single timeline.
func (a *App) rangeOffered() bool { return !a.sectionFixed && !a.info.Playlist }

// showMedia is the heading every later step refers back to.
func (a *App) showMedia() {
	platform := a.info.Platform
	if platform == "Youtube" {
		platform = "YouTube"
	}

	duration, extent := ui.FormatDuration(a.info.Duration), bestPicture(a.info.Formats)
	if a.info.Playlist {
		extent = itemsLabel(a.info)
		if a.info.Duration <= 0 {
			duration = ""
		}
	}

	facts := []string{}
	for _, fact := range []string{a.info.Uploader, platform, duration, extent} {
		if fact != "" {
			facts = append(facts, fact)
		}
	}
	a.console.Heading(a.info.Title, strings.Join(facts, " · "))
}

// bestPicture is the tallest picture the site offers, which is what the quality
// step is about to be decided against.
func bestPicture(formats []ytdlp.Format) string {
	tallest := 0
	for _, format := range formats {
		tallest = max(tallest, format.Height)
	}
	if tallest == 0 {
		return ""
	}
	return "up to " + strconv.Itoa(tallest) + "p"
}

// askMode is the top-level choice: keep the picture, or only the sound.
func (a *App) askMode() (stage, error) {
	choices := []Choice{
		{Label: "Video", Detail: "picture and sound, merged into one file"},
		{Label: "Audio", Detail: "sound only, ready for a music library"},
		{Label: "Subtitles", Detail: "plain text only, without video or audio"},
		backChoice,
	}

	initial := 0
	if a.mode == domain.MediaModeAudio || a.info.SoundOnly {
		initial = 1
	}
	if a.info.Playlist && a.info.SoundOnly {
		// At most one item was looked at. The others may still differ.
		choices[0].Detail = "this playlist looks like sound alone"
	}
	if a.mode == domain.MediaModeSubtitles {
		initial = 2
	}
	picked, err := a.prompt.Choose("What do you want out of it?", choices, initial)
	if err != nil {
		return stageMode, err
	}

	subtitlesOnly := len(a.info.Formats) == 0 && !a.info.Playlist
	switch picked {
	case 0:
		if subtitlesOnly {
			a.carry("No media streams available", "This item only offers subtitles. Choose Subtitles instead.")
			return stageMode, nil
		}
		if a.info.SoundOnly && !a.info.Playlist {
			a.carry("No picture here", "This item is sound alone. Choose Audio instead.")
			return stageMode, nil
		}
		a.mode = domain.MediaModeVideo
		a.clearManualSelection()
		return stageVideoQuality, nil
	case 1:
		if subtitlesOnly {
			a.carry("No media streams available", "This item only offers subtitles. Choose Subtitles instead.")
			return stageMode, nil
		}
		a.mode = domain.MediaModeAudio
		a.clearManualSelection()
		return stageAudioFormat, nil
	case 2:
		if a.info.Playlist {
			a.carry("Subtitles come one item at a time", "Paste the link of a single item to get its transcript.")
			return stageMode, nil
		}
		if len(a.info.Subtitles) == 0 {
			a.carry("No subtitles available", "This item has no uploaded or automatic subtitle tracks.")
			return stageMode, nil
		}
		a.mode = domain.MediaModeSubtitles
		a.clearManualSelection()
		return stageSubtitleTrack, nil
	default:
		if a.rangeOffered() {
			return stageRange, nil
		}
		return a.backFromRange(), nil
	}
}

// askSubtitleTrack picks exactly one language and source. Uploaded subtitles
// come first in metadata order, with automatic captions labelled explicitly.
func (a *App) askSubtitleTrack() (stage, error) {
	choices := make([]Choice, 0, len(a.info.Subtitles)+1)
	for _, track := range a.info.Subtitles {
		source := "uploaded"
		if track.Automatic {
			source = "automatic"
		}
		choices = append(choices, Choice{
			Label:  track.Name + " · " + source,
			Detail: track.Language,
		})
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Subtitle language", choices, 0)
	if err != nil {
		return stageSubtitleTrack, err
	}
	if picked == len(choices)-1 {
		return stageMode, nil
	}
	a.subtitle = a.info.Subtitles[picked]
	return stageReview, nil
}

// askRange decides whether this item should be downloaded whole or clipped.
// CLI-provided ranges never enter this stage: they are an explicit choice that
// has already been parsed before the interface starts.
func (a *App) askRange() (stage, error) {
	duration := ui.FormatDuration(a.info.Duration)
	choices := []Choice{
		{Label: "Whole video", Detail: "download all " + duration},
		{Label: "Choose a range", Detail: "set start → set end → confirm your clip"},
		backChoice,
	}

	picked, err := a.prompt.Choose("Time range", choices, 0)
	if err != nil {
		return stageRange, err
	}

	switch picked {
	case 0:
		a.options.Section = nil
		return a.finishRange(), nil
	case 1:
		a.rangeDraft = domain.TimeRange{}
		if a.options.Section != nil {
			a.rangeDraft = *a.options.Section
		}
		return stageRangeStart, nil
	default:
		return a.backFromRange(), nil
	}
}

func (a *App) askRangeStart() (stage, error) {
	a.console.Accent("1 / 3  ·  Where should the clip start?")
	initial := ""
	if a.rangeDraft.Start > 0 {
		initial = ui.FormatDuration(float64(a.rangeDraft.Start))
	}
	typed, err := a.prompt.Text(
		"Start at",
		"Seconds: 90 · Timecode: 1:30 or 0:01:30 · Beginning: 0",
		initial,
	)
	if errors.Is(err, ErrBack) {
		return stageRange, nil
	}
	if err != nil {
		return stageRangeStart, err
	}
	start, parseErr := domain.ParseTimecode(typed)
	if parseErr != nil {
		return a.rangeError(parseErr, stageRangeStart), nil
	}
	if a.info.Duration <= 0 || math.IsNaN(a.info.Duration) || math.IsInf(a.info.Duration, 0) {
		return a.rangeError(fmt.Errorf("video duration is unavailable; choose Whole video instead"), stageRange), nil
	}
	if float64(start) >= a.info.Duration {
		return a.rangeError(fmt.Errorf("start must be before the video ends at %s", ui.FormatDuration(a.info.Duration)), stageRangeStart), nil
	}
	a.rangeDraft.Start = start
	return stageRangeEnd, nil
}

func (a *App) askRangeEnd() (stage, error) {
	a.console.Accent("2 / 3  ·  Where should the clip end?")
	a.console.Text("Starts at " + ui.FormatDuration(float64(a.rangeDraft.Start)) + " · video ends at " + ui.FormatDuration(a.info.Duration))
	initial := ""
	if a.rangeDraft.End > a.rangeDraft.Start {
		initial = ui.FormatDuration(float64(a.rangeDraft.End))
	}
	typed, err := a.prompt.Text("End at", "Use a position in the video, not a duration: 120 or 2:00.", initial)
	if errors.Is(err, ErrBack) {
		return stageRangeStart, nil
	}
	if err != nil {
		return stageRangeEnd, err
	}
	end, parseErr := domain.ParseTimecode(typed)
	if parseErr != nil {
		return a.rangeError(parseErr, stageRangeEnd), nil
	}
	draft := domain.TimeRange{Start: a.rangeDraft.Start, End: end}
	if err := draft.ValidateDuration(a.info.Duration); err != nil {
		return a.rangeError(err, stageRangeEnd), nil
	}
	a.rangeDraft = draft
	return stageRangeConfirm, nil
}

func (a *App) confirmRange() (stage, error) {
	a.console.Accent("3 / 3  ·  Check your clip")
	a.console.PanelFields("Your clip", []ui.Field{
		{Label: "From", Value: ui.FormatDuration(float64(a.rangeDraft.Start))},
		{Label: "To", Value: ui.FormatDuration(float64(a.rangeDraft.End))},
		{Label: "Clip length", Value: ui.FormatDuration(float64(a.rangeDraft.End - a.rangeDraft.Start))},
	})
	picked, err := a.prompt.Choose("Confirm this clip?", []Choice{
		{Label: "Use this clip", Detail: "continue with these start and end times"},
		{Label: "Change start", Detail: "choose a different beginning"},
		{Label: "Change end", Detail: "choose a different ending"},
		{Label: "Cancel changes", Detail: "keep the previous selection"},
	}, 0)
	if errors.Is(err, ErrBack) {
		picked, err = 3, nil
	}
	if err != nil {
		return stageRangeConfirm, err
	}
	switch picked {
	case 0:
		section := a.rangeDraft
		a.options.Section = &section
		return a.finishRange(), nil
	case 1:
		return stageRangeStart, nil
	case 2:
		return stageRangeEnd, nil
	default:
		if a.rangeReturn == stageReview {
			return a.backFromRange(), nil
		}
		return stageRange, nil
	}
}

func (a *App) rangeError(err error, retry stage) stage {
	a.carry("Check the time", err.Error())
	return retry
}

func (a *App) finishRange() stage {
	next := a.rangeReturn
	a.rangeReturn = stageMode
	return next
}

func (a *App) backFromRange() stage {
	next := a.rangeReturn
	a.rangeReturn = stageMode
	if next == stageReview {
		return stageReview
	}
	if a.capture != nil {
		return stageCapture
	}
	return stageLink
}

// askVideoQuality offers the presets, plus the exact stream table.
func (a *App) askVideoQuality() (stage, error) {
	presets := domain.VideoPresets()
	if a.info.Playlist {
		// A stream belongs to one item. The next one has others.
		presets = slices.DeleteFunc(presets, func(preset domain.VideoPreset) bool { return preset.Manual })
	}
	choices := make([]Choice, 0, len(presets)+1)
	for _, preset := range presets {
		choices = append(choices, Choice{Label: preset.Label, Detail: qualityDetail(preset)})
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Video quality", choices, 0)
	if err != nil {
		return stageVideoQuality, err
	}
	if picked == len(choices)-1 {
		return stageMode, nil
	}

	preset := presets[picked]
	if preset.Manual {
		return stageManualVideo, nil
	}

	a.maxHeight = preset.MaxHeight
	a.clearManualSelection()
	return stageVideoContainer, nil
}

func qualityDetail(preset domain.VideoPreset) string {
	switch {
	case preset.Manual:
		return "pick exact streams from the table"
	case preset.MaxHeight == 0:
		return "whatever the site offers"
	default:
		return "never taller than this"
	}
}

// containerChoice is a container caxxxd can remux into.
type containerChoice struct {
	container domain.VideoContainer
	label     string
	// detail is what can be said of it in general, for when the streams this
	// very item would put into it are not known.
	detail string
}

// containerChoices are in display order.
var containerChoices = []containerChoice{
	{
		container: domain.VideoContainerMKV,
		label:     "MKV",
		detail:    "maximum source quality, recommended",
	},
	{
		container: domain.VideoContainerMP4,
		label:     "MP4",
		detail:    "the best picture, whichever codec it comes in",
	},
	{
		container: domain.VideoContainerMP4H264,
		label:     "MP4 · H.264",
		detail:    "for QuickTime and older devices, often in a lower resolution",
	},
	{
		container: domain.VideoContainerWebM,
		label:     "WebM",
		detail:    "AV1 or VP9 + Opus where available",
	},
}

// containerDetail says what the item would be downloaded as. caxxxd does not
// transcode, so the container decides which streams there are to choose from,
// and that can cost resolution: the place to see it is before choosing.
func (a *App) containerDetail(choice containerChoice) string {
	if len(a.info.Formats) == 0 {
		return choice.detail
	}
	streams := ytdlp.PresetStreams(a.info.Formats, choice.container, a.maxHeight)
	if len(streams) == 0 {
		return "not available for this item"
	}
	summary := streamSummary(streams, a.options.Section == nil)
	if summary == "" {
		return choice.detail
	}

	if choice.container == domain.VideoContainerMKV {
		summary += " · recommended"
	}
	if note := quickTimeNote(choice.container, streams); note != "" {
		summary += " · " + note
	}
	return summary
}

// quickTimeNote says whether an MP4 made of streams opens in QuickTime, or
// nothing when their codecs do not tell: a site that does not name them leaves
// nothing to promise.
func quickTimeNote(container domain.VideoContainer, streams []ytdlp.Format) string {
	if container != domain.VideoContainerMP4 && container != domain.VideoContainerMP4H264 || len(streams) == 0 {
		return ""
	}
	sure := true
	for _, stream := range streams {
		for _, codec := range []string{stream.VideoCodec, stream.AudioCodec} {
			switch codecName(codec) {
			case "AV1", "VP9", "Opus", "Vorbis":
				return "may not open in QuickTime"
			case "H.264", "AAC":
			default:
				sure = sure && codec == "none"
			}
		}
	}
	if !sure {
		return ""
	}
	return "opens in QuickTime"
}

func containerLabel(container domain.VideoContainer) string {
	for _, option := range containerChoices {
		if option.container == container {
			return option.label
		}
	}
	return strings.ToUpper(string(container))
}

func containerIndex(container domain.VideoContainer) int {
	for index, option := range containerChoices {
		if option.container == container {
			return index
		}
	}
	return 0
}

// askContainer picks the file the streams are merged into.
func (a *App) askContainer() (stage, error) {
	choices := make([]Choice, 0, len(containerChoices)+1)
	for _, option := range containerChoices {
		choices = append(choices, Choice{Label: option.label, Detail: a.containerDetail(option)})
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Container", choices, containerIndex(a.container))
	if err != nil {
		return stageVideoContainer, err
	}
	if picked == len(choices)-1 {
		return stageVideoQuality, nil
	}

	a.container = containerChoices[picked].container
	return stageReview, nil
}

func audioPresetIndex(format domain.AudioFormat) int {
	for index, preset := range domain.AudioPresets() {
		if preset.Format == format && !preset.Manual {
			return index
		}
	}
	return 0
}

// audioPresetDetails explains each audio choice in one honest line.
var audioPresetDetails = map[string]string{
	"source": "avoids unnecessary re-encoding",
	"opus":   "efficient and high quality",
	"m4a":    "strong Apple compatibility",
	"mp3":    "widest compatibility, re-encoded",
	"flac":   "lossless container, but the source is already lossy",
	"wav":    "uncompressed output, but the source is already lossy",
	"manual": "pick an exact audio stream yourself",
}

// askAudioFormat picks what the sound is written as.
func (a *App) askAudioFormat() (stage, error) {
	presets := domain.AudioPresets()
	if a.info.Playlist {
		presets = slices.DeleteFunc(presets, func(preset domain.AudioPreset) bool { return preset.Manual })
	}
	choices := make([]Choice, 0, len(presets)+1)
	for _, preset := range presets {
		choices = append(choices, Choice{Label: preset.Label, Detail: audioPresetDetails[preset.ID]})
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Audio format", choices, audioPresetIndex(a.audioFormat))
	if err != nil {
		return stageAudioFormat, err
	}
	if picked == len(choices)-1 {
		return stageMode, nil
	}

	preset := presets[picked]
	if preset.Manual {
		if len(a.audioStreams()) == 0 {
			a.carry("No separate audio streams", "This item only offers sound merged with picture.")
			return stageAudioFormat, nil
		}
		return stageManualAudio, nil
	}

	if preset.ShowLossySourceWarning {
		accepted, err := a.confirmLossyConversion(preset.Format)
		if err != nil {
			return stageAudioFormat, err
		}
		if !accepted {
			return stageAudioFormat, nil
		}
	}

	a.audioFormat = preset.Format
	a.manual.audioID = ""
	return stageReview, nil
}

// confirmLossyConversion says plainly that the conversion cannot help, then
// lets the user have it anyway.
func (a *App) confirmLossyConversion(format domain.AudioFormat) (bool, error) {
	name := strings.ToUpper(string(format))
	a.console.Notice("Converting to "+name+" cannot recover quality",
		"The source audio is already lossy. Converting it to "+name+" makes a much larger",
		"file without bringing back any of the detail the site threw away.",
		"",
		a.console.Theme().Slate.Sprint("\"Best source audio\" is the highest fidelity actually available."),
	)

	picked, err := a.prompt.Choose("Continue with "+name+"?", []Choice{
		{Label: "Yes, use " + name, Detail: "I know what it costs"},
		{Label: "No, choose another format", Detail: "go back to the list"},
	}, 1)
	if errors.Is(err, ErrBack) {
		return false, nil
	}
	return picked == 0, err
}

// chooseStream shows the exact stream table. The row after the last stream is
// the way back.
func (a *App) chooseStream(question string, streams []ytdlp.Format) (int, error) {
	layout := func(width int) (string, []Choice) {
		table := tableFor(width)
		return question + "\n" + table.header(), append(streamChoices(streams, table), backChoice)
	}
	if table, ok := a.prompt.(tablePrompter); ok {
		return table.ChooseRow(layout, 0)
	}
	question, choices := layout(a.console.Width())
	return a.prompt.Choose(question, choices, 0)
}

// askManualVideo picks from anything carrying a picture.
func (a *App) askManualVideo() (stage, error) {
	streams := a.videoStreams()
	picked, err := a.chooseStream("Choose a video stream", streams)
	if err != nil {
		return stageManualVideo, err
	}
	if picked == len(streams) {
		return stageVideoQuality, nil
	}

	selected := streams[picked]
	if selected.Kind == ytdlp.FormatKindMuxed {
		a.manual = manualSelection{muxedID: selected.ID}
		return stageReview, nil
	}

	// A video-only stream is only half a download; it needs sound next. When
	// there is no sound to be had, saying so beats sending someone into an
	// empty table whose only row is the way back out of it.
	if len(a.audioStreams()) == 0 {
		a.carry("Nothing to pair "+selected.ID+" with",
			"This item offers no separate audio stream, so a video-only one cannot be completed.",
			"Choose a stream that already carries sound.")
		return stageManualVideo, nil
	}

	a.manual.muxedID = ""
	a.manual.videoID = selected.ID
	return stageManualAudio, nil
}

// askManualAudio picks from the streams that are sound alone.
func (a *App) askManualAudio() (stage, error) {
	streams := a.audioStreams()
	question := "Choose an audio stream"
	if a.manual.videoID != "" {
		question += " to pair with " + a.manual.videoID
	}

	picked, err := a.chooseStream(question, streams)
	if err != nil {
		return stageManualAudio, err
	}
	if picked == len(streams) {
		// Half a pair is not a selection: drop it on the way back.
		if a.mode == domain.MediaModeVideo {
			a.manual.videoID = ""
			return stageManualVideo, nil
		}
		return stageAudioFormat, nil
	}

	a.manual.audioID = streams[picked].ID
	if a.mode == domain.MediaModeAudio {
		a.audioFormat = domain.AudioFormatSource
	}
	return stageReview, nil
}

func (a *App) videoStreams() []ytdlp.Format {
	return ytdlp.FormatsByKind(a.info.Formats, ytdlp.FormatKindMuxed, ytdlp.FormatKindVideo)
}

func (a *App) audioStreams() []ytdlp.Format {
	return ytdlp.FormatsByKind(a.info.Formats, ytdlp.FormatKindAudio)
}

// askReview is the last look before anything is written to disk.
func (a *App) askReview() (stage, error) {
	a.console.PanelFields("Ready to download", a.reviewFields())

	choices := []Choice{
		{Label: "Download", Detail: "save the file with these settings"},
		{Label: "Add to queue", Detail: "save this selection for a later download"},
		{Label: "Change download folder", Detail: collapseHome(a.outputDir, a.options.Home), Apart: true},
	}
	if a.info.Playlist {
		choices[0].Detail = "save every item with these settings"
	}
	const queueIndex, folderIndex = 1, 2
	changeRange := -1
	if a.rangeOffered() {
		changeRange = len(choices)
		choices = append(choices, Choice{Label: "Change time range", Detail: "choose a different part of the video"})
	}
	backIndex := len(choices)
	choices = append(choices, backChoice)
	quitIndex := len(choices)
	choices = append(choices, quitChoice)

	picked, err := a.prompt.Choose("Start?", choices, 0)
	if err != nil {
		return stageReview, err
	}

	switch picked {
	case 0:
		return stageDownload, nil
	case folderIndex:
		if err := a.askDestination(); err != nil {
			return stageReview, err
		}
		return stageReview, nil
	case changeRange:
		a.rangeReturn = stageReview
		return stageRange, nil
	case queueIndex:
		return a.enqueueCurrent()
	case backIndex:
		return a.reviewReturn(), nil
	case quitIndex:
		return stageReview, errQuit
	default:
		return stageReview, errQuit
	}
}

// reviewFields is the plan, in the order someone checking it would read it.
func (a *App) reviewFields() []ui.Field {
	fields := []ui.Field{{Label: "Title", Value: a.info.Title}}
	if a.info.Playlist {
		fields = append(fields, ui.Field{Label: "Playlist", Value: itemsLabel(a.info) + " · saved in a folder of its own"})
	}
	if a.options.Section != nil {
		fields = append(fields, ui.Field{Label: "Time range", Value: a.options.Section.String()})
	}

	if a.mode == domain.MediaModeVideo {
		fields = append(fields, ui.Field{Label: "Mode", Value: "Video"})
		switch {
		case a.manual.muxedID != "":
			fields = append(fields, ui.Field{Label: "Stream", Value: a.manual.muxedID})
		case a.manual.videoID != "":
			fields = append(fields, ui.Field{Label: "Streams", Value: a.manual.videoID + " + " + a.manual.audioID})
		default:
			streams := ytdlp.PresetStreams(a.info.Formats, a.container, a.maxHeight)
			container := containerLabel(a.container)
			if note := quickTimeNote(a.container, streams); note != "" {
				container += " · " + note
			}
			fields = append(fields,
				ui.Field{Label: "Quality", Value: qualityLabel(a.maxHeight)},
				ui.Field{Label: "Container", Value: container},
			)
			if summary := streamSummary(streams, a.options.Section == nil); summary != "" {
				fields = append(fields, ui.Field{Label: "Streams", Value: summary})
			}
		}
	} else if a.mode == domain.MediaModeAudio {
		fields = append(fields, ui.Field{Label: "Mode", Value: "Audio"})
		if a.manual.audioID != "" {
			fields = append(fields, ui.Field{Label: "Stream", Value: a.manual.audioID})
		}
		fields = append(fields, ui.Field{Label: "Format", Value: audioFormatLabel(a.audioFormat)})
	} else {
		source := "Uploaded"
		if a.subtitle.Automatic {
			source = "Automatic"
		}
		fields = append(fields,
			ui.Field{Label: "Mode", Value: "Subtitles"},
			ui.Field{Label: "Language", Value: a.subtitle.Name + " (" + a.subtitle.Language + ")"},
			ui.Field{Label: "Source", Value: source},
			ui.Field{Label: "Format", Value: "Plain text (UTF-8)"},
		)
	}

	return append(fields, ui.Field{Label: "Destination", Value: collapseHome(a.outputDir, a.options.Home)})
}

// reviewReturn is the last stage that actually changed the selection.
func (a *App) reviewReturn() stage {
	if a.mode == domain.MediaModeSubtitles {
		return stageSubtitleTrack
	}
	if a.mode == domain.MediaModeAudio {
		if a.manual.audioID != "" {
			return stageManualAudio
		}
		return stageAudioFormat
	}
	if a.manual.chosen() {
		return stageManualVideo
	}
	return stageVideoContainer
}

func qualityLabel(maxHeight int) string {
	if maxHeight <= 0 {
		return "Best available"
	}
	return "Up to " + strconv.Itoa(maxHeight) + "p"
}

func audioFormatLabel(format domain.AudioFormat) string {
	if format == domain.AudioFormatSource || format == "" {
		return "Best source audio"
	}
	return strings.ToUpper(string(format))
}

// askDestination edits the download folder. The directory itself is only
// created when the download starts.
func (a *App) askDestination() error {
	typed, err := a.prompt.Text(
		"Download folder",
		"A full path, for example ~/Movies.",
		collapseHome(a.outputDir, a.options.Home),
	)
	if errors.Is(err, ErrBack) {
		return nil
	}
	if err != nil {
		return err
	}

	expanded := config.ExpandHome(strings.TrimSpace(typed), a.options.Home)
	if expanded == "" || !filepath.IsAbs(expanded) {
		a.carry("That is not a folder caxxxd can use",
			"Enter a full path, for example ~/Movies. The folder is created when the download starts.")
		return nil
	}

	a.outputDir = filepath.Clean(expanded)
	return nil
}

// changeFolder sets the download folder from the opening menu, where there is
// no download to remember it later.
func (a *App) changeFolder() (stage, error) {
	previous := a.outputDir
	if err := a.askDestination(); err != nil {
		return stageFolder, err
	}
	if a.outputDir != previous {
		a.savePreferences()
	}
	return stageSource, nil
}
