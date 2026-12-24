// Package browser discovers media through isolated or opted-in Chromium sessions.
package browser

import (
	"context"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/ballisarium/caxxxd/internal/process"
)

// Candidate contains display metadata only, never the captured address.
type Candidate struct {
	Kind          string
	Host          string
	ID            int // Stable selection across sorting and later network responses.
	Size          int64
	Approximate   bool
	Duration      float64
	Width, Height int
	Codecs        string
	Bitrate       int64
	Source        string // Page host only, never its private URL.
}

// Selection stays private to the download pipeline for the session lifetime.
// ConfigFile already names the address to yt-dlp, through a private file of its
// own. URL is for caxxxd alone and does not belong in an argument, which every
// account on the Mac can read.
type Selection struct {
	URL        string
	ConfigFile string
}

type Capture interface {
	Candidates() []Candidate
	Prepare(context.Context, int) (Selection, error)
	Err() error
	Close() error
}

type Launcher struct {
	Binary    string
	Headless  bool // For opt-in local integration tests; normal use is visible.
	TempDir   string
	DebugPort int // Explicit loopback port; zero discovers Chrome's opted-in endpoint.
}

type attached struct {
	target, session string
	err             error
}

// target is what one debugging session watches.
type target struct {
	kind   string // As Chrome calls it: page, iframe, worker, service_worker.
	parent string // The session it was found from: the page of a frame or worker.
}

type Session struct {
	mu           sync.Mutex
	items        []resource
	nextID       int
	requests     map[string]request
	cmd          *exec.Cmd
	conn         *connection
	directory    string
	done         chan struct{}
	ready        chan attached
	once         sync.Once
	closed       bool
	closeErr     error
	rootSession  string
	borrowed     bool
	targets      map[string]bool
	sessions     map[string]target
	manifests    map[string]manifestEstimate
	failure      error
	metadataOnce sync.Once
	sources      map[string]int
}

// browserStart is how long a browser may take until its first answer.
const browserStart = 30 * time.Second

var errTabClosed = errors.New("The capture tab was closed. Open the page again.")

func ValidURL(raw string) bool {
	u, err := url.ParseRequestURI(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// Start opens one visible window with a disposable profile. The user's usual
// browser and profile are never attached, read, or terminated.
func (l Launcher) Start(ctx context.Context, pageURL string) (capture Capture, startErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ValidURL(pageURL) {
		return nil, errors.New("enter an http:// or https:// page URL without embedded credentials")
	}
	binary := l.Binary
	if binary == "" {
		_, binary = findBrowser()
	}
	if binary == "" {
		return nil, errors.New("install Google Chrome, Chromium, Microsoft Edge, or Helium to use browser capture")
	}
	s, err := l.newSession(false)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			startErr = errors.Join(startErr, s.Close())
		}
	}()
	readChild, writeParent, err := os.Pipe()
	if err != nil {
		return nil, errors.New("could not create browser pipe")
	}
	defer readChild.Close()
	readParent, writeChild, err := os.Pipe()
	if err != nil {
		_ = writeParent.Close()
		return nil, errors.New("could not create browser pipe")
	}
	defer writeChild.Close()
	args := []string{"--remote-debugging-pipe", "--user-data-dir=" + s.directory,
		"--no-first-run", "--no-default-browser-check", "--no-startup-window"}
	if l.Headless {
		args = append(args, "--headless=new")
	}
	cmd := exec.Command(binary, args...)
	cmd.ExtraFiles = []*os.File{readChild, writeChild}
	process.ConfigureGroup(cmd)
	if err := s.launch(cmd, readParent, writeParent); err != nil {
		_ = readParent.Close()
		_ = writeParent.Close()
		return nil, err
	}
	if err := s.openPage(ctx, pageURL); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

// launch starts the browser, unless the session has been closed in the meantime.
func (s *Session) launch(cmd *exec.Cmd, in *os.File, out *os.File) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errClosed
	}
	if err := cmd.Start(); err != nil {
		return errors.New("could not start the capture browser")
	}
	// The connection's reader calls event, which waits for this lock.
	conn := newConnection(in, out, s.event)
	s.cmd, s.conn = cmd, conn
	go func() {
		_ = cmd.Wait()
		close(s.done)
		conn.close()
	}()
	return nil
}

func (s *Session) openPage(ctx context.Context, pageURL string) error {
	if !s.borrowed {
		starting, cancel := context.WithTimeout(ctx, browserStart)
		err := s.conn.call(starting, "", "Target.setAutoAttach", autoAttachParams(), nil)
		cancel()
		if errors.Is(err, errNoAnswer) {
			return errors.New("The browser did not start in time. Try again.")
		}
		if err != nil {
			return err
		}
	}
	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := s.conn.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return err
	}
	if s.borrowed {
		s.mu.Lock()
		s.targets = map[string]bool{target.TargetID: true}
		s.mu.Unlock()
		// Pause new pages before their first network request. Unrelated targets
		// are immediately resumed and detached without enabling Network.
		if err := s.conn.call(ctx, "", "Target.setAutoAttach", autoAttachParams(), nil); err != nil {
			return err
		}
	}
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		select {
		case <-startup.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errNoAnswer
		case <-s.conn.done:
			return errClosed
		case ready := <-s.ready:
			if ready.target != target.TargetID {
				continue
			}
			if ready.err != nil {
				return ready.err
			}
			var navigation struct {
				ErrorText string `json:"errorText"`
			}
			// A slow site answers late. Its tab goes on loading, and the
			// capture is already watching it.
			err := s.conn.call(ctx, ready.session, "Page.navigate", map[string]any{"url": pageURL}, &navigation)
			if err != nil && !errors.Is(err, errNoAnswer) {
				return err
			}
			if navigation.ErrorText != "" {
				return errors.New("the browser could not open this page; check the address and connection")
			}
			s.rootSession = ready.session
			s.startMetadataWatch()
			return nil
		}
	}
}

// Name is what the browser is called that Start would open, or nothing without one.
func Name() string {
	name, _ := findBrowser()
	return name
}

// findBrowser returns the name of a browser that can be watched, and its program.
func findBrowser() (name, path string) {
	userHome, _ := os.UserHomeDir()
	for _, base := range []string{"/Applications", filepath.Join(userHome, "Applications")} {
		for _, name := range []string{"Google Chrome", "Chromium", "Microsoft Edge", "Helium"} {
			path := filepath.Join(base, name+".app", "Contents", "MacOS", name)
			if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return name, path
			}
		}
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "microsoft-edge"} {
		if path, err := exec.LookPath(name); err == nil {
			return name, path
		}
	}
	return "", ""
}

func (s *Session) Err() error {
	s.mu.Lock()
	failure := s.failure
	s.mu.Unlock()
	if failure != nil {
		return failure
	}
	select {
	case <-s.conn.done:
		return errClosed
	default:
		return nil
	}
}

func (s *Session) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn, cmd := s.conn, s.cmd
		s.mu.Unlock()
		if conn != nil {
			conn.close()
		}
		if cmd != nil {
			select {
			case <-s.done:
				// Do not signal a process ID after the browser has been reaped.
			default:
				_ = process.TerminateGroup(cmd)
				select {
				case <-s.done:
				case <-time.After(time.Second):
					_ = process.KillGroup(cmd)
					<-s.done
				}
			}
		}
		if err := os.RemoveAll(s.directory); err != nil {
			s.closeErr = errors.New("could not remove the temporary browser profile")
		}
		forget(s)
	})
	return s.closeErr
}
