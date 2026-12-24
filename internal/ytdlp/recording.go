package ytdlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// unfinishedMark is what yt-dlp adds to the name of a file until it is complete.
const unfinishedMark = ".part"

// UnfinishedFiles are what is left of the file yt-dlp was about to download under that
// name. Picture and sound can be files of their own, and then one that is complete is
// left as well. The same name in another container is another download, which can still
// be going on in another window.
func UnfinishedFiles(name string) []string {
	folder, base := filepath.Split(name)
	entries, err := os.ReadDir(folder)
	if err != nil || base == "" {
		return nil
	}
	var files []string
	for _, entry := range entries {
		part, unfinished := strings.CutSuffix(entry.Name(), unfinishedMark)
		of := withoutStream(stem(part))
		whole := of == stem(part)
		if !unfinished && (whole || !isMedia(part)) || whole && !strings.EqualFold(filepath.Ext(part), filepath.Ext(base)) {
			continue
		}
		file, err := entry.Info()
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 {
			continue
		}
		if of == stem(base) {
			files = append(files, filepath.Join(folder, entry.Name()))
			continue
		}
		// Some disks give the letters of a name back in another form, and know both.
		same, err := os.Lstat(filepath.Join(folder, stem(base)+strings.TrimPrefix(entry.Name(), of)))
		if err == nil && os.SameFile(file, same) {
			files = append(files, filepath.Join(folder, entry.Name()))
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
	name := withoutStream(stem(strings.TrimSuffix(unfinished, unfinishedMark)))
	first, last := "m4a", ".mka"
	switch {
	case request.Mode != domain.MediaModeAudio:
		last = ".mkv"
		container, err := containerName(request.Container)
		if first = container; err != nil {
			first = "mkv"
		}
	case request.AudioFormat != "" && request.AudioFormat != domain.AudioFormatSource:
		first = string(request.AudioFormat)
	}
	var names []string
	for _, extension := range slices.Compact([]string{"." + first, last}) {
		names = append(names, name+extension)
	}
	return names
}

// encoders make the sound of a recording into what the name of a file says, with the
// settings an ordinary download has.
var encoders = map[string][]string{
	".mp3":  {"-c:a", "libmp3lame", "-q:a", "0"},
	".opus": {"-c:a", "libopus", "-b:a", "160k"},
	".flac": {"-c:a", "flac"},
	".wav":  {"-c:a", "pcm_s16le"},
}

// Remux puts the picture and the sound of the files into another one as they are. A
// recording that was cut off has no end, and this gives it one. A sound file gets the
// sound alone, encoded where it cannot hold it as it is.
func (t Trimmer) Remux(ctx context.Context, files []string, destination, title string) error {
	extension := filepath.Ext(destination)
	args := []string{"-y", "-hide_banner", "-loglevel", "error"}
	var streams []string
	for index, file := range files {
		args = append(args, "-i", file)
		if !soundFiles[strings.TrimPrefix(extension, ".")] {
			streams = append(streams, "-map", fmt.Sprintf("%d:v:0?", index))
		}
		streams = append(streams, "-map", fmt.Sprintf("%d:a:0?", index))
	}
	args = append(args, streams...)
	args = append(args, "-metadata", "title="+title)

	ways := [][]string{{"-c", "copy"}, encoders[extension]}
	if extension == ".wav" {
		// It takes any sound under its name, and few players open the result.
		ways = ways[1:]
	}
	var failed error
	for _, way := range ways {
		if way == nil {
			continue
		}
		if failed = t.record(ctx, append(slices.Clone(args), append(way, destination)...), destination); failed == nil || ctx.Err() != nil {
			return failed
		}
	}
	return failed
}

func (t Trimmer) record(ctx context.Context, args []string, destination string) error {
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
