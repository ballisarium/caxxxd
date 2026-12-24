package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/ballisarium/caxxxd/internal/browser"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

var errCaptureLeaseClosed = errors.New("browser capture lease is closed")

// captureReferences holds a browser session until its current selection and
// every queued selection have released their own lease.
type captureReferences struct {
	mu      sync.Mutex
	capture browser.Capture
	refs    int
	closed  bool
}

// managedCapture is one ownership lease on a shared browser capture. Each
// retained lease has its own Close guard, so transferring one queue entry
// cannot release another entry's ownership.
type managedCapture struct {
	references *captureReferences
	once       sync.Once
	mu         sync.Mutex
	released   bool
}

func newManagedCapture(capture browser.Capture) *managedCapture {
	if capture == nil {
		return nil
	}
	return &managedCapture{references: &captureReferences{capture: capture, refs: 1}}
}

func (capture *managedCapture) retain() *managedCapture {
	if capture == nil || capture.references == nil {
		return nil
	}
	capture.mu.Lock()
	if capture.released {
		capture.mu.Unlock()
		return nil
	}
	state := capture.references
	state.mu.Lock()
	if state.closed || state.capture == nil {
		state.mu.Unlock()
		capture.mu.Unlock()
		return nil
	}
	state.refs++
	state.mu.Unlock()
	capture.mu.Unlock()
	return &managedCapture{references: state}
}

func (capture *managedCapture) underlying() (browser.Capture, error) {
	if capture == nil || capture.references == nil {
		return nil, errCaptureLeaseClosed
	}
	capture.mu.Lock()
	if capture.released {
		capture.mu.Unlock()
		return nil, errCaptureLeaseClosed
	}
	state := capture.references
	state.mu.Lock()
	capture.mu.Unlock()
	defer state.mu.Unlock()
	if state.closed || state.capture == nil {
		return nil, errCaptureLeaseClosed
	}
	return state.capture, nil
}

func (capture *managedCapture) Candidates() []browser.Candidate {
	underlying, err := capture.underlying()
	if err != nil {
		return nil
	}
	return underlying.Candidates()
}

func (capture *managedCapture) Prepare(ctx context.Context, id int) (browser.Selection, error) {
	underlying, err := capture.underlying()
	if err != nil {
		return browser.Selection{}, err
	}
	return underlying.Prepare(ctx, id)
}

func (capture *managedCapture) Err() error {
	underlying, err := capture.underlying()
	if err != nil {
		return err
	}
	return underlying.Err()
}

func (capture *managedCapture) Close() error {
	if capture == nil || capture.references == nil {
		return nil
	}
	var closeErr error
	capture.once.Do(func() {
		capture.mu.Lock()
		if capture.released {
			capture.mu.Unlock()
			return
		}
		capture.released = true
		state := capture.references
		state.mu.Lock()
		capture.mu.Unlock()
		if state.refs > 0 {
			state.refs--
		}
		if state.refs == 0 && !state.closed {
			state.closed = true
			underlying := state.capture
			state.capture = nil
			state.mu.Unlock()
			if underlying != nil {
				closeErr = underlying.Close()
			}
			return
		}
		state.mu.Unlock()
	})
	return closeErr
}

type queuedDownload struct {
	url string
	// unread is a link nobody has looked at yet: its info is empty.
	unread         bool
	info           ytdlp.MediaInfo
	mode           domain.MediaMode
	maxHeight      int
	container      domain.VideoContainer
	audioFormat    domain.AudioFormat
	manual         manualSelection
	subtitles      []ytdlp.SubtitleTrack
	subtitleFormat domain.SubtitleFormat
	items          []int
	cover          domain.CoverUse
	outputDir      string
	borrowed       bool
	section        *domain.TimeRange
	captureID      int
	capture        *managedCapture
}

// selection is what has been chosen, with a lease of its own on the browser.
func (a *App) selection() (queuedDownload, error) {
	capture, err := a.retainCurrentCapture()
	if err != nil {
		return queuedDownload{}, err
	}
	captureID := a.captureID
	if capture == nil {
		captureID = 0
	}
	return queuedDownload{
		url:            a.url,
		unread:         a.unread,
		info:           cloneMediaInfo(a.info),
		mode:           a.mode,
		maxHeight:      a.maxHeight,
		container:      a.container,
		audioFormat:    a.audioFormat,
		manual:         a.manual,
		subtitles:      a.subtitles,
		subtitleFormat: a.subtitleFormat,
		items:          a.items,
		cover:          a.cover,
		outputDir:      a.outputDir,
		borrowed:       a.borrowedFolder,
		section:        cloneTimeRange(a.options.Section),
		captureID:      captureID,
		capture:        capture,
	}, nil
}

// enqueueCurrent saves the reviewed item, then returns to the source that can
// provide another one. The active capture remains open while its queue lease
// keeps the session available for later downloads.
func (a *App) enqueueCurrent() (stage, error) {
	if a.url == "" {
		return a.currentQueueSource(), errors.New("cannot queue an item without a link")
	}
	if err := a.enqueue(); err != nil {
		return a.currentQueueSource(), err
	}

	a.url = ""
	a.batch, a.unread = nil, false
	a.info = ytdlp.MediaInfo{}
	a.captureConfig = ""
	a.captureID = 0
	a.mode = ""
	a.repeated = false
	a.returnFolder()
	a.restoreChoices()
	a.subtitles, a.items = nil, nil
	a.clearManualSelection()
	if !a.sectionFixed {
		a.options.Section = nil
	}
	return a.currentQueueSource(), nil
}

// enqueue adds what is reviewed to the queue, and the other links of its batch.
func (a *App) enqueue() error {
	item, err := a.selection()
	if err != nil {
		return err
	}
	items := []queuedDownload{item}
	for _, link := range a.batch {
		other := item
		other.url, other.info, other.unread = link, ytdlp.MediaInfo{}, true
		other.capture, other.captureID = nil, 0
		items = append(items, other)
	}
	for _, item := range items {
		if slices.ContainsFunc(a.queue, item.same) {
			a.carryHint("In the queue already: " + item.title())
			continue
		}
		a.forgetUnfinished(item)
		a.queue = append(a.queue, item)
	}
	return nil
}

// same reports whether another entry would make the same file.
func (q queuedDownload) same(other queuedDownload) bool {
	if q.capture != nil || other.capture != nil {
		return false
	}
	q.info, other.info = ytdlp.MediaInfo{}, ytdlp.MediaInfo{}
	q.unread, other.unread = false, false
	q.borrowed, other.borrowed = false, false
	return reflect.DeepEqual(q, other)
}

func (a *App) retainCurrentCapture() (*managedCapture, error) {
	if a.capture == nil {
		return nil, nil
	}
	managed, ok := a.capture.(*managedCapture)
	if !ok {
		managed = newManagedCapture(a.capture)
		a.capture = managed
	}
	retained := managed.retain()
	if retained == nil {
		return nil, errCaptureLeaseClosed
	}
	return retained, nil
}

func (a *App) currentQueueSource() stage {
	if a.capture != nil {
		return stageCapture
	}
	return stageSource
}

// askQueue lets the user start reviewed items, inspect an item's settings, or
// remove that item. Queue entries are only downloaded after Start is chosen.
func (a *App) askQueue(ctx context.Context) (stage, error) {
	firstPass := true
	for {
		if len(a.queue) == 0 && len(a.results) > 0 {
			// What was still waiting has been taken out.
			return a.reportQueue(ctx)
		}
		if !firstPass {
			a.screen(stageQueue)
		}
		firstPass = false

		choices := make([]Choice, 0, len(a.queue)+2)
		startIndex := -1
		if len(a.queue) > 0 {
			if soFar := a.resultCounts(); len(soFar) > 0 {
				a.console.Hint("So far: " + strings.Join(soFar, " · "))
				a.console.Blank()
			}
			startIndex = len(choices)
			choices = append(choices, Choice{
				Label:  "Start queue",
				Detail: "download " + counted(len(a.queue), "item") + ", one after the other",
				Acts:   true,
			})
		} else {
			a.console.Hint("No queued downloads.")
			a.console.Hint("Add items from the review screen.")
			a.console.Blank()
		}
		itemStart := len(choices)
		for index, item := range a.queue {
			choices = append(choices, Choice{
				Label:  fmt.Sprintf("%d · %s", index+1, item.title()),
				Detail: queueDescription(item),
			})
		}
		backIndex := len(choices)
		choices = append(choices, backChoice)

		picked, err := a.prompt.Choose("Download queue", choices, 0)
		if err != nil {
			return stageQueue, err
		}
		if picked == startIndex && startIndex >= 0 {
			return a.startNextQueued()
		}
		if picked == backIndex {
			return a.currentQueueSource(), nil
		}
		itemIndex := picked - itemStart
		if itemIndex < 0 || itemIndex >= len(a.queue) {
			return stageQueue, errNoSuchChoice
		}

		item := a.queue[itemIndex]
		a.screen(stageQueue)
		a.console.PanelFields("Queued item", queueFields(item, a.options.Home))
		action, err := a.prompt.Choose("What should happen to it?", []Choice{
			{Label: "Remove from queue", Detail: "discard this reviewed selection"},
			backChoice,
		}, 1)
		if err != nil {
			return stageQueue, err
		}
		if action == 1 {
			continue
		}
		if action != 0 {
			return stageQueue, errNoSuchChoice
		}
		a.queue = append(a.queue[:itemIndex], a.queue[itemIndex+1:]...)
		if item.capture != nil {
			if err := item.capture.Close(); err != nil {
				a.carry("Browser cleanup failed", err.Error())
			}
		}
	}
}

// startNextQueued removes and activates the first item. The queue's capture
// lease transfers to App, while the previous active lease is released.
func (a *App) startNextQueued() (stage, error) {
	if len(a.queue) == 0 {
		a.queueRunning = false
		return a.currentQueueSource(), nil
	}

	item := a.queue[0]
	a.queue[0] = queuedDownload{}
	a.queue = a.queue[1:]
	if err := a.closeCapture(); err != nil {
		a.carry("Browser cleanup failed", err.Error())
	}

	a.url, a.unread, a.batch = item.url, item.unread, nil
	a.info = cloneMediaInfo(item.info)
	a.mode = item.mode
	a.maxHeight = item.maxHeight
	a.container = item.container
	a.audioFormat = item.audioFormat
	a.manual = item.manual
	a.subtitles, a.subtitleFormat = item.subtitles, item.subtitleFormat
	a.items = item.items
	a.cover = item.cover
	a.outputDir, a.borrowedFolder = item.outputDir, item.borrowed
	a.options.Section = cloneTimeRange(item.section)
	a.captureID = item.captureID
	a.captureConfig = ""
	a.capture = nil
	if item.capture != nil {
		a.capture = item.capture
	}
	a.completedPath, a.others, a.covers, a.notes = "", nil, nil, nil
	a.playlist = playlistRun{}
	a.failure = Failure{}
	a.logs = nil
	a.queueRunning = true
	return stageDownload, nil
}

// resultState is what became of a queued download.
type resultState int

const (
	resultSaved resultState = iota
	resultThere
	resultPartial
	resultFailed
)

// queueResult is one line of what a queue has done.
type queueResult struct {
	state  resultState
	label  string
	detail string
	path   string
	// failure and item are kept for what was not saved, or not all of it.
	failure Failure
	item    queuedDownload
	// later means that the same can work another time, and signIn that it may with the
	// session of a browser.
	later, signIn bool
}

func (r queueResult) unfinished() bool { return r.state == resultPartial || r.state == resultFailed }

// inBatch reports whether the current download is one of several. They follow each
// other without a question, and what became of them is shown at the end.
func (a *App) inBatch() bool {
	return a.queueRunning && len(a.queue)+len(a.results) > 0
}

// noteResult keeps what became of the current download for the end of the queue. A list
// that was stopped can have been gone on with since.
func (a *App) noteResult(result queueResult) error {
	if result.unfinished() || a.info.Playlist {
		item, err := a.selection()
		if err != nil {
			return err
		}
		result.item = item
		a.forgetUnfinished(item)
	}
	a.results = append(a.results, result)
	return nil
}

// forgetUnfinished takes back that an item was not saved, because it waits again or has
// another result by now. It reports whether there was one to forget.
func (a *App) forgetUnfinished(item queuedDownload) bool {
	before := len(a.results)
	a.results = slices.DeleteFunc(a.results, func(result queueResult) bool { return result.unfinished() && result.item.same(item) })
	return len(a.results) < before
}

// renoteList brings up to date what the queue has of a list that was stopped, after the
// user has gone on with it.
func (a *App) renoteList() error {
	item, err := a.selection()
	if err != nil || !a.forgetUnfinished(item) {
		return err
	}
	return a.noteResult(a.playlistResult())
}

// resultCounts says how the downloads of the queue have ended so far.
func (a *App) resultCounts() (counts []string) {
	for _, line := range resultLabels {
		if count := a.countResults(line.state); count > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", count, lowerFirst(line.label)))
		}
	}
	return counts
}

func (a *App) countResults(state resultState) (count int) {
	for _, result := range a.results {
		if result.state == state {
			count++
		}
	}
	return count
}

// resultLabels are in the order they are shown in.
var resultLabels = []struct {
	state resultState
	label string
}{{resultSaved, "Saved"}, {resultThere, "Already there"}, {resultPartial, "Saved in part"}, {resultFailed, "Not saved"}}

// nextInQueue notes a result and goes on.
func (a *App) nextInQueue(ctx context.Context, result queueResult) (stage, error) {
	if err := a.noteResult(result); err != nil {
		return stageQueue, err
	}
	if len(a.queue) > 0 {
		if result.state == resultFailed {
			a.carryHint("Not saved: " + result.label + " · " + result.detail)
		} else {
			a.carryHint("Completed: " + result.label)
		}
		return a.startNextQueued()
	}
	return a.reportQueue(ctx)
}

// reportQueue is the end of a queue: what was saved, and what was not and why.
func (a *App) reportQueue(ctx context.Context) (stage, error) {
	a.queueRunning = false
	if err := a.closeCapture(); err != nil {
		a.carry("Browser cleanup failed", err.Error())
	}
	var fields []ui.Field
	for _, line := range resultLabels {
		if count := a.countResults(line.state); count > 0 {
			fields = append(fields, ui.Field{Label: line.label, Value: counted(count, "download")})
		}
	}
	draw := func() { a.console.SuccessFields("Queue finished", fields) }
	var choices []Choice
	again, session := -1, -1
	if unfinished := a.countResults(resultPartial) + a.countResults(resultFailed); unfinished > 0 {
		draw = func() { a.console.AlertFields("Queue finished", fields) }
		again = len(choices)
		choices = append(choices, Choice{Label: "Try the unfinished ones again", Detail: counted(unfinished, "download"), Acts: true})
	}
	if slices.ContainsFunc(a.results, func(result queueResult) bool { return result.signIn }) {
		way := withSession("unfinished ones", stageDownload)
		session = len(choices)
		choices = append(choices, Choice{Label: way.label, Detail: way.detail})
	}
	first := len(choices)
	for index, result := range a.results {
		detail := result.detail
		if result.state != resultFailed {
			detail += " · show in Finder"
		}
		choices = append(choices, Choice{Label: fmt.Sprintf("%d · %s", index+1, result.label), Detail: detail})
	}

	for {
		next, picked, err := a.whatNow(ctx, draw, choices)
		if err != nil || picked < 0 {
			return next, err
		}
		if picked == session {
			if chosen, err := a.askSession(); err != nil {
				return stageQueue, err
			} else if !chosen {
				continue
			}
			picked = again
		}
		if picked == again {
			for _, result := range a.results {
				if result.unfinished() {
					a.queue = append(a.queue, result.item)
				}
			}
			a.results = slices.DeleteFunc(a.results, queueResult.unfinished)
			return a.startNextQueued()
		}
		if err := a.showResult(a.results[picked-first]); err != nil {
			return stageQueue, err
		}
	}
}

// showResult opens what was saved, or says why it was not.
func (a *App) showResult(result queueResult) error {
	if result.state != resultFailed {
		show := a.options.RevealFile
		if result.item.info.Playlist {
			show = a.options.OpenFile
		}
		if err := show(result.path); err != nil {
			a.carryHint("Could not open Finder.")
		}
		return nil
	}
	a.screen(stageDownload)
	a.console.Alert(string(result.failure.Category), result.label, result.failure.NextStep)
	if result.failure.Detail != "" {
		a.console.Bullets(strings.Split(ytdlp.SafeDiagnostic(result.failure.Detail), "\n"))
	}
	_, err := a.prompt.Choose("What now?", []Choice{backChoice}, 0)
	if errors.Is(err, ErrBack) {
		return nil
	}
	return err
}

// leaveResults is the end of a finished queue. What can still be saved waits in the queue
// again, so that going on with something else does not lose it.
func (a *App) leaveResults() {
	if len(a.queue) > 0 {
		// It is not finished, only interrupted.
		return
	}
	for index, result := range a.results {
		if result.later || result.signIn {
			a.queue = append(a.queue, result.item)
			a.results[index].item = queuedDownload{}
		}
	}
	if count := len(a.queue); count > 0 {
		verb := " is"
		if count > 1 {
			verb = "s are"
		}
		a.carryHint(fmt.Sprintf("%d unfinished download%s in the queue again.", count, verb))
	}
	a.clearResults()
}

// clearResults forgets a finished queue and lets go of the browsers it held.
func (a *App) clearResults() {
	for _, result := range a.results {
		if result.item.capture != nil {
			if err := result.item.capture.Close(); err != nil {
				a.carry("Browser cleanup failed", err.Error())
			}
		}
	}
	a.results = nil
}

func (a *App) closeQueuedCaptures() error {
	var closeErrors []error
	for _, result := range a.results {
		if result.item.capture != nil {
			closeErrors = append(closeErrors, result.item.capture.Close())
		}
	}
	for _, item := range a.queue {
		if item.capture != nil {
			closeErrors = append(closeErrors, item.capture.Close())
		}
	}
	a.queue, a.results = nil, nil
	return errors.Join(closeErrors...)
}

func cloneMediaInfo(info ytdlp.MediaInfo) ytdlp.MediaInfo {
	info.Formats = slices.Clone(info.Formats)
	info.Subtitles = slices.Clone(info.Subtitles)
	info.Entries = slices.Clone(info.Entries)
	return info
}

func cloneTimeRange(section *domain.TimeRange) *domain.TimeRange {
	if section == nil {
		return nil
	}
	copy := *section
	return &copy
}

// title is what an entry is called: by its link until somebody has looked at it.
func (q queuedDownload) title() string {
	title := strings.TrimSpace(q.info.Title)
	switch {
	case title != "":
		return title
	case q.unread:
		return linkLabel(q.url)
	default:
		return "Untitled media"
	}
}

func queueDescription(item queuedDownload) string {
	parts := []string{queueModeLabel(item.mode)}
	if item.info.Playlist {
		if len(item.items) > 0 {
			parts = append(parts, fmt.Sprintf("%d of %s", len(item.items), itemsLabel(item.info)))
		} else {
			parts = append(parts, itemsLabel(item.info))
		}
	}
	switch item.mode {
	case domain.MediaModeVideo:
		if item.manual.chosen() {
			parts = append(parts, "manual streams")
		} else {
			parts = append(parts, qualityLabel(item.maxHeight), containerLabel(item.container))
		}
	case domain.MediaModeAudio:
		parts = append(parts, audioFormatLabel(item.audioFormat))
	case domain.MediaModeSubtitles:
		parts = append(parts, subtitleLabel(item.subtitles), subtitleFormatLabel(item.subtitleFormat))
	}
	if item.section != nil {
		parts = append(parts, partLabel(*item.section))
	}
	return strings.Join(parts, " · ")
}

func queueModeLabel(mode domain.MediaMode) string {
	switch mode {
	case domain.MediaModeVideo:
		return "Video"
	case domain.MediaModeAudio:
		return "Audio"
	case domain.MediaModeSubtitles:
		return "Subtitles"
	case domain.MediaModeCover:
		return "Cover"
	default:
		return "Media"
	}
}

func queueFields(item queuedDownload, home string) []ui.Field {
	fields := []ui.Field{{Label: "Title", Value: item.title()}, {Label: "Selection", Value: queueDescription(item)}}
	if item.outputDir != "" {
		fields = append(fields, ui.Field{Label: "Folder", Value: collapseHome(item.outputDir, home)})
	}
	return fields
}
