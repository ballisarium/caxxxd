package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// unfinishedMark is what yt-dlp adds to the name of a file until it is complete.
const unfinishedMark = ".part"

// UnfinishedFiles are what a run that began at a certain time has left of the item.
// Picture and sound can be files of their own.
func UnfinishedFiles(request DownloadRequest, began time.Time) []string {
	entries, err := os.ReadDir(request.OutputDir)
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), unfinishedMark) || !strings.Contains(entry.Name(), "["+request.itemID()+"]") {
			continue
		}
		// The clock of a disk can be a little behind.
		file, err := entry.Info()
		if err == nil && file.Mode().IsRegular() && file.Size() > 0 && file.ModTime().After(began.Add(-2*time.Second)) {
			files = append(files, filepath.Join(request.OutputDir, entry.Name()))
		}
	}
	return files
}

// withoutStream leaves out what yt-dlp puts between the name of a file and the extension
// of one of its parts, such as ".f137".
func withoutStream(name string) string {
	if stream := filepath.Ext(name); strings.HasPrefix(stream, ".f") && !strings.ContainsAny(stream, " ]") {
		return strings.TrimSuffix(name, stream)
	}
	return name
}

// RecordedNames are the names a recording made of a file can have, the one that suits
// the request first. Matroska takes what the others refuse.
func RecordedNames(request DownloadRequest, unfinished string) []string {
	name := strings.TrimSuffix(unfinished, unfinishedMark)
	name = withoutStream(strings.TrimSuffix(name, filepath.Ext(name)))
	extensions := []string{".mkv"}
	if request.Mode == domain.MediaModeAudio {
		extensions = []string{".m4a", ".mka"}
	} else if container, err := containerName(request.Container); err == nil {
		extensions = slices.Compact([]string{"." + container, ".mkv"})
	}
	names := make([]string, len(extensions))
	for index, extension := range extensions {
		names[index] = name + extension
	}
	return names
}

// Remux puts the picture and the sound of the files into another one as they are. A
// recording that was cut off has no end, and this gives it one. A sound file gets the
// sound alone.
func (t Trimmer) Remux(ctx context.Context, files []string, destination string) error {
	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	var streams []string
	for index, file := range files {
		args = append(args, "-i", file)
		if !soundFiles[strings.TrimPrefix(filepath.Ext(destination), ".")] {
			streams = append(streams, "-map", fmt.Sprintf("%d:v:0?", index))
		}
		streams = append(streams, "-map", fmt.Sprintf("%d:a:0?", index))
	}
	args = append(args, streams...)
	args = append(args, "-c", "copy", destination)
	output, err := runFFmpeg(ctx, t.Binary, nil, nil, args)
	if err != nil {
		if detail := sanitize(string(output)); detail != "" {
			return fmt.Errorf("%s: %w", detail, err)
		}
		return err
	}
	played, err := t.span(ctx, destination)
	if err != nil {
		return err
	}
	if played.end <= played.zero {
		return errors.New("the recording has nothing in it")
	}
	return nil
}
