package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/ballisarium/caxxxd/internal/ui"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// playlistRun is what one run of yt-dlp made of a playlist.
type playlistRun struct {
	item     ytdlp.Item
	previews map[string]bool
	files    []string

	// reached is as far as the bar has got. An item made of two streams counts
	// from zero twice, and the bar of the whole list must not go back for it.
	reached float64
}

// next moves on to another item.
func (r *playlistRun) next(item ytdlp.Item) {
	r.item = item
	r.reached = 0
}

// saved counts a finished file.
func (r *playlistRun) saved(path string) {
	if r.item.Preview {
		if r.previews == nil {
			r.previews = map[string]bool{}
		}
		r.previews[path] = true
	}
	r.files = append(r.files, path)
}

// sample turns the progress of one item into that of the whole list. The title
// comes last, where a narrow window cuts it rather than the numbers.
func (r *playlistRun) sample(part ui.Sample) ui.Sample {
	if r.item.Index == 0 {
		return ui.Sample{Detail: "Looking up the first item"}
	}

	position := fmt.Sprintf("item %d", r.item.Index)
	if r.item.Total > 0 {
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

// verify keeps the files that are really there.
func (r *playlistRun) verify() {
	present := r.files[:0]
	for _, path := range r.files {
		if fileDelivered(path) {
			present = append(present, path)
		}
	}
	r.files = present
}

// folders groups the files by where they are, in the order they were saved. A
// list of lists has a folder for each. A file saved twice is counted once.
func (r *playlistRun) folders() (order []string, files map[string][]string) {
	files = map[string][]string{}
	counted := map[string]bool{}
	for _, path := range r.files {
		if counted[path] {
			continue
		}
		counted[path] = true
		folder := filepath.Dir(path)
		if files[folder] == nil {
			order = append(order, folder)
		}
		files[folder] = append(files[folder], path)
	}
	return order, files
}

// fileCount is how many files there are, which is fewer than the items that were
// saved when the list repeats itself.
func (r *playlistRun) fileCount() int {
	count := 0
	_, files := r.folders()
	for _, paths := range files {
		count += len(paths)
	}
	return count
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

// playlistShort reports whether something of the list is known to be missing.
func (a *App) playlistShort() bool {
	return !a.info.Nested && len(a.playlist.files) < a.info.Items
}

// savedLabel says how much of the list is on disk, against how much there is
// when that is known.
func (a *App) savedLabel() string {
	if a.info.Nested {
		return counted(a.playlist.fileCount(), "file")
	}
	return fmt.Sprintf("%d of %s", len(a.playlist.files), counted(a.info.Items, "item"))
}

// completedLabel names what has just been downloaded.
func (a *App) completedLabel() string {
	if !a.info.Playlist {
		return filepath.Base(a.completedPath)
	}
	label := a.info.Title + " · " + counted(a.playlist.fileCount(), "file")
	if previews := a.playlist.previewCount(); previews > 0 {
		label += fmt.Sprintf(", %d of them short previews", previews)
	}
	return label
}

// playlistFolder is where to look for the files: their own folder, or the
// destination when a list of lists left several.
func (a *App) playlistFolder() string {
	folders, _ := a.playlist.folders()
	if len(folders) == 1 {
		return folders[0]
	}
	return a.outputDir
}

// playlistFields is what the result of a playlist shows.
func (a *App) playlistFields() []ui.Field {
	folders, files := a.playlist.folders()
	var size int64
	for _, folder := range folders {
		size += sizeOf(files[folder])
	}
	summary := counted(a.playlist.fileCount(), "file") + " · " + ui.FormatBytes(size)
	if len(folders) > 1 {
		summary += " · " + counted(len(folders), "folder")
	}

	fields := []ui.Field{
		{Label: "Saved", Value: summary},
		{Label: "Folder", Value: collapseHome(a.playlistFolder(), a.options.Home)},
	}
	if note := previewNote(a.playlist.previewCount()); note != "" {
		fields = append(fields, ui.Field{Label: "Previews", Value: note, Whole: true})
	}
	return fields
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
const previewReason = "The site keeps the full track for subscribers. If you are one, choose your signed-in browser with caxxxd --cookies."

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

// reportPartial says what of a playlist was saved and offers to go on. One item
// that is gone must not hide the others, nor pass unnoticed among them.
func (a *App) reportPartial() (stage, error) {
	reason := "yt-dlp reported no error for the rest"
	if slices.ContainsFunc(a.logs, reportsError) {
		reason = "the details say why the rest is missing"
	}
	next, err := a.reportFailure(Failure{
		Category: FailurePartial,
		NextStep: a.savedLabel() + " saved, and " + reason + ". Look in " +
			collapseHome(a.playlistFolder(), a.options.Home) +
			". Trying again keeps what is there and asks for the rest once more.",
	},
		recovery{"Try again", "fetch what is missing", stageDownload},
		recovery{"Keep what was saved", "go on without the rest", stageResult},
		recovery{"Change something", "go back to the review", stageReview},
	)
	if err == nil && next == stageResult {
		return a.reportSuccess("Saved in part")
	}
	return next, err
}
