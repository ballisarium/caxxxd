package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func trackChoice(track ytdlp.SubtitleTrack) Choice {
	return Choice{Label: track.Label(), Detail: track.Language, Search: track.Label() + " " + track.Search()}
}

// askSubtitleTrack picks a language and source, the most useful ones first. More of
// them can be added from the review.
func (a *App) askSubtitleTrack() (stage, error) {
	choices := make([]Choice, 0, len(a.info.Subtitles)+2)
	several := 0
	if len(a.subtitles) > 1 {
		// One of the rows below would replace them all.
		several = 1
		choices = append(choices, Choice{Label: subtitleLabel(a.subtitles), Detail: "chosen already"})
	}
	initial := 0
	for index, track := range a.info.Subtitles {
		choices = append(choices, trackChoice(track))
		if len(a.subtitles) == 1 && a.subtitles[0] == track {
			initial = index
		}
	}
	choices = append(choices, backChoice)

	picked, err := a.prompt.Choose("Subtitle language", choices, initial)
	if err != nil {
		return stageSubtitleTrack, err
	}
	if picked == len(choices)-1 {
		return stageMode, nil
	}
	if picked >= several {
		a.subtitles = []ytdlp.SubtitleTrack{a.info.Subtitles[picked-several]}
	}
	return stageReview, nil
}

// askSubtitleTracks marks several languages for one download.
func (a *App) askSubtitleTracks() (stage, error) {
	// yt-dlp cannot be asked for uploaded and automatic subtitles in one language at
	// once. The uploaded ones are better.
	var tracks []ytdlp.SubtitleTrack
	marked := map[int]bool{}
	for _, track := range a.info.Subtitles {
		if track.Automatic && slices.ContainsFunc(tracks, func(other ytdlp.SubtitleTrack) bool { return other.Language == track.Language }) {
			continue
		}
		marked[len(tracks)] = slices.Contains(a.subtitles, track)
		tracks = append(tracks, track)
	}
	rows := make([]Choice, len(tracks))
	for index, track := range tracks {
		rows[index] = trackChoice(track)
	}
	done, err := a.pickSeveral(stageSubtitleTracks, "Subtitle languages", rows, marked)
	if err != nil || !done {
		return stageReview, err
	}
	a.subtitles = nil
	for index, track := range tracks {
		if marked[index] {
			a.subtitles = append(a.subtitles, track)
		}
	}
	return stageReview, nil
}

func countLanguages(tracks []ytdlp.SubtitleTrack) int {
	languages := map[string]bool{}
	for _, track := range tracks {
		languages[track.Language] = true
	}
	return len(languages)
}

// subtitleLabel names the chosen tracks, or their number when there is no room.
func subtitleLabel(tracks []ytdlp.SubtitleTrack) string {
	switch len(tracks) {
	case 0:
		return "no language chosen"
	case 1:
		return tracks[0].Label()
	}
	names := make([]string, len(tracks))
	for index, track := range tracks {
		names[index] = track.Name
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:2], ", "), len(names)-2)
	}
	return strings.Join(names, ", ")
}

func subtitleFormatLabel(format domain.SubtitleFormat) string {
	if format == domain.SubtitleFormatSRT {
		return "SRT with times"
	}
	return "plain text"
}

// finishTranscripts turns the subtitles yt-dlp has saved into the files that were
// asked for. A language that did not come does not take the others with it.
func (a *App) finishTranscripts(ctx context.Context, request ytdlp.DownloadRequest, replace bool) error {
	entries, err := os.ReadDir(request.OutputDir)
	if err != nil {
		return explain(classifyTranscriptError(fmt.Errorf("read downloaded subtitles: %w", err)))
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() {
			files = append(files, entry.Name())
		}
	}

	convert := a.options.TranscriptConverter.Convert
	if a.subtitleFormat == domain.SubtitleFormatSRT {
		convert = a.options.TranscriptConverter.ConvertSRT
	}
	var saved []string
	var firstErr error
	for _, track := range request.Subtitles {
		path, err := func() (string, error) {
			source, name, ok := request.SubtitleFile(track, files)
			if !ok {
				return "", errNoTrack
			}
			ready := filepath.Join(request.OutputDir, "ready"+request.SubtitleFormat.Extension())
			if err := convert(ctx, filepath.Join(request.OutputDir, source), ready, track.Automatic, request.Section); err != nil {
				return "", err
			}
			target := filepath.Join(a.outputDir, name)
			if replace {
				return target, os.Rename(ready, target)
			}
			return moveWithoutReplacing(ready, target)
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			firstErr = errors.Join(firstErr, err)
			if len(request.Subtitles) > 1 {
				a.noteOnce(track.Name + ": " + transcriptTrouble(err))
			}
			continue
		}
		saved = append(saved, path)
	}
	if len(saved) == 0 {
		return a.explainTranscript(firstErr)
	}
	a.completedPath, a.others = saved[0], saved[1:]
	return nil
}

var errNoTrack = errors.New("the site did not send this track")

// transcriptTrouble is why there is no text, in a few words.
func transcriptTrouble(err error) string {
	switch {
	case errors.Is(err, ytdlp.ErrNoSpeech):
		return "nothing is said in it"
	case errors.Is(err, ytdlp.ErrSubtitleEncoding):
		return "the text is in an encoding that cannot be read"
	case errors.Is(err, errNoTrack):
		return "the site did not send it"
	default:
		return "it could not be read"
	}
}

func (a *App) explainTranscript(err error) error {
	switch {
	case errors.Is(err, ytdlp.ErrNoSpeech) && a.options.Section != nil:
		return explain(Failure{Category: FailureSilent, NextStep: "Nobody speaks in this part. Choose another one from the review.", Detail: err.Error()})
	case errors.Is(err, ytdlp.ErrNoSpeech):
		return explain(Failure{Category: FailureSilent, NextStep: "The track has no text in it. Choose another language.", Detail: err.Error()})
	case errors.Is(err, ytdlp.ErrSubtitleEncoding):
		return explain(Failure{Category: FailureSubtitles, NextStep: "The text is in an encoding that cannot be told. Choose another track.", Detail: err.Error()})
	case errors.Is(err, errNoTrack) && len(a.logs) > 0:
		// yt-dlp has said why.
		return classified(a.logs, err)
	default:
		return explain(classifyTranscriptError(err))
	}
}

// classified explains an error with what yt-dlp wrote.
func classified(logs []string, err error) error {
	failure := classifyDownloadError(err, logs)
	if failure.Category == FailureTool {
		failure = classifyTranscriptError(err)
		failure.Detail = strings.Join(logs, "\n")
	}
	return explain(failure)
}
