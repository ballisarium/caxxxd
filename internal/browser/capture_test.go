package browser

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// respond lets a session see a media response the way the browser reports it.
func respond(s *Session, address, mime string, headers map[string]string) {
	params, _ := json.Marshal(map[string]any{"requestId": address, "type": "Fetch",
		"response": map[string]any{"url": address, "mimeType": mime, "status": 200, "headers": headers}})
	s.event(packet{Method: "Network.responseReceived", Params: params})
}

func sized(size int) map[string]string {
	return map[string]string{"Content-Length": strconv.Itoa(size)}
}

const playlistType = "application/vnd.apple.mpegurl"

func TestAMasterStandsForItsVariantsAndKeepsTheirMetadata(t *testing.T) {
	s := &Session{manifests: map[string]manifestEstimate{}}
	respond(s, "https://media.example.test/master.m3u8", playlistType, nil)
	respond(s, "https://media.example.test/video.m3u8", playlistType, nil)
	respond(s, "https://media.example.test/advert.mp4", "video/mp4", nil)
	s.manifests[s.items[0].url] = manifestEstimate{Variants: []manifestVariant{{URL: s.items[1].url, Bandwidth: 800000, Width: 1920, Height: 1080, Codecs: "avc1,mp4a"}}}
	s.manifests[s.items[1].url] = manifestEstimate{DurationSeconds: 120}
	s.applyManifestMetadata()
	items := s.Candidates()
	if len(items) != 2 || items[0].ID != s.items[0].ID || items[1].Kind != "MP4" {
		t.Fatalf("the list must have the master and the unrelated advertisement, not the variant: %+v", items)
	}
	if items[0].Duration != 120 || items[0].Height != 1080 || items[0].Codecs != "avc1,mp4a" {
		t.Fatal("variant metadata was not propagated to the captured resource")
	}
}

func TestCaptureRefreshRemovesObsoleteVariantMetadata(t *testing.T) {
	s := &Session{manifests: map[string]manifestEstimate{}}
	for _, name := range []string{"master", "high", "low"} {
		respond(s, "https://media.example.test/"+name+".m3u8", playlistType, nil)
	}
	s.manifests[s.items[0].url] = manifestEstimate{Variants: []manifestVariant{{URL: s.items[1].url, Width: 1920, Height: 1080, Bandwidth: 800000}, {URL: s.items[2].url, Width: 1280, Height: 720, Bandwidth: 400000}}}
	s.manifests[s.items[1].url] = manifestEstimate{DurationSeconds: 120}
	s.manifests[s.items[2].url] = manifestEstimate{DurationSeconds: 120}
	s.applyManifestMetadata()
	s.manifests[s.items[0].url] = manifestEstimate{Variants: []manifestVariant{{URL: s.items[2].url, Width: 1280, Height: 720, Bandwidth: 400000}}}
	s.applyManifestMetadata()
	if s.items[0].Height != 720 || s.items[0].Size != 6000000 || s.items[1].Height != 0 {
		t.Fatal("refreshed manifest retained obsolete resolution or size")
	}
	if items := s.Candidates(); len(items) != 2 || items[0].ID != s.items[0].ID && items[1].ID != s.items[0].ID {
		t.Fatalf("a playlist the master no longer names must be listed again: %+v", items)
	}
}

func TestCaptureUsesFullRangeSizeAndKeepsSelectionStable(t *testing.T) {
	s := &Session{requests: make(map[string]request)}
	for _, response := range []string{
		`{"requestId":"small","response":{"url":"https://media.example.test/small.mp4","mimeType":"video/mp4","status":200,"headers":{"Content-Length":"100"}}}`,
		`{"requestId":"large","response":{"url":"https://media.example.test/large.mp4","mimeType":"video/mp4","status":206,"headers":{"content-length":"10","content-range":"bytes 0-9/9000"}}}`,
		`{"requestId":"playlist","response":{"url":"https://media.example.test/master.m3u8","mimeType":"application/vnd.apple.mpegurl","status":200,"headers":{"Content-Length":"40"}}}`,
		`{"requestId":"overflow","response":{"url":"https://media.example.test/overflow.mp4","mimeType":"video/mp4","status":200,"headers":{"Content-Length":"900000000000000000000000"}}}`,
	} {
		s.event(packet{Method: "Network.responseReceived", Params: json.RawMessage(response)})
	}
	items := s.Candidates()
	if len(items) != 4 || items[0].Host != "media.example.test" {
		t.Fatal("media candidates missing")
	}
	// The full resource total, not the fetched range or playlist text, orders files.
	if items[0].Kind != "MP4" || items[0].Size != 9000 || items[0].ID != 1 || items[1].Size != 100 || items[2].Size != 0 || items[3].Size != 0 {
		t.Fatal("expected full file sizes in descending order with stable selection IDs")
	}
}

func TestCaptureKeepsPlayableResourcesAndHidesAddresses(t *testing.T) {
	s := &Session{}
	for _, item := range []struct{ url, mime string }{
		{"https://media.example.test/watch", "application/vnd.apple.mpegurl"},
		{"https://media.example.test/other", "video/\x1b[2J"},
		{"https://media.example.test/clip.mp4", "video/mp4"},
		{"https://media.example.test/part.m4s", "video/mp4"},
		{"https://media.example.test/part.ts", "video/mp2t"},
		{"https://media.example.test/watch", "application/vnd.apple.mpegurl"},
	} {
		respond(s, item.url, item.mime, nil)
	}
	items := s.Candidates()
	if len(items) != 3 || items[0].Kind != "HLS" || items[1].Kind != "VIDEO" || items[2].Kind != "MP4" {
		t.Fatal("expected a playlist and two safe file labels, without fragments or duplicates")
	}
	if items[0].Host != "media.example.test" {
		t.Fatal("expected a host-only display label")
	}
}

func TestBrowserStartupFailureRemovesPrivateProfile(t *testing.T) {
	directory := t.TempDir()
	_, err := (Launcher{Binary: filepath.Join(directory, "missing-browser"), TempDir: directory}).Start(context.Background(), "https://example.test/")
	if err == nil {
		t.Fatal("missing browser must fail")
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatal("failed startup left its temporary profile behind")
	}
}

func TestPiecesOfAStreamAreNotOfferedAsFiles(t *testing.T) {
	const at = "https://media.example.test/"
	playlists := map[string]string{
		"HLS": "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:4,\npart1.mp4\n#EXT-X-PART:DURATION=1,URI=\"part2.mp4?n=2\"\n",
		"DASH": `<MPD mediaPresentationDuration="PT8S"><Period><BaseURL>/</BaseURL><AdaptationSet contentType="video">
			<SegmentTemplate media="$RepresentationID$$Number%01d$.mp4" initialization="init.mp4"/><Representation id="part" bandwidth="900"/></AdaptationSet></Period></MPD>`,
	}
	for kind, body := range playlists {
		for _, order := range [][]string{{"playlist", "init.mp4", "part1.mp4", "part2.mp4?n=2"}, {"part1.mp4", "init.mp4", "playlist", "part2.mp4?n=2"}} {
			s := &Session{}
			for _, name := range order {
				if name == "playlist" {
					respond(s, at+name, map[string]string{"HLS": playlistType, "DASH": "application/dash+xml"}[kind], nil)
					s.learn(at+name, manifestSize(at+name, kind, body))
					continue
				}
				respond(s, at+name, "video/mp4", sized(700_000))
			}
			respond(s, at+"advert.mp4", "video/mp4", sized(5_000_000))
			items := s.Candidates()
			if len(items) != 2 || items[0].Kind != kind || items[1].Size != 5_000_000 {
				t.Errorf("%s seen as %v is listed as %+v", kind, order, items)
			}
		}
	}
}

func TestOneFileInManyRequestsIsOneRow(t *testing.T) {
	const film = "https://media.example.test/film.mp4"
	s := &Session{}
	respond(s, film+"?token=old&rn=1", "video/mp4", sized(9000))
	respond(s, film+"?token=new&rn=2", "video/mp4", sized(9000))
	respond(s, film+"?id=another", "video/mp4", sized(8000))
	respond(s, film+"?id=unknown", "video/mp4", nil)
	items := s.Candidates()
	if len(items) != 3 || items[0].ID != 0 || s.items[0].url != film+"?token=new&rn=2" {
		t.Fatalf("one file must be one row with its latest address: %+v", items)
	}

	// The same goes for a playlist the page asks for again with a new token.
	body := "#EXTM3U\n#EXTINF:4,\npart1.ts\n#EXT-X-ENDLIST\n"
	s = &Session{}
	for _, address := range []string{"https://a.test/film.m3u8?token=old", "https://a.test/film.m3u8?token=new", "https://b.test/film.m3u8?token=new"} {
		respond(s, address, playlistType, nil)
		s.learn(address, manifestSize(address, "HLS", body))
	}
	if items := s.Candidates(); len(items) != 2 || items[0].ID != 0 || s.items[0].url != "https://a.test/film.m3u8?token=new" {
		t.Fatalf("one playlist must be one row with its latest address: %+v", items)
	}
}

func TestAFullListMakesRoomForTheFilm(t *testing.T) {
	s := connected(t, answerLikeABrowser)
	respond(s, "https://media.example.test/queued.mp3", "audio/mpeg", sized(10))
	if _, err := s.Prepare(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	for i := range maxResources + 30 {
		respond(s, "https://media.example.test/sound"+strconv.Itoa(i)+".mp3", "audio/mpeg", sized(2000+i))
	}
	respond(s, "https://media.example.test/film.mp4", "video/mp4", sized(5_000_000))
	items := s.Candidates()
	if len(items) != maxResources || items[0].Kind != "MP4" {
		t.Fatalf("%d resources, the first is %+v", len(items), items[0])
	}
	if selected, err := s.Prepare(t.Context(), items[0].ID); err != nil || selected.URL != "https://media.example.test/film.mp4" {
		t.Fatalf("Prepare() = %v", err)
	}
	if selected, err := s.Prepare(t.Context(), 0); err != nil || selected.URL != "https://media.example.test/queued.mp3" {
		t.Fatalf("what waits in the queue must not make way: %v", err)
	}
}

func TestAnUntypedPlaylistIsFoundByItsText(t *testing.T) {
	s := connected(t, func(command packet) []packet {
		body := "just some text"
		if strings.Contains(string(command.Params), "/list") {
			body = "#EXTM3U\n#EXTINF:4,\nseg0\n#EXT-X-ENDLIST\n"
		}
		result, _ := json.Marshal(map[string]any{"body": body})
		return []packet{{ID: command.ID, Result: result}}
	})
	for _, name := range []string{"text", "list"} {
		address := "https://media.example.test/" + name
		respond(s, address, "text/plain", nil)
		s.event(packet{Method: "Network.loadingFinished", Params: json.RawMessage(`{"requestId":"` + address + `"}`)})
	}
	eventually(t, "the playlist was read", func() bool { return len(s.Candidates()) > 0 })
	respond(s, "https://media.example.test/seg0", "video/mp4", sized(50_000))
	if items := s.Candidates(); len(items) != 1 || items[0].Kind != "HLS" || items[0].Duration != 4 {
		t.Fatalf("only the playlist must be listed: %+v", items)
	}
}
