// Package app is caxxxd's workflow: one linear conversation that walks the
// user from a URL to a finished file. It owns no process and no file handling
// of its own; those live in the deps, ytdlp, and config packages, and every
// pixel of it is drawn by the ui package.
package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/browser"
	"github.com/ballisarium/caxxxd/internal/config"
	"github.com/ballisarium/caxxxd/internal/deps"
	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// ErrDependenciesMissing ends the run when yt-dlp or ffmpeg is not installed.
// The reason has already been shown by the time it is returned.
var ErrDependenciesMissing = errors.New("required tools are missing")

// errQuit unwinds the step machine when the user asks to leave. It never
// reaches the caller of Run.
var errQuit = errors.New("quit")

// maxDetailLines is how much raw diagnostic output an error keeps.
const maxDetailLines = 20

// Downloader is the part of ytdlp.Downloader the flow depends on. Keeping it
// an interface is what lets tests drive the whole download lifecycle from a
// fake event stream instead of a real process.
type Downloader interface {
	Start(ctx context.Context, args []string) (<-chan ytdlp.RunEvent, error)
}

// Trimmer is the local post-processing step used to normalize a downloaded
// time range without re-encoding its streams.
type Trimmer interface {
	Trim(ctx context.Context, path string, section domain.TimeRange) error
}

// TranscriptConverter turns yt-dlp's temporary subtitle file into the final output,
// which is plain text or, with ConvertSRT, text with its times.
type TranscriptConverter interface {
	Convert(ctx context.Context, source, destination string, automatic bool, section *domain.TimeRange) error
	ConvertSRT(ctx context.Context, source, destination string, automatic bool, section *domain.TimeRange) error
}

// Options carries the flow's dependencies. Anything left zero-valued is filled
// in with the real implementation, so tests inject only what they care about.
type Options struct {
	OpenBrowser func(context.Context, string) (browser.Capture, error)
	// CaptureBrowser is the name of the browser OpenBrowser starts.
	CaptureBrowser func() string
	// CookieBrowsers are the browsers on this Mac whose session can be used.
	CookieBrowsers   func() []ytdlp.CookieBrowser
	ConnectBrowser   func(context.Context, string, int) (browser.Capture, error)
	ConfigureCookies bool
	InitialURL       string
	Section          *domain.TimeRange
	Version          string
	Checker          deps.Checker
	Client           ytdlp.Client
	Downloader       Downloader
	Trimmer          Trimmer
	Remuxer          Remuxer
	// Reconnect are the pauses before each attempt to go on with a recording.
	Reconnect           []time.Duration
	TranscriptConverter TranscriptConverter
	ConfigStore         config.Store
	RevealFile          func(string) error
	OpenFile            func(string) error
	FreeSpace           func(folder string) (int64, error)
	Home                string
	Console             *ui.Console
	Prompter            Prompter
}

// manualSelection is an exact pick from the stream table. A muxed stream needs
// nothing else; a video-only stream is always paired with an audio one.
type manualSelection struct {
	videoID string
	audioID string
	muxedID string
}

func (m manualSelection) chosen() bool {
	return m.videoID != "" || m.muxedID != "" || m.audioID != ""
}

func (m manualSelection) label() string {
	if m.videoID != "" {
		return m.videoID + " + " + m.audioID
	}
	return m.muxedID + m.audioID
}

// App is one caxxxd session: the current selection and the services it needs.
type App struct {
	options Options
	console *ui.Console
	prompt  Prompter

	dependencies deps.Status
	// toolCheck brings what running the tools once has shown. The opening menu
	// does not wait for it, and the first lookup does.
	toolCheck   <-chan deps.Status
	preferences config.Config
	outputDir   string

	url  string
	info ytdlp.MediaInfo
	// batch are the links that were given together with this one and get the same
	// settings, and unread says that nobody has looked yet at what this one is.
	batch  []string
	unread bool

	sectionFixed bool
	// historyAt is the row the history was left on, until the opening menu is back.
	historyAt int
	// fromCommand is a link that came with the command and has not been opened yet.
	fromCommand bool
	rangeDraft  domain.TimeRange

	mode           domain.MediaMode
	maxHeight      int
	container      domain.VideoContainer
	audioFormat    domain.AudioFormat
	manual         manualSelection
	subtitles      []ytdlp.SubtitleTrack
	subtitleFormat domain.SubtitleFormat
	// items are the places in the list to download, or nothing for all of them.
	items []int
	cover domain.CoverUse
	// repeated means the choices came from the last download as a whole.
	repeated bool

	logs          []string
	failure       Failure
	completedPath string
	// others are the files that were saved with it, such as further languages.
	others []string
	// refused is what was typed into a field and could not be used.
	refused refusal
	// borrowedFolder says that the folder is that of an old download.
	borrowedFolder bool
	// asked is the question of the last field.
	asked string
	// failedURL is a link that did not open. It is not offered as an answer, but can be
	// asked for again.
	failedURL string
	// begun are the files yt-dlp has announced and not finished. kept says that some of
	// what it downloaded can be used the next time, and untagged is a file that is
	// complete but for its tags and cover.
	begun    []begunFile
	kept     bool
	untagged string
	// lost means that the last recording ended because the stream could not be reached.
	lost bool
	// covers are the pictures the last run saved as files.
	covers []string
	// litter is what came in place of a picture and is of no use to anyone.
	litter []string
	// reserved is the lock on the files that are being saved.
	reserved *os.File
	// compared are the videos of a list that are there already, by their place in it.
	compared map[int]string
	// inner are the files the lists in a list have already.
	inner []ytdlp.InnerFile
	// pretenders are the files that have to be out of the way of the next run.
	pretenders ytdlp.Pretenders
	// notes are what went wrong without spoiling the result, and replace is a file
	// that is there already and may go.
	notes         []string
	replace       string
	playlist      playlistRun
	initialURL    string
	capture       browser.Capture
	captureConfig string
	captureID     int
	captureCursor string
	queue         []queuedDownload
	queueRunning  bool
	results       []queueResult

	current stage
	pending []message
}

// message is something worth saying that was discovered while a screen was
// already on its way out. Screens are cleared between steps, so anything found
// at the end of one has to be carried to the top of the next.
type message struct {
	title string
	body  []string
	quiet bool
}

// carry queues a panel for the next screen.
func (a *App) carry(title string, body ...string) {
	a.pending = append(a.pending, message{title: title, body: body})
}

// carryHint queues a single quiet line for the next screen.
func (a *App) carryHint(text string) {
	a.pending = append(a.pending, message{title: text, quiet: true})
}

// deliver prints what the last screen left to say, at the top of this one.
func (a *App) deliver() {
	for _, pending := range a.pending {
		if pending.quiet {
			a.console.Hint(pending.title)
			a.console.Blank()
			continue
		}
		a.console.Notice(pending.title, pending.body...)
	}
	a.pending = nil
}

// New builds a session.
func New(options Options) *App {
	options = withDefaults(options)
	preferences := config.Default()

	return &App{
		options:      options,
		console:      options.Console,
		prompt:       options.Prompter,
		preferences:  preferences,
		outputDir:    preferences.OutputDir,
		container:    preferences.VideoContainer,
		audioFormat:  preferences.AudioFormat,
		initialURL:   strings.TrimSpace(options.InitialURL),
		sectionFixed: options.Section != nil,
	}
}

func withDefaults(options Options) Options {
	if options.CaptureBrowser == nil {
		options.CaptureBrowser = browser.Name
	}
	if options.CookieBrowsers == nil {
		options.CookieBrowsers = ytdlp.CookieBrowsers
	}
	if options.OpenBrowser == nil {
		options.OpenBrowser = browser.Launcher{}.Start
	}
	if options.ConnectBrowser == nil {
		options.ConnectBrowser = func(ctx context.Context, page string, port int) (browser.Capture, error) {
			return (browser.Launcher{DebugPort: port}).Connect(ctx, page)
		}
	}
	if options.Checker.LookPath == nil || options.Checker.Version == nil {
		options.Checker = deps.NewChecker()
	}
	if options.Client.Runner == nil {
		options.Client = ytdlp.NewClient(binaryOr(options.Client.Binary))
	}
	if options.Downloader == nil {
		options.Downloader = ytdlp.Downloader{Binary: "yt-dlp"}
	}
	if options.Trimmer == nil {
		options.Trimmer = ytdlp.Trimmer{Binary: "ffmpeg"}
	}
	if options.Remuxer == nil {
		options.Remuxer = ytdlp.Trimmer{Binary: "ffmpeg"}
	}
	if options.Reconnect == nil {
		options.Reconnect = reconnectWaits
	}
	if options.TranscriptConverter == nil {
		options.TranscriptConverter = ytdlp.TranscriptConverter{}
	}
	if options.ConfigStore.Path == "" {
		options.ConfigStore = config.NewStore(defaultConfigPath())
	}
	if options.RevealFile == nil {
		options.RevealFile = revealInFileBrowser
	}
	if options.OpenFile == nil {
		options.OpenFile = func(path string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return exec.CommandContext(ctx, "open", path).Run()
		}
	}
	if options.FreeSpace == nil {
		options.FreeSpace = freeSpace
	}
	if options.Home == "" {
		if home, err := os.UserHomeDir(); err == nil {
			options.Home = home
		}
	}
	if options.Console == nil {
		options.Console = ui.NewConsole(os.Stdout)
	}
	if options.Prompter == nil {
		options.Prompter = NewTerminalPrompter(options.Console)
	}
	return options
}

func binaryOr(binary string) string {
	if binary == "" {
		return "yt-dlp"
	}
	return binary
}

func defaultConfigPath() string {
	directory, err := os.UserConfigDir()
	if err != nil {
		directory = os.TempDir()
	}
	return filepath.Join(directory, "caxxxd", "config.json")
}

// revealInFileBrowser shows the finished file in Finder. Like every other
// subprocess caxxxd starts, it runs under a context so it cannot hang.
func revealInFileBrowser(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "open", "-R", path).Run()
}

// Run draws the session and walks the steps until the user leaves.
func (a *App) Run(ctx context.Context) (runErr error) {
	defer func() {
		runErr = errors.Join(runErr, a.closeCapture(), a.closeQueuedCaptures())
	}()
	a.console.SetSteps(stepTitles...)

	a.loadPreferences()
	if a.options.ConfigureCookies {
		a.screen(stageCookies)
		if _, err := a.configureCookies(); err != nil {
			if errors.Is(err, ErrInterrupted) {
				return a.leave()
			}
			return err
		}
	}

	if err := a.findTools(ctx); err != nil {
		if errors.Is(err, errQuit) {
			return a.leave()
		}
		return err
	}

	stage := stageSource
	if a.initialURL != "" {
		stage = stageLink
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		next, err := a.step(ctx, stage)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, errQuit), errors.Is(err, ErrInterrupted):
			if a.keepsQueue() {
				next = stageQueue
				break
			}
			return a.leave()
		case err != nil:
			return err
		}
		stage = next
	}
}

// keepsQueue asks before a queue that has not been downloaded is thrown away.
func (a *App) keepsQueue() bool {
	if len(a.queue) == 0 {
		return false
	}
	a.queueRunning = false
	a.screen(stageQueue)
	picked, err := a.prompt.Choose(counted(len(a.queue), "download")+" still in the queue", []Choice{
		{Label: "Back to the queue", Detail: "download them or take them out"},
		{Label: "Quit and lose them", Detail: "the queue is not saved"},
	}, 0)
	return err == nil && picked == 0 || errors.Is(err, ErrBack)
}

// leave ends the session the same way however it was asked for.
func (a *App) leave() error {
	a.console.Blank()
	a.console.Hint("Bye.")
	return nil
}

// interrupted runs work that has no keyboard of its own — a metadata lookup, a
// dependency probe — under a context Ctrl+C cancels, and reports whether that
// is what ended it.
//
// Without this the default signal handling kills the process where it stands,
// which during a spinner means leaving the cursor hidden and skipping every
// bit of cleanup on the way out.
//
// Esc on the spinner, if there is one, ends the work as well.
func interrupted(ctx context.Context, spinner *ui.Spinner, work func(context.Context)) bool {
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	if spinner != nil {
		spinner.OnEscape(stop)
	}

	work(runCtx)
	return runCtx.Err() != nil && ctx.Err() == nil
}

// loadPreferences applies the stored settings. A broken config file is worth a
// note, never a stopped download.
func (a *App) loadPreferences() {
	loaded, err := a.options.ConfigStore.Load()
	if err != nil {
		if !errors.Is(err, config.ErrDamaged) || !a.renew("The file with your settings", a.options.ConfigStore.Path) {
			a.carry("Preferences could not be read", "Falling back to the built-in defaults.")
		}
		return
	}

	a.preferences = loaded
	if _, err := ytdlp.CookieArgs(loaded.CookieBrowser); err != nil {
		a.preferences.CookieBrowser = ""
		a.carry("Browser cookies disabled", "The saved browser is unsupported. Choose one under Browser cookies.")
	}
	a.options.Client.CookieBrowser = a.preferences.CookieBrowser
	a.outputDir = loaded.OutputDir
	a.restoreChoices()
}

// restoreChoices goes back to what was chosen last, from whatever this item or
// a queued one needed.
func (a *App) restoreChoices() {
	a.container = a.preferences.VideoContainer
	a.audioFormat = a.preferences.AudioFormat
	a.maxHeight = a.preferences.MaxHeight
	a.cover = a.preferences.Cover
	a.subtitleFormat = a.preferences.Subtitles
}

// findTools looks for yt-dlp and ffmpeg and refuses to go on without them.
// Running them takes most of a second, so that goes on behind the opening menu.
func (a *App) findTools(ctx context.Context) error {
	a.dependencies = a.options.Checker.Locate()
	if !a.dependencies.Ready() {
		return a.askForTools(ctx)
	}

	checked := make(chan deps.Status, 1)
	go func() { checked <- a.options.Checker.Check(ctx) }()
	a.toolCheck = checked
	return nil
}

// toolsRun waits until it is known whether the tools run.
func (a *App) toolsRun(ctx context.Context) bool {
	if a.toolCheck != nil {
		select {
		case a.dependencies = <-a.toolCheck:
			a.toolCheck = nil
		case <-ctx.Done():
		}
	}
	return a.dependencies.Ready()
}

// askForTools says what is missing and looks again once it is installed.
func (a *App) askForTools(ctx context.Context) error {
	for !a.dependencies.Ready() {
		a.console.Screen()
		a.console.Logo(a.banner())

		fields := []ui.Field{
			{Label: "yt-dlp", Value: dependencyState(a.dependencies.YTDLP), Whole: true},
			{Label: "ffmpeg", Value: dependencyState(a.dependencies.FFmpeg), Whole: true},
			{Label: "ffprobe", Value: dependencyState(a.dependencies.FFprobe), Whole: true},
		}
		if missing := a.dependencies.Missing(); len(missing) > 0 {
			fields = append(fields, ui.Field{Label: "Install with", Value: "brew install " + strings.Join(missing, " "), Whole: true})
		}
		if broken := a.dependencies.Broken(); len(broken) > 0 {
			fields = append(fields, ui.Field{Label: "Repair with", Value: "brew reinstall " + strings.Join(broken, " "), Whole: true})
		}
		a.console.AlertFields("caxxxd cannot run without them", fields)

		choice, err := a.prompt.Choose("What now?", []Choice{
			{Label: "Check again", Detail: "look for the tools once more"},
			{Label: "Quit", Detail: "leave caxxxd"},
		}, 0)
		if errors.Is(err, ErrBack) || errors.Is(err, ErrInterrupted) {
			return errQuit
		}
		if err != nil || choice == 1 {
			return ErrDependenciesMissing
		}

		spinner := a.console.Spinner("Looking for yt-dlp and ffmpeg")
		stopped := interrupted(ctx, spinner, func(runCtx context.Context) {
			a.dependencies = a.options.Checker.Check(runCtx)
		})
		spinner.Stop()
		if stopped {
			return errQuit
		}
	}
	return nil
}

func dependencyState(dependency deps.Dependency) string {
	switch {
	case dependency.Found && dependency.Version != "":
		return dependency.Version
	case dependency.Found:
		return "found"
	case dependency.Path != "":
		// It is on the PATH but would not answer. Saying "not found" would
		// send someone off to install what they already have.
		return "found at " + dependency.Path + ", but it would not run"
	default:
		return "not found"
	}
}

// banner is what the opening screen says is running: this version, and the two
// tools it found.
func (a *App) banner() string {
	return a.options.Version + "  ·  " + toolMark("yt-dlp", a.dependencies.YTDLP) + "  " + toolMark("ffmpeg", a.dependencies.FFmpeg)
}

func toolMark(name string, dependency deps.Dependency) string {
	if dependency.Found {
		return name + " ✔"
	}
	return name + " ✖"
}

// request builds the download request described by the current selection.
func (a *App) request() ytdlp.DownloadRequest {
	request := ytdlp.DownloadRequest{
		ConfigFile:    a.captureConfig,
		CookieBrowser: a.preferences.CookieBrowser,
		URL:           a.url,
		ID:            a.info.ID,
		Site:          a.info.Platform,
		Title:         a.info.Title,
		Language:      ytdlp.BestLanguage(a.info.Formats),
		Live:          a.recording(),
		Mode:          a.mode,
		OutputDir:     a.outputDir,
		Section:       a.options.Section,
		Playlist:      a.info.Playlist,
		ListItem:      a.info.ListItem,
		Items:         a.items,
	}
	if a.capture != nil {
		request.CookieBrowser = ""
	}
	if a.mode == domain.MediaModeCover {
		request.Section = nil
	}

	switch a.mode {
	case domain.MediaModeVideo:
		if a.manual.videoID != "" || a.manual.muxedID != "" {
			request.VideoFormatID = a.manual.videoID
			request.AudioFormatID = a.manual.audioID
			request.MuxedFormatID = a.manual.muxedID
			request.Streams = a.manualStreams()
			return request
		}
		request.MaxHeight = a.maxHeight
		request.Container = a.container
		request.Streams = ytdlp.PresetStreams(a.info.Formats, a.container, a.maxHeight)
	case domain.MediaModeAudio:
		request.AudioFormat = a.audioFormat
		request.AudioFormatID = a.manual.audioID
		request.Cover = a.cover
		if stream, ok := ytdlp.PresetSound(a.info.Formats, a.audioFormat); ok && a.manual.audioID == "" {
			request.Streams = []ytdlp.Format{stream}
		} else {
			request.Streams = a.manualStreams()
		}
	case domain.MediaModeSubtitles:
		request.Subtitles, request.SubtitleFormat = a.subtitles, a.subtitleFormat
	}

	return request
}

// rememberChoices notes what the next run should start from. It touches only what was
// decided here.
func (a *App) rememberChoices(preferences *config.Config) {
	if a.outputDir != a.preferences.OutputDir && !a.borrowedFolder {
		preferences.OutputDir = a.outputDir
	}
	preferences.LastMode = a.mode
	if a.manual.chosen() {
		preferences.LastMode = ""
	}
	switch a.mode {
	case domain.MediaModeVideo:
		// What the item left no choice in says nothing about what is liked.
		if !a.manual.chosen() && !a.combinedOnly() {
			preferences.VideoContainer, preferences.MaxHeight = a.container, a.maxHeight
		}
	case domain.MediaModeAudio:
		if a.audioFormat != "" && a.manual.audioID == "" {
			preferences.AudioFormat = a.audioFormat
		}
		preferences.Cover = a.cover
	case domain.MediaModeSubtitles:
		preferences.Subtitles = a.subtitleFormat
	}
}

// clearManualSelection forgets an exact pick so a preset choice is never mixed
// with leftover stream ids.
func (a *App) clearManualSelection() {
	a.manual = manualSelection{}
}

// returnFolder goes back to the usual folder after a repeat of an old download.
func (a *App) returnFolder() {
	if a.borrowedFolder {
		a.outputDir, a.borrowedFolder = a.preferences.OutputDir, false
	}
}

// resetForNextDownload clears everything about the finished item but keeps the
// preferences the user just confirmed.
func (a *App) resetForNextDownload() {
	if err := a.closeCapture(); err != nil {
		a.carry("Browser cleanup failed", err.Error())
	}
	a.info = ytdlp.MediaInfo{}
	a.url = ""
	a.batch, a.unread = nil, false
	a.initialURL = ""
	if !a.sectionFixed {
		a.options.Section = nil
	}
	a.mode = ""
	a.repeated = false
	a.returnFolder()
	a.restoreChoices()
	a.subtitles, a.items = nil, nil
	a.logs = nil
	a.failure = Failure{}
	a.completedPath = ""
	a.others, a.covers, a.notes = nil, nil, nil
	a.refused = refusal{}
	a.replace = ""
	a.playlist = playlistRun{}
	a.queueRunning = false
	a.leaveResults()
	a.clearManualSelection()
}

// appendLog keeps only as much diagnostic output as an error can show: the end
// of it, and the errors from before. One item of a playlist can fail long before
// the last one is through.
func (a *App) appendLog(line string) {
	a.logs = append(a.logs, line)
	if len(a.logs) > maxDetailLines {
		oldest := max(0, slices.IndexFunc(a.logs, func(line string) bool { return !reportsError(line) }))
		a.logs = slices.Delete(a.logs, oldest, oldest+1)
	}
}

func reportsError(line string) bool { return strings.HasPrefix(line, "ERROR:") }

// collapseHome shortens a path under the home directory back to ~ form.
func collapseHome(path string, home string) string {
	if home == "" || !strings.HasPrefix(path, home) {
		return path
	}
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+"/") {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}
