package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	stageMode
	stageVideoQuality
	stageVideoContainer
	stageAudioFormat
	stageSubtitleTrack
	stageSubtitleTracks
	stageItems
	stageItemNumbers
	stageManualVideo
	stageManualAudio
	stageReview
	stageCover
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
	// stageBatch goes on with the next of several links.
	stageBatch
	// stageAgain asks for a link that failed once more.
	stageAgain
)

// stepTitles are the steps the status bar counts. Several stages share one
// step: choosing a container is still choosing a format.
var stepTitles = []string{"Link", "Media", "Format", "Review", "Download"}

// stepOf maps a stage onto its step number.
func stepOf(current stage) int {
	switch current {
	case stageLink, stageBrowserPage, stageCapture, stageBatch, stageAgain:
		return 1
	case stageMode:
		return 2
	case stageReview, stageCover, stageRange, stageRangeStart, stageRangeEnd, stageSubtitleTracks, stageItems, stageItemNumbers:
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
	case stageRange, stageRangeStart, stageRangeEnd, stageMode, stageVideoQuality, stageVideoContainer, stageCover,
		stageAudioFormat, stageSubtitleTrack, stageSubtitleTracks, stageManualVideo, stageManualAudio, stageItems, stageItemNumbers:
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
		return a.askQueue(ctx)
	case stageHistory:
		return a.askHistory()
	case stageFolder:
		return a.changeFolder()
	case stageCookies:
		_, err := a.changeCookies()
		return stageSource, err
	case stageAgain:
		return a.openAgain(ctx)
	case stageLink:
		return a.askLink(ctx)
	case stageBatch:
		if len(a.batch) == 0 {
			return stageLink, nil
		}
		return a.openText(ctx, strings.Join(a.batch, " "), stageLink)
	case stageRange:
		return a.askRange()
	case stageRangeStart:
		return a.askRangeStart()
	case stageRangeEnd:
		return a.askRangeEnd()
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
	case stageSubtitleTracks:
		return a.askSubtitleTracks()
	case stageItems:
		return a.askItems()
	case stageItemNumbers:
		return a.askItemNumbers()
	case stageManualVideo:
		return a.askManualVideo()
	case stageManualAudio:
		return a.askManualAudio()
	case stageReview:
		return a.askReview()
	case stageCover:
		return a.askCover()
	case stageDownload:
		return a.runDownload(ctx)
	default:
		return stageLink, nil
	}
}

const linkQuestion = "Paste a link"

// askLink takes a URL and turns it into media the rest of the flow can talk
// about. It is also where a failed lookup comes back to.
func (a *App) askLink(ctx context.Context) (stage, error) {
	if link := a.initialURL; link != "" {
		// It came with the command, so there is nothing left to ask.
		a.initialURL, a.fromCommand = "", HasLink(link)
		return a.openText(ctx, link, stageLink)
	}

	// Coming back to this step to fix a typo should not mean typing the whole
	// link again.
	typed, err := a.ask(
		linkQuestion,
		"One item, a playlist, or several links · Browser cookies: "+a.cookieBrowser(),
		a.typedLinks(),
	)
	if errors.Is(err, ErrBack) {
		a.resetForNextDownload()
		return stageSource, nil
	}
	if err != nil {
		return stageLink, err
	}

	if strings.TrimSpace(typed) == "" {
		a.resetForNextDownload()
		return stageSource, nil
	}
	return a.openText(ctx, typed, stageLink)
}

// openText opens the link in what was typed or pasted, or says why it cannot.
func (a *App) openText(ctx context.Context, text string, back stage) (stage, error) {
	links := linksIn(text)
	switch len(links) {
	case 0:
		if back == stageLink {
			// Nobody has looked it up, so it is there to be corrected.
			a.refused = refusal{linkQuestion, text}
		}
		a.refuseText()
		return back, nil
	case 1:
		a.batch = nil
		a.screen(stageLink)
		return a.openLink(ctx, links[0])
	default:
		return a.openLinks(ctx, links)
	}
}

func (a *App) refuseText() {
	a.carry("That is not a link caxxxd can open", "Paste one full address, starting with https://")
}

// openLink starts over with a new item.
func (a *App) openLink(ctx context.Context, link string) (stage, error) {
	if !a.sectionFixed && link != a.url {
		a.options.Section = nil
	}
	a.url = link
	return a.fetchMetadata(ctx)
}

// sectionError is a --section that the item cannot be cut to.
type sectionError struct{ error }

// resolve asks yt-dlp what the link is, and takes the answer for the current item. An
// error that is explained is about the link, and any other but a sectionError ends the
// session.
func (a *App) resolve(ctx context.Context) (outcome, error) {
	// What went wrong with an earlier item says nothing about this one.
	a.logs = nil

	// The link is on the line right above this one; repeating it here would
	// only push the title that comes next further down.
	spinner := a.console.Spinner("Asking yt-dlp what this is")
	defer spinner.Stop()

	var (
		info  ytdlp.MediaInfo
		err   error
		ready bool
	)
	if interrupted(ctx, spinner, func(runCtx context.Context) {
		if ready = a.toolsRun(runCtx); !ready {
			return
		}
		client := a.options.Client
		client.ConfigFile = a.captureConfig
		if a.capture != nil {
			client.CookieBrowser = ""
		}
		info, err = client.Fetch(runCtx, a.url)
	}) {
		return outcomeCancelled, context.Canceled
	}
	switch {
	case ctx.Err() != nil:
		return outcomeFailed, ctx.Err()
	case !ready:
		spinner.Stop()
		if err := a.askForTools(ctx); err != nil {
			return outcomeFailed, err
		}
		a.screen(a.current)
		return a.resolve(ctx)
	case err != nil:
		spinner.Fail("That link did not resolve")
		return outcomeFailed, explain(classifyMetadataError(err))
	}

	if info.Duration <= 0 {
		// A bare media file does not say how long it is. The player that was
		// watched playing it did.
		info.Duration = a.capturedDuration()
	}
	if a.options.Section != nil {
		if info.Playlist {
			spinner.Fail("That is a playlist")
			return outcomeFailed, &sectionError{errors.New("--section is for a single item, and this link is a playlist")}
		}
		if err := a.options.Section.ValidateDuration(info.Duration); err != nil {
			spinner.Fail("That time range is not valid")
			return outcomeFailed, &sectionError{fmt.Errorf("invalid --section %q: %w", a.options.Section.String(), err)}
		}
	}

	spinner.Done("Found " + info.Title)
	if info.ID != a.info.ID || info.Platform != a.info.Platform {
		a.items = nil
	}
	// The list may have become shorter since they were chosen.
	a.items = slices.DeleteFunc(slices.Clone(a.items), func(position int) bool {
		return !slices.ContainsFunc(info.Entries, func(entry ytdlp.Entry) bool { return entry.Position == position })
	})
	a.info = info
	a.clearManualSelection()
	return outcomeDone, nil
}

// fetchMetadata looks at a link that has just been given.
func (a *App) fetchMetadata(ctx context.Context) (stage, error) {
	// A link and a range from one command belong together. Any later link is another one.
	together := a.fromCommand && len(a.queue)+len(a.batch) == 0
	a.fromCommand = false
	result, err := a.resolve(ctx)
	var (
		known  *explained
		misfit *sectionError
	)
	switch {
	case result == outcomeCancelled:
		// The link was not refused, so it stays for another try.
		a.carryHint("Stopped. Press Enter to ask again, or paste another link.")
		if a.capture != nil {
			return stageCapture, nil
		}
		return stageLink, nil
	case errors.As(err, &known) && a.capture != nil:
		a.url = ""
		return a.reportFailure(ctx, known.failure,
			recovery{label: "Choose another stream", detail: "refresh the page or select another resource", next: stageCapture})
	case errors.As(err, &known):
		// The rejected URL is not a loaded item. Do not offer it as the next
		// answer when the user chooses to try another link.
		return a.linkFailed(ctx, known.failure)
	case errors.As(err, &misfit) && !together:
		return a.linkFailed(ctx, misfit.failure())
	case err != nil:
		return stageLink, err
	}

	if len(a.batch) > 0 {
		a.carryHint(fmt.Sprintf("%d links. What you choose here goes for all of them.", len(a.batch)+1))
	}
	if previewOnly(a.info.Formats) {
		a.carry("Only a preview is available", previewReason)
	}
	if a.info.Live {
		a.carry("This is live right now",
			"It is recorded from the moment the download starts until it ends. Ctrl+C stops earlier and saves what there is.")
	}
	return stageMode, nil
}

// linkFailed says why a link did not open, and what can be done about it.
func (a *App) linkFailed(ctx context.Context, failure Failure) (stage, error) {
	a.failedURL, a.url = a.url, ""
	var ways []recovery
	another := recovery{label: "Try another link", detail: "go back to the link field, or paste a link", next: stageLink}
	menu := recovery{label: "Opening menu", detail: "web page capture, cookies, queue, and history", next: stageSource}
	if len(a.batch) > 0 {
		ways = append(ways, recovery{label: "Skip this link", detail: "go on without it, " + a.otherLinks() + " to look at", next: stageBatch})
		another.detail = "go back to the link field with the others"
		menu.detail = "leave the other links as well"
	}
	if failure.signInHelps() {
		ways = append(ways, withSession("link", stageAgain))
	}
	if failure.passes() {
		ways = append(ways, recovery{label: "Try again", detail: "ask for the same link once more", next: stageAgain})
	}
	next, err := a.reportFailure(ctx, failure, append(ways, another, menu)...)
	if next == stageSource && err == nil {
		a.resetForNextDownload()
	}
	return next, err
}

// openAgain asks for a link that failed once more.
func (a *App) openAgain(ctx context.Context) (stage, error) {
	link := a.failedURL
	a.failedURL = ""
	if link == "" {
		return stageLink, nil
	}
	a.screen(stageLink)
	return a.openLink(ctx, link)
}

// showMedia is the heading every later step refers back to.
func (a *App) showMedia() {
	duration, extent := ui.FormatDuration(a.info.Duration), bestPicture(a.info.Formats)
	if a.info.Live {
		duration = "live"
	}
	if a.info.Playlist {
		extent = itemsLabel(a.info)
		if a.info.Duration <= 0 {
			duration = ""
		}
	}

	facts := []string{}
	author := a.info.Artist
	if author == "" {
		author = a.info.Uploader
	}
	for _, fact := range []string{author, a.siteName(), duration, extent} {
		if fact != "" {
			facts = append(facts, fact)
		}
	}
	a.console.Heading(a.info.Title, strings.Join(facts, " · "))
}

// siteNames are the names of sites that yt-dlp writes in another way.
var siteNames = map[string]string{
	"Youtube": "YouTube", "Soundcloud": "SoundCloud", "TwitchVod": "Twitch", "TwitchClips": "Twitch", "ArchiveOrg": "archive.org",
}

// siteName is where the item is from. yt-dlp calls a plain link "Generic", and its
// host says more. That of a captured stream belongs to a player, not to the page.
func (a *App) siteName() string {
	if a.info.Platform == "Generic" {
		link, err := url.Parse(a.url)
		if err != nil || a.capture != nil {
			return ""
		}
		return strings.TrimPrefix(link.Hostname(), "www.")
	}
	if name, known := siteNames[a.info.Platform]; known {
		return name
	}
	return a.info.Platform
}

// bestPicture is the largest picture the site offers, which is what the quality
// step is about to be decided against.
func bestPicture(formats []ytdlp.Format) string {
	sizes := ytdlp.PictureSizes(formats)
	if len(sizes) == 0 {
		return ""
	}
	return "up to " + strconv.Itoa(sizes[0]) + "p"
}

// askMode is the top-level choice: the picture, the sound, the words, or the
// cover. What the item does not have is not offered.
func (a *App) askMode() (stage, error) {
	type row struct {
		choice Choice
		mode   domain.MediaMode
	}
	var rows []row
	add := func(mode domain.MediaMode, label, detail string) {
		rows = append(rows, row{Choice{Label: label, Detail: detail}, mode})
	}

	again, repeatable := a.sameAgain()
	if repeatable {
		add("", "Same as last time", again)
	}
	streams := a.info.Playlist || len(a.info.Formats) > 0
	switch {
	case a.info.Playlist && a.info.SoundOnly:
		// At most one item was looked at. The others may still differ.
		add(domain.MediaModeVideo, "Video", "this playlist looks like sound alone")
	case streams && !a.info.SoundOnly:
		add(domain.MediaModeVideo, "Video", "picture and sound in one file")
	}
	if streams {
		add(domain.MediaModeAudio, "Audio", "sound only, ready for a music library")
	}
	if len(a.info.Subtitles) > 0 {
		add(domain.MediaModeSubtitles, "Subtitles", "the words, plain or with times · "+counted(countLanguages(a.info.Subtitles), "language"))
	}
	switch {
	case a.info.Playlist:
		add(domain.MediaModeCover, "Cover", "the picture of every item, once if they share it")
	case a.info.Cover.Found:
		detail := "the picture that comes with it"
		if size := coverSize(a.info.Cover); size != "" {
			detail += " · " + size
		}
		add(domain.MediaModeCover, "Cover", detail)
	}

	wanted := a.mode
	if wanted == "" && !repeatable && a.info.SoundOnly {
		wanted = domain.MediaModeAudio
	}
	choices := make([]Choice, 0, len(rows)+1)
	initial := 0
	for index, row := range rows {
		choices = append(choices, row.choice)
		if wanted != "" && row.mode == wanted {
			initial = index
		}
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("What do you want out of it?", choices, initial)
	if err != nil {
		return stageMode, err
	}
	if picked >= len(rows) {
		if a.capture != nil {
			return stageCapture, nil
		}
		return stageLink, nil
	}

	a.clearManualSelection()
	a.repeated = false
	a.mode = rows[picked].mode
	switch a.mode {
	case "":
		a.mode = a.preferences.LastMode
		a.container, a.maxHeight = a.preferences.VideoContainer, a.preferences.MaxHeight
		a.audioFormat, a.cover = a.preferences.AudioFormat, a.preferences.Cover
		a.repeated = true
		return stageReview, nil
	case domain.MediaModeVideo:
		return a.videoStart(), nil
	case domain.MediaModeAudio:
		return stageAudioFormat, nil
	case domain.MediaModeSubtitles:
		return stageSubtitleTrack, nil
	default:
		return stageReview, nil
	}
}

// sameAgain describes the choices of the last download, when they make sense for
// this item too. Streams and languages belong to the item they were picked for.
func (a *App) sameAgain() (string, bool) {
	last := a.preferences
	switch last.LastMode {
	case domain.MediaModeVideo:
		if a.info.SoundOnly || a.combinedOnly() {
			return "", false
		}
		if len(a.info.Formats) > 0 && len(ytdlp.PresetStreams(a.info.Formats, last.VideoContainer, last.MaxHeight)) == 0 {
			return "", false
		}
		if len(a.info.Formats) == 0 && !a.info.Playlist {
			return "", false
		}
		return "Video · " + qualityLabel(last.MaxHeight) + " · " + containerLabel(last.VideoContainer), true
	case domain.MediaModeAudio:
		if len(a.info.Formats) == 0 && !a.info.Playlist {
			return "", false
		}
		return "Audio · " + audioFormatLabel(last.AudioFormat), true
	case domain.MediaModeCover:
		return "Cover", a.info.Playlist || a.info.Cover.Found
	default:
		return "", false
	}
}

// combinedOnly reports whether everything the item has is one file with picture
// and sound, which leaves no quality to choose.
func (a *App) combinedOnly() bool {
	return len(a.info.Formats) == 1 && a.info.Formats[0].Kind != ytdlp.FormatKindAudio
}

// ownContainer is the container of an item that is one file already. Packing it
// into another one would change nothing but the name.
func (a *App) ownContainer() (domain.VideoContainer, bool) {
	if !a.combinedOnly() {
		return "", false
	}
	switch container := domain.VideoContainer(a.info.Formats[0].Extension); container {
	case domain.VideoContainerMP4, domain.VideoContainerWebM, domain.VideoContainerMKV:
		return container, len(ytdlp.PresetStreams(a.info.Formats, container, 0)) > 0
	default:
		return "", false
	}
}

// videoStart is the first thing there is to decide about a video.
func (a *App) videoStart() stage {
	if !a.combinedOnly() {
		return stageVideoQuality
	}
	a.maxHeight = 0
	if container, ok := a.ownContainer(); ok {
		a.container = container
		return stageReview
	}
	return stageVideoContainer
}

// coverSize is empty when the site does not say.
func coverSize(cover ytdlp.Cover) string {
	if cover.Original {
		return "original size"
	}
	if cover.Width <= 0 || cover.Height <= 0 {
		return ""
	}
	return fmt.Sprintf("%d×%d", cover.Width, cover.Height)
}

// rangeOffered reports whether a part of the item can be chosen here. A range
// given with --section is chosen already, a playlist has no single timeline, and
// one that is not known has nothing to check a time against.
func (a *App) rangeOffered() bool {
	return !a.sectionFixed && len(a.batch) == 0 && !a.info.Playlist && !a.info.Live &&
		a.mode != domain.MediaModeCover && knownDuration(a.info.Duration) &&
		(a.options.Section != nil || !a.wholeOnly())
}

// wholeOnly reports whether what is chosen can only be saved from start to end.
func (a *App) wholeOnly() bool {
	return slices.ContainsFunc(a.request().Streams, func(stream ytdlp.Format) bool { return stream.WholeOnly })
}

func knownDuration(seconds float64) bool {
	return seconds > 0 && !math.IsNaN(seconds) && !math.IsInf(seconds, 0)
}

// changeRange opens the times for editing, starting from the part chosen already
// or from the moment the link points at.
func (a *App) changeRange() stage {
	if a.options.Section != nil {
		a.rangeDraft = *a.options.Section
		return stageRange
	}
	a.rangeDraft = domain.TimeRange{}
	if a.info.StartTime < a.info.Duration {
		a.rangeDraft.Start = int64(a.info.StartTime)
	}
	return stageRangeStart
}

// askRange is what can be done with a part that was chosen before.
func (a *App) askRange() (stage, error) {
	picked, err := a.prompt.Choose("Time range", []Choice{
		{Label: "Change the times", Detail: partLabel(*a.options.Section) + " now"},
		{Label: "Save all of it", Detail: ui.FormatDuration(a.info.Duration)},
		backChoice,
	}, 0)
	if err != nil {
		return stageRange, err
	}
	switch picked {
	case 0:
		return stageRangeStart, nil
	case 1:
		a.options.Section = nil
	}
	return stageReview, nil
}

func partLabel(section domain.TimeRange) string {
	return ui.FormatDuration(float64(section.Start)) + " – " + ui.FormatDuration(float64(section.End))
}

func (a *App) askRangeStart() (stage, error) {
	initial := ""
	if a.rangeDraft.Start > 0 {
		initial = ui.FormatDuration(float64(a.rangeDraft.Start))
	}
	typed, err := a.ask(
		"Start at",
		"90 or 1:30 · both ends at once: 1:30-2:00 · blank is the beginning",
		initial,
	)
	if errors.Is(err, ErrBack) {
		return stageReview, nil
	}
	if err != nil {
		return stageRangeStart, err
	}

	if domain.IsTimeRange(typed) {
		section, parseErr := domain.ParseTimeRange(typed)
		if parseErr == nil {
			parseErr = section.ValidateDuration(a.info.Duration)
		}
		if parseErr != nil {
			return a.rangeError(typed, parseErr, stageRangeStart), nil
		}
		a.options.Section = &section
		return stageReview, nil
	}

	var start int64
	if strings.TrimSpace(typed) != "" {
		var parseErr error
		if start, parseErr = domain.ParseTimecode(typed); parseErr != nil {
			return a.rangeError(typed, parseErr, stageRangeStart), nil
		}
	}
	if float64(start) >= a.info.Duration {
		return a.rangeError(typed, fmt.Errorf("it has to start before %s, where the item ends", ui.FormatDuration(a.info.Duration)), stageRangeStart), nil
	}
	a.rangeDraft.Start = start
	return stageRangeEnd, nil
}

func (a *App) askRangeEnd() (stage, error) {
	initial := ""
	if a.rangeDraft.End > a.rangeDraft.Start {
		initial = ui.FormatDuration(float64(a.rangeDraft.End))
	}
	typed, err := a.ask("End at",
		"Starts at "+ui.FormatDuration(float64(a.rangeDraft.Start))+
			" · a position, not a length · blank is the end, "+ui.FormatDuration(a.info.Duration),
		initial)
	if errors.Is(err, ErrBack) {
		return stageRangeStart, nil
	}
	if err != nil {
		return stageRangeEnd, err
	}

	draft := domain.TimeRange{Start: a.rangeDraft.Start}
	if strings.TrimSpace(typed) == "" {
		// Past the last whole second, so that the rest of it is not cut off.
		draft.End = int64(math.Ceil(a.info.Duration))
		if draft.Start == 0 {
			a.options.Section = nil
			return stageReview, nil
		}
	} else {
		var parseErr error
		if draft.End, parseErr = domain.ParseTimecode(typed); parseErr == nil {
			parseErr = draft.ValidateDuration(a.info.Duration)
		}
		if parseErr != nil {
			return a.rangeError(typed, parseErr, stageRangeEnd), nil
		}
	}
	a.options.Section = &draft
	return stageReview, nil
}

// refusal is what a field did not take.
type refusal struct{ question, typed string }

// ask is a text prompt that gives back what was typed and refused, to be corrected.
func (a *App) ask(question, hint, initial string) (string, error) {
	if a.refused.question == question {
		initial = a.refused.typed
	}
	a.refused = refusal{}
	typed, err := a.prompt.Text(question, hint, initial)
	a.asked = question
	return typed, err
}

func (a *App) reject(typed, title string, body ...string) {
	a.refused = refusal{a.asked, typed}
	a.carry(title, body...)
}

func (a *App) rangeError(typed string, err error, retry stage) stage {
	a.reject(typed, "Check the time", upperFirst(err.Error())+".")
	return retry
}

// askVideoQuality offers the sizes the item comes in, plus the exact stream
// table. A playlist gets the usual sizes, because its items have not been opened.
func (a *App) askVideoQuality() (stage, error) {
	var (
		choices []Choice
		limits  []int
	)
	initial, wanted := 0, a.maxHeight
	add := func(limit int, label, detail string) {
		// The largest size that is not above the one chosen before.
		if limit > 0 && limit <= wanted {
			initial, wanted = len(choices), 0
		}
		choices, limits = append(choices, Choice{Label: label, Detail: detail}), append(limits, limit)
	}

	manual := -1
	if a.info.Playlist {
		for _, preset := range domain.VideoPresets() {
			switch {
			case preset.Manual:
				// A stream belongs to one item. The next one has others.
			case preset.MaxHeight == 0:
				add(0, preset.Label, "the best each item has")
			default:
				add(preset.MaxHeight, preset.Label, "or the smallest an item has")
			}
		}
	} else {
		add(0, qualityLabel(0), a.qualityDetail(0))
		sizes := ytdlp.PictureSizes(a.info.Formats)
		if len(sizes) > 0 && sizes[0] <= wanted {
			wanted = 0
		}
		for _, lines := range sizes[min(1, len(sizes)):] {
			add(lines, strconv.Itoa(lines)+"p", a.qualityDetail(lines))
		}
		if len(a.batch) == 0 {
			manual = len(choices)
			if a.manual.chosen() {
				initial = manual
			}
			choices = append(choices, Choice{Label: "Exact streams", Detail: "pick them from the full table"})
		}
	}
	choices = append(choices, backChoice)

	if last := len(limits) - 1; wanted > 0 && last > 0 && !a.manual.chosen() {
		// Everything here is larger than that. The smallest comes closest.
		initial = last
	}
	picked, err := a.prompt.Choose("Video quality", choices, initial)
	if err != nil {
		return stageVideoQuality, err
	}
	switch {
	case picked == manual:
		return stageManualVideo, nil
	case picked >= len(limits):
		return stageMode, nil
	}
	a.maxHeight = limits[picked]
	a.clearManualSelection()
	return stageVideoContainer, nil
}

// qualityDetail is what the item offers at a size, before a container narrows it.
func (a *App) qualityDetail(lines int) string {
	streams := ytdlp.PresetStreams(a.info.Formats, domain.VideoContainerMKV, lines)
	if summary := streamSummary(streams, a.options.Section == nil); summary != "" {
		return summary
	}
	return "whatever the site offers"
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

	switch {
	case a.options.Section != nil:
		summary += " · " + clipNote(choice.container)
	case choice.container == domain.VideoContainerMKV:
		summary += " · recommended"
	}
	if note := quickTimeNote(choice.container, streams); note != "" {
		summary += " · " + note
	}
	return summary
}

// clipNote says how exact the start of a clip is. A picture can only be cut where a
// whole one is stored, and only an MP4 can hide what comes before the start.
func clipNote(container domain.VideoContainer) string {
	if container == domain.VideoContainerMP4 || container == domain.VideoContainerMP4H264 {
		return "starts on time"
	}
	return "may start a few seconds early"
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
		if a.combinedOnly() {
			return stageMode, nil
		}
		return stageVideoQuality, nil
	}

	chosen := containerChoices[picked]
	if len(a.info.Formats) > 0 && len(ytdlp.PresetStreams(a.info.Formats, chosen.container, a.maxHeight)) == 0 {
		a.carry(chosen.label+" is not available for this item",
			"Nothing the site offers can go into such a file as it is, and caxxxd does not re-encode video.")
		return stageVideoContainer, nil
	}
	a.container = chosen.container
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

// audioPresetDetails explains each audio choice in one line, for when the sound
// this very item has is not known.
var audioPresetDetails = map[string]string{
	"source": "as the site has it, copied where possible",
	"opus":   "small and good, for most players",
	"m4a":    "AAC, for Apple devices",
	"mp3":    "plays anywhere, usually re-encoded",
	"flac":   "lossless, but the source rarely is",
	"wav":    "uncompressed and large, but the source rarely is",
	"manual": "pick one from the full table",
}

// audioDetail says what a choice would do to the sound this item has.
func (a *App) audioDetail(preset domain.AudioPreset) string {
	stream, ok := ytdlp.PresetSound(a.info.Formats, preset.Format)
	source := codecName(stream.AudioCodec)
	if preset.Manual || !ok || source == "" {
		return audioPresetDetails[preset.ID]
	}
	conversion := ytdlp.ConversionOf(stream, preset.Format)
	if conversion == ytdlp.ConversionNone {
		detail := soundSummary(stream, a.options.Section == nil)
		if preset.Format != domain.AudioFormatSource {
			detail += " · copied as it is"
		}
		return detail
	}
	return conversionNote(source, conversion)
}

// conversionNote says what making another format out of the source costs.
func conversionNote(source string, conversion ytdlp.Conversion) string {
	switch conversion {
	case ytdlp.ConversionLossy:
		return "re-encoded from " + source + ", loses a little"
	case ytdlp.ConversionLossless:
		return "from " + source + ", nothing is lost"
	case ytdlp.ConversionPadded:
		return "from " + source + ", larger and no better"
	default:
		return ""
	}
}

// askAudioFormat picks what the sound is written as.
func (a *App) askAudioFormat() (stage, error) {
	presets := domain.AudioPresets()
	if a.info.Playlist || len(a.batch) > 0 || len(a.audioStreams()) < 2 {
		// One stream is no choice, and other items have their own.
		presets = slices.DeleteFunc(presets, func(preset domain.AudioPreset) bool { return preset.Manual })
	}
	choices := make([]Choice, 0, len(presets)+1)
	for _, preset := range presets {
		choices = append(choices, Choice{Label: preset.Label, Detail: a.audioDetail(preset)})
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
		return stageManualAudio, nil
	}

	if stream, ok := ytdlp.PresetSound(a.info.Formats, preset.Format); preset.ShowLossySourceWarning &&
		(!ok || ytdlp.ConversionOf(stream, preset.Format) == ytdlp.ConversionPadded) {
		accepted, err := a.confirmLossyConversion(preset.Format, ok)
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
func (a *App) confirmLossyConversion(format domain.AudioFormat, known bool) (bool, error) {
	name := strings.ToUpper(string(format))
	reason := "The source is lossy already, and what it left out is gone."
	if !known {
		reason = "Most sites serve lossy sound, and what it left out is gone."
	}
	a.console.Notice("Converting to "+name+" cannot recover quality",
		reason+" "+name+" makes a much larger file that sounds the same.",
	)

	picked, err := a.prompt.Choose("Continue with "+name+"?", []Choice{
		{Label: "Yes, use " + name, Detail: "a larger file is fine"},
		{Label: "No, choose another format", Detail: "go back to the list"},
	}, 1)
	if errors.Is(err, ErrBack) {
		return false, nil
	}
	return picked == 0, err
}

// chooseStream shows the exact stream table. The row after the last stream is
// the way back.
func (a *App) chooseStream(question string, streams []ytdlp.Format, chosen string) (int, error) {
	initial := max(0, slices.IndexFunc(streams, func(stream ytdlp.Format) bool { return stream.ID == chosen }))
	layout := func(width int) (string, []Choice) {
		table := tableFor(width)
		return question + "\n" + table.header(), append(streamChoices(streams, table), backChoice)
	}
	if table, ok := a.prompt.(tablePrompter); ok {
		return table.ChooseRow(layout, initial)
	}
	question, choices := layout(a.console.Width())
	return a.prompt.Choose(question, choices, initial)
}

// askManualVideo picks from anything carrying a picture.
func (a *App) askManualVideo() (stage, error) {
	streams := a.videoStreams()
	picked, err := a.chooseStream("Choose a video stream", streams, a.manual.muxedID+a.manual.videoID)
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
	if len(a.audioStreams()) == 0 && len(a.videoStreams()) == len(ytdlp.FormatsByKind(a.info.Formats, ytdlp.FormatKindVideo)) {
		// The item has no sound at all, so there is nothing missing.
		a.manual = manualSelection{muxedID: selected.ID}
		return stageReview, nil
	}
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

	picked, err := a.chooseStream(question, streams, a.manual.audioID)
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

	type row struct {
		choice Choice
		act    func() (stage, error)
	}
	goTo := func(next stage) func() (stage, error) {
		return func() (stage, error) { return next, nil }
	}
	download := "save the file with these settings"
	switch {
	case a.info.Playlist && len(a.items) > 0:
		download = "save the chosen items with these settings"
	case a.info.Playlist:
		download = "save every item with these settings"
	case len(a.batch) > 0:
		download = "save this one and " + a.otherLinks() + ", one after the other"
	case a.recording():
		download = "record until it ends or you press Ctrl+C"
	}
	rows := []row{
		{Choice{Label: "Download", Detail: download, Acts: true}, a.startDownload},
		{Choice{Label: "Add to queue", Detail: "save this selection for a later download", Acts: true}, a.enqueueCurrent},
	}
	if a.rangeOffered() {
		choice := Choice{Label: "Save only a part", Detail: "choose where it starts and ends"}
		if a.options.Section != nil {
			choice = Choice{Label: "Change the part", Detail: partLabel(*a.options.Section) + " now"}
		}
		rows = append(rows, row{choice, func() (stage, error) { return a.changeRange(), nil }})
	}
	if a.mode == domain.MediaModeAudio && (a.info.Playlist || a.info.Cover.Found) {
		rows = append(rows, row{Choice{Label: "Cover", Detail: coverLabel(a.cover, a.audioFormat)}, goTo(stageCover)})
	}
	if a.mode == domain.MediaModeSubtitles {
		other := domain.SubtitleFormatSRT
		if a.subtitleFormat == other {
			other = domain.SubtitleFormatText
		}
		if countLanguages(a.info.Subtitles) > 1 {
			rows = append(rows, row{Choice{Label: "Several languages", Detail: "add them to this download"}, goTo(stageSubtitleTracks)})
		}
		rows = append(rows, row{Choice{Label: "Save as " + subtitleFormatLabel(other), Detail: "instead of " + subtitleFormatLabel(a.subtitleFormat)},
			func() (stage, error) { a.subtitleFormat = other; return stageReview, nil }})
	}
	if a.itemsOffered() {
		rows = append(rows, row{Choice{Label: "Choose items", Detail: a.chosenLabel() + " now"}, goTo(stageItems)})
	}
	rows = append(rows,
		row{Choice{Label: "Change download folder", Detail: collapseHome(a.outputDir, a.options.Home)},
			func() (stage, error) { return stageReview, a.askDestination() }},
		row{backChoice, func() (stage, error) { return a.reviewReturn(), nil }},
		row{quitChoice, func() (stage, error) { return stageReview, errQuit }},
	)
	rows[2].choice.Apart = true

	choices := make([]Choice, 0, len(rows))
	for _, row := range rows {
		choices = append(choices, row.choice)
	}
	picked, err := a.prompt.Choose("Start?", choices, 0)
	if err != nil {
		return stageReview, err
	}
	if picked < 0 || picked >= len(rows) {
		return stageReview, errNoSuchChoice
	}
	return rows[picked].act()
}

// askCover decides what happens to the picture that comes with the sound.
func (a *App) askCover() (stage, error) {
	uses := []domain.CoverUse{domain.CoverInside, domain.CoverBoth, domain.CoverNone}
	choices := []Choice{
		{Label: "Inside the file", Detail: "players and music libraries show it"},
		{Label: "Inside and as an image", Detail: "one cover.jpg when a whole album shares it"},
		{Label: "No cover", Detail: "sound and tags only"},
		backChoice,
	}
	if a.audioFormat == domain.AudioFormatWAV {
		choices[0].Detail = "WAV cannot hold one"
		choices[1] = Choice{Label: "As an image", Detail: "next to the file"}
	} else if !a.info.Playlist {
		choices[1].Detail = "the image goes next to the file"
	}
	picked, err := a.prompt.Choose("Cover", choices, max(0, slices.Index(uses, a.cover)))
	if err != nil {
		return stageCover, err
	}
	if picked < len(uses) {
		a.cover = uses[picked]
	}
	return stageReview, nil
}

func coverLabel(use domain.CoverUse, format domain.AudioFormat) string {
	switch {
	case use == domain.CoverNone, use == domain.CoverInside && format == domain.AudioFormatWAV:
		return "none"
	case use == domain.CoverInside:
		return "inside the file"
	case format == domain.AudioFormatWAV:
		return "as an image"
	default:
		return "inside the file and as an image"
	}
}

// reviewFields is the plan, in the order someone checking it would read it.
func (a *App) reviewFields() []ui.Field {
	fields := []ui.Field{{Label: "Title", Value: a.info.Title}}
	add := func(label, value string) {
		if value != "" {
			fields = append(fields, ui.Field{Label: label, Value: value})
		}
	}
	if a.info.Playlist {
		label := itemsLabel(a.info)
		if len(a.items) > 0 {
			label = a.chosenLabel() + " items"
		}
		add("Playlist", label+" · saved in a folder of its own")
	}

	if len(a.batch) > 0 {
		add("Also", a.otherLinks()+" with the same settings")
	}

	whole := a.options.Section == nil
	switch a.mode {
	case domain.MediaModeVideo:
		streams := a.manualStreams()
		if len(streams) == 0 {
			streams = ytdlp.PresetStreams(a.info.Formats, a.container, a.maxHeight)
			container := containerLabel(a.container)
			if note := quickTimeNote(a.container, streams); note != "" {
				container += " · " + note
			}
			add("Save", "Video · "+qualityLabel(a.maxHeight))
			add("Container", container)
		} else {
			add("Save", "Video · stream "+a.manual.label())
		}
		add("Streams", streamSummary(streams, whole))
		add("Language", a.spokenLanguage(streams...))
	case domain.MediaModeAudio:
		stream, known := ytdlp.PresetSound(a.info.Formats, a.audioFormat)
		if a.manual.audioID != "" {
			add("Save", "Audio · stream "+a.manual.label())
			stream, known = a.manualStreams()[0], true
		} else {
			add("Save", "Audio · "+audioFormatLabel(a.audioFormat))
		}
		if known {
			add("Source", soundSummary(stream, whole))
			if note := conversionNote(codecName(stream.AudioCodec), ytdlp.ConversionOf(stream, a.audioFormat)); note != "" {
				add("Sound", note)
			}
			add("Language", a.spokenLanguage(stream))
		}
		if a.info.Playlist || a.info.Cover.Found {
			cover := coverLabel(a.cover, a.audioFormat)
			if size := coverSize(a.info.Cover); size != "" && cover != "none" {
				cover += " · " + size
				if a.info.Cover.Original {
					cover += " up to 10 MB"
				}
			}
			add("Cover", cover)
		}
	case domain.MediaModeSubtitles:
		add("Save", "Subtitles · "+subtitleFormatLabel(a.subtitleFormat))
		language := subtitleLabel(a.subtitles)
		if len(a.subtitles) == 1 {
			language += " · " + a.subtitles[0].Language
		}
		add("Language", language)
	case domain.MediaModeCover:
		save := "Cover"
		if a.info.Playlist {
			save = "Cover of every item"
		} else if size := coverSize(a.info.Cover); size != "" {
			save += " · " + size
		}
		add("Save", save)
	}

	if a.options.Section != nil && a.mode != domain.MediaModeCover {
		part := partLabel(*a.options.Section) + " · " +
			ui.FormatDuration(float64(a.options.Section.End-a.options.Section.Start)) + " long"
		if a.mode == domain.MediaModeVideo && !a.manual.chosen() {
			part += " · " + clipNote(a.container)
		}
		add("Part", part)
	}
	add("Destination", collapseHome(a.outputDir, a.options.Home))
	add("Space", a.spaceNote())
	return fields
}

// spokenLanguage names what is spoken in the chosen streams, for an item that comes in
// more than one language.
func (a *App) spokenLanguage(chosen ...ytdlp.Format) string {
	languages := make(map[string]bool)
	for _, format := range a.info.Formats {
		if format.Language != "" {
			languages[format.Language] = true
		}
	}
	at := slices.IndexFunc(chosen, func(format ytdlp.Format) bool { return format.Language != "" })
	if len(languages) < 2 || at < 0 {
		return ""
	}
	return chosen[at].LanguageName()
}

// manualStreams are the streams picked by hand.
func (a *App) manualStreams() []ytdlp.Format {
	var streams []ytdlp.Format
	for _, id := range []string{a.manual.muxedID, a.manual.videoID, a.manual.audioID} {
		index := slices.IndexFunc(a.info.Formats, func(format ytdlp.Format) bool { return format.ID == id })
		if id != "" && index >= 0 {
			streams = append(streams, a.info.Formats[index])
		}
	}
	return streams
}

// reviewReturn is the last stage that actually changed the selection.
func (a *App) reviewReturn() stage {
	switch {
	case a.repeated || a.mode == domain.MediaModeCover:
		return stageMode
	case a.mode == domain.MediaModeSubtitles:
		return stageSubtitleTrack
	case a.mode == domain.MediaModeAudio && a.manual.audioID != "":
		return stageManualAudio
	case a.mode == domain.MediaModeAudio:
		return stageAudioFormat
	case a.manual.chosen():
		return stageManualVideo
	}
	if _, own := a.ownContainer(); own {
		return stageMode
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
		return "Original audio"
	}
	return strings.ToUpper(string(format))
}

// askDestination edits the download folder. The directory itself is only
// created when the download starts.
func (a *App) askDestination() error {
	for {
		typed, err := a.ask(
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

		expanded := config.ExpandHome(droppedPath(typed, a.options.Home), a.options.Home)
		if expanded != "" && filepath.IsAbs(expanded) {
			if folder := filepath.Clean(expanded); folder != a.outputDir {
				a.outputDir, a.borrowedFolder = folder, false
			}
			return nil
		}
		a.reject(typed, "That is not a folder caxxxd can use",
			"Enter a full path, for example ~/Movies. The folder is created when the download starts.")
		a.screen(a.current)
	}
}

// shellEscape is a character a terminal has put a backslash before.
var shellEscape = regexp.MustCompile(`\\([^A-Za-z0-9])`)

// droppedPath reads a path that was dragged into the window from Finder. The terminal
// writes it for a shell. A folder can also have a backslash in its real name.
func droppedPath(typed, home string) string {
	typed = strings.TrimSpace(typed)
	if len(typed) > 1 && (typed[0] == '\'' || typed[0] == '"') && typed[len(typed)-1] == typed[0] {
		return typed[1 : len(typed)-1]
	}
	if _, err := os.Stat(config.ExpandHome(typed, home)); err == nil {
		return typed
	}
	return shellEscape.ReplaceAllString(typed, "$1")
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
