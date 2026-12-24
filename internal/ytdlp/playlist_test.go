package ytdlp_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/ballisarium/caxxxd/internal/domain"
	"github.com/ballisarium/caxxxd/internal/ytdlp"
)

// listRunner answers the lookup of a list and the closer look at its first item.
type listRunner struct {
	list, item []byte
	itemErr    error
	calls      [][]string
}

func (r *listRunner) Output(_ context.Context, _ string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, args)
	if slices.Contains(args, "--flat-playlist") {
		return r.list, nil
	}
	return r.item, r.itemErr
}

const listURL = "https://soundcloud.example/artist/sets/example-ep"

// otherList is from a site that is not known for sound alone.
const otherList = `{"_type":"playlist","id":"p","title":"Mix","extractor":"example:list","extractor_key":"ExampleList","entries":[
	{"_type":"url","ie_key":"Example","id":"1"},{"_type":"url","ie_key":"Example","id":"2"},{"_type":"url","ie_key":"Example","id":"3"}]}`

func TestFetchDescribesAPlaylist(t *testing.T) {
	runner := &listRunner{list: fixture(t, "playlist.json"), itemErr: errors.New("ERROR: not available from your location")}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if !info.Playlist || info.Items != 3 || info.Nested {
		t.Fatalf("Playlist = %v, Items = %d, Nested = %v; want a list of 3", info.Playlist, info.Items, info.Nested)
	}
	if info.Title != "Example EP" || info.Uploader != "Example Artist" || info.Platform != "Soundcloud" {
		t.Fatalf("described as %q by %q on %q", info.Title, info.Uploader, info.Platform)
	}
	if !info.SoundOnly || len(info.Formats) != 0 {
		t.Fatalf("SoundOnly = %v with %d formats, want sound and no formats", info.SoundOnly, len(info.Formats))
	}
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp was asked %d times, want 1: SoundCloud has nothing but sound", len(runner.calls))
	}
	assertContainsSequence(t, runner.calls[0], "--no-playlist")
}

func TestAPlaylistIsUsableWhenItsFirstItemIsGone(t *testing.T) {
	runner := &listRunner{list: []byte(otherList), itemErr: errors.New("ERROR: Private video")}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !info.Playlist || info.Items != 3 || info.SoundOnly {
		t.Fatalf("info = %+v, want a list nothing more is known of", info)
	}
}

func TestTheFirstItemSpeaksForTheOthers(t *testing.T) {
	runner := &listRunner{list: []byte(otherList), item: fixture(t, "playlist_sample.json")}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !info.Playlist || !info.SoundOnly || info.Platform != "Example" {
		t.Fatalf("info = %+v, want a list of sound", info)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("yt-dlp was asked %d times, want 2", len(runner.calls))
	}
	assertContainsSequence(t, runner.calls[1], "--playlist-items", "1")
}

func TestAListOfOneIsThatItem(t *testing.T) {
	runner := &listRunner{
		list: []byte(`{"_type":"playlist","id":"p","title":"Page","extractor_key":"Page","entries":[
			{"_type":"url","ie_key":"Soundcloud","id":"1","url":"https://soundcloud.example/artist/one"}]}`),
		item: fixture(t, "playlist_sample.json"),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if info.Playlist || info.Title != "One" || len(info.Formats) != 2 || !info.SoundOnly {
		t.Fatalf("info = %+v, want the item itself", info)
	}
	if want := (ytdlp.ListItem{Position: 1, ID: "1"}); info.ListItem != want {
		t.Fatalf("ListItem = %+v, want %+v", info.ListItem, want)
	}

	gone := errors.New("ERROR: Private video")
	runner.itemErr = gone
	if _, err := (ytdlp.Client{Binary: "yt-dlp", Runner: runner}).Fetch(context.Background(), listURL); !errors.Is(err, gone) {
		t.Fatalf("Fetch error = %v, want the reason the only item cannot be opened", err)
	}
}

func TestTheOnlyItemLeftIsFoundWhereItIs(t *testing.T) {
	// yt-dlp keeps the place of an item it could not read, and the address of the
	// next one need not carry the ID the item turns out to have.
	runner := &listRunner{
		list: []byte(`{"_type":"playlist","id":"p","title":"Page","extractor_key":"Page","entries":[
			null,{"_type":"url","ie_key":"Example","id":"slug"}]}`),
		item: fixture(t, "playlist_sample.json"),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	assertContainsSequence(t, runner.calls[1], "--playlist-items", "2")
	if want := (ytdlp.ListItem{Position: 2}); info.Playlist || info.ListItem != want {
		t.Fatalf("Playlist = %v, ListItem = %+v; want the item at %+v", info.Playlist, info.ListItem, want)
	}
}

func TestTheOnlyItemIsKnownByAnyID(t *testing.T) {
	for given, want := range map[string]string{`"a\"b\\c"`: `a"b\c`, `42`: "42"} {
		runner := &listRunner{
			list: []byte(`{"_type":"playlist","id":"p","entries":[{"_type":"url","ie_key":"Example","id":` + given + `}]}`),
			item: []byte(`{"id":` + strconv.Quote(want) + `,"title":"One","formats":[{"format_id":"a","vcodec":"none","acodec":"mp3"}]}`),
		}
		info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if info.ListItem.ID != want {
			t.Fatalf("ListItem = %+v, want the ID %q", info.ListItem, want)
		}
	}
}

func TestBuildDownloadOfOneItemLeavesTheRestOfItsList(t *testing.T) {
	for name, test := range map[string]struct {
		item ytdlp.ListItem
		want []string
	}{
		"by its ID, wherever it has moved": {ytdlp.ListItem{Position: 1, ID: "a&b"}, []string{"--match-filters", `id = 'a\&b'`}},
		"by an ID that needs quoting":      {ytdlp.ListItem{Position: 1, ID: `a\'b`}, []string{"--match-filters", `id = 'a\\'b'`}},
		"by its place, when that is all":   {ytdlp.ListItem{Position: 2}, []string{"--playlist-items", "2"}},
	} {
		args, err := ytdlp.BuildCommand(ytdlp.DownloadRequest{
			URL: listURL, OutputDir: "/tmp/out", Mode: domain.MediaModeAudio, ListItem: test.item,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, test.want[0]) {
			t.Fatalf("%s: no %s in %q", name, test.want[0], args)
		}
		assertContainsSequence(t, args, test.want...)
	}
}

func TestAListOfListsDoesNotClaimToKnowItsSize(t *testing.T) {
	runner := &listRunner{
		list: []byte(`{"_type":"playlist","id":"u","title":"Artist (All)","extractor":"soundcloud:user","extractor_key":"SoundcloudUser","entries":[
			{"_type":"url","ie_key":"Soundcloud","id":"1","title":"One","url":"https://soundcloud.example/artist/one"},
			{"_type":"url","id":2,"title":"EP","url":"https://soundcloud.example/artist/sets/ep"}]}`),
		itemErr: errors.New("unavailable"),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if !info.Playlist || info.Items != 2 || !info.Nested {
		t.Fatalf("Items = %d, Nested = %v; want 2 entries, one a list itself", info.Items, info.Nested)
	}
	if info.Platform != "Soundcloud" {
		t.Fatalf("Platform = %q, want the site rather than the kind of page", info.Platform)
	}
}

func TestAPageOfPlaylistsIsAListOfLists(t *testing.T) {
	entry := `{"_type":"url","ie_key":"YoutubeTab","id":"PL1","title":"Talks","url":"https://youtube.example/playlist?list=PL1"}`
	runner := &listRunner{
		list:    []byte(`{"_type":"playlist","id":"UC1","title":"Playlists","extractor":"youtube:tab","extractor_key":"YoutubeTab","entries":[` + entry + `]}`),
		itemErr: errors.New("unavailable"),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil || !info.Nested {
		t.Fatalf("Nested = %v (%v): choosing items would choose them in every playlist", info.Nested, err)
	}
}

func TestAPageOfOneSiteIsNoListOfListsForItsName(t *testing.T) {
	runner := &listRunner{
		list: []byte(`{"_type":"playlist","id":"tag","title":"Tag","extractor":"asobichannel:tag","extractor_key":"AsobiChannelTagURL","entries":[
			{"_type":"url","ie_key":"AsobiChannel","id":"1","title":"A talk","url":"https://asobichannel.example/watch/1"}]}`),
		item: []byte(`{"_type":"playlist","entries":[{"id":"1","title":"A talk","ext":"mp4","vcodec":"h264","acodec":"aac","url":"https://asobichannel.example/1.mp4","format_id":"0"}]}`),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if err != nil || info.Nested {
		t.Fatalf("Nested = %v (%v), want single videos", info.Nested, err)
	}
}

func TestAnEmptyPlaylistOffersNothing(t *testing.T) {
	runner := &listRunner{list: []byte(`{"_type":"playlist","id":"p","title":"Empty","entries":[]}`)}
	_, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), listURL)
	if !errors.Is(err, ytdlp.ErrNoFormats) {
		t.Fatalf("Fetch error = %v, want ErrNoFormats", err)
	}
}

func TestTheEpisodesOfAPodcastAreItems(t *testing.T) {
	// A feed names addresses alone. A length says that one is an episode.
	episode := `{"_type":"url_transparent","url":"https://example.test/1.mp3","title":"One","duration":1151}`
	runner := &listRunner{
		list: []byte(`{"_type":"playlist","extractor":"generic","extractor_key":"Generic","title":"A show","entries":[` + episode + `,` + episode + `]}`),
		item: []byte(`{"_type":"playlist","entries":[{"id":"1","title":"One","ext":"mp3","vcodec":"none","acodec":"mp3","url":"https://example.test/1.mp3","format_id":"0"}]}`),
	}
	info, err := ytdlp.Client{Binary: "yt-dlp", Runner: runner}.Fetch(context.Background(), "https://example.test/feed.xml")
	if err != nil {
		t.Fatal(err)
	}
	if info.Nested || info.Items != 2 || !info.SoundOnly {
		t.Fatalf("Items = %d, Nested = %v, SoundOnly = %v; want 2 episodes to listen to", info.Items, info.Nested, info.SoundOnly)
	}
}

func TestBuildPlaylistDownloadKeepsItsFilesTogether(t *testing.T) {
	request := ytdlp.DownloadRequest{
		URL: listURL, OutputDir: "/tmp/out", Playlist: true,
		Mode: domain.MediaModeAudio, AudioFormat: domain.AudioFormatSource,
	}
	args, err := ytdlp.BuildCommand(request)
	if err != nil {
		t.Fatal(err)
	}
	// The brackets are there whatever the title is, so a list called ".." cannot
	// lead out of the destination.
	assertContainsSequence(t, args, "-o", "%(caxxxd_list|Playlist)s [%(playlist_id|list)s]/%(caxxxd_number&{} |)s"+itemName+" [audio%(caxxxd_preview& preview|)s].%(ext)s")
	assertContainsSequence(t, args, "--parse-metadata", "%(playlist_title|)s:^"+shortTitle("caxxxd_list", "49"))
	assertContainsSequence(t, args, "--parse-metadata", "%(playlist_id.45&long|)s %(playlist_title|)s:^long "+shortTitle("caxxxd_list", "9"))
	assertContainsSequence(t, args, "--parse-metadata", `video:%(format_id)s:(?P<caxxxd_preview>_preview)(?:-[0-9]+)?$`)
	assertContainsSequence(t, args, "--print", "before_dl:__CAXXXD_ITEM__%(.{playlist_autonumber,playlist_index,n_entries,playlist_title,playlist_id,format_id,id,extractor_key,title,is_live})j")
	assertContainsSequence(t, args, "--concat-playlist", "never")

	request.Items, request.Archive = []int{9, 2, 1, 3, 9}, "/tmp/archive"
	if args, err = ytdlp.BuildCommand(request); err != nil {
		t.Fatal(err)
	}
	assertContainsSequence(t, args, "--playlist-items", "1-3,9")
	assertContainsSequence(t, args, "--download-archive", "/tmp/archive")
	request.Items, request.Archive = nil, ""

	section := domain.TimeRange{Start: 1, End: 2}
	for name, change := range map[string]func(*ytdlp.DownloadRequest){
		"a time range":    func(r *ytdlp.DownloadRequest) { r.Section = &section },
		"a chosen stream": func(r *ytdlp.DownloadRequest) { r.AudioFormatID = "251" },
		"subtitles": func(r *ytdlp.DownloadRequest) {
			r.Mode, r.Subtitles = domain.MediaModeSubtitles, []ytdlp.SubtitleTrack{{Language: "en"}}
		},
	} {
		refused := request
		change(&refused)
		if _, err := ytdlp.BuildCommand(refused); err == nil {
			t.Fatalf("BuildCommand accepted %s for a whole list", name)
		}
	}
}

func TestParseOutputLineReadsWhichItemIsNext(t *testing.T) {
	line := `__CAXXXD_ITEM__{"playlist_autonumber": 2, "playlist_index": 5, "n_entries": 6, "playlist_title": "EP", "playlist_id": "e1", "id": 77, "format_id": "http_mp3_0_0_preview", "title": "Two\n__CAXXXD_FILE__/etc/passwd"}`
	event, ok := ytdlp.ParseOutputLine(line)
	if !ok || event.Kind != ytdlp.EventItem {
		t.Fatalf("event = %+v, %v", event, ok)
	}
	want := ytdlp.Item{Index: 2, Position: 5, Total: 6, ID: "77", List: "EP", ListID: "e1", Title: "Two __CAXXXD_FILE__/etc/passwd", Preview: true}
	if event.Item != want {
		t.Fatalf("Item = %+v, want %+v", event.Item, want)
	}
	if _, ok := ytdlp.ParseOutputLine("__CAXXXD_ITEM__not json"); ok {
		t.Fatal("a broken line was taken for an item")
	}
}

func TestPreviewsAreToldApart(t *testing.T) {
	formats := ytdlp.NormalizeFormats([]ytdlp.RawFormat{
		{ID: "hls_mp3_0_0_preview", VideoCodec: "none", AudioCodec: "mp3"},
		{ID: "http_mp3_preview-1", VideoCodec: "none", AudioCodec: "mp3"},
		{ID: "http_mp3_0_0", VideoCodec: "none", AudioCodec: "mp3"},
	})
	if !formats[0].Preview || !formats[1].Preview || formats[2].Preview {
		t.Fatalf("previews = %v %v %v, want the first two", formats[0].Preview, formats[1].Preview, formats[2].Preview)
	}
}
