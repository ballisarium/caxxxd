package ytdlp_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

func TestAFinishedFileIsKnownByItsName(t *testing.T) {
	folder := t.TempDir()
	place := func(parts ...string) string {
		t.Helper()
		path := filepath.Join(append([]string{folder}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("media"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	video := []ytdlp.Format{{ID: "137", Width: 1080, Height: 1920}, {ID: "140"}}
	section := &domain.TimeRange{Start: 5, End: 15}

	for _, test := range []struct {
		name    string
		request ytdlp.DownloadRequest
		there   string
		others  []string
	}{
		{"sound", ytdlp.DownloadRequest{Mode: domain.MediaModeAudio}, "Another title [ID_1-x] [audio].opus",
			// Still to be converted, a preview, another item, another choice, and unfinished ones.
			[]string{"A [ID_1-x] [audio].webm", "A [ID_1-x] [audio preview].opus", "A [ID_2] [audio].opus", "A [ID_1-x] [MP3].mp3",
				"A [ID_1-x] [audio].temp.opus", "A [ID_1-x] [audio].opus.part", "A [ID_1-x] [audio] [5-15].opus"}},
		{"a clip", ytdlp.DownloadRequest{Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatMP3, Section: section},
			"A [ID_1-x] [MP3] [5-15].mp3", []string{"A [ID_1-x] [MP3] [5-16].mp3"}},
		{"a picture filmed upright", ytdlp.DownloadRequest{Mode: domain.MediaModeVideo, Container: domain.VideoContainerMKV, Streams: video},
			"A [ID_1-x] [1080p].mkv", []string{"A [ID_1-x] [1920p].mkv", "A [ID_1-x] [1080p].mp4", "A [ID_1-x] [1080p].f137.mp4"}},
		{"one combined stream", ytdlp.DownloadRequest{Mode: domain.MediaModeVideo, Container: domain.VideoContainerMP4, Streams: video[:1]},
			"A [ID_1-x] [1080p MP4].mp4", nil},
		{"chosen streams", ytdlp.DownloadRequest{Mode: domain.MediaModeVideo, VideoFormatID: "137", AudioFormatID: "140"},
			"A [ID_1-x] [format 137+140].mp4", nil},
		{"a transcript", ytdlp.DownloadRequest{Mode: domain.MediaModeSubtitles, Subtitles: []ytdlp.SubtitleTrack{{Language: "en", Automatic: true}}},
			"A [ID_1-x] [automatic].en.txt", []string{"A [ID_1-x].en.txt"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			folder = t.TempDir()
			request := test.request
			request.ID, request.OutputDir = "ID_1-x", folder
			for _, other := range test.others {
				place(other)
			}
			if path, ok := ytdlp.FinishedFile(request); ok {
				t.Fatalf("%q was taken for the finished file", path)
			}
			want := place(test.there)
			if path, ok := ytdlp.FinishedFile(request); !ok || path != want {
				t.Fatalf("found %q, want %q", path, want)
			}
		})
	}
}

func TestFinishedItemsOfAListAreFound(t *testing.T) {
	folder := t.TempDir()
	list := filepath.Join(folder, "An EP [p1]")
	if err := os.MkdirAll(list, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"One [1] [audio].opus", "Two [2] [audio].webm"} {
		if err := os.WriteFile(filepath.Join(list, name), []byte("media"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	request := ytdlp.DownloadRequest{Mode: domain.MediaModeAudio, Playlist: true, ID: "p1", OutputDir: folder}
	items := []ytdlp.Entry{{Position: 1, ID: "1", Site: "Soundcloud"}, {Position: 2, ID: "2", Site: "Soundcloud"}}
	found := ytdlp.FinishedItems(request, items)
	if len(found) != 1 || found[1] != filepath.Join(list, "One [1] [audio].opus") {
		t.Fatalf("found %v, want the first item alone", found)
	}
	if line := ytdlp.ArchiveLine(items[0].Site, items[0].ID); line != "soundcloud 1" {
		t.Fatalf("yt-dlp would not know the item as %q", line)
	}
	numbered := filepath.Join(list, "02 Two [2] [audio].opus")
	if err := os.WriteFile(numbered, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	if found := ytdlp.FinishedItems(request, items); len(found) != 2 || found[2] != numbered {
		t.Fatalf("found %v, want the numbered track of the album as well", found)
	}
	request.Mode = domain.MediaModeVideo
	if found := ytdlp.FinishedItems(request, items); len(found) != 0 {
		t.Fatalf("a video of any size was taken for the wanted one: %v", found)
	}
}

func TestAHalfMadeFileIsNotTakenForTheResult(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"A song [ID_1-x] [MP3].webm", "A song [ID_1-x] [MP3].mp3"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	request := ytdlp.DownloadRequest{ID: "ID_1-x", Title: "A song", OutputDir: folder, Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatMP3}
	if path, ok := ytdlp.FinishedFile(request); ok {
		t.Fatalf("%q was still being made out of the file next to it", path)
	}
	if half := ytdlp.HalfMade(request, nil); len(half) != 1 || filepath.Ext(half[0]) != ".mp3" {
		t.Fatalf("HalfMade() = %q", half)
	}
	if err := os.Remove(filepath.Join(folder, "A song [ID_1-x] [MP3].webm")); err != nil {
		t.Fatal(err)
	}
	if _, ok := ytdlp.FinishedFile(request); !ok {
		t.Fatal("the finished file was not recognised")
	}
	// Some sites give the same ID to different items.
	request.Title = "Another one"
	if path, ok := ytdlp.FinishedFile(request); ok {
		t.Fatalf("%q was taken for another item with the same ID", path)
	}
}
