package app

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// outcome is how a run of yt-dlp ended, from the user's point of view.
type outcome int

const (
	outcomeDone outcome = iota
	outcomeCancelled
	outcomeFailed
)

// errNotDelivered means every step reported success and there is no file.
var errNotDelivered = errors.New("no completed file was found")

// runDownload turns the selection into a real file, or into an explanation.
func (a *App) runDownload(ctx context.Context) (stage, error) {
	a.logs, a.notes, a.begun = nil, nil, nil
	a.failure = Failure{}
	a.kept, a.untagged = false, ""
	if a.unread {
		if next, ready, err := a.readQueued(ctx); !ready {
			return next, err
		}
	}
	if stopped, err := a.prepareCapture(ctx); stopped {
		a.queueRunning = false
		return stageReview, ctx.Err()
	} else if err != nil {
		return a.endFailed(ctx, err)
	}

	request := a.request()
	if !a.reserve(request) {
		return a.endFailed(ctx, explain(Failure{
			Category: FailureElsewhere,
			NextStep: "Wait until it is done there, then try again.",
		}))
	}
	defer a.release()
	// Every recording is one of its own, also of the same stream.
	path, there := ytdlp.FinishedFile(request)
	there = there && !a.recording()
	replace := there && path == a.replace
	if there && !replace {
		return a.endThere(ctx, path)
	}

	a.completedPath, a.others, a.covers, a.litter = "", nil, nil, nil
	if !request.Playlist {
		a.playlist = playlistRun{}
	}
	if stopped := a.compareItems(ctx, request); stopped {
		return a.endStopped(ctx)
	}
	space, err := a.openWorkspace(&request, replace)
	if err != nil {
		return a.endFailed(ctx, errors.Join(&outputDirError{err: err}, space.close(false)))
	}
	if request.Playlist && request.Mode != domain.MediaModeCover && a.playlist.complete(a.entries()) {
		// There is nothing to ask the site for.
		if err := space.close(false); err != nil {
			a.carry("A temporary file was left behind", err.Error())
		}
		return a.endDone(ctx)
	}
	if request.Section != nil && slices.ContainsFunc(request.Streams, func(stream ytdlp.Format) bool { return stream.WholeOnly }) {
		return a.endFailed(ctx, errors.Join(explain(Failure{
			Category: FailureChoice,
			NextStep: "The site gives this one in pieces that cannot be cut. Save all of it, or choose another format.",
		}), space.close(false)))
	}
	began := time.Now()
	request.Began = began
	args, err := ytdlp.BuildCommand(request)
	if err != nil {
		return a.endFailed(ctx, errors.Join(explain(Failure{
			Category: FailureChoice,
			NextStep: "Go back and choose something else.",
			Detail:   err.Error(),
		}), space.close(false)))
	}
	a.savePreferences()

	ending := "Ctrl+C stops the download"
	if a.recording() {
		ending = "Ctrl+C stops the recording and saves it"
	}
	note := ending + " · Saving to " + shown(collapseHome(a.outputDir, a.options.Home))
	if a.inBatch() {
		note = fmt.Sprintf("%d of %d in the queue · %s", len(a.results)+1, len(a.results)+1+len(a.queue), note)
	}
	a.console.Heading(a.info.Title, note)
	result, err := a.stream(ctx, args)
	if result == outcomeFailed && !request.ListedCover && ytdlp.WithoutOriginals(a.logs) {
		a.logs, request.ListedCover = nil, true
		if args, err = ytdlp.BuildCommand(request); err == nil {
			result, err = a.stream(ctx, args)
		}
	}
	a.removeLeftovers(began)
	switch {
	case a.recording() && (result == outcomeCancelled || ctx.Err() != nil):
		result, err = a.keepRecording(ctx, request, began, true)
	case a.recording() && result == outcomeFailed:
		if kept, _ := a.keepRecording(ctx, request, began, false); kept == outcomeDone {
			result, err = kept, nil
			a.recordOn(ctx, request)
		}
	case result == outcomeDone:
		if !a.info.Playlist {
			a.begun = nil
		}
		a.settleUnfinished(began)
		result, err = a.finish(ctx, request, replace, space)
		if result == outcomeDone && a.recording() && a.lost {
			a.recordOn(ctx, request)
		}
	default:
		a.settleUnfinished(began)
		if a.mode == domain.MediaModeCover && len(a.covers) > 0 {
			// The pictures that have come are complete.
			err = errors.Join(err, a.finishCovers(space.private))
		}
	}
	if closeErr := space.close(result == outcomeDone); closeErr != nil {
		a.carry("A temporary file was left behind", closeErr.Error())
	}
	for _, path := range space.renamed {
		note := "The file that had this name before is now " + shown(filepath.Base(path))
		if result == outcomeDone {
			a.noteOnce(note)
		} else {
			a.carryHint(note)
		}
	}
	if ctx.Err() != nil {
		// The whole program is going down, not just this download.
		return stageReview, ctx.Err()
	}

	switch result {
	case outcomeCancelled:
		return a.endStopped(ctx)
	case outcomeFailed:
		return a.endFailed(ctx, err)
	default:
		a.replace = ""
		return a.endDone(ctx)
	}
}

// compareItems finds the items of a list that are there already, where that takes more
// than a look at the names. yt-dlp has to open a video before it can say what its file
// would be called, so it is asked about those that may be there, and only about them. It
// does not open them again after that.
func (a *App) compareItems(ctx context.Context, request ytdlp.DownloadRequest) (stopped bool) {
	before := a.compared
	a.compared, a.inner = map[int]string{}, nil
	if a.pretenders = (ytdlp.Pretenders{}); !a.info.Nested {
		a.pretenders = ytdlp.FindPretenders(request, a.entries())
	}
	same := a.playlist.choice == a.choiceKey()
	var (
		positions []int
		ids       []string
	)
	if a.info.Nested {
		candidates, others := ytdlp.InnerFiles(request, a.entries())
		a.pretenders = others
		for _, file := range candidates {
			// An earlier run has seen to its own.
			if request.Mode != domain.MediaModeVideo || same && slices.Contains(a.playlist.files, file.Path) {
				a.foundInside(file)
			}
		}
		for _, file := range candidates {
			if !a.hasInside(file) {
				ids = append(ids, file.ID)
			}
		}
		if len(ids) == 0 {
			return false
		}
		// The lists themselves have to pass as well.
		for _, list := range a.entries() {
			if list.ID != "" {
				ids = append(ids, list.ID)
			}
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
	} else {
		for _, position := range ytdlp.ItemsToCompare(request, a.entries()) {
			if !same || !a.playlist.at[position] {
				positions = append(positions, position)
			} else if path := before[position]; path != "" {
				// An earlier run has seen to this one.
				a.compared[position] = path
			}
		}
		if len(positions) == 0 {
			return false
		}
	}
	args, err := ytdlp.CompareCommand(request, positions, ids)
	if err != nil {
		return false
	}
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	spinner := a.console.Spinner("Looking at what is there already")
	defer spinner.Stop()
	events, err := a.options.Downloader.Start(runCtx, args)
	if err != nil {
		// The download itself will say what is wrong.
		return false
	}
	var item ytdlp.Item
	for event := range events {
		if event.Done {
			break
		}
		switch event.Parsed.Kind {
		case ytdlp.EventItem:
			item = event.Parsed.Item
			if len(positions) > 0 {
				spinner.Update(fmt.Sprintf("Looking at what is there already, %d of %d", item.Index, len(positions)))
			}
		case ytdlp.EventName:
			path, others := ytdlp.ComparedFile(request, event.Parsed.FilePath)
			a.pretenders.Add(others)
			switch {
			case path == "":
			case a.info.Nested:
				a.foundInside(request.InnerFile(item.ID, path))
			case item.Position > 0:
				a.compared[item.Position] = path
			}
		}
	}
	return runCtx.Err() != nil
}

// foundInside notes a file that an item in one of the lists in a list has already.
func (a *App) foundInside(file ytdlp.InnerFile) {
	if !a.hasInside(file) {
		a.inner = append(a.inner, file)
	}
}

func (a *App) hasInside(file ytdlp.InnerFile) bool {
	return slices.ContainsFunc(a.inner, func(other ytdlp.InnerFile) bool { return other.List == file.List && other.ID == file.ID })
}

// prepareCapture gets a fresh address for a stream found in the browser.
func (a *App) prepareCapture(ctx context.Context) (stopped bool, err error) {
	if a.capture == nil {
		return false, nil
	}
	stopped = interrupted(ctx, nil, func(runCtx context.Context) {
		selected, prepareErr := a.capture.Prepare(runCtx, a.captureID)
		if prepareErr != nil {
			err = explain(Failure{
				Category: FailureStream,
				NextStep: "Keep the capture browser open, play the page again, and choose a fresh stream.",
				Detail:   prepareErr.Error(),
			})
			return
		}
		a.url, a.captureConfig = selected.URL, selected.ConfigFile
	})
	return stopped, err
}

// workspace is what a run leaves on disk besides its result.
type workspace struct {
	// private is where subtitles and pictures arrive. What is made of them must
	// not replace anything, nor stay behind.
	private string
	// archive lists the items yt-dlp must not load again.
	archive string
	aside   []asideFile
	// renamed are the new names of files whose old one is taken now.
	renamed []string
}

// asideFile is a file that is out of the way for as long as yt-dlp runs.
type asideFile struct {
	path, kept string
	until      asideUntil
}

type asideUntil int

const (
	// alwaysBack is for a file that only shares its name with what is downloaded.
	alwaysBack asideUntil = iota
	// unlessReplaced is for one that is no good, once there is another with its name.
	unlessReplaced
	// unlessDone is for one the user asked to replace. The title may have changed, and
	// the new file then has another name.
	unlessDone
)

// setAside takes a file out of the way, because yt-dlp would take it for its own. It
// keeps a name its owner can find if caxxxd does not live to bring it back.
func (w *workspace) setAside(path string, until asideUntil) error {
	kept, err := moveWithoutReplacing(path, withNote(path, "old"))
	if err != nil {
		return explain(Failure{
			Category: FailureOutputDirectory,
			NextStep: "The download would write over " + shown(filepath.Base(path)) + ", and caxxxd could not move it away. It may be locked in Finder. Move it yourself, or choose another folder.",
			Detail:   err.Error(),
		})
	}
	w.aside = append(w.aside, asideFile{path, kept, until})
	return nil
}

// setAllAside does it for several files. A list can name an item twice.
func (w *workspace) setAllAside(paths []string, until asideUntil) error {
	for _, path := range slices.Compact(slices.Sorted(slices.Values(paths))) {
		if err := w.setAside(path, until); err != nil {
			return err
		}
	}
	return nil
}

// openWorkspace creates the destination and what the run needs in it. The folder
// is made here rather than when it was typed: it is only worth making once
// something is going into it.
func (a *App) openWorkspace(request *ytdlp.DownloadRequest, replace bool) (*workspace, error) {
	space := &workspace{}
	if err := os.MkdirAll(a.outputDir, 0o755); err != nil {
		return space, err
	}
	sweep(a.outputDir)
	sweep(os.TempDir())
	others, pictures := a.pretenders, alwaysBack
	if replace {
		others.Add(ytdlp.Beside(*request, a.replace))
		if request.Cover == domain.CoverBoth {
			// It comes anew, next to the file.
			pictures = unlessReplaced
		}
	}
	if err := errors.Join(
		space.setAllAside(others.Half, unlessReplaced),
		space.setAllAside(others.Sources, alwaysBack),
		space.setAllAside(others.Pictures, pictures),
	); err != nil {
		return space, err
	}
	switch {
	case a.mode == domain.MediaModeSubtitles || a.mode == domain.MediaModeCover:
		a.playlist = playlistRun{}
		a.playlist.begin(nil, a.info.Nested, a.choiceKey(), nil)
		folder, err := os.MkdirTemp(a.outputDir, ".caxxxd-"+string(a.mode)+"-*")
		if err != nil {
			return space, err
		}
		space.private, request.OutputDir = folder, folder
	case request.Playlist:
		found := ytdlp.FinishedItems(*request, a.entries())
		if len(found) == 0 {
			found = a.compared
		}
		lines := a.playlist.begin(a.entries(), a.info.Nested, a.choiceKey(), found)
		a.playlist.alreadyInside(a.inner)
		request.Skip = a.inner
		if len(lines) == 0 {
			return space, nil
		}
		file, err := os.CreateTemp("", "caxxxd-items-*")
		if err != nil {
			return space, err
		}
		space.archive, request.Archive = file.Name(), file.Name()
		_, err = file.WriteString(strings.Join(lines, "\n") + "\n")
		return space, errors.Join(err, file.Close())
	case replace:
		return space, space.setAside(a.replace, unlessDone)
	}
	return space, nil
}

// withNote adds a word to the end of a file name, which also makes it a name that no
// download has.
func withNote(path, note string) string {
	extension := filepath.Ext(path)
	return strings.TrimSuffix(path, extension) + " (" + note + ")" + extension
}

func (w *workspace) close(delivered bool) error {
	var errs []error
	if w.private != "" {
		errs = append(errs, os.RemoveAll(w.private))
	}
	if w.archive != "" {
		errs = append(errs, os.Remove(w.archive))
	}
	for _, file := range w.aside {
		if file.until != alwaysBack && fileDelivered(file.path) || file.until == unlessDone && delivered {
			errs = append(errs, os.Remove(file.kept))
		} else {
			path, err := moveWithoutReplacing(file.kept, file.path)
			if errs = append(errs, err); err == nil && path != file.path {
				w.renamed = append(w.renamed, path)
			}
		}
	}
	return errors.Join(errs...)
}

// finish makes the result out of what yt-dlp has saved.
func (a *App) finish(ctx context.Context, request ytdlp.DownloadRequest, replace bool, space *workspace) (outcome, error) {
	var err error
	switch {
	case a.mode == domain.MediaModeSubtitles:
		runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		if err = a.finishTranscripts(runCtx, request, replace); err != nil {
			if runCtx.Err() != nil {
				return outcomeCancelled, runCtx.Err()
			}
			return outcomeFailed, err
		}
	case a.mode == domain.MediaModeCover:
		if err = a.finishCovers(space.private); err != nil {
			return outcomeFailed, err
		}
	default:
		if a.options.Section != nil {
			if result, err := a.trimSection(ctx); result != outcomeDone {
				return result, err
			}
		}
		if err = a.settleCovers(); err != nil {
			a.notes = append(a.notes, "The covers could not be put in order: "+err.Error())
		}
	}
	if a.info.Playlist && !a.playlist.empty() || fileDelivered(a.completedPath) {
		return outcomeDone, nil
	}
	if a.info.Playlist && a.playlist.onlyLive() {
		return outcomeFailed, explain(Failure{Category: FailureChoice, NextStep: liveInList})
	}
	return outcomeFailed, errNotDelivered
}

// trimSection repairs the timestamps left by independent remote DASH streams.
// yt-dlp still performs the network-side range seek; this local pass only
// reads the short merged result and copies it into place atomically.
func (a *App) trimSection(ctx context.Context) (outcome, error) {
	if a.completedPath == "" {
		return outcomeFailed, errNotDelivered
	}

	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	spinner := a.console.Spinner("Cutting the clip")
	err := a.options.Trimmer.Trim(runCtx, a.completedPath, *a.options.Section)
	if err != nil {
		// It has the name of a finished clip, and must not be taken for one later.
		if kept, moveErr := moveWithoutReplacing(a.completedPath, withNote(a.completedPath, "not cut")); moveErr == nil {
			a.completedPath = kept
		}
	}
	if runCtx.Err() != nil {
		spinner.Stop()
		return outcomeCancelled, runCtx.Err()
	}
	if err != nil {
		spinner.Fail("The clip could not be cut")
		return outcomeFailed, explain(classifyClipError(err, shown(filepath.Base(a.completedPath))))
	}
	spinner.Done("Clipped file is ready")
	return outcomeDone, nil
}

const (
	coverNotLoaded = "The cover did not load, so the file has none."
	coverNotAdded  = "The cover could not be added."
)

// extras are the steps of yt-dlp that a file can do without. When one of them
// fails, the sound and the picture are already complete.
var extras = map[string]string{
	"EmbedThumbnail":      coverNotAdded,
	"ThumbnailsConvertor": coverNotAdded,
	"Metadata":            "The tags could not be written.",
}

// steps counts what yt-dlp has begun and not finished.
type steps map[string]int

func (s steps) note(event ytdlp.Event) {
	switch event.Stage {
	case "started":
		s[event.Step]++
	case "finished":
		s[event.Step]--
	}
}

// converting reports whether the result is being made out of what has arrived.
func (s steps) converting() bool {
	for step, open := range s {
		if _, extra := extras[step]; open > 0 && !extra && !beforeDownload[step] {
			return true
		}
	}
	return false
}

// broken lists the steps that failed. harmless means that all of them are extras.
func (s steps) broken() (notes []string, harmless bool) {
	harmless = true
	for step, open := range s {
		if open <= 0 {
			continue
		}
		note, extra := extras[step]
		harmless = harmless && extra
		if extra && !slices.Contains(notes, note) {
			notes = append(notes, note)
		}
	}
	slices.Sort(notes)
	return notes, harmless
}

// stream runs yt-dlp and draws its progress until it stops.
//
// The run gets its own context so Ctrl+C reaches the process group — yt-dlp
// and the ffmpeg it spawned — instead of only this program. The signal stays
// caught until the group is gone, which takes a few seconds at most: a second
// Ctrl+C in between would leave it running on its own.
func (a *App) stream(ctx context.Context, args []string) (outcome, error) {
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	events, err := a.options.Downloader.Start(runCtx, args)
	if err != nil {
		return outcomeFailed, &startError{err: err}
	}

	a.lost = false
	progress := a.console.Progress()
	defer progress.Stop()

	// A playlist shows how far the whole of it is.
	show := progress.Show
	if a.info.Playlist {
		show = func(sample ui.Sample) { progress.Show(a.playlist.sample(sample)) }
	}
	show(ui.Sample{Detail: "Contacting the site"})

	var (
		sample    ytdlp.Progress
		phase     string
		partsDone int
		work      = steps{}
	)

	for event := range untilStopped(runCtx, events, func() {
		// yt-dlp needs a moment to end, and the numbers on screen say it goes on.
		progress.Show(ui.Sample{Detail: "Stopping"})
		show = func(ui.Sample) {}
	}) {
		switch {
		case event.Done:
			progress.Stop()
			return a.judge(ctx, runCtx, event.Err, work)

		case event.Log != "":
			a.appendLog(event.Log)
			a.lost = a.lost || event.Lost
			if a.info.Playlist {
				a.playlist.hear(event.Log)
			}
			if runCtx.Err() == nil && work.converting() {
				a.conversionFailed(event.Log)
			}

		default:
			switch event.Parsed.Kind {
			case ytdlp.EventProgress:
				sample = event.Parsed.Progress
				phase = sample.Status
				// A merged download fetches video and audio one after the
				// other, so the bar legitimately restarts. Counting the
				// finished streams is what lets the line say so.
				if sample.Status == "finished" {
					partsDone++
				}
				show(progressSample(sample, phase, partsDone))

			case ytdlp.EventPostProcess:
				// ffmpeg reports nothing while it works, so this stays on
				// screen for as long as the merge takes. The view animates and
				// counts the wait rather than freezing on its last frame.
				work.note(event.Parsed)
				if event.Parsed.Stage == "started" && !beforeDownload[event.Parsed.Step] {
					a.conversionBegun()
				}
				phase = "postprocess"
				if label := a.finishingLabel(event.Parsed.Step); label != "" {
					show(ui.Sample{Detail: label})
				}

			case ytdlp.EventItem:
				partsDone = 0
				clear(work)
				a.playlist.next(event.Parsed.Item)
				show(ui.Sample{Detail: "starting"})

			case ytdlp.EventName:
				a.fileBegun(event.Parsed)

			case ytdlp.EventLive:
				a.playlist.live(event.Parsed.Item)

			case ytdlp.EventCover:
				a.coverArrived(event.Parsed.FilePath)

			case ytdlp.EventCompletedFile:
				if a.info.Playlist {
					notes, harmless := work.broken()
					if harmless {
						a.fileFinished()
						a.playlist.saved(event.Parsed.FilePath)
						a.noteOnce(notes...)
					}
					show(ui.Sample{Known: true, Fraction: 1, Detail: "saved"})
					continue
				}
				a.completedPath = event.Parsed.FilePath
			}
		}
	}

	// A closed stream without a terminal result cannot prove success.
	progress.Stop()
	err = errors.New("yt-dlp stopped without reporting its exit status")
	return outcomeFailed, err
}

// untilStopped hands on the events, and says once that the run is being stopped.
func untilStopped(ctx context.Context, events <-chan ytdlp.RunEvent, stopping func()) iter.Seq[ytdlp.RunEvent] {
	return func(yield func(ytdlp.RunEvent) bool) {
		stopped := ctx.Done()
		for {
			select {
			case <-stopped:
				stopped = nil
				stopping()
			case event, open := <-events:
				if !open || !yield(event) {
					return
				}
			}
		}
	}
}

// finishingLabel says what a step of yt-dlp does, if that is worth a word.
func (a *App) finishingLabel(step string) string {
	early := beforeDownload[step]
	switch {
	case a.recording() && (early || len(a.begun) == 0):
		// yt-dlp does not say how much has come.
		return "Recording"
	case a.recording():
		return "Finishing the file"
	case early && (a.mode == domain.MediaModeVideo || a.mode == domain.MediaModeAudio):
		return ""
	case a.mode == domain.MediaModeVideo:
		return "Joining picture and sound"
	case a.mode == domain.MediaModeAudio:
		return "Writing sound, tags and cover"
	case a.mode == domain.MediaModeSubtitles:
		return "Preparing subtitles"
	default:
		return "Finishing the file"
	}
}

// beforeDownload are the steps yt-dlp takes before it asks for the stream itself.
var beforeDownload = map[string]bool{"MetadataParser": true, "ThumbnailsConvertor": true, "CaxxxdCover": true}

// coverArrived notes what became of the picture of an item.
func (a *App) coverArrived(path string) {
	switch {
	case path == "" || !isPicture(path) && fileDelivered(path):
		if a.info.Cover.Found && a.mode == domain.MediaModeAudio {
			a.noteOnce(coverNotLoaded)
		}
		if path != "" && a.mode == domain.MediaModeAudio {
			a.litter = append(a.litter, path)
		}
	case a.mode == domain.MediaModeCover:
		a.covers = append(a.covers, path)
		a.playlist.got()
	case a.cover == domain.CoverBoth, fileDelivered(path):
		// One that did not go into the file is still there, next to it.
		a.covers = append(a.covers, path)
	}
}

func (a *App) noteOnce(notes ...string) {
	for _, note := range notes {
		// A cover that did not load could not be added either.
		if !slices.Contains(a.notes, note) && !(note == coverNotAdded && slices.Contains(a.notes, coverNotLoaded)) {
			a.notes = append(a.notes, note)
		}
	}
}

// judge tells a failure from a download the user stopped, and from one that has
// its file and failed at something the file can do without.
func (a *App) judge(ctx, runCtx context.Context, err error, work steps) (outcome, error) {
	switch {
	case ctx.Err() != nil:
		return outcomeFailed, ctx.Err()
	case runCtx.Err() != nil, errors.Is(err, context.Canceled):
		return outcomeCancelled, err
	case err == nil, a.mode == domain.MediaModeSubtitles && len(a.subtitles) > 1:
		// One language can fail without the others. What came is looked at next.
		return outcomeDone, nil
	case a.info.Playlist:
		// Every item is judged by its own file. The run as a whole counts as failed
		// as soon as one of them did.
		if !a.playlist.empty() {
			return outcomeDone, nil
		}
		return outcomeFailed, err
	}
	if notes, harmless := work.broken(); harmless && len(notes) > 0 && a.completedPath != "" {
		a.noteOnce(notes...)
		return outcomeDone, nil
	}
	a.completedPath = ""
	return outcomeFailed, err
}

// progressSample turns one yt-dlp sample into the line of numbers. The parts
// are joined plainly here; the view decides how to set them apart.
func progressSample(progress ytdlp.Progress, phase string, partsDone int) ui.Sample {
	total, known := progress.Total()

	// A stream that has just finished has nothing left to estimate. Reporting
	// a speed and an unknown time next to a full bar reads like a stall, which
	// is exactly what it is not.
	if phase == "finished" {
		detail := "stream complete"
		if progress.DownloadedBytes > 0 {
			detail = ui.FormatBytes(progress.DownloadedBytes) + " | " + detail
		}
		return ui.Sample{Known: known, Fraction: 1, Detail: detail}
	}

	// What has arrived is counted, not reported: at the start of a download
	// that is a genuine zero, and "?" would suggest the opposite.

	parts := []string{}
	if known {
		parts = append(parts, ui.FormatCounted(progress.DownloadedBytes)+" / "+ui.FormatBytes(total))
	} else {
		parts = append(parts, ui.FormatCounted(progress.DownloadedBytes)+" downloaded, size unknown")
	}
	// FormatSpeed says "—" when there is nothing to report, which is right in
	// a table cell and wrong on a line that has room to say what it means.
	speed := "speed unknown"
	if progress.SpeedBytes > 0 {
		speed = ui.FormatSpeed(progress.SpeedBytes)
	}
	parts = append(parts, speed, etaLabel(progress))

	if label := phaseLabel(phase, partsDone); label != "" {
		parts = append(parts, label)
	}

	return ui.Sample{
		Known:    known,
		Fraction: progress.Fraction(),
		Detail:   strings.Join(parts, " | "),
	}
}

func etaLabel(progress ytdlp.Progress) string {
	switch {
	case !progress.ETAKnown:
		return "time left unknown"
	case progress.ETASeconds <= 0:
		return "almost done"
	default:
		return ui.FormatETA(progress.ETASeconds) + " left"
	}
}

// phaseLabel names the stream being fetched, but only once there is more than
// one of them: "part 1" on a single-file download would be noise.
func phaseLabel(phase string, partsDone int) string {
	switch {
	case phase == "":
		return "starting"
	case phase == "downloading" && partsDone > 0:
		return "part " + strconv.Itoa(partsDone+1)
	case phase == "downloading":
		return ""
	default:
		return phase
	}
}

// savePreferences remembers the choices the user just confirmed.
func (a *App) savePreferences() {
	if err := a.options.ConfigStore.Update(a.rememberChoices); err != nil {
		a.carryHint("Preferences could not be saved for next time.")
		return
	}
	a.rememberChoices(&a.preferences)
}
