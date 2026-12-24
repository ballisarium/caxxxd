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
	"unicode"
	"unicode/utf8"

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
	whole, _ := finished(request, request.OutputDir, entries, request.itemID())
	return whole, whole != ""
}

// HalfMade finds the files that have the name of a result and are none: caxxxd or the
// Mac went down while they were made out of what lies next to them. yt-dlp would take
// them for the result.
func HalfMade(request DownloadRequest, items []Entry) []string {
	if !request.Playlist {
		entries, err := os.ReadDir(request.OutputDir)
		if err != nil {
			return nil
		}
		_, half := finished(request, request.OutputDir, entries, request.itemID())
		return half
	}
	var all []string
	request.eachInList(items, func(_ Entry, _ string, half []string) { all = append(all, half...) })
	return all
}

// FinishedItems finds the files of a list that are there already, by the place of
// the item. It is empty for a choice that a name does not tell apart: how large a
// picture comes out is not known before an item is opened.
func FinishedItems(request DownloadRequest, items []Entry) map[int]string {
	found := map[int]string{}
	request.eachInList(items, func(item Entry, whole string, _ []string) {
		if whole != "" {
			found[item.Position] = whole
		}
	})
	return found
}

// eachInList looks for the files of every item in the folders the list has.
func (request DownloadRequest) eachInList(items []Entry, see func(item Entry, whole string, half []string)) {
	if request.Mode != domain.MediaModeAudio {
		return
	}
	for folder, files := range request.listFolders() {
		for _, item := range items {
			whole, half := finished(request, folder, files, item.ID)
			see(item, whole, half)
		}
	}
}

// listFolders are the folders an earlier download of the list has made. Its title may
// have changed since.
func (request DownloadRequest) listFolders() map[string][]os.DirEntry {
	list := request.itemID()
	folders, err := os.ReadDir(request.OutputDir)
	if err != nil || !request.Playlist || !plainID.MatchString(list) {
		return nil
	}
	found := map[string][]os.DirEntry{}
	for _, folder := range folders {
		if !folder.IsDir() || !strings.HasSuffix(folder.Name(), " ["+list+"]") {
			continue
		}
		path := filepath.Join(request.OutputDir, folder.Name())
		if files, err := os.ReadDir(path); err == nil {
			found[path] = files
		}
	}
	return found
}

// ItemsToCompare are the items of a list of videos that may be there already. How large
// their picture comes out is not known before they are opened, so only yt-dlp can say
// which name they would get.
func ItemsToCompare(request DownloadRequest, items []Entry) []int {
	if request.Mode != domain.MediaModeVideo {
		return nil
	}
	var positions []int
	for _, files := range request.listFolders() {
		for _, item := range items {
			if item.Position > 0 && plainID.MatchString(item.ID) && slices.ContainsFunc(files, func(file os.DirEntry) bool {
				return videoFiles[strings.ToLower(filepath.Ext(file.Name()))] && strings.Contains(file.Name(), " ["+item.ID+"] [")
			}) {
				positions = append(positions, item.Position)
			}
		}
	}
	slices.Sort(positions)
	return slices.Compact(positions)
}

// CompareCommand asks yt-dlp which files the items would become, and downloads nothing.
func CompareCommand(request DownloadRequest, positions []int) ([]string, error) {
	request.Items, request.Archive = positions, ""
	args, err := BuildCommand(request)
	if err != nil {
		return nil, err
	}
	address := len(args) - 1
	if request.ConfigFile != "" {
		address = len(args)
	}
	return slices.Insert(args, address, "--simulate", "--print", "video:"+itemMarker+itemFields, "--print", "video:"+nameMarker+nameField), nil
}

// ComparedFile is the file that has the name an item would get, if there is one. A
// combined stream is announced in the container the site has it in.
func ComparedFile(request DownloadRequest, name string) (string, bool) {
	names := []string{name}
	if container, err := containerName(request.Container); err == nil {
		names = append(names, strings.TrimSuffix(name, filepath.Ext(name))+"."+container)
	}
	for _, name := range names {
		if file, err := os.Stat(name); err == nil && file.Mode().IsRegular() && file.Size() > 0 {
			return name, true
		}
	}
	return "", false
}

var videoFiles = map[string]bool{".mkv": true, ".mp4": true, ".webm": true, ".mov": true, ".flv": true, ".ts": true}

// finished finds the file of an item, and those that only look like it.
func finished(request DownloadRequest, folder string, entries []os.DirEntry, id string) (whole string, half []string) {
	end, extensions, ok := request.nameEnd(id)
	if !ok {
		return "", nil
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
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 {
			continue
		}
		path := filepath.Join(folder, name)
		switch title := strings.TrimSuffix(strings.TrimSuffix(name, extension), end); {
		case !request.Playlist && !sameTitle(title, request.Title):
			// Another site has an item with this ID.
		case request.madeFrom(entries, name, extensions):
			half = append(half, path)
		default:
			matches = append(matches, match{path, file})
		}
	}
	if len(matches) == 0 {
		return "", half
	}
	return slices.MaxFunc(matches, func(a, b match) int {
		return cmp.Compare(a.file.ModTime().UnixNano(), b.file.ModTime().UnixNano())
	}).path, half
}

// ResultIn reports whether a file with this extension can be what was asked for, and not
// just what it is made out of.
func (request DownloadRequest) ResultIn(extension string) bool {
	if request.Mode == domain.MediaModeVideo && !manualVideo(request) {
		container, err := containerName(request.Container)
		return err == nil && extension == "."+container
	}
	_, extensions, _ := request.nameEnd("x")
	return slices.Contains(extensions, strings.ToLower(extension))
}

// madeFrom reports whether what a file is made out of still lies next to it. yt-dlp
// removes that only when the file is complete.
func (request DownloadRequest) madeFrom(entries []os.DirEntry, name string, results []string) bool {
	if request.Mode == domain.MediaModeVideo && (len(request.Streams) != 1 || manualVideo(request)) {
		// Separate streams have names of their own, and the same name in another
		// container is another file.
		return false
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		return strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name())) == stem &&
			(videoFiles[extension] || soundFiles[strings.TrimPrefix(extension, ".")]) && !slices.Contains(results, extension)
	})
}

// sameTitle compares the start of a file name with a title. yt-dlp replaces characters
// a name cannot have, and cuts a long one, so only letters and digits count. The owner may
// have added something to it.
func sameTitle(name, title string) bool {
	letters := func(text string) string {
		return strings.Map(func(char rune) rune {
			if unicode.IsLetter(char) || unicode.IsDigit(char) {
				return unicode.ToLower(char)
			}
			return -1
		}, text)
	}
	have, want := letters(name), letters(title)
	return strings.HasPrefix(have, want) || utf8.RuneCountInString(name) >= leastTitle/2 && have != "" && strings.HasPrefix(want, have)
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
			extensions = []string{".opus", ".m4a", ".mp3", ".ogg", ".flac", ".wav", ".aiff", ".aif", ".mka"}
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
