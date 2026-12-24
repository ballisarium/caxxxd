package ytdlp_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	folder := t.TempDir()
	sound := func(extension, seconds string) string {
		t.Helper()
		path := filepath.Join(folder, "A song [ID_1-x] [MP3]"+extension)
		if output, err := exec.Command(ffmpeg, "-y", "-v", "error", "-f", "lavfi", "-i", "sine=d="+seconds, path).CombinedOutput(); err != nil {
			t.Fatalf("make %s: %v: %s", path, err, output)
		}
		return path
	}
	request := ytdlp.DownloadRequest{ID: "ID_1-x", Title: "A song", OutputDir: folder, Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatMP3}
	source := sound(".webm", "6")
	if found := ytdlp.FindPretenders(request, nil); len(found.Half) != 0 || !slices.Equal(found.Sources, []string{source}) {
		t.Fatalf("found %+v, want the one source", found)
	}
	result := sound(".mp3", "2")
	if path, ok := ytdlp.FinishedFile(request); !ok || path != result {
		t.Fatalf("found %q, want what its owner has cut", path)
	}
	ytdlp.MarkSource(source, true)
	if path, ok := ytdlp.FinishedFile(request); ok {
		t.Fatalf("%q was still being made out of the file next to it", path)
	}
	if found := ytdlp.FindPretenders(request, nil); !slices.Equal(found.Half, []string{result}) || len(found.Sources) != 0 {
		t.Fatalf("found %+v, want the short one alone", found)
	}
	if err := os.Truncate(result, 0); err != nil {
		t.Fatal(err)
	}
	if found := ytdlp.FindPretenders(request, nil); !slices.Equal(found.Half, []string{result}) {
		t.Fatalf("found %+v, want the empty one, which yt-dlp takes for whole", found)
	}
	copied := sound(".m4a", "6")
	if found := ytdlp.FindPretenders(request, nil); !slices.Equal(found.Half, []string{result}) || !slices.Equal(found.Sources, []string{copied}) {
		t.Fatalf("found %+v, want the empty one and the file of the owner next to it", found)
	}
	if err := os.Remove(copied); err != nil {
		t.Fatal(err)
	}
	// A whole one can have a copy next to it that its owner has made.
	sound(".mp3", "6")
	if path, ok := ytdlp.FinishedFile(request); !ok || path != result {
		t.Fatalf("found %q, want %q", path, result)
	}
	if found := ytdlp.FindPretenders(request, nil); len(found.Half)+len(found.Sources) != 0 {
		t.Fatalf("found %+v, want nothing", found)
	}
	// Some sites give the same ID to different items.
	request.Title = "Another one"
	if path, ok := ytdlp.FinishedFile(request); ok {
		t.Fatalf("%q was taken for another item with the same ID", path)
	}
}

func TestOnlyWhatIsBrokenIsLoadedAgain(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	folder := t.TempDir()
	picture, sound, broken := filepath.Join(folder, "a.f1.mp4"), filepath.Join(folder, "a.f2.m4a"), filepath.Join(folder, "a.f3.m4a")
	if output, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc=d=1:s=64x64", "-f", "lavfi", "-i", "sine=d=1",
		"-map", "0", picture, "-map", "1", sound).CombinedOutput(); err != nil {
		t.Fatalf("make the parts: %v: %s", err, output)
	}
	if err := os.WriteFile(broken, []byte("<html>not a song</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if found := ytdlp.Broken([]string{picture, broken}); !slices.Equal(found, []string{broken}) {
		t.Fatalf("broken: %q, want the page alone", found)
	}
	if found := ytdlp.Broken([]string{picture, sound}); len(found) != 2 {
		t.Fatalf("broken: %q, want both when nothing tells which one it is", found)
	}
}

func TestANameIsKnownInEveryFormADiskGivesIt(t *testing.T) {
	for _, test := range []struct{ title, onDisk string }{
		{"\u0419\u043e\u0433\u0430 \u0438 caf\u00e9", "\u0418\u0306\u043e\u0433\u0430 \u0438 cafe\u0301"},
		{"\ubd04\ub0a0 \uac00", "\u1107\u1169\u11b7\u1102\u1161\u11af \u1100\u1161"},
	} {
		request := ytdlp.DownloadRequest{ID: "1", Title: test.title, OutputDir: t.TempDir(), Mode: domain.MediaModeAudio}
		end := " [1] [audio].m4a"
		path := filepath.Join(request.OutputDir, test.onDisk+end)
		if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
		if found, ok := ytdlp.FinishedFile(request); !ok || found != path {
			t.Errorf("%q is there and was not found", test.title)
		}
		if err := os.Rename(path, path+".part"); err != nil {
			t.Fatal(err)
		}
		if parts := ytdlp.UnfinishedFiles(filepath.Join(request.OutputDir, test.title+end)); !slices.Equal(parts, []string{path + ".part"}) {
			t.Errorf("the unfinished %q was not found: %q", test.title, parts)
		}
		request.Title = "Something else"
		if found, ok := ytdlp.FinishedFile(request); ok {
			t.Errorf("%q was taken for something else", found)
		}
	}
}

func TestAStreamOnItsWayIntoAnotherContainerIsNoResult(t *testing.T) {
	folder := t.TempDir()
	request := ytdlp.DownloadRequest{Mode: domain.MediaModeVideo, Container: domain.VideoContainerMKV, Playlist: true, OutputDir: folder}
	stream := filepath.Join(folder, "A film [1] [360p MKV].mp4")
	if path, others := ytdlp.ComparedFile(request, stream); path != "" || len(others.Sources) != 0 {
		t.Fatalf("found %q and %+v in an empty folder", path, others)
	}
	if err := os.WriteFile(stream, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, others := ytdlp.ComparedFile(request, stream); path != "" || !slices.Equal(others.Sources, []string{stream}) {
		t.Fatalf("found %q and %+v, want the owner's file to be kept out of it", path, others)
	}
	ytdlp.MarkSource(stream, false)
	if path, others := ytdlp.ComparedFile(request, stream); path != "" || len(others.Sources) != 0 {
		t.Fatalf("found %q and %+v, want yt-dlp to go on from its own file", path, others)
	}
	film := strings.TrimSuffix(stream, ".mp4") + ".mkv"
	if err := errors.Join(os.Remove(stream), os.WriteFile(stream, []byte("media"), 0o600), os.WriteFile(film, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if path, others := ytdlp.ComparedFile(request, stream); path != "" || !slices.Equal(others.Half, []string{film}) || !slices.Equal(others.Sources, []string{stream}) {
		t.Fatalf("found %q and %+v, want the empty film and the file of the owner next to it", path, others)
	}
	if err := os.WriteFile(film, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, _ := ytdlp.ComparedFile(request, stream); path != film {
		t.Fatalf("found %q, want %q", path, film)
	}
	// Another window saves the same film in the other container.
	for _, name := range []string{"B [2] [360p].mp4.part", "B [2] [360p].mkv.part", "B [2] [360p].f137.mp4.part"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("media"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{filepath.Join(folder, "B [2] [360p].f137.mp4.part"), filepath.Join(folder, "B [2] [360p].mkv.part")}
	if parts := ytdlp.UnfinishedFiles(filepath.Join(folder, "B [2] [360p].mkv")); !slices.Equal(parts, want) {
		t.Fatalf("unfinished: %q, want %q", parts, want)
	}
}
