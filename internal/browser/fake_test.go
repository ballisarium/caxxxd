package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"testing"
)

// The test binary stands in for the two programs a capture is made of. Started
// with the flags of a browser it answers like one, and with captureRole set it
// is a caxxxd that has a capture open.
const captureRole = "CAXXXD_TEST_CAPTURE_IN"

func TestMain(m *testing.M) {
	switch {
	case slices.Contains(os.Args, "--remote-debugging-pipe"):
		if os.Getenv("CAXXXD_TEST_SILENT_BROWSER") != "" {
			_, _ = io.Copy(io.Discard, os.NewFile(3, "commands"))
			return
		}
		serveCommands(os.NewFile(3, "commands"), os.NewFile(4, "answers"), answerLikeABrowser)
		return
	case os.Getenv(captureRole) != "":
		holdACapture(os.Getenv(captureRole))
	}
	os.Exit(m.Run())
}

// holdACapture opens a capture and waits for a signal, as caxxxd would.
func holdACapture(directory string) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGHUP)
	if _, err := (Launcher{Binary: os.Args[0], TempDir: directory}).Start(context.Background(), "https://example.test/"); err != nil {
		os.Exit(1)
	}
	_, _ = os.Stdout.WriteString("open\n")
	received := <-stop
	go CloseAll()
	CloseAll()
	os.Exit(128 + int(received.(syscall.Signal)))
}

func answerLikeABrowser(command packet) []packet {
	result, events := `{}`, []packet(nil)
	switch command.Method {
	case "Target.createTarget":
		result = `{"targetId":"tab"}`
		events = append(events, attachedTo("tab-session", "tab", "page", ""))
	case "Runtime.evaluate":
		result = `{"result":{"value":"Dune: Part Two"}}`
	case "Browser.getVersion":
		result = `{"userAgent":"Test"}`
	case "Storage.getCookies", "Network.getCookies":
		result = `{"cookies":[]}`
	}
	return append([]packet{{ID: command.ID, Result: json.RawMessage(result)}}, events...)
}

func attachedTo(session, target, kind, from string) packet {
	params, _ := json.Marshal(map[string]any{"sessionId": session, "targetInfo": map[string]string{"targetId": target, "type": kind}})
	return packet{Method: "Target.attachedToTarget", SessionID: from, Params: params}
}

// serveCommands is the browser's end of the pipe.
func serveCommands(in io.Reader, out io.Writer, answer func(packet) []packet) {
	commands := bufio.NewReader(in)
	for {
		frame, err := commands.ReadBytes(0)
		if err != nil {
			return
		}
		var command packet
		if json.Unmarshal(frame[:len(frame)-1], &command) != nil {
			return
		}
		for _, reply := range answer(command) {
			data, _ := json.Marshal(reply)
			if _, err := out.Write(append(data, 0)); err != nil {
				return
			}
		}
	}
}

// connected is a session whose browser is a function.
func connected(t *testing.T, answer func(packet) []packet) *Session {
	t.Helper()
	commandsIn, commandsOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	answersIn, answersOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	s := &Session{directory: t.TempDir(), ready: make(chan attached, 32), requests: make(map[string]request)}
	s.mu.Lock()
	s.conn = newConnection(answersIn, commandsOut, s.event)
	s.mu.Unlock()
	go serveCommands(commandsIn, answersOut, answer)
	t.Cleanup(func() {
		s.conn.close()
		_ = commandsIn.Close()
		_ = answersOut.Close()
	})
	return s
}
