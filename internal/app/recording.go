package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// Remuxer puts streams into another file, as they are where it can hold them.
type Remuxer interface {
	Remux(ctx context.Context, files []string, destination, title string) error
}

// recording reports whether what is being saved goes on until the user stops it.
func (a *App) recording() bool {
	return a.info.Live && (a.mode == domain.MediaModeVideo || a.mode == domain.MediaModeAudio)
}

// keepRecording turns what a live stream has left into a file. Stopping is how such a
// download ends, so it is not a cancelled one. Without anything to keep it reports a
// cancellation.
func (a *App) keepRecording(ctx context.Context, request ytdlp.DownloadRequest, began time.Time, stopped bool) (outcome, error) {
	var files []string
	if len(a.begun) > 0 {
		item := a.begun[len(a.begun)-1]
		if files = ytdlp.UnfinishedFiles(item.name); len(files) == 0 {
			// The stream was over, and yt-dlp was already at work on the file.
			files, stopped = a.endedRecording(item, request, began), false
		}
	}
	if len(files) == 0 {
		return outcomeCancelled, context.Canceled
	}
	// Another Ctrl+C is easily pressed while the first one takes effect, and there is
	// nothing to gain from ending this early.
	presses := make(chan os.Signal, 1)
	signal.Notify(presses, os.Interrupt)
	defer signal.Stop(presses)
	spinner := a.console.Spinner("Saving the recording")
	defer spinner.Stop()

	var failed error
	for _, name := range ytdlp.RecordedNames(request, files[0]) {
		path, err := a.remuxAs(ctx, files, name)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		for _, file := range files {
			if file != path {
				_ = os.Remove(file)
			}
		}
		a.completedPath = path
		if stopped {
			a.noteOnce("The recording ends where you stopped it.")
		}
		return outcomeDone, nil
	}
	// Under the name it has now, the next recording could write over it.
	for index, file := range files {
		if kept, err := moveWithoutReplacing(file, withNote(strings.TrimSuffix(file, ".part"), "not finished")); err == nil {
			files[index] = kept
		}
	}
	if ctx.Err() != nil {
		return outcomeCancelled, ctx.Err()
	}
	return outcomeFailed, explain(Failure{
		Category: FailureProcessing,
		NextStep: "The recording could not be finished. What was recorded is kept as " + shown(filepath.Base(files[0])),
		Detail:   failed.Error(),
	})
}

// endedRecording finds the whole recording of a stream that ended by itself, when yt-dlp
// was stopped on the way from there to the result. What it was making is taken away.
func (a *App) endedRecording(item begunFile, request ytdlp.DownloadRequest, began time.Time) []string {
	a.removeHalfWritten(item, request, began)
	found := siblings(item.name)
	source := stem(item.name) + strings.ToLower(filepath.Ext(item.name))
	_, whole := found[source]
	for path, file := range found {
		switch {
		case path == source || !item.touched(path, file, began) || !request.ResultIn(filepath.Ext(path)):
		case whole:
			_ = os.Remove(path)
		default:
			// yt-dlp removes the source once this is complete.
			return []string{path}
		}
	}
	if whole {
		return []string{source}
	}
	return nil
}

// reconnectWaits make up about six minutes.
var reconnectWaits = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second,
	time.Minute, time.Minute, time.Minute, time.Minute, time.Minute}

// recordOn goes on with a stream after its connection was lost, for as long as it is
// live. What comes after a break is a file of its own.
func (a *App) recordOn(ctx context.Context, request ytdlp.DownloadRequest) {
	request.StillLive = true
	// lost is a break nothing has been recorded after.
	saved, lost, stopped := []string{a.completedPath}, true, false
	for attempt := 0; lost && !stopped && attempt < len(a.options.Reconnect); attempt++ {
		if stopped = !a.waitToReconnect(ctx, a.options.Reconnect[attempt]); stopped {
			break
		}
		a.completedPath, a.logs, a.begun = "", nil, nil
		began := time.Now()
		request.Began = began
		args, err := ytdlp.BuildCommand(request)
		if err != nil {
			break
		}
		result, err := a.stream(ctx, args)
		a.removeLeftovers(began)
		stopped = result == outcomeCancelled || ctx.Err() != nil
		if stopped || result == outcomeFailed {
			_, _ = a.keepRecording(ctx, request, began, stopped)
		}
		delivered := fileDelivered(a.completedPath)
		if delivered {
			saved, attempt = append(saved, a.completedPath), -1
		}
		switch {
		case stopped:
			lost = !delivered
		case result == outcomeFailed:
			// Whatever the site answers now, it can be about to come back. What is wrong
			// on this Mac is not.
			if a.explain(err).onThisMac() {
				stopped = true
			}
		default:
			// Without a file the stream is over.
			lost = delivered && a.lost
		}
	}
	a.completedPath, a.others = saved[0], saved[1:]
	if len(a.others) > 0 {
		a.noteOnce(fmt.Sprintf("The connection was lost on the way, so the recording is in %d files.", len(saved)))
	}
	if lost {
		a.noteOnce("The connection was lost and did not come back. The stream may still be live.")
	}
}

// waitToReconnect reports false when the user has had enough.
func (a *App) waitToReconnect(ctx context.Context, wait time.Duration) bool {
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	spinner := a.console.Spinner("The connection was lost. Trying again")
	defer spinner.Stop()
	select {
	case <-runCtx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}

// remuxAs writes under a name of its own first, so that no half of a file is ever
// taken for the whole.
func (a *App) remuxAs(ctx context.Context, files []string, name string) (string, error) {
	temporary, err := os.CreateTemp(filepath.Dir(name), ".caxxxd-trim-*"+filepath.Ext(name))
	if err != nil {
		return "", err
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Close(); err != nil {
		return "", err
	}
	if err := a.options.Remuxer.Remux(ctx, files, temporary.Name(), a.info.Title); err != nil {
		return "", err
	}
	if err := os.Chmod(temporary.Name(), 0o644); err != nil {
		return "", err
	}
	if slices.Contains(files, name) {
		return name, os.Rename(temporary.Name(), name)
	}
	return moveWithoutReplacing(temporary.Name(), name)
}
