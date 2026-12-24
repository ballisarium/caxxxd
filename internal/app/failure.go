package app

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// FailureCategory is the user-facing classification of a failure. Every
// category maps to a concrete next step.
type FailureCategory string

const (
	FailureNone            FailureCategory = ""
	FailureInvalidURL      FailureCategory = "Invalid link"
	FailureUnsupported     FailureCategory = "Page not supported"
	FailureUnavailable     FailureCategory = "Media is unavailable"
	FailureRestricted      FailureCategory = "Not available in your country"
	FailureProtected       FailureCategory = "Protected by DRM"
	FailurePrivate         FailureCategory = "This item is private"
	FailureMembers         FailureCategory = "For members only"
	FailureSignIn          FailureCategory = "Sign-in required"
	FailureNotStarted      FailureCategory = "Not live yet"
	FailureNoFormats       FailureCategory = "No downloadable formats"
	FailureNetwork         FailureCategory = "Network or site error"
	FailureAccess          FailureCategory = "The site refused access"
	FailureTooMany         FailureCategory = "Too many requests"
	FailureRobot           FailureCategory = "The site suspects a bot"
	FailureTool            FailureCategory = "yt-dlp failed"
	FailureOldTool         FailureCategory = "yt-dlp is out of date"
	FailureNoTool          FailureCategory = "yt-dlp could not start"
	FailureChoice          FailureCategory = "This choice cannot be downloaded"
	FailureNoFile          FailureCategory = "No file was saved"
	FailureNoFFmpeg        FailureCategory = "ffmpeg is missing"
	FailureCookies         FailureCategory = "Browser cookies unavailable"
	FailureOutputDirectory FailureCategory = "Output directory error"
	FailureDiskFull        FailureCategory = "Not enough disk space"
	FailureCancelled       FailureCategory = "Download cancelled"
	FailureProcessing      FailureCategory = "Processing failed"
	FailureClipping        FailureCategory = "Clipping failed"
	FailureSubtitles       FailureCategory = "No subtitles were saved"
	FailureSilent          FailureCategory = "There are no words"
	FailureNoCover         FailureCategory = "No cover was saved"
	FailureStream          FailureCategory = "The browser stream is gone"
	FailureElsewhere       FailureCategory = "Another window is saving this"
	FailurePartial         FailureCategory = "Some items were not saved"
	FailureNoItems         FailureCategory = "Nothing was saved"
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

// explained is an error of caxxxd's own part of the work, which knows what to say.
type explained struct {
	failure Failure
}

func (e *explained) Error() string { return string(e.failure.Category) + ": " + e.failure.Detail }

func explain(failure Failure) error { return &explained{failure: failure} }

func (e *sectionError) failure() Failure {
	return Failure{Category: FailureChoice, NextStep: upperFirst(e.Error()) + "."}
}

// onThisMac reports whether the site has nothing to do with it.
func (f Failure) onThisMac() bool {
	switch f.Category {
	case FailureDiskFull, FailureOutputDirectory, FailureNoFFmpeg, FailureOldTool, FailureNoTool, FailureCookies:
		return true
	default:
		return false
	}
}

// stopsQueue reports whether the next download would fail for the same reason.
func (f Failure) stopsQueue() bool {
	return f.onThisMac() || f.Category == FailureTooMany || f.Category == FailureRobot
}

// reason is a cause of failure, told by the words yt-dlp has for it.
type reason struct {
	signs    []string
	category FailureCategory
	nextStep string
}

const diskFullStep = "Free some space or choose another folder, then try again. What had arrived is kept."

// reasons are in order: the first that fits is the one shown. What is wrong on
// this Mac comes first, then what the site says about the item. What the network
// does comes last, because other failures mention it as well.
var reasons = []reason{
	{[]string{"no space left on device", "disk quota exceeded"},
		FailureDiskFull, diskFullStep},
	{[]string{"permission denied", "operation not permitted", "read-only file system", "unable to create directory", "file name too long", "input/output error"},
		FailureOutputDirectory, "caxxxd could not write to that folder. Pick another one from the review step."},
	{[]string{"ffmpeg not found", "ffmpeg is not installed", "ffprobe not found", "ffprobe and ffmpeg not found"},
		FailureNoFFmpeg, "Install it with brew install ffmpeg, then try again."},
	{[]string{"no such option", "invalid postprocessor"},
		FailureOldTool, "This version does not know an option caxxxd needs. Update it: brew upgrade yt-dlp"},
	{[]string{"postprocessing:", "conversion failed", "merging formats", "unable to obtain file audio codec", "error opening input", "error opening output"},
		FailureProcessing, "The download arrived, but ffmpeg could not finish the file. The details say why. Try again, or choose another format."},

	{[]string{"not a bot", "captcha", "anti-bot"},
		FailureRobot, "Wait a while, or choose your signed-in browser under Browser cookies."},
	{[]string{"confirm your age", "age-restricted", "age restricted"},
		FailureSignIn, "The item has an age limit. Choose a browser where you are signed in under Browser cookies."},
	{[]string{"in your country", "geo restriction", "geo-restricted", "from your location", "in your region"},
		FailureRestricted, "The site does not offer this item where you are."},
	{[]string{"drm protect", "drm-protect", "protected by drm", "is drm"},
		FailureProtected, "This item is copy-protected and cannot be downloaded."},
	{[]string{"will begin in", "premieres in", "not currently live", "has not started", "is upcoming", "is offline"},
		FailureNotStarted, "Try again once it has started."},
	{[]string{"private video", "video is private", "is private"},
		FailurePrivate, "Only people its owner invited can open it. If you are one, choose your signed-in browser under Browser cookies."},
	{[]string{"members-only", "join this channel", "for members", "subscribers only", "premium"},
		FailureMembers, "If you are a member, choose your signed-in browser under Browser cookies."},
	{[]string{"--cookies", "registered users", "are needed", "login required", "log in to", "logged in", "logged-in", "sign in"},
		FailureSignIn, "Open the item in your browser and sign in if asked, then choose that browser under Browser cookies."},
	{[]string{"http error 429", "too many requests", "rate-limit", "rate limit"},
		FailureTooMany, "The site asks to slow down. Wait a few minutes and try again."},
	{[]string{"http error 401", "http error 403", "403 forbidden", "ip address is blocked", "access denied"},
		FailureAccess, "Update yt-dlp (brew upgrade yt-dlp), or choose your signed-in browser under Browser cookies and try again."},
	{[]string{"unable to download video subtitles"},
		FailureSubtitles, "The site did not send this track. Choose another one, or try again later."},
	{[]string{"fragment not found", "unable to continue"},
		FailureNetwork, "A piece of it did not arrive. Try again, or choose another quality."},
	{[]string{"http error 5"},
		FailureNetwork, "The site has a problem of its own. Try again later."},
	{[]string{"unavailable", "is not available", "no longer available", "not available anymore", "has been removed", "been deleted",
		"does not exist", "has ended", "not found", "http error 404", "http error 410"},
		FailureUnavailable, "It was removed, or the link is wrong."},
	{[]string{"unsupported url"},
		FailureUnsupported, "Paste the link of the media itself, or try Web page · beta."},
	{[]string{"no video formats", "no video could be found", "no media found", "there is no video", "no downloadable formats"},
		FailureNoFormats, "There is no video or audio behind this link. Try the address of the page it plays on."},

	{[]string{"certificate", "[ssl:"},
		FailureNetwork, "There is no secure connection to the site. Check the address."},
	{[]string{"failed to resolve", "name resolution", "network is unreachable", "no route to host", "nodename nor servname"},
		FailureNetwork, "The site could not be reached. Check your connection and the address."},
	{[]string{"timed out", "timeout"},
		FailureNetwork, "The site did not answer in time. Check your connection and try again."},
	{[]string{"connection", "http error", "unable to download", "temporary failure"},
		FailureNetwork, "Check your connection and try again."},
}

// signInHelps reports whether the site may open the item to someone it knows.
func (f Failure) signInHelps() bool {
	switch f.Category {
	case FailureRobot, FailureSignIn, FailurePrivate, FailureMembers, FailureAccess, FailureCookies:
		return true
	}
	return false
}

// passes reports whether the same link can work a little later.
func (f Failure) passes() bool {
	switch f.Category {
	case FailureNetwork, FailureTooMany, FailureRobot, FailureNotStarted, FailureTool, FailureCookies, FailureElsewhere:
		return true
	}
	return false
}

// classify finds the reason in what yt-dlp wrote.
func classify(detail string) (Failure, bool) {
	text := errorText(detail)
	if cookieProblem(text) {
		return cookieFailure(detail), true
	}
	text = quotedPath.ReplaceAllString(text, "")
	for _, reason := range reasons {
		if !containsAny(text, reason.signs...) {
			continue
		}
		failure := Failure{Category: reason.category, NextStep: reason.nextStep, Detail: detail}
		if failure.signInHelps() && keyRefused(detail) {
			failure.Category = FailureCookies
			failure.NextStep = "macOS did not give out the key of the cookies, so the site did not know you. Try again, and choose Allow when macOS asks."
		}
		return failure, true
	}
	return Failure{Detail: detail}, false
}

// quotedPath is a file name inside an error. A title can hold any word at all, so
// it must not be read as part of the reason.
var quotedPath = regexp.MustCompile(`'[^'\n]*/[^'\n]*'|"[^"\n]*/[^"\n]*"`)

// errorText keeps what yt-dlp calls an error, in lower case, or everything when it
// calls nothing that.
func errorText(detail string) string {
	var lines []string
	inError := false
	for _, line := range strings.Split(detail, "\n") {
		switch {
		case reportsError(line):
			inError = true
		case strings.HasPrefix(line, "WARNING:"), strings.HasPrefix(line, "["):
			inError = false
		}
		if inError {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		lines = []string{detail}
	}
	return strings.ToLower(strings.ReplaceAll(strings.Join(lines, "\n"), "\u2019", "'"))
}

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
	if errors.Is(err, ytdlp.ErrInvalidURL) {
		return Failure{
			Category: FailureInvalidURL,
			NextStep: "Check the link and paste the full address, including https://",
			Detail:   detail,
		}
	}
	if failure, ok := classify(detail); ok {
		return failure
	}
	return Failure{
		Category: FailureTool,
		NextStep: "yt-dlp could not read this link. Updating it often helps: brew upgrade yt-dlp",
		Detail:   detail,
	}
}

// explain finds out what went wrong with a run.
func (a *App) explain(err error) Failure {
	var known *explained
	if errors.As(err, &known) {
		return known.failure
	}
	failure := classifyDownloadError(err, a.logs)
	switch {
	case failure.Category == FailureProcessing && a.noSpaceLeft():
		// ffmpeg does not pass on why it could not write.
		failure.Category, failure.NextStep = FailureDiskFull, diskFullStep
	case errors.Is(err, errNotDelivered):
		if failure.Category == FailureTool {
			failure.Category = FailureNoFile
			failure.NextStep = "yt-dlp finished, but there is no file. Try again, or choose another format."
		}
	case a.capture != nil && failure.goneAddress():
		failure.Category = FailureStream
		failure.NextStep = "This link has expired or belongs to the page. Play or reload it in the browser, then choose the stream again."
	}
	return failure
}

// goneAddress reports whether the site turned down the address itself.
func (f Failure) goneAddress() bool {
	return containsAny(strings.ToLower(f.Detail), "http error 403", "http error 404", "http error 410")
}

// noSpaceLeft reports whether the disk has less room than the download needs.
func (a *App) noSpaceLeft() bool {
	free, err := a.options.FreeSpace(a.outputDir)
	return err == nil && free < max(minimumSpace, a.expectedSize())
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
		if errors.Is(err, syscall.ENOSPC) {
			failure, _ := classify(syscall.ENOSPC.Error())
			failure.Detail = err.Error()
			return failure
		}
		return Failure{
			Category: FailureOutputDirectory,
			NextStep: "caxxxd could not use that folder. Pick another one from the review step.",
			Detail:   err.Error(),
		}
	}

	var launchErr *startError
	if errors.As(err, &launchErr) {
		return Failure{
			Category: FailureNoTool,
			NextStep: "Check that it is still installed: brew install yt-dlp",
			Detail:   err.Error(),
		}
	}
	if errors.Is(err, context.Canceled) {
		return Failure{Category: FailureCancelled, NextStep: "Nothing was kept.", Detail: detail}
	}

	if strings.Contains(errorText(detail), "requested format is not available") {
		return Failure{
			Category: FailureNoFormats,
			NextStep: "That exact combination is not offered. Try another quality or container.",
			Detail:   detail,
		}
	}
	if failure, ok := classify(detail); ok {
		return failure
	}
	return Failure{
		Category: FailureTool,
		NextStep: "yt-dlp stopped with an error. The details say why; updating often helps: brew upgrade yt-dlp",
		Detail:   detail,
	}
}

func cookieFailure(detail string) Failure {
	return Failure{Category: FailureCookies,
		NextStep: "macOS may be blocking this terminal. Allow it in System Settings > Privacy & Security > Full Disk Access, then quit and reopen it. Or choose another browser under Browser cookies.",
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

// keyRefused reports whether yt-dlp had to go on without the key of the cookies. It only
// warns about that.
func keyRefused(detail string) bool {
	return containsAny(detail, "find-generic-password failed", "cookies: no key found")
}

func classifyClipError(err error, kept string) Failure {
	return Failure{
		Category: FailureClipping,
		NextStep: "The part has arrived, but ffmpeg could not cut it exactly. It is kept as " + kept,
		Detail:   strings.TrimSpace(err.Error()),
	}
}

func classifyTranscriptError(err error) Failure {
	return Failure{
		Category: FailureSubtitles,
		NextStep: "The subtitle track was downloaded, but caxxxd could not turn it into text. Choose another one, or try again later.",
		Detail:   strings.TrimSpace(err.Error()),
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
