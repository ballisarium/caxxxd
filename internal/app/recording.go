package app

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// Remuxer puts streams into another file without re-encoding them.
type Remuxer interface {
	Remux(ctx context.Context, files []string, destination string) error
}

// recording reports whether what is being saved goes on until the user stops it.
func (a *App) recording() bool {
	return a.info.Live && (a.mode == domain.MediaModeVideo || a.mode == domain.MediaModeAudio)
}

// keepRecording turns what a live stream has left into a file. Stopping is how such a
// download ends, so it is not a cancelled one.
func (a *App) keepRecording(ctx context.Context, request ytdlp.DownloadRequest, began time.Time) (outcome, error) {
	files := ytdlp.UnfinishedFiles(request, began)
	if len(files) == 0 {
		return outcomeCancelled, context.Canceled
	}
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	spinner := a.console.Spinner("Saving the recording")
	defer spinner.Stop()

	var failed error
	for _, name := range ytdlp.RecordedNames(request, files[0]) {
		path, err := a.remuxAs(runCtx, files, name)
		if runCtx.Err() != nil {
			return outcomeCancelled, runCtx.Err()
		}
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		for _, file := range files {
			_ = os.Remove(file)
		}
		a.completedPath = path
		a.noteOnce("The recording ends where you stopped it.")
		return outcomeDone, nil
	}
	return outcomeFailed, explain(Failure{
		Category: FailureProcessing,
		NextStep: "The recording could not be finished. What was recorded is kept as " + shown(filepath.Base(files[0])),
		Detail:   failed.Error(),
	})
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
	if err := a.options.Remuxer.Remux(ctx, files, temporary.Name()); err != nil {
		return "", err
	}
	if err := os.Chmod(temporary.Name(), 0o644); err != nil {
		return "", err
	}
	return moveWithoutReplacing(temporary.Name(), name)
}
