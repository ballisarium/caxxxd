package app

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// playlistRun is what has become of a playlist. It outlives a run of yt-dlp, so that
// going on asks only for what is still missing.
type playlistRun struct {
	// choice is what the files were made with. Another one makes other files.
	choice string
	// nested means that the places and totals below are those of a list inside the
	// list, which say nothing about the whole.
	nested bool
	item   ytdlp.Item

	// done names the items that have their file, the way yt-dlp's own list of
	// downloaded items does, and at says where in the list they are.
	done map[string]bool
	at   map[int]bool
	// there are the files that were on disk before.
	there []string
	files []string
	// trouble is what yt-dlp said about an item, by its ID, or by its place when it
	// was already being downloaded.
	trouble   map[string]string
	troubleAt map[int]string
	// streaming are the items that were left out because they are live, by ID.
	streaming map[string]bool
	// unlisted are the items of the lists in a list that have one of these. The list
	// itself does not name them.
	unlisted []innerLost

	previews map[string]bool
	// stopped says that the user ended the last run before it was through.
	stopped bool

	// reached is as far as the bar has got. An item made of two streams counts
	// from zero twice, and the bar of the whole list must not go back for it.
	reached float64
}

// begin prepares for a run and names the items it can leave out. finished are the
// files that are on disk already, by the place of their item.
func (r *playlistRun) begin(entries []ytdlp.Entry, nested bool, choice string, finished map[int]string) (skip []string) {
	if r.choice != choice || r.done == nil {
		*r = playlistRun{choice: choice, nested: nested, done: map[string]bool{}, at: map[int]bool{}}
	}
	r.item, r.reached, r.there, r.stopped = ytdlp.Item{}, 0, nil, false
	r.trouble, r.troubleAt, r.streaming, r.unlisted = map[string]string{}, map[int]string{}, map[string]bool{}, nil

	counted := r.filesCounted()
	for _, entry := range entries {
		path, onDisk := finished[entry.Position]
		if onDisk && counted.add(path) {
			r.there = append(r.there, path)
		}
		if onDisk || r.has(entry) {
			r.at[entry.Position] = true
			if entry.ID != "" && entry.Site != "" {
				r.done[ytdlp.ArchiveLine(entry.Site, entry.ID)] = true
			}
		}
	}
	skip = slices.Sorted(maps.Keys(r.done))
	if nested {
		// These are known by their files, and the same item in another list has none yet.
		skip = slices.DeleteFunc(skip, func(line string) bool {
			_, id, _ := strings.Cut(line, " ")
			return ytdlp.PlainID(id)
		})
	}
	return skip
}

// alreadyInside counts the files the lists in a list have already.
func (r *playlistRun) alreadyInside(files []ytdlp.InnerFile) {
	counted := r.filesCounted()
	for _, file := range files {
		if counted.add(file.Path) {
			r.there = append(r.there, file.Path)
		}
	}
}

// pathSet knows a file under every form a disk gives its name in. Some take a letter that
// is written with a mark apart. The files are kept by what else is in their names.
type pathSet map[string][]string

func (s pathSet) add(path string) (added bool) {
	key := strings.Map(func(char rune) rune {
		if char > unicode.MaxASCII || unicode.IsLetter(char) {
			return -1
		}
		return char
	}, path)
	if slices.ContainsFunc(s[key], func(other string) bool { return other == path || sameFile(other, path) }) {
		return false
	}
	s[key] = append(s[key], path)
	return true
}

func (r *playlistRun) filesCounted() pathSet {
	counted := pathSet{}
	for _, path := range slices.Concat(r.files, r.there) {
		counted.add(path)
	}
	return counted
}

// has reports whether the item has its file. A list can name one item twice.
func (r *playlistRun) has(entry ytdlp.Entry) bool {
	return !r.nested && r.at[entry.Position] || entry.ID != "" && r.done[ytdlp.ArchiveLine(entry.Site, entry.ID)]
}

// complete reports whether every item has its file.
func (r *playlistRun) complete(entries []ytdlp.Entry) bool {
	return !r.nested && len(entries) > 0 && !slices.ContainsFunc(entries, func(entry ytdlp.Entry) bool { return !r.has(entry) })
}

// empty reports whether there is nothing to show for the list.
func (r *playlistRun) empty() bool { return len(r.done)+len(r.at)+len(r.there) == 0 }

// next moves on to another item.
func (r *playlistRun) next(item ytdlp.Item) {
	r.item = item
	r.reached = 0
}

// got counts the current item as done.
func (r *playlistRun) got() {
	if !r.nested && r.item.Position > 0 {
		r.at[r.item.Position] = true
	}
	if r.item.ID != "" && r.item.Site != "" {
		r.done[ytdlp.ArchiveLine(r.item.Site, r.item.ID)] = true
	}
	r.unlisted = slices.DeleteFunc(r.unlisted, func(item innerLost) bool { return item.list == listOf(r.item) && item.id == r.item.ID })
}

// innerLost is an item without a file in one of the lists in a list. Another of them can
// have the same item, with a file.
type innerLost struct {
	// list is empty when the item failed before yt-dlp said which one it is in.
	list, id, title string
}

func listOf(item ytdlp.Item) string { return cmp.Or(item.ListID, item.List) }

// lacks notes an item of a list in the list.
func (r *playlistRun) lacks(lost innerLost) {
	if r.nested && lost.id != "" && !slices.ContainsFunc(r.unlisted, func(other innerLost) bool { return other.list == lost.list && other.id == lost.id }) {
		r.unlisted = append(r.unlisted, lost)
	}
}

// saved counts a finished file.
func (r *playlistRun) saved(path string) {
	if !fileDelivered(path) {
		return
	}
	for _, other := range slices.Concat(r.files, r.there) {
		if other != path && strings.EqualFold(other, path) && sameFile(other, path) {
			// macOS takes both names for one file, and yt-dlp took it for this item.
			r.troubleAt[r.item.Position] = "ERROR: Its file would have the name of another one, but for capital letters"
			return
		}
	}
	r.got()
	if r.item.Preview {
		if r.previews == nil {
			r.previews = map[string]bool{}
		}
		r.previews[path] = true
	}
	if !slices.Contains(r.files, path) {
		r.files = append(r.files, path)
	}
}

func sameFile(first, second string) bool {
	one, err := os.Stat(first)
	if err != nil {
		return false
	}
	two, err := os.Stat(second)
	return err == nil && os.SameFile(one, two)
}

// liveInList is why a list does not save a stream that is live: it would wait for its end.
const liveInList = "It is live right now. Open it by itself to record it."

func (r *playlistRun) live(item ytdlp.Item) {
	if r.streaming != nil {
		r.streaming[item.ID] = true
		r.lacks(innerLost{listOf(item), item.ID, item.Title})
	}
}

func (r *playlistRun) onlyLive() bool { return r.empty() && len(r.streaming) > 0 }

// troubleWith is how yt-dlp starts an error about one item.
var troubleWith = regexp.MustCompile(`^ERROR: \[[^\]]+\] ([^:\s]+): `)

// hear remembers what went wrong with which item.
func (r *playlistRun) hear(line string) {
	match := troubleWith.FindStringSubmatch(line)
	switch {
	case !reportsError(line) || r.trouble == nil:
	case match != nil && match[1] != r.item.ID:
		r.trouble[match[1]] = line
		r.lacks(innerLost{id: match[1]})
	case match != nil || r.nested && r.item.ID != "":
		r.trouble[r.item.ID] = line
		r.lacks(innerLost{listOf(r.item), r.item.ID, r.item.Title})
	case r.item.Position > 0 && !r.nested:
		r.troubleAt[r.item.Position] = line
	}
}

// lost is an item of the list that has no file.
type lost struct {
	entry ytdlp.Entry
	// reason is why, in a few words. passing means that it can be different the
	// next time.
	reason  string
	passing bool
	// signIn means that the site may give it to someone it knows.
	signIn bool
	// live is an item that is left out for as long as it is live.
	live bool
}

// unexplained is the reason of an item that yt-dlp left out without a word.
const unexplained = "yt-dlp gave no reason"

// missing are the items without a file. Of a list of lists these are the ones yt-dlp
// has said something about.
func (r *playlistRun) missing(entries []ytdlp.Entry) []lost {
	if r.nested {
		lists := entries
		entries = nil
		for index, item := range r.unlisted {
			at := slices.IndexFunc(lists, func(list ytdlp.Entry) bool { return list.ID == item.id })
			if at >= 0 && item.title == "" {
				item.title = lists[at].Title
			}
			entries = append(entries, ytdlp.Entry{Position: index + 1, ID: item.id, Title: item.title})
		}
	}
	var all []lost
	for _, entry := range entries {
		if !r.nested && r.has(entry) {
			continue
		}
		item := lost{entry: entry, reason: unexplained, passing: true}
		if r.stopped {
			item.reason = "not downloaded yet"
		}
		line := r.trouble[entry.ID]
		if line == "" {
			line = r.troubleAt[entry.Position]
		}
		if r.streaming[entry.ID] {
			item.reason, item.passing, item.live = "live right now, open it by itself", false, true
		} else if line != "" {
			item.reason, item.passing, item.signIn = troubleLabel(line)
		} else if entry.Gone {
			item.reason, item.passing = "removed or private", false
		}
		all = append(all, item)
	}
	return all
}

// reasonsDiffer reports whether every item has failed, and not all of them for the same
// known reason. One error would then not speak for the list.
func (r *playlistRun) reasonsDiffer(entries []ytdlp.Entry) bool {
	missing := r.missing(entries)
	return len(missing) == len(entries) &&
		!slices.ContainsFunc(missing, func(item lost) bool { return item.reason == unexplained }) &&
		slices.ContainsFunc(missing, func(item lost) bool { return item.reason != missing[0].reason })
}

// troubleLabel puts an error of yt-dlp in a few words.
func troubleLabel(line string) (label string, passing, signIn bool) {
	failure := classifyDownloadError(errors.New(line), []string{line})
	switch failure.Category {
	case FailureTool:
		text := troubleWith.ReplaceAllString(line, "")
		return ytdlp.SafeDiagnostic(strings.TrimSpace(strings.TrimPrefix(text, "ERROR:"))), true, false
	case FailureNetwork, FailureTooMany, FailureRobot, FailureProcessing, FailureDiskFull, FailureNotStarted:
		passing = true
	}
	label = string(failure.Category)
	return lowerFirst(label), passing, failure.signInHelps()
}

// sample turns the progress of one item into that of the whole list. The title
// comes last, where a narrow window cuts it rather than the numbers.
func (r *playlistRun) sample(part ui.Sample) ui.Sample {
	if r.item.Index == 0 {
		return ui.Sample{Detail: "Looking up the first item"}
	}

	position := fmt.Sprintf("item %d", r.item.Index)
	switch {
	case r.nested:
		// The numbers are those of the inner list, so there is no bar for the whole.
		if r.item.Total > 0 {
			position = fmt.Sprintf("%d of %d", r.item.Index, r.item.Total)
		}
		if r.item.List != "" {
			position = r.item.List + " | " + position
		}
	case r.item.Total > 0:
		position = fmt.Sprintf("%d of %d", r.item.Index, r.item.Total)
		done := part.Fraction
		if !part.Known {
			done = 0
		}
		r.reached = max(r.reached, (float64(r.item.Index-1)+done)/float64(r.item.Total))
		part.Known, part.Fraction = true, min(r.reached, 1)
	}
	part.Detail = position + " | " + part.Detail
	if r.item.Title != "" {
		part.Detail += " | " + r.item.Title
	}
	return part
}

// folders groups the files by where they are, in the order they were saved. A
// list of lists has a folder for each.
func folders(paths []string) (order []string, files map[string][]string) {
	files = map[string][]string{}
	for _, path := range paths {
		folder := filepath.Dir(path)
		if files[folder] == nil {
			order = append(order, folder)
		}
		files[folder] = append(files[folder], path)
	}
	return order, files
}

func fileDelivered(path string) bool {
	file, err := os.Stat(path)
	return err == nil && file.Mode().IsRegular() && file.Size() > 0
}

// itemsLabel says how much there is in a playlist.
func itemsLabel(info ytdlp.MediaInfo) string {
	label := counted(info.Items, "item")
	if info.Nested {
		// Their own items are not known until yt-dlp opens them.
		return label + ", some of them playlists"
	}
	return label
}

func counted(number int, noun string) string {
	if number == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", number, noun)
}

// choiceKey tells apart the runs of a list that make different files.
func (a *App) choiceKey() string {
	return fmt.Sprint([]any{a.url, a.outputDir, a.mode, a.audioFormat, a.container, a.maxHeight})
}

// savedLabel says how much of the list is on disk, against how much there is
// when that is known.
func (a *App) savedLabel() string {
	if a.info.Nested {
		return counted(len(a.playlist.files), "file")
	}
	entries := a.entries()
	return fmt.Sprintf("%d of %s", len(entries)-len(a.playlist.missing(entries)), counted(len(entries), "item"))
}

// playlistFolder is where to look for the files: their own folder, or the
// destination when a list of lists left several.
func (a *App) playlistFolder() string {
	if folders, _ := folders(slices.Concat(a.playlist.files, a.playlist.there)); len(folders) == 1 {
		return folders[0]
	}
	return a.outputDir
}

func (r *playlistRun) previewCount() int {
	count := 0
	for path := range r.previews {
		if fileDelivered(path) {
			count++
		}
	}
	return count
}

func previewNote(count int) string {
	switch count {
	case 0:
		return ""
	case 1:
		return "1 is a short preview. " + previewReason
	default:
		return fmt.Sprintf("%d are short previews. %s", count, previewReason)
	}
}

// previewReason is why a site gives a preview and what can be done about it.
const previewReason = "The site keeps the full track for subscribers. If you are one, choose your signed-in browser under Browser cookies."

// previewOnly reports whether the site gives nothing but previews of an item.
func previewOnly(formats []ytdlp.Format) bool {
	for _, format := range formats {
		if !format.Preview {
			return false
		}
	}
	return len(formats) > 0
}

func sizeOf(paths []string) int64 {
	var size int64
	for _, path := range paths {
		if file, err := os.Stat(path); err == nil {
			size += file.Size()
		}
	}
	return size
}
