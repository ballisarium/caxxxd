package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// endDone records what was saved and shows it, or goes on with the queue.
func (a *App) endDone(ctx context.Context) (stage, error) {
	a.release()
	a.recordHistory()
	if a.inBatch() {
		result := queueResult{state: resultSaved, label: a.completedLabel(), detail: "saved", path: a.resultPath()}
		if a.info.Playlist {
			result = a.playlistResult()
		}
		result.detail = strings.Join(append([]string{result.detail}, a.notes...), " · ")
		return a.nextInQueue(ctx, result)
	}
	a.queueRunning = false
	if a.info.Playlist {
		if err := a.renoteList(); err != nil {
			return stageQueue, err
		}
		return a.reportPlaylist(ctx, false)
	}
	return a.reportSuccess(ctx)
}

// playlistResult is what became of a list, as one line of a queue.
func (a *App) playlistResult() queueResult {
	result := queueResult{state: resultSaved, label: a.completedLabel(), detail: "saved", path: a.resultPath()}
	missing := a.playlist.missing(a.entries())
	switch {
	case len(missing) > 0 || a.playlist.stopped:
		result.state, result.detail = resultPartial, a.savedLabel()+" saved"
		result.later = a.playlist.stopped || slices.ContainsFunc(missing, func(item lost) bool { return item.passing })
		result.signIn = slices.ContainsFunc(missing, func(item lost) bool { return item.signIn })
	case len(a.playlist.files) == 0:
		result.state, result.detail = resultThere, "already there"
	}
	return result
}

// endThere is a download that would only make a file that exists. yt-dlp would
// write its tags over the ones the owner may have changed.
func (a *App) endThere(ctx context.Context, path string) (stage, error) {
	a.release()
	a.completedPath = path
	if a.inBatch() {
		return a.nextInQueue(ctx, queueResult{state: resultThere, label: a.completedLabel(), detail: "already there", path: path})
	}
	a.queueRunning = false
	fields := a.fileFields()
	if old := withNote(path, "old"); fileDelivered(old) {
		// caxxxd was killed while it made a new one, and did not get to bring it back.
		fields = append(fields, ui.Field{Label: "Old file", Value: shown(filepath.Base(old)), Whole: true})
	}

	for {
		a.screen(stageDownload)
		a.console.PanelFields("You already have this file", fields)
		picked, pasted, err := a.chooseOrPaste("What now?", []Choice{
			{Label: "Open file", Detail: "open with your default app", Acts: true},
			{Label: "Reveal in Finder", Detail: "show the file in Finder", Acts: true},
			{Label: "Download again", Detail: "replace this file with a new one", Acts: true},
			another,
			backChoice,
			quitChoice,
		}, 0, false)
		if err != nil {
			return stageReview, err
		}
		if pasted != "" {
			if next, opened, err := a.openPasted(ctx, pasted); opened {
				return next, err
			}
			continue
		}
		switch picked {
		case 0:
			a.open()
		case 1:
			a.reveal()
		case 2:
			a.replace = path
			return stageDownload, nil
		case 3:
			a.resetForNextDownload()
			return stageSource, nil
		case 5:
			return stageReview, errQuit
		default:
			return stageReview, nil
		}
	}
}

// endStopped is a download the user stopped. What has arrived stays where it is,
// and yt-dlp goes on from there the next time.
func (a *App) endStopped(ctx context.Context) (stage, error) {
	a.release()
	queued, fromQueue := a.inBatch(), a.queueRunning
	a.queueRunning = false
	a.playlist.stopped = true
	if a.info.Playlist && !a.playlist.empty() {
		// Whatever follows, the queue must not lose the rest of it.
		note := a.renoteList
		if fromQueue {
			note = func() error { return a.noteResult(a.playlistResult()) }
		}
		if err := note(); err != nil {
			return stageQueue, err
		}
		if len(a.playlist.files) > 0 {
			a.recordHistory()
		}
		return a.reportPlaylist(ctx, true)
	}
	switch {
	case a.options.Section != nil && a.completedPath != "":
		a.carry("Clipping cancelled",
			"The part has arrived, but it was not cut exactly yet. It is kept as "+shown(filepath.Base(a.completedPath)))
	case a.untagged != "":
		a.carry("Download cancelled",
			"The file is complete but for its tags and cover. It is kept as "+shown(filepath.Base(a.untagged)))
	case !a.kept:
		a.carry("Download cancelled", "Nothing was saved.")
	default:
		a.carry("Download cancelled",
			"What had already downloaded is kept in the destination.",
			"Starting the same download again picks up from there.")
	}
	if queued {
		return a.requeue()
	}
	return stageReview, nil
}

// requeue puts the current item back, in front of the others.
func (a *App) requeue() (stage, error) {
	item, err := a.selection()
	if err != nil {
		return stageQueue, err
	}
	a.queue = append([]queuedDownload{item}, a.queue...)
	a.queueRunning = false
	a.carryHint("Stopped. What is left waits here.")
	return stageQueue, nil
}

// endFailed explains what went wrong. A queue goes on when the reason lies with
// the item, and stops when the next one would fail the same way.
func (a *App) endFailed(ctx context.Context, err error) (stage, error) {
	a.release()
	failure := a.explain(err)
	if a.inBatch() && !failure.stopsQueue() {
		return a.nextInQueue(ctx, a.failedResult(failure))
	}

	if count := len(a.entries()); a.info.Playlist && !a.info.Nested && count > 1 && a.playlist.empty() && len(a.covers) == 0 {
		if a.playlist.reasonsDiffer(a.entries()) {
			return a.reportPlaylist(ctx, false)
		}
		failure.NextStep = fmt.Sprintf("None of the %d items was saved. ", count) + failure.NextStep
	}

	again := recovery{label: "Try again", detail: "resume the same download where supported", next: stageDownload}
	change := recovery{label: "Change something", detail: "go back to the review", next: stageReview}
	recapture := recovery{label: "Recapture stream", detail: "play or reload the page, then choose a fresh stream", next: stageCapture}
	ways := []recovery{again, change}
	switch {
	case a.unread:
		// Nobody has seen the item, so there is nothing to go back to and change.
		ways[1] = recovery{label: "Back to the queue", detail: "it waits there with the others", next: stageReview}
	case failure.Category == FailureStream:
		ways = []recovery{recapture, change}
	case a.capture != nil:
		ways = append(ways, recapture)
	case failure.Category == FailureOutputDirectory:
		change.detail = "choose another folder"
		ways = []recovery{change, again}
	}
	if failure.signInHelps() && a.capture == nil {
		ways = append([]recovery{withSession("download", stageDownload)}, ways...)
	}
	next, err := a.reportFailure(ctx, failure, ways...)
	if a.unread && err == nil && next == stageReview {
		return a.requeue()
	}
	return next, err
}

// failedResult is a download without a file, as one line of a queue.
func (a *App) failedResult(failure Failure) queueResult {
	return queueResult{
		state: resultFailed, label: (queuedDownload{url: a.url, unread: a.unread, info: a.info}).title(),
		detail: lowerFirst(string(failure.Category)), failure: failure,
		later: failure.passes() || failure.onThisMac(), signIn: failure.signInHelps() && a.capture == nil,
	}
}

// fileFields say where the file is. The card shortens a folder from its front. A
// name is shown in full, because it ends in what was chosen.
func (a *App) fileFields() []ui.Field {
	fields := []ui.Field{
		{Label: "File", Value: shown(filepath.Base(a.completedPath)), Whole: true},
		{Label: "Folder", Value: shown(collapseHome(filepath.Dir(a.completedPath), a.options.Home))},
	}
	if a.mode == domain.MediaModeCover {
		// The site seldom says beforehand how large its picture is.
		if size := pictureSize(a.completedPath); size != "" {
			fields = append(fields, ui.Field{Label: "Picture", Value: size})
		}
	}
	return fields
}

// noteFields are the things worth knowing about a download that went well.
func (a *App) noteFields() []ui.Field {
	var fields []ui.Field
	for index, note := range a.notes {
		label := ""
		if index == 0 {
			label = "Note"
		}
		fields = append(fields, ui.Field{Label: label, Value: ytdlp.SafeDiagnostic(note), Whole: true})
	}
	return fields
}

// reportSuccess is the end of a single item.
func (a *App) reportSuccess(ctx context.Context) (stage, error) {
	fields := a.fileFields()
	for _, path := range a.others {
		fields = append(fields, ui.Field{Label: "Also", Value: shown(filepath.Base(path)), Whole: true})
	}
	for _, cover := range a.covers {
		if cover != a.completedPath {
			fields = append(fields, ui.Field{Label: "Cover", Value: shown(filepath.Base(cover))})
		}
	}
	fields = append(fields, a.noteFields()...)

	for {
		const open, reveal = 0, 1
		next, picked, err := a.whatNow(ctx, func() { a.console.SuccessFields("Download complete", fields) }, []Choice{
			{Label: "Open file", Detail: "open with your default app", Acts: true},
			{Label: "Reveal in Finder", Detail: "show the file in Finder", Acts: true},
		})
		switch {
		case err != nil || picked < 0:
			return next, err
		case picked == open:
			a.open()
		case picked == reveal:
			a.reveal()
		}
	}
}

// another goes on with something new.
var another = Choice{Label: "Download another", Detail: "choose a new link or web page, or paste a link"}

// whatNow shows a result and asks what to do after it. It handles the ways out that are
// the same everywhere, and returns the index of any other choice, or -1. The result is
// drawn again on every pass, so that revealing a file, which has something of its own to
// say, does not stack up under the menu.
func (a *App) whatNow(ctx context.Context, draw func(), choices []Choice) (next stage, picked int, err error) {
	own := len(choices)
	choices = append(slices.Clip(choices), another)
	more := -1
	if len(a.queue) > 0 {
		more = len(choices)
		choices = append(choices, Choice{Label: "Continue queue", Detail: fmt.Sprintf("%d waiting", len(a.queue)), Acts: true})
	}
	choices = append(choices, quitChoice)

	var pasted string
	for {
		a.screen(stageDownload)
		draw()
		if picked, pasted, err = a.chooseOrPaste("What now?", choices, 0, false); pasted == "" || HasLink(pasted) {
			break
		}
		a.refuseText()
	}
	switch {
	case errors.Is(err, ErrBack), err == nil && pasted == "" && picked == own:
		a.resetForNextDownload()
		return stageSource, -1, nil
	case err != nil:
		return stageSource, -1, err
	case pasted != "":
		a.resetForNextDownload()
		next, err = a.openText(ctx, pasted, stageSource)
		return next, -1, err
	case picked < own:
		return stageDownload, picked, nil
	case picked == more:
		if a.info.Playlist && a.playlist.stopped {
			// The rest of this list is part of what the queue has not saved.
			if err := a.noteResult(a.playlistResult()); err != nil {
				return stageQueue, -1, err
			}
		}
		next, err = a.startNextQueued()
		return next, -1, err
	default:
		return stageSource, -1, errQuit
	}
}

// chooseOrPaste shows a menu that a pasted link answers as well.
func (a *App) chooseOrPaste(question string, choices []Choice, initial int, typing bool) (picked int, pasted string, err error) {
	if paster, ok := a.prompt.(pastePrompter); ok {
		return paster.ChooseOrPaste(question, choices, initial, typing)
	}
	picked, err = a.prompt.Choose(question, choices, initial)
	return picked, "", err
}

// openPasted leaves the item at hand for the link in a text, if there is one.
func (a *App) openPasted(ctx context.Context, text string) (next stage, opened bool, err error) {
	if !HasLink(text) {
		a.refuseText()
		return stageSource, false, nil
	}
	if a.current != stageLink {
		a.resetForNextDownload()
	}
	next, err = a.openText(ctx, text, stageSource)
	return next, true, err
}

// reportPlaylist says what of a list was saved, what was there, and what is
// missing. One item that is gone must not hide the others, nor pass unnoticed. A list
// can come here without a single file, when its items have not failed for one reason.
func (a *App) reportPlaylist(ctx context.Context, stopped bool) (stage, error) {
	missing := a.playlist.missing(a.entries())
	passing := slices.ContainsFunc(missing, func(item lost) bool { return item.passing })
	nothing := len(a.playlist.files)+len(a.playlist.there) == 0

	type row struct {
		choice Choice
		act    func() (stage, bool, error)
	}
	stay := func(act func() error) func() (stage, bool, error) {
		return func() (stage, bool, error) { return stageDownload, false, act() }
	}
	again := row{
		Choice{Label: "Try the missing ones again", Detail: "keep what is there and ask for the rest", Acts: true},
		func() (stage, bool, error) { return stageDownload, true, nil },
	}
	var rows []row
	if !nothing {
		rows = append(rows, row{
			Choice{Label: "Open folder", Detail: "show the files in Finder", Acts: true},
			stay(func() error {
				if err := a.options.OpenFile(a.playlistFolder()); err != nil {
					a.carryHint("Could not open Finder. The files are still where it says above.")
				}
				return nil
			}),
		})
	}
	switch {
	case stopped:
		again.choice = Choice{Label: "Continue", Detail: "keep what is there and go on with the rest", Acts: true}
		rows = append([]row{again}, rows...)
	case passing:
		rows = append([]row{again}, rows...)
	case slices.ContainsFunc(missing, func(item lost) bool { return !item.live }):
		rows = append(rows, again)
	}
	if a.capture == nil && slices.ContainsFunc(missing, func(item lost) bool { return item.signIn }) {
		way := withSession("missing ones", stageDownload)
		rows = append(rows, row{
			Choice{Label: way.label, Detail: way.detail},
			func() (stage, bool, error) {
				chosen, err := a.askSession()
				return stageDownload, chosen, err
			},
		})
	}
	if len(missing) > 0 {
		rows = append(rows, row{
			Choice{Label: "Show what is missing", Detail: counted(len(missing), "item")},
			stay(func() error { return a.showMissing(missing) }),
		})
	}

	draw := func() {
		fields := append(a.playlistFields(len(missing)), a.noteFields()...)
		switch {
		case stopped:
			a.console.PanelFields("Stopped", fields)
		case nothing && len(missing) > 0:
			a.console.AlertFields(string(FailureNoItems), fields)
		case len(missing) > 0:
			a.console.AlertFields(string(FailurePartial), fields)
		case len(a.playlist.files) == 0:
			a.console.PanelFields("You already have all of it", fields)
		default:
			a.console.SuccessFields("Download complete", fields)
		}
	}
	choices := make([]Choice, len(rows))
	for index, row := range rows {
		choices[index] = row.choice
	}

	for {
		next, picked, err := a.whatNow(ctx, draw, choices)
		if err != nil || picked < 0 {
			return next, err
		}
		next, leave, err := rows[picked].act()
		if err != nil || leave {
			return next, err
		}
	}
}

// showMissing lists the items without a file and why they have none.
func (a *App) showMissing(missing []lost) error {
	a.screen(stageDownload)
	choices := make([]Choice, 0, len(missing)+1)
	choices = append(choices, backChoice)
	for _, item := range missing {
		choices = append(choices, Choice{Label: fmt.Sprintf("%d · %s", item.entry.Position, entryTitle(item.entry)), Detail: item.reason})
	}
	_, err := a.prompt.Choose("What is missing", choices, 0)
	if errors.Is(err, ErrBack) {
		return nil
	}
	return err
}

// playlistFields is what the result of a playlist shows.
func (a *App) playlistFields(missing int) []ui.Field {
	folders, _ := folders(slices.Concat(a.playlist.files, a.playlist.there))
	var fields []ui.Field
	if files := a.playlist.files; len(files) > 0 {
		saved := counted(len(files), "file") + " · " + ui.FormatBytes(sizeOf(files))
		if len(folders) > 1 {
			saved += " · " + counted(len(folders), "folder")
		}
		fields = append(fields, ui.Field{Label: "Saved", Value: saved})
	}
	if there := len(a.playlist.there); there > 0 {
		fields = append(fields, ui.Field{Label: "Already there", Value: counted(there, "file")})
	}
	if missing > 0 {
		value := fmt.Sprintf("%d of %s", missing, counted(len(a.entries()), "item"))
		if a.info.Nested {
			value = counted(missing, "item")
		}
		fields = append(fields, ui.Field{Label: "Missing", Value: value})
	}
	if len(folders) > 0 {
		fields = append(fields, ui.Field{Label: "Folder", Value: shown(collapseHome(a.playlistFolder(), a.options.Home))})
	}
	if note := previewNote(a.playlist.previewCount()); note != "" {
		fields = append(fields, ui.Field{Label: "Previews", Value: note, Whole: true})
	}
	return fields
}

// completedLabel names what has just been downloaded.
func (a *App) completedLabel() string {
	if !a.info.Playlist {
		return shown(filepath.Base(a.completedPath))
	}
	label := a.info.Title + " · " + counted(len(a.playlist.files)+len(a.playlist.there), "file")
	if previews := a.playlist.previewCount(); previews > 0 {
		label += fmt.Sprintf(", %d of them short previews", previews)
	}
	return label
}

// resultPath is what Finder is pointed at.
func (a *App) resultPath() string {
	if a.info.Playlist {
		return a.playlistFolder()
	}
	return a.completedPath
}

func (a *App) open() {
	if err := a.options.OpenFile(a.completedPath); err != nil {
		a.carryHint("Could not open the file. Use Reveal in Finder to choose an app.")
	}
}

func (a *App) reveal() {
	if err := a.options.RevealFile(a.completedPath); err != nil {
		a.carryHint("Could not open Finder. The file is still where it says above.")
	}
}

// recovery is one way out of a failure, offered as a menu row.
type recovery struct {
	label  string
	detail string
	next   stage
	// signIn asks for a browser first, and leads on only with an answer.
	signIn bool
}

// withSession is a way out for what the site may open to someone it knows.
func withSession(what string, next stage) recovery {
	return recovery{
		label:  "Browser cookies",
		detail: "choose your signed-in browser and try the " + what + " again",
		next:   next, signIn: true,
	}
}

// askSession asks for the browser to sign in with, and reports whether there is an answer.
func (a *App) askSession() (chosen bool, err error) {
	a.screen(stageCookies)
	return a.changeCookies()
}

// reportFailure explains what went wrong and offers the ways forward. The raw
// output is kept behind a choice: it is the second question someone asks, not
// the first. Another link can be pasted where nothing else would be lost with it.
func (a *App) reportFailure(ctx context.Context, failure Failure, ways ...recovery) (stage, error) {
	current := a.current
	switch {
	case current != stageDownload:
	case len(a.queue) > 0:
		ways = append(ways, recovery{label: "Skip item and view queue", detail: "keep the remaining selections", next: stageQueue})
	case a.inBatch():
		ways = append(ways, recovery{label: "Skip item", detail: "see what became of the others", next: stageQueue})
	}
	alone := a.capture == nil && len(a.batch) == 0 && !a.inBatch() && !a.unread
	failure.Detail = ytdlp.SafeDiagnostic(failure.Detail)
	if failure.Category == FailureNone {
		failure.Category = FailureTool
	}
	a.failure = failure

	// One step back: to the choices that led here, to the page, or to the link.
	back := stageLink
	switch {
	case current == stageDownload:
		back = stageReview
	case a.capture != nil:
		back = stageCapture
	}

	details := false
	for {
		// The failure keeps its own screen: asking for the raw output redraws
		// it with the output in place, rather than below the menu that offered it.
		a.screen(current)
		a.console.Alert(string(failure.Category), failure.NextStep)
		if details {
			a.console.Bullets(a.detailLines())
		}

		choices := make([]Choice, 0, len(ways)+2)
		for _, way := range ways {
			choices = append(choices, Choice{Label: way.label, Detail: way.detail, Acts: way.next == stageDownload})
		}
		choices = append(choices,
			Choice{Label: detailsLabel(details), Detail: "the raw output caxxxd kept", Apart: true},
			quitChoice,
		)

		var (
			picked int
			pasted string
			err    error
		)
		if alone {
			picked, pasted, err = a.chooseOrPaste("What now?", choices, 0, false)
		} else {
			picked, err = a.prompt.Choose("What now?", choices, 0)
		}
		if errors.Is(err, ErrBack) {
			a.queueRunning = false
			return back, nil
		}
		if err != nil {
			return back, err
		}

		switch {
		case pasted != "":
			if next, opened, err := a.openPasted(ctx, pasted); opened {
				return next, err
			}
		case picked < len(ways):
			if ways[picked].signIn {
				if chosen, err := a.askSession(); err != nil {
					return back, err
				} else if !chosen {
					continue
				}
			}
			switch ways[picked].next {
			case stageDownload:
			case stageQueue:
				// The skipped item is done with. The queue keeps the rest, and names it at
				// the end.
				if err := a.noteResult(a.failedResult(failure)); err != nil {
					return back, err
				}
				if len(a.queue) == 0 {
					return a.reportQueue(ctx)
				}
				a.resetForNextDownload()
			default:
				a.queueRunning = false
			}
			return ways[picked].next, nil
		case picked == len(ways):
			details = !details
		default:
			return back, errQuit
		}
	}
}

func detailsLabel(shown bool) string {
	if shown {
		return "Hide details"
	}
	return "Show details"
}

// detailLines is the raw diagnostic tail kept for the details section.
func (a *App) detailLines() []string {
	if len(a.logs) > 0 {
		return a.logs
	}
	if a.failure.Detail == "" {
		return []string{"No diagnostic output was captured."}
	}
	return strings.Split(a.failure.Detail, "\n")
}

// shown makes a path fit to be drawn. The real one can hold characters a terminal
// would act on.
func shown(path string) string { return ytdlp.SafeDiagnostic(path) }

func lowerFirst(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToLower(text[:1]) + text[1:]
}
