// Package deps checks that the external tools caxxxd drives are installed and
// runnable. caxxxd never installs anything itself; it only reports.
package deps

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ballisarium/caxxxd/internal/process"
)

// Dependency describes a single external tool.
type Dependency struct {
	Name    string
	Path    string
	Version string
	Found   bool
	Err     error
}

// Status is the result of a dependency check.
type Status struct {
	YTDLP   Dependency
	FFmpeg  Dependency
	FFprobe Dependency
}

func (s Status) tools() []Dependency { return []Dependency{s.YTDLP, s.FFmpeg, s.FFprobe} }

// Ready reports whether caxxxd can run downloads.
func (s Status) Ready() bool {
	return !slices.ContainsFunc(s.tools(), func(tool Dependency) bool { return !tool.Found })
}

// Missing lists the Homebrew formulae that bring what is not there, and Broken
// those of tools that are there and do not run. ffprobe comes with ffmpeg.
func (s Status) Missing() []string {
	return s.formulae(func(tool Dependency) bool { return tool.Path == "" })
}

func (s Status) Broken() []string {
	return s.formulae(func(tool Dependency) bool { return tool.Path != "" && !tool.Found })
}

func (s Status) formulae(wanted func(Dependency) bool) []string {
	names := make([]string, 0, 2)
	for _, tool := range s.tools() {
		name := tool.Name
		if name == "ffprobe" {
			name = "ffmpeg"
		}
		if wanted(tool) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// Checker resolves and probes the external tools. Both hooks are injectable so
// tests never touch the real PATH.
type Checker struct {
	LookPath func(string) (string, error)
	Version  func(context.Context, string) (string, error)
}

// NewChecker returns a Checker wired to the real filesystem.
func NewChecker() Checker {
	return Checker{
		LookPath: exec.LookPath,
		Version:  executableVersion,
	}
}

// Locate only looks for the tools, which takes no time. That they also run is
// for Check to say.
func (c Checker) Locate() Status {
	return c.each(func(name string) Dependency {
		path, err := c.LookPath(name)
		return Dependency{Name: name, Path: path, Found: err == nil, Err: err}
	})
}

// Check runs every tool once, all of them at the same time.
func (c Checker) Check(ctx context.Context) Status {
	return c.each(func(name string) Dependency { return c.checkOne(ctx, name) })
}

func (c Checker) each(look func(name string) Dependency) Status {
	var (
		status Status
		group  sync.WaitGroup
	)
	for name, result := range map[string]*Dependency{
		"yt-dlp": &status.YTDLP, "ffmpeg": &status.FFmpeg, "ffprobe": &status.FFprobe,
	} {
		group.Go(func() { *result = look(name) })
	}
	group.Wait()
	return status
}

func (c Checker) checkOne(ctx context.Context, name string) Dependency {
	path, err := c.LookPath(name)
	if err != nil {
		return Dependency{Name: name, Err: err}
	}

	version, err := c.Version(ctx, path)
	return Dependency{
		Name:    name,
		Path:    path,
		Version: version,
		Found:   err == nil,
		Err:     err,
	}
}

// versionFlags are tried in order. yt-dlp answers to the GNU-style flag, while
// ffmpeg and ffprobe accept only the single-dash form and exit nonzero on the
// other, so theirs is the first one tried.
func versionFlags(path string) []string {
	if strings.HasPrefix(filepath.Base(path), "ff") {
		return []string{"-version", "--version"}
	}
	return []string{"--version", "-version"}
}

// executableVersion asks a tool for its version and keeps the first line, which
// is the only part worth showing: ffmpeg follows it with its whole build config.
func executableVersion(ctx context.Context, path string) (string, error) {
	var lastErr error
	for _, flag := range versionFlags(path) {
		version, err := runVersion(ctx, path, flag)
		if err == nil {
			return version, nil
		}
		lastErr = err
	}
	return "", lastErr
}

func runVersion(ctx context.Context, path string, flag string) (string, error) {
	cmd := exec.CommandContext(ctx, path, flag)
	// Ctrl+C is for caxxxd. A tool that it ended would seem to be broken.
	process.ConfigureGroup(cmd)
	cmd.Cancel = func() error { return process.KillGroup(cmd) }
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return "", err
	}

	output := strings.TrimSpace(stdout.String())
	if line, _, found := strings.Cut(output, "\n"); found {
		return strings.TrimSpace(line), nil
	}
	return output, nil
}
