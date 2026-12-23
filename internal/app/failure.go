package app

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// FailureCategory is the user-facing classification of a failure. Every
// category maps to a concrete next step.
type FailureCategory string

const (
	FailureNone            FailureCategory = ""
	FailureInvalidURL      FailureCategory = "Invalid URL"
	FailureUnavailable     FailureCategory = "Media is unavailable"
	FailureNoFormats       FailureCategory = "No downloadable formats"
	FailureNetwork         FailureCategory = "Network or site error"
	FailureTool            FailureCategory = "yt-dlp failed"
	FailureCookies         FailureCategory = "Browser cookies unavailable"
	FailureOutputDirectory FailureCategory = "Output directory error"
	FailureCancelled       FailureCategory = "Download cancelled"
	FailureProcessing      FailureCategory = "Clipping failed"
	FailureSubtitles       FailureCategory = "Subtitle conversion failed"
	FailurePartial         FailureCategory = "Some items were not saved"
)

// Failure is what an error report shows: a category, a next step, and the raw
// diagnostics behind them.
type Failure struct {
	Category FailureCategory
	NextStep string
	Detail   string
}

// outputDirError marks a failure that is about the destination folder rather
// than about the media itself.
type outputDirError struct {
	err error
}

func (e *outputDirError) Error() string { return "output directory: " + e.err.Error() }
func (e *outputDirError) Unwrap() error { return e.err }

// startError marks yt-dlp never having started, as opposed to a run that
// started and then went wrong. The distinction has to be carried rather than
// read out of the message: "no such file or directory" is what a missing
// binary and an unusable folder both say.
type startError struct {
	err error
}

func (e *startError) Error() string { return "start yt-dlp: " + e.err.Error() }
func (e *startError) Unwrap() error { return e.err }

// classifyMetadataError turns an opaque yt-dlp failure into a category the
// user can act on. The raw output is kept for the details section.
func classifyMetadataError(err error) Failure {
	if err == nil {
		return Failure{}
	}
	if errors.Is(err, context.Canceled) {
		return Failure{Category: FailureCancelled, NextStep: "The metadata lookup was cancelled."}
	}

	detail := err.Error()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		detail = strings.TrimSpace(string(exitErr.Stderr))
	}
	haystack := strings.ToLower(detail)

	switch {
	case cookieProblem(haystack):
		return cookieFailure(detail)
	case containsAny(haystack, "403 forbidden", "http error 403", "sign in to confirm"):
		return accessFailure(detail)
	case siteWantsCookies(haystack):
		return siteCookiesFailure(detail)
	case errors.Is(err, ytdlp.ErrNoFormats):
		return Failure{
			Category: FailureNoFormats,
			NextStep: "Nothing downloadable was offered for this link. Try the original page URL.",
			Detail:   detail,
		}
	case strings.Contains(haystack, "invalid url"), strings.Contains(haystack, "unsupported url"):
		return Failure{
			Category: FailureInvalidURL,
			NextStep: "Check the link and paste the full address, including https://",
			Detail:   detail,
		}
	case containsAny(haystack, "video unavailable", "private video", "members-only", "has been removed", "sign in to confirm", "drm"):
		return Failure{
			Category: FailureUnavailable,
			NextStep: "This item cannot be fetched without an account, or it no longer exists.",
			Detail:   detail,
		}
	case containsAny(haystack, "unable to download webpage", "http error", "connection", "network", "timed out", "temporary failure", "name resolution", "ssl"):
		return Failure{
			Category: FailureNetwork,
			NextStep: "Check your connection and try the link again.",
			Detail:   detail,
		}
	default:
		return Failure{
			Category: FailureTool,
			NextStep: "yt-dlp could not read this link. Updating it often helps: brew upgrade yt-dlp",
			Detail:   detail,
		}
	}
}

// classifyDownloadError maps a failed run onto a category the user can act on.
func classifyDownloadError(err error, logs []string) Failure {
	if err == nil {
		return Failure{}
	}

	detail := strings.TrimSpace(strings.Join(logs, "\n"))
	if detail == "" {
		detail = err.Error()
	}

	var outputErr *outputDirError
	if errors.As(err, &outputErr) {
		return Failure{
			Category: FailureOutputDirectory,
			NextStep: "caxxxd could not use that folder. Pick another one from the review step.",
			Detail:   err.Error(),
		}
	}

	var launchErr *startError
	if errors.As(err, &launchErr) {
		return Failure{
			Category: FailureTool,
			NextStep: "caxxxd could not start yt-dlp. Check that it is still installed and on your PATH.",
			Detail:   err.Error(),
		}
	}
	if errors.Is(err, context.Canceled) {
		return Failure{Category: FailureCancelled, NextStep: "Nothing was kept.", Detail: detail}
	}

	haystack := strings.ToLower(detail)
	switch {
	case cookieProblem(haystack):
		return cookieFailure(detail)
	case containsAny(haystack, "403 forbidden", "http error 403", "sign in to confirm"):
		return accessFailure(detail)
	case siteWantsCookies(haystack):
		return siteCookiesFailure(detail)
	case containsAny(haystack, "video unavailable", "private video", "members-only", "has been removed", "sign in to confirm", "drm"):
		return Failure{
			Category: FailureUnavailable,
			NextStep: "This item cannot be downloaded without an account, or it no longer exists.",
			Detail:   detail,
		}
	case containsAny(haystack, "requested format is not available", "no video formats"):
		return Failure{
			Category: FailureNoFormats,
			NextStep: "That exact combination is not offered. Try another quality or container.",
			Detail:   detail,
		}
	case containsAny(haystack, "unable to download", "http error", "connection", "network", "timed out", "temporary failure", "name resolution", "ssl"):
		return Failure{
			Category: FailureNetwork,
			NextStep: "Check your connection and try again.",
			Detail:   detail,
		}
	case containsAny(haystack, "permission denied", "read-only file system", "no such file or directory"):
		return Failure{
			Category: FailureOutputDirectory,
			NextStep: "caxxxd could not write to that folder. Pick another one from the review step.",
			Detail:   detail,
		}
	default:
		return Failure{
			Category: FailureTool,
			NextStep: "yt-dlp stopped with an error. The details say why; updating often helps: brew upgrade yt-dlp",
			Detail:   detail,
		}
	}
}

func cookieFailure(detail string) Failure {
	return Failure{Category: FailureCookies,
		NextStep: "macOS may be blocking this terminal. Allow it in System Settings > Privacy & Security > Full Disk Access, then quit and reopen it. Or choose another browser with caxxxd --cookies.",
		Detail:   detail}
}

// cookieProblem reports whether yt-dlp could not read the browser's cookie
// store. A store macOS hides from the terminal is reported as missing, not as
// a permission error. Sites also mention cookies when they want an account, so
// the word alone proves nothing.
func cookieProblem(detail string) bool {
	for _, line := range strings.Split(detail, "\n") {
		switch {
		case strings.Contains(line, "could not find") && strings.Contains(line, "cookies database"),
			strings.Contains(line, "no such table: cookies"),
			containsAny(line, "operation not permitted", "permission denied") &&
				containsAny(line, "/cookies'", "/cookies.sqlite'", "/cookies.binarycookies'"):
			return true
		}
	}
	return false
}

// siteWantsCookies reports whether the site itself asked for a browser session.
// Only error lines count: yt-dlp gives the same hint in harmless warnings.
func siteWantsCookies(detail string) bool {
	for _, line := range strings.Split(detail, "\n") {
		if strings.Contains(line, "error:") && containsAny(line, "--cookies", "cookies (not necessarily logged in) are needed") {
			return true
		}
	}
	return false
}

func siteCookiesFailure(detail string) Failure {
	return Failure{Category: FailureUnavailable,
		NextStep: "The site wants a browser session. Open this item in your browser and sign in if asked, then choose that browser with caxxxd --cookies.",
		Detail:   detail}
}

func accessFailure(detail string) Failure {
	category := FailureNetwork
	if strings.Contains(strings.ToLower(detail), "sign in to confirm") {
		category = FailureUnavailable
	}
	return Failure{Category: category,
		NextStep: "The site refused access. Update yt-dlp (brew upgrade yt-dlp), or choose your signed-in browser with caxxxd --cookies and try again.",
		Detail:   detail}
}

func classifyProcessingError(err error) Failure {
	detail := "ffmpeg could not finalize the clipped file"
	if err != nil {
		detail = strings.TrimSpace(err.Error())
	}
	return Failure{
		Category: FailureProcessing,
		NextStep: "The section was downloaded, but ffmpeg could not finalize it. Try the same section again.",
		Detail:   detail,
	}
}

func classifyTranscriptError(err error) Failure {
	detail := "caxxxd could not create the transcript"
	if err != nil {
		detail = strings.TrimSpace(err.Error())
	}
	return Failure{
		Category: FailureSubtitles,
		NextStep: "The subtitle track was downloaded, but caxxxd could not turn it into plain text. Try the same track again.",
		Detail:   detail,
	}
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}
