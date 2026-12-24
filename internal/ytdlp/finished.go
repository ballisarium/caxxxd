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

	"golang.org/x/sys/unix"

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

// Pretenders are the files yt-dlp would take for something they are not, or write over.
type Pretenders struct {
	// Half have the name of a result and are none: caxxxd or the Mac went down while they
	// were made out of what lies next to them. Some have nothing in them yet.
	Half []string
	// Sources have the name of what a result is made out of, and no result next to them.
	// yt-dlp makes one out of such a file and then removes it, whoever it belongs to.
	Sources []string
	// Pictures have the name yt-dlp gives the cover, which it removes once it is inside
	// the file.
	Pictures []string
}

// Add puts the files of others to these.
func (p *Pretenders) Add(others Pretenders) {
	p.Half = append(p.Half, others.Half...)
	p.Sources = append(p.Sources, others.Sources...)
	p.Pictures = append(p.Pictures, others.Pictures...)
}

// FindPretenders looks for them where the files of the request go. Those in the lists of
// a list come from InnerFiles.
func FindPretenders(request DownloadRequest, items []Entry) (found Pretenders) {
	if request.Playlist {
		request.eachInList(items, func(_ Entry, files itemFiles) { found.Add(files.Pretenders) })
	} else if entries, err := os.ReadDir(request.OutputDir); err == nil {
		found = finished(request, request.OutputDir, entries, request.itemID()).Pretenders
	}
	return found
}

// Beside are the files next to this one that a new one in its place would use up.
func Beside(request DownloadRequest, path string) (found Pretenders) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return found
	}
	for _, other := range beside(path, entries, isMedia) {
		if !IsSource(other) {
			found.Sources = append(found.Sources, other)
		}
	}
	if request.loadsPicture() {
		found.Pictures = beside(path, entries, IsPictureName)
	}
	return found
}

// beside are the other files of a kind with the name of this one.
func beside(path string, entries []os.DirEntry, kind func(name string) bool) []string {
	folder, name := filepath.Split(path)
	var others []string
	for _, entry := range entries {
		if entry.Name() != name && kind(entry.Name()) && stem(entry.Name()) == stem(name) {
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

// IsPictureName reports whether a file is called like a picture, in any of the forms a
// site has a cover in.
func IsPictureName(name string) bool {
	return pictureFiles[strings.ToLower(filepath.Ext(name))]
}

var pictureFiles = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".image": true, ".avif": true, ".gif": true}

// loadsPicture reports whether yt-dlp saves a picture under the name of the sound file.
func (request DownloadRequest) loadsPicture() bool {
	return request.Mode == domain.MediaModeAudio && len(coverArgs(request, request.AudioFormat)) > 0
}

// sourceMark is on a file that was downloaded to make the result out of. yt-dlp goes on
// from it the next time. One without the mark may be the owner's.
const (
	sourceMark  = "caxxxd.source"
	sourceKept  = "1"
	sourceInUse = "2"
)

// MarkSource says that the file is caxxxd's own. While the result is made out of it, what
// has the name of the result can be a half of one, also after caxxxd was killed.
func MarkSource(path string, inUse bool) {
	state := sourceKept
	if inUse {
		state = sourceInUse
	}
	// A disk that keeps no marks leaves it one that may be the owner's.
	_ = unix.Setxattr(path, sourceMark, []byte(state), 0)
}

func sourceState(path string) string {
	state := make([]byte, 1)
	if size, err := unix.Getxattr(path, sourceMark, state); err != nil || size != 1 {
		return ""
	}
	return string(state)
}

// IsSource reports whether caxxxd has downloaded the file to make a result out of it.
func IsSource(path string) bool { return sourceState(path) != "" }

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

// InnerFile is a file that an item of a list inside the list has. The same item can be in
// several of them, and gets a file in each.
type InnerFile struct {
	// List is empty where the folders do not say which list they belong to.
	List, ID, Path string
}

// InnerFiles finds the files that lists in a list have already, which is known by their
// folders, and the pretenders among them. A list does not say what is in the lists it
// holds, so items are known by the names of the files. For a video these are the files
// that may be the wanted ones.
func InnerFiles(request DownloadRequest, lists []Entry) (there []InnerFile, others Pretenders) {
	folders, err := os.ReadDir(request.OutputDir)
	if err != nil {
		return nil, others
	}
	// Some items lie on the page itself, and not in a list of their own.
	known := map[string]bool{request.itemID(): true}
	for _, list := range lists {
		known[cmp.Or(list.ID, list.Page)] = true
	}
	for _, folder := range folders {
		if match := listAtEnd.FindStringSubmatch(folder.Name()); !folder.IsDir() || match == nil || !known[match[1]] {
			continue
		}
		path := filepath.Join(request.OutputDir, folder.Name())
		files, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		for _, file := range files {
			for _, id := range idsIn(file.Name()) {
				if request.Mode == domain.MediaModeVideo {
					if videoFiles[strings.ToLower(filepath.Ext(file.Name()))] {
						there = append(there, request.InnerFile(id, filepath.Join(path, file.Name())))
					}
					continue
				}
				if seen[id] || request.Mode != domain.MediaModeAudio {
					continue
				}
				seen[id] = true
				found := finished(request, path, files, id)
				others.Add(found.Pretenders)
				if found.whole != "" {
					there = append(there, request.InnerFile(id, found.whole))
				}
			}
		}
	}
	return there, others
}

// InnerFile is the file of an item, with the list its folder stands for.
func (request DownloadRequest) InnerFile(id, path string) InnerFile {
	file := InnerFile{ID: id, Path: path}
	if match := listAtEnd.FindStringSubmatch(filepath.Base(filepath.Dir(path))); match != nil && !request.anonymous() {
		file.List = match[1]
	}
	return file
}

var (
	listAtEnd  = regexp.MustCompile(` \[([A-Za-z0-9_.-]+)\]$`)
	inBrackets = regexp.MustCompile(` \[([A-Za-z0-9_.-]+)\]`)
)

// idsIn are the parts of a file name that can be the ID of the item: what is in brackets
// with more brackets after it. A title can have some of its own.
func idsIn(name string) []string {
	var ids []string
	for _, at := range inBrackets.FindAllStringSubmatchIndex(name, -1) {
		if strings.HasPrefix(name[at[1]:], " [") {
			ids = append(ids, name[at[2]:at[3]])
		}
	}
	return ids
}

// PlainID reports whether an ID is the same in the name of a file.
func PlainID(id string) bool { return plainID.MatchString(id) }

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

// ComparedFile is the file an item would get, if it is there. A combined stream is
// announced under the name it has before it is put into the container that was chosen. A
// file with that name is no result, and tells whether the one next to it is whole.
func ComparedFile(request DownloadRequest, announced string) (path string, others Pretenders) {
	there := func(name string) bool {
		file, err := os.Stat(name)
		return err == nil && file.Mode().IsRegular()
	}
	empty := func(name string) bool {
		file, err := os.Stat(name)
		return err == nil && file.Size() == 0
	}
	result := announced
	if container, err := containerName(request.Container); err == nil {
		result = stem(announced) + "." + container
	}
	if there(result) {
		if !empty(result) && (result == announced || !endsBefore(result, announced, false)) {
			return result, others
		}
		others.Half = []string{result}
	}
	if result != announced && there(announced) && !IsSource(announced) {
		others.Sources = []string{announced}
	}
	return "", others
}

var videoFiles = map[string]bool{".mkv": true, ".mp4": true, ".webm": true, ".mov": true, ".flv": true, ".ts": true}

// itemFiles is what a folder has of an item: the finished file, and what passes for a
// part of it.
type itemFiles struct {
	whole string
	Pretenders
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
		// killed means that caxxxd did not live to clear away what it had loaded.
		killed bool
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
		picture := IsPictureName(name) && request.loadsPicture()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(stem(name), end) || !result && !picture && !(isMedia(name) && request.converted()) {
			continue
		}
		file, err := os.Stat(filepath.Join(folder, name))
		if err != nil || !file.Mode().IsRegular() || file.Size() == 0 && !result {
			continue
		}
		path := filepath.Join(folder, name)
		if !request.Playlist && !sameTitle(strings.TrimSuffix(stem(name), end), request.Title) {
			// Another site has an item with this ID.
			continue
		}
		switch {
		case picture:
			found.Pictures = append(found.Pictures, path)
			continue
		case !result:
			state := sourceState(path)
			if killed = killed || state == sourceInUse; state == "" {
				found.Sources = append(found.Sources, path)
			}
			continue
		}
		if file.Size() == 0 || request.halfMade(path, entries, extensions) {
			found.Half = append(found.Half, path)
		} else {
			results[stem(path)] = true
			matches = append(matches, match{path, file})
		}
	}
	found.Sources = slices.DeleteFunc(found.Sources, func(path string) bool { return results[stem(path)] })
	if killed || len(matches) > 0 {
		// It is the cover of that run, or none will come now.
		found.Pictures = nil
	}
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

// Makes names what the request puts on disk. Two requests with one name would write to
// the same files.
func (request DownloadRequest) Makes() string {
	name, _, ok := request.nameEnd(request.itemID())
	if !ok || request.Playlist {
		name = fmt.Sprint(request.itemID(), outputTemplate(request), request.MaxHeight, request.VideoFormatID, request.AudioFormatID, request.MuxedFormatID)
	}
	return strings.Join([]string{request.OutputDir, request.Site, name}, "\n")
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
// still lies next to it.
func (request DownloadRequest) halfMade(path string, entries []os.DirEntry, results []string) bool {
	return request.converted() && slices.ContainsFunc(beside(path, entries, isMedia), func(source string) bool {
		return !slices.Contains(results, strings.ToLower(filepath.Ext(source))) && endsBefore(path, source, request.Mode == domain.MediaModeAudio)
	})
}

// endsBefore reports whether caxxxd was killed while it made the result out of the
// source. Length and age alone say nothing: the owner may have cut the result, or made
// the other one out of it.
func endsBefore(result, source string, sound bool) bool {
	if sourceState(source) != sourceInUse {
		return false
	}
	until, readable := playedUntil(source, sound)
	if !readable {
		return false
	}
	end, ok := playedUntil(result, sound)
	return !ok || end < until-1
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

// Broken are the parts of an item that keep ffmpeg from making the result: those it can
// read nothing of, or all of them when that does not tell.
func Broken(parts []string) []string {
	unreadable := slices.DeleteFunc(slices.Clone(parts), func(path string) bool {
		_, sound := playedUntil(path, true)
		if sound {
			return true
		}
		_, picture := playedUntil(path, false)
		return picture
	})
	if len(unreadable) == 0 {
		return parts
	}
	return unreadable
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
