package ytdlp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestACoverWithAnOriginalIsKnownByItsAddress(t *testing.T) {
	const music = "https://yt3.googleusercontent.com/abc_DEF-1"
	for _, test := range []struct {
		name, thumbnails string
		original         bool
	}{
		{"Bandcamp", `[{"url":"https://f4.bcbits.com/img/a12_5.jpg"}]`, true},
		{"a song on YouTube Music, whose cover is listed before the still", `[{"url":"` + music + `=w544-h544-l90-rj","width":544,"height":544},{"url":"https://i.ytimg.com/vi/x/maxresdefault.jpg","width":1280,"height":720}]`, true},
		{"SoundCloud, where yt-dlp finds it", `[{"id":"t500x500","width":500,"height":500},{"id":"original","url":"https://i1.sndcdn.com/artworks-x-original.jpg"}]`, true},
		{"a still of a video", `[{"url":"https://example.test/still.jpg","width":1280,"height":720}]`, false},
		{"the picture of a channel", `[{"url":"` + music + `=s900-c-k-c0x00ffffff-no-rj","width":900,"height":900}]`, false},
	} {
		var raw RawInfo
		if err := json.Unmarshal([]byte(`{"thumbnails":`+test.thumbnails+`}`), &raw); err != nil {
			t.Fatal(err)
		}
		if cover := raw.cover(); !cover.Found || cover.Original != test.original || cover.Original == (cover.Width > 0) {
			t.Errorf("%s: %+v, want an original: %v", test.name, cover, test.original)
		}
	}
}

func TestTheSizeYouTubeClaimsIsNotRepeated(t *testing.T) {
	var raw RawInfo
	err := json.Unmarshal([]byte(`{"thumbnails":[{"url":"https://i.ytimg.com/vi_webp/x/maxresdefault.webp","width":1920,"height":1080}]}`), &raw)
	if cover := raw.cover(); err != nil || cover != (Cover{Found: true}) {
		t.Fatalf("%+v (%v), want a cover of a size nobody knows", cover, err)
	}
}

// The helper runs inside yt-dlp, so it is tried with the real one.
func TestYtdlpTakesTheOriginalOfACover(t *testing.T) {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		t.Skip("yt-dlp is not installed")
	}
	t.Setenv("TMPDIR", t.TempDir())
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/there_0.jpg":
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", "3000")
		case "/page_0.jpg":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "3000")
		case "/png_0.jpg", "/jpeg_0.jpg":
			// The server says what it has, and breaks off when it is asked for it.
			w.Header().Set("Content-Type", "image"+strings.TrimSuffix(r.URL.Path, "_0.jpg"))
			w.Header().Set("Content-Length", "3000")
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("\x89PNG"))
			}
		case "/png_5.jpg", "/jpeg_5.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("a small picture"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	known := originals
	defer func() { originals = known }()
	originals = []original{{`^(http://127\.0\.0\.1:\d+/\w+)_5\.jpg$`, `\1_0.jpg`}}

	order := func(cover string, limit string) string {
		t.Helper()
		item := filepath.Join(t.TempDir(), "item.json")
		err := os.WriteFile(item, []byte(`{"id":"1","title":"Song","extractor":"x","extractor_key":"X","url":"`+site.URL+`/x.mp3","ext":"mp3","thumbnails":[
			{"id":"cover","url":"`+site.URL+cover+`"},{"id":"still","url":"`+site.URL+`/still.jpg","width":1280,"height":720}]}`), 0o600)
		if err != nil {
			t.Fatal(err)
		}
		said, err := ExecOutputRunner{}.Output(t.Context(), "yt-dlp", "--ignore-config", "--simulate", "--load-info-json", item,
			"--use-postprocessor", originalHelper+":when=pre_process;limit="+limit, "--print", "%(thumbnails.:.id)j %(thumbnails.-1.ext)s")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(said)), "")
	}
	for _, test := range []struct{ name, cover, limit, wanted string }{
		{"an original", "/there_5.jpg", "0", `["still","cover","original"]png`},
		{"one too large for a song", "/there_5.jpg", "2000", `["still","cover"]NA`},
		{"none", "/missing_5.jpg", "0", `["still","cover"]NA`},
		{"a page in its place", "/page_5.jpg", "0", `["still","cover"]NA`},
		{"a cover of a server it does not know", "/other.jpg", "0", `["cover","still"]NA`},
	} {
		if got := order(test.cover, test.limit); got != test.wanted {
			t.Errorf("%s: %s, want %s", test.name, got, test.wanted)
		}
	}

	for _, kind := range []string{"png", "jpeg"} {
		folder := t.TempDir()
		item := filepath.Join(t.TempDir(), "item.json")
		if err := os.WriteFile(item, []byte(`{"id":"1","title":"Song","extractor":"x","extractor_key":"X","url":"`+site.URL+`/x.mp3","ext":"mp3",
			"thumbnails":[{"id":"cover","url":"`+site.URL+`/`+kind+`_5.jpg"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		args := append([]string{"--ignore-config", "--skip-download", "--write-thumbnail", "--load-info-json", item, "-P", folder, "-o", "Song.%(ext)s"},
			originalArgs(DownloadRequest{Site: "Bandcamp"}, 0)...)
		if _, err := (ExecOutputRunner{}).Output(t.Context(), "yt-dlp", args...); err != nil {
			t.Fatal(err)
		}
		if picture, err := os.ReadFile(filepath.Join(folder, "Song.jpg")); err != nil || string(picture) != "a small picture" {
			t.Errorf("after half of a %s there is no cover: %q, %v", kind, picture, err)
		}
		if left, err := os.ReadDir(folder); err != nil || len(left) != 1 {
			t.Errorf("half of a %s stays next to the cover: %v, %v", kind, left, err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "caxxxd-cover-*")); len(left) != 0 {
		t.Errorf("the helper stays behind: %q", left)
	}
}
