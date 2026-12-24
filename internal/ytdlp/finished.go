package ytdlp

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ballisarium/caxxxd/internal/domain"
)

// yt-dlp takes a file that has the right name for the one it was asked for. It
// does not download it again, but it writes the tags again, over whatever the owner
// has made of them. So caxxxd looks for finished files first. They are known by the
// end of their name, which says what they are and how they were made; the title at
// the start may have changed since.

// plainID is an ID that is the same in a file name. yt-dlp replaces other characters.
var plainID = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:[.][A-Za-z0-9_-]+)*$`)

// FinishedFile finds the file this request would make, if it is there already.
func FinishedFile(request DownloadRequest) (string, bool) {
	entries, err := os.ReadDir(request.OutputDir)
	if err != nil || request.Playlist {
		return "", false
	}
	return finished(request, request.OutputDir, entries, request.itemID())
}

// FinishedItems finds the files of a list that are there already, by the place of
// the item. It is empty for a choice that a name does not tell apart: how large a
// picture comes out is not known before an item is opened.
func FinishedItems(request DownloadRequest, items []Entry) map[int]string {
	list := request.itemID()
	if !request.Playlist || request.Mode != domain.MediaModeAudio || !plainID.MatchString(list) {
		return nil
	}
	folders, err := os.ReadDir(request.OutputDir)
	if err != nil {
		return nil
	}
	found := map[int]string{}
	for _, folder := range folders {
		if !folder.IsDir() || !strings.HasSuffix(folder.Name(), " ["+list+"]") {
			continue
		}
		path := filepath.Join(request.OutputDir, folder.Name())
		files, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		for _, item := range items {
			if file, ok := finished(request, path, files, item.ID); ok {
				found[item.Position] = file
			}
		}
	}
	return found
}

func finished(request DownloadRequest, folder string, entries []os.DirEntry, id string) (string, bool) {
	end, extensions, ok := request.nameEnd(id)
	if !ok {
		return "", false
	}
	type match struct {
		path string
		file os.FileInfo
	}
	var matches []match
	for _, entry := range entries {
		name := entry.Name()
		extension := filepath.Ext(name)
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.TrimSuffix(name, extension), end) ||
			!slices.Contains(extensions, strings.ToLower(extension)) {
			continue
		}
		file, err := os.Stat(filepath.Join(folder, name))
		if err == nil && file.Mode().IsRegular() && file.Size() > 0 {
			matches = append(matches, match{filepath.Join(folder, name), file})
		}
	}
	if len(matches) == 0 {
		return "", false
	}
	return slices.MaxFunc(matches, func(a, b match) int {
		return cmp.Compare(a.file.ModTime().UnixNano(), b.file.ModTime().UnixNano())
	}).path, true
}

// nameEnd is what the name of the file ends with, before its extension, and the
// extensions it can have. It has to say the same as outputTemplate.
func (request DownloadRequest) nameEnd(id string) (end string, extensions []string, ok bool) {
	if !plainID.MatchString(id) {
		return "", nil, false
	}
	section := request.sectionMark()

	choice := ""
	switch request.Mode {
	case domain.MediaModeSubtitles:
		if len(request.Subtitles) != 1 {
			return "", nil, false
		}
		if request.automaticOnly() {
			choice = automaticMark
		}
		return " [" + id + "]" + choice + section + "." + request.Subtitles[0].Language, []string{request.SubtitleFormat.Extension()}, true
	case domain.MediaModeAudio:
		choice = strings.ToUpper(string(request.AudioFormat))
		extensions = []string{"." + string(request.AudioFormat)}
		if request.AudioFormat == "" || request.AudioFormat == domain.AudioFormatSource {
			choice = "audio"
			// A file in any other container still has to become one of these.
			extensions = []string{".opus", ".m4a", ".mp3", ".ogg", ".flac", ".wav", ".mka"}
		}
		if request.AudioFormatID != "" {
			choice = request.streamName() + " " + choice
		}
	case domain.MediaModeVideo:
		extensions = []string{".mkv", ".mp4", ".webm"}
		if manualVideo(request) {
			choice = request.streamName()
			break
		}
		if len(request.Streams) == 0 {
			return "", nil, false
		}
		name, err := containerName(request.Container)
		if err != nil {
			return "", nil, false
		}
		extensions = []string{"." + name}
		choice = "video"
		if lines := request.Streams[0].Lines(); lines > 0 {
			choice = strconv.Itoa(lines) + "p"
		}
		switch {
		case request.Container == domain.VideoContainerMP4H264:
			choice += " H.264"
		case len(request.Streams) == 1:
			choice += " " + strings.ToUpper(name)
		}
	default:
		return "", nil, false
	}
	return " [" + id + "] [" + choice + "]" + section, extensions, true
}

func (request DownloadRequest) sectionMark() string {
	if request.Section == nil {
		return ""
	}
	return fmt.Sprintf(" [%d-%d]", request.Section.Start, request.Section.End)
}

// SubtitleFile finds the subtitles of a track among the files yt-dlp has saved, and
// the name their text is to have.
func (request DownloadRequest) SubtitleFile(track SubtitleTrack, files []string) (source, name string, ok bool) {
	end := "." + track.Language + ".srt"
	index := slices.IndexFunc(files, func(file string) bool { return strings.HasSuffix(file, end) })
	if index < 0 {
		return "", "", false
	}
	name = strings.TrimSuffix(files[index], end)
	if track.Automatic && !request.automaticOnly() {
		section := request.sectionMark()
		name = strings.TrimSuffix(name, section) + automaticMark + section
	}
	return files[index], name + "." + track.Language + request.SubtitleFormat.Extension(), true
}

// streamName is streamLabel with the IDs filled in.
func (request DownloadRequest) streamName() string {
	var ids []string
	for _, id := range []string{request.MuxedFormatID, request.VideoFormatID, request.AudioFormatID} {
		if id != "" {
			ids = append(ids, id)
		}
	}
	return strings.ReplaceAll(streamLabel(request), "%(format_id)s", strings.Join(ids, "+"))
}

// ArchiveLine names an item the way yt-dlp's list of downloaded items does.
func ArchiveLine(site, id string) string {
	return strings.ToLower(site) + " " + id
}
