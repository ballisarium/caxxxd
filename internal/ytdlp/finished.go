package ytdlp

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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
	whole := finished(request, request.OutputDir, entries, request.itemID()).whole
	return whole, whole != ""
}

// Pretenders finds the files yt-dlp would take for something they are not. half have the
// name of a result and are none: caxxxd or the Mac went down while they were made out of
// what lies next to them. sources have the name of what a result is made out of, and no
// result next to them. yt-dlp makes one out of such a file and then removes it, whoever
// it belongs to.
func Pretenders(request DownloadRequest, items []Entry) (half, sources []string) {
	see := func(_ Entry, files itemFiles) {
		half, sources = append(half, files.half...), append(sources, files.sources...)
	}
	if request.Playlist {
		request.eachInList(items, see)
	} else if entries, err := os.ReadDir(request.OutputDir); err == nil {
		see(Entry{}, finished(request, request.OutputDir, entries, request.itemID()))
	}
	return half, sources
}

// Beside are the other sound and video files with the name of this one.
func Beside(path string) []string {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil
	}
	return beside(path, entries)
}

func beside(path string, entries []os.DirEntry) []string {
	folder, name := filepath.Split(path)
	var others []string
	for _, entry := range entries {
		if entry.Name() != name && isMedia(entry.Name()) && stem(entry.Name()) == stem(name) {
			others = append(others, filepath.Join(folder, entry.Name()))
		}
	}
	return others
}

func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

func isMedia(name string) bool {
	extension := strings.ToLower(filepath.Ext(name))
	return videoFiles[extension] || soundFiles[strings.TrimPrefix(extension, ".")]
}

// FinishedItems finds the files of a list that are there already, by the place of
// the item. It is empty for a choice that a name does not tell apart: how large a
// picture comes out is not known before an item is opened.
func FinishedItems(request DownloadRequest, items []Entry) map[int]string {
	found := map[int]string{}
	request.eachInList(items, func(item Entry, files itemFiles) {
		if files.whole != "" {
			found[item.Position] = files.whole
		}
	})
	return found
}

// eachInList looks for the files of every item in the folders the list has.
func (request DownloadRequest) eachInList(items []Entry, see func(item Entry, files itemFiles)) {
	if request.Mode != domain.MediaModeAudio {
		return
	}
	for folder, files := range request.listFolders() {
		for _, item := range items {
			see(item, finished(request, folder, files, item.ID))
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

// InnerFiles finds what the lists in a list have on disk already, by the ID of the item.
// For videos these are only the ones that may be it, as for ItemsToCompare.
func InnerFiles(request DownloadRequest, lists []Entry) map[string]string {
	folders, err := os.ReadDir(request.OutputDir)
	if err != nil || !request.Playlist {
		return nil
	}
	known := map[string]bool{}
	for _, list := range lists {
		known[cmp.Or(list.ID, list.Page)] = true
	}
	found := map[string]string{}
	for _, folder := range folders {
		if match := listAtEnd.FindStringSubmatch(folder.Name()); !folder.IsDir() || match == nil || !known[match[1]] {
			continue
		}
		path := filepath.Join(request.OutputDir, folder.Name())
		files, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		for _, file := range files {
			for _, match := range idInName.FindAllStringSubmatch(file.Name(), -1) {
				id := match[1]
				switch {
				case found[id] != "":
				case request.Mode == domain.MediaModeVideo && videoFiles[strings.ToLower(filepath.Ext(file.Name()))]:
					found[id] = filepath.Join(path, file.Name())
				case request.Mode == domain.MediaModeAudio:
					if whole := finished(request, path, files, id).whole; whole != "" {
						found[id] = whole
					}
				}
			}
		}
	}
	return found
}

var (
	listAtEnd = regexp.MustCompile(` \[([A-Za-z0-9_.-]+)\]$`)
	idInName  = regexp.MustCompile(` \[([A-Za-z0-9_.-]+)\] \[`)
)

// CompareCommand asks yt-dlp which files the items would become, and downloads nothing. The
// items are those at the positions, or in the lists of a list those with one of the IDs.
func CompareCommand(request DownloadRequest, positions []int, ids []string) ([]string, error) {
	request.Items, request.Only, request.Archive = positions, ids, ""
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

// itemFiles is what a folder has of an item: the finished file, and what Pretenders
// tells about.
type itemFiles struct {
	whole         string
	half, sources []string
}

// finished finds the files of an item.
func finished(request DownloadRequest, folder string, entries []os.DirEntry, id string) itemFiles {
	end, extensions, ok := request.nameEnd(id)
	if !ok {
		return itemFiles{}
	}
	var (
		found   itemFiles
		results = map[string]bool{}
	)
	type match struct {
		path string
		file os.FileInfo
	}
	var matches []match
	for _, entry := range entries {
		name := entry.Name()
		extension := filepath.Ext(name)
		result := slices.Contains(extensions, strings.ToLower(extension))
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(stem(name), end) || !result && !(isMedia(name) && request.converted()) {
			continue
		}
		file, err := os.Stat(filepath.Join(folder, name))
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 {
			continue
		}
		path := filepath.Join(folder, name)
		if !request.Playlist && !sameTitle(strings.TrimSuffix(stem(name), end), request.Title) {
			// Another site has an item with this ID.
			continue
		}
		if !result {
			found.sources = append(found.sources, path)
			continue
		}
		results[stem(path)] = true
		if request.halfMade(path, entries, extensions) {
			found.half = append(found.half, path)
		} else {
			matches = append(matches, match{path, file})
		}
	}
	found.sources = slices.DeleteFunc(found.sources, func(path string) bool { return results[stem(path)] })
	if len(matches) > 0 {
		found.whole = slices.MaxFunc(matches, func(a, b match) int {
			return cmp.Compare(a.file.ModTime().UnixNano(), b.file.ModTime().UnixNano())
		}).path
	}
	return found
}

// converted reports whether what is downloaded gets the name of the result, and only then
// its extension. Separate streams have names of their own, and the same name in another
// container is another file.
func (request DownloadRequest) converted() bool {
	return request.Mode == domain.MediaModeAudio ||
		request.Mode == domain.MediaModeVideo && len(request.Streams) == 1 && !manualVideo(request)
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

// halfMade reports whether a file ends before the one it was being made out of, which
// still lies next to it. The same name alone says nothing: the owner may have made the
// other one out of it, and that one is then the younger.
func (request DownloadRequest) halfMade(path string, entries []os.DirEntry, results []string) bool {
	if !request.converted() {
		return false
	}
	result, err := os.Stat(path)
	if err != nil {
		return false
	}
	for _, source := range beside(path, entries) {
		if slices.Contains(results, strings.ToLower(filepath.Ext(source))) {
			continue
		}
		if file, err := os.Stat(source); err != nil || file.ModTime().After(result.ModTime().Add(2*time.Second)) {
			continue
		}
		whole, readable := playedUntil(source, request.Mode == domain.MediaModeAudio)
		if !readable {
			continue
		}
		if end, ok := playedUntil(path, request.Mode == domain.MediaModeAudio); !ok || end < whole-1 {
			return true
		}
	}
	return false
}

// playedUntil is when the last packet of the sound or of the picture ends. What a file
// that was cut off says about its own length is a guess.
func playedUntil(path string, sound bool) (seconds float64, readable bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stream := "V:0"
	if sound {
		stream = "a:0"
	}
	output, err := runFFProbe(ctx, Trimmer{}.probeBinary(), []string{
		"-v", "error", "-select_streams", stream, "-show_entries", "packet=pts_time,duration_time", "-of", "csv=p=0", path,
	})
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Fields(string(output)) {
		start, lasting, _ := strings.Cut(line, ",")
		if at, err := strconv.ParseFloat(start, 64); err == nil {
			length, _ := strconv.ParseFloat(strings.TrimSuffix(lasting, ","), 64)
			seconds, readable = max(seconds, at+length), true
		}
	}
	return seconds, readable
}

// sameTitle compares the start of a file name with a title. yt-dlp replaces characters
// a name cannot have, and cuts a long one, so only letters and digits count. The owner may
// have added something to it.
func sameTitle(name, title string) bool {
	have, want := letters(name), letters(title)
	startsWith := func(text, start []rune) bool {
		return len(text) >= len(start) && slices.EqualFunc(text[:len(start)], start, func(a, b rune) bool {
			return a == b || a == marked || b == marked
		})
	}
	return startsWith(have, want) || utf8.RuneCountInString(name) >= leastTitle/2 && len(have) > 0 && startsWith(want, have)
}

// marked stands for a letter that is written together with a mark, such as й. Some disks
// give it back in two parts, and it then passes for any one letter.
const marked = '\u0300'

func letters(text string) []rune {
	var all []rune
	for _, char := range text {
		last := len(all) - 1
		switch {
		case unicode.Is(unicode.Mn, char) && last >= 0:
			all[last] = marked
		case last >= 0 && joinedSyllable(all[last], char) != 0:
			all[last] = joinedSyllable(all[last], char)
		case unicode.IsLetter(char) || unicode.IsDigit(char):
			all = append(all, unicode.ToLower(char))
		}
	}
	return all
}

// joinedSyllable puts the parts of a Korean syllable together again, the way Unicode
// numbers them, or returns zero for anything else.
func joinedSyllable(first, second rune) rune {
	const (
		syllables, leads, vowels, tails = 0xAC00, 0x1100, 0x1161, 0x11A7
		vowelCount, tailCount           = 21, 28
	)
	switch {
	case first >= leads && first < leads+19 && second >= vowels && second < vowels+vowelCount:
		return syllables + ((first-leads)*vowelCount+second-vowels)*tailCount
	case first >= syllables && first < syllables+11172 && (first-syllables)%tailCount == 0 && second > tails && second < tails+tailCount:
		return first + second - tails
	}
	return 0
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
