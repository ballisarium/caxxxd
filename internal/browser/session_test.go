package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func eventually(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ready(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func TestAPausedServiceWorkerIsResumedBeforeItAnswers(t *testing.T) {
	var (
		mu     sync.Mutex
		sent   []string
		queued []packet
	)
	s := connected(t, func(command packet) []packet {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, command.Method)
		queued = append(queued, packet{ID: command.ID, Result: json.RawMessage(`{}`)})
		if command.Method != "Runtime.runIfWaitingForDebugger" {
			return nil
		}
		return queued
	})
	started := time.Now()
	s.event(attachedTo("worker-session", "worker", "service_worker", "tab-session"))
	select {
	case worker := <-s.ready:
		if worker.err != nil {
			t.Fatalf("the worker was not attached: %v", worker.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the worker was left paused, waiting for an answer it cannot give")
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(sent, " "); got != "Network.enable Target.setAutoAttach Runtime.runIfWaitingForDebugger" {
		t.Fatalf("commands = %s", got)
	}
	if time.Since(started) > time.Second || s.Err() != nil {
		t.Fatalf("the capture did not go on at once: %v", s.Err())
	}
}

func captureFolders(t *testing.T, directory string) []string {
	t.Helper()
	folders, err := filepath.Glob(filepath.Join(directory, folderPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return folders
}

func TestASignalledCaptureLeavesNothingBehind(t *testing.T) {
	directory := t.TempDir()
	capture := func() *exec.Cmd {
		t.Helper()
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), captureRole+"="+directory)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if line, _ := bufio.NewReader(out).ReadString('\n'); line != "open\n" {
			t.Fatalf("the capture did not open: %q", line)
		}
		return cmd
	}

	asked := capture()
	if len(captureFolders(t, directory)) != 1 {
		t.Fatal("an open capture must have its folder")
	}
	_ = asked.Process.Signal(syscall.SIGHUP)
	_ = asked.Wait()
	if asked.ProcessState.ExitCode() != 129 || len(captureFolders(t, directory)) != 0 {
		t.Fatalf("exit status %d, folders %v", asked.ProcessState.ExitCode(), captureFolders(t, directory))
	}

	// A killed one cannot clean up. The next capture does it, and leaves alone
	// what is still in use and what does not say whose it is.
	killed := capture()
	_ = killed.Process.Kill()
	_ = killed.Wait()
	abandoned := captureFolders(t, directory)
	used, nameless := filepath.Join(directory, folderPrefix+"used"), filepath.Join(directory, folderPrefix+"nameless")
	for _, folder := range []string{used, nameless} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(used, ownerFile), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	removeAbandoned(directory)
	left := captureFolders(t, directory)
	if len(abandoned) != 1 || len(left) != 2 || left[0] != nameless || left[1] != used {
		t.Fatalf("abandoned %v, left %v", abandoned, left)
	}
}

func TestABrowserThatDoesNotAnswerIsSaidToBeSlow(t *testing.T) {
	t.Setenv("CAXXXD_TEST_SILENT_BROWSER", "1")
	directory := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := (Launcher{Binary: os.Args[0], TempDir: directory}).Start(ctx, "https://example.test/")
	if err == nil || err.Error() != "The browser did not start in time. Try again." {
		t.Fatalf("Start() = %v", err)
	}
	if left := captureFolders(t, directory); len(left) != 0 {
		t.Fatalf("a failed start left %v", left)
	}
}

func TestClosingTheLastTabEndsTheCapture(t *testing.T) {
	s := &Session{conn: &connection{done: make(chan struct{})}, ready: make(chan attached, 32), sessions: map[string]target{
		"tab": {kind: "page"}, "player": {kind: "page"}, "frame": {kind: "iframe", parent: "tab"},
	}}
	closed := func(session string) {
		s.event(packet{Method: "Target.detachedFromTarget", Params: json.RawMessage(`{"sessionId":"` + session + `"}`)})
	}
	closed("frame")
	closed("tab")
	if s.Err() != nil {
		t.Fatalf("the player is still open in a tab of its own: %v", s.Err())
	}
	closed("player")
	if err := s.Err(); err == nil || err.Error() != "The capture tab was closed. Open the page again." {
		t.Fatalf("Err() = %v", err)
	}
	s.borrowed, s.items = true, []resource{{url: "https://media.example.test/film.mp4"}}
	if _, err := s.Prepare(t.Context(), 0); !errors.Is(err, errTabClosed) {
		t.Fatalf("Prepare() = %v", err)
	}
}

func TestPreparePassesTheTitleAndTheAddressInPrivateFiles(t *testing.T) {
	const address = "https://media.example.test/film.mp4?token=invented"
	s := connected(t, answerLikeABrowser)
	s.event(attachedTo("tab-session", "tab", "page", ""))
	s.event(attachedTo("frame-session", "frame", "iframe", "tab-session"))
	params, _ := json.Marshal(map[string]any{"requestId": "1", "response": map[string]any{"url": address, "mimeType": "video/mp4", "status": 200}})
	s.event(packet{Method: "Network.responseReceived", SessionID: "frame-session", Params: params})
	eventually(t, "the tab was asked for its title", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.items[0].title != ""
	})
	selected, err := s.Prepare(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(selected.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	addressFile := filepath.Join(filepath.Dir(selected.ConfigFile), "download.url")
	stored, err := os.ReadFile(addressFile)
	if err != nil || string(stored) != address+"\n" {
		t.Fatalf("address file = %q, %v", stored, err)
	}
	if info, err := os.Stat(addressFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("the address must be private")
	}
	for _, want := range []string{"--batch-file '" + addressFile + "'\n", `--parse-metadata 'Dune\: Part Two :(?P<title>.+?)\s*$'` + "\n"} {
		if !strings.Contains(string(config), want) {
			t.Errorf("configuration has no %q:\n%s", want, config)
		}
	}
	if strings.Contains(string(config), "invented") {
		t.Error("the configuration must not repeat the address")
	}
}

func TestTitlesAreNeverAddresses(t *testing.T) {
	for title, want := range map[string]string{
		"Sintel":                        `Sintel`,
		"  Dune:\n Part\tTwo\x1b[2J":    `Dune\: Part Two[2J`,
		"100% real":                     `100%% real`,
		"%(url)s":                       `%%(url)s`,
		"AC/DC live, 9/11, what?":       `AC/DC live, 9/11, what?`,
		"":                              fallbackTitle,
		"https://example.test/a?sig=b":  fallbackTitle,
		"127.0.0.1:80/film.mp4?sig=b":   fallbackTitle,
		"media.example.test/film/token": fallbackTitle,
		"film.mp4?sig=invented":         fallbackTitle,
	} {
		if got := titleRule(cleanTitle(title)); got != want+` :(?P<title>.+?)\s*$` {
			t.Errorf("title %q becomes %q", title, got)
		}
	}
}
