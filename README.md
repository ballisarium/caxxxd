# caxxxd

> media downloads without the flag maze

a small terminal frontend for `yt-dlp` and `ffmpeg` on macOS. download video,
audio with its cover and tags, subtitles, or the cover alone through a short
conversation.

![caxxxd opening download menu](docs/screen.png)

## install and update

requires macOS 13 or newer. Homebrew installs the external tools too.

```bash
brew install --cask ballisarium/tap/caxxxd
caxxxd
```

to update:

```bash
brew update
brew upgrade --cask caxxxd
caxxxd --version
```

or download an Apple Silicon / Intel archive from
[Releases](https://github.com/ballisarium/caxxxd/releases).
manual installations also need `yt-dlp`, `ffmpeg`, and `ffprobe` on `PATH`.

## use it

paste or type a link in the opening menu. caxxxd looks it up and asks what you
want out of it: **Video**, **Audio**, **Subtitles**, or **Cover**. then choose a
quality or a format, check the review, and download. questions with one possible
answer are not asked, and **Same as last time** goes straight to the review with the
settings of your last download. it is left out after subtitles and hand-picked streams,
which belong to one item. the bar at the top shows which step you are on.

the opening menu also has **Web page · beta** for media on a page yt-dlp does not
know, the queue, and the history. **Download folder** and **Browser cookies** show
the current settings and are remembered. a link on the command line is looked up
right away. a link or a download that failed can be tried again from the same screen,
also with the session of your browser when the site wants one.

use the arrow keys and Enter to choose; Esc goes back and Ctrl+C exits. what you
chose stays chosen when you go back. Esc also stops a lookup, and the link stays in
the field. an empty link returns to the opening menu. long lists support
typing to filter, and Esc clears the filter before it goes back. a list that
does not fit the window scrolls and shows your position; Page Up, Page Down,
Home, and End move through it. when a row is shortened, its selected
description appears below the list. the interface supports terminals from 40
columns wide; the animated wave needs 65 and is left out of smaller windows.
colours follow what the terminal can show and whether its background is light or
dark; `NO_COLOR` turns them off.
after a download, **Open file** launches the default app and **Reveal in Finder**
shows the saved file. the next link can be pasted right there.

```bash
caxxxd
caxxxd "https://www.youtube.com/watch?v=..."
caxxxd "https://vimeo.com/..." "https://soundcloud.com/..."
caxxxd --help
```

### several links

paste several links at once, or give them on the command line. caxxxd looks at the
first one, and what you choose for it goes for the others. they are downloaded one
after the other; each is looked up when its turn comes. a link that does not open
or has nothing that fits does not stop the rest, and the result says which it was
and why. on the command line, options may stand before or after the links.

### playlists

paste the link of a playlist, an album, an artist's page, or a podcast feed, such
as a SoundCloud set, to download all of it with one choice of quality or audio
format. the files go into a folder named after the playlist and its ID, inside
your download folder. a playlist found inside another one gets a folder of its
own. the tracks of an album start with their number on it.

**Choose items** on the review takes a part of the list: by number, such as `1-50`
or `3, 7, 12-20`, or marked in a list. items that are in the folder already are not
downloaded again.

an item that cannot be downloaded does not stop the others. caxxxd says how many
were saved, lists the missing ones with their reasons, and lets you try just those
again or keep what is there. a download you cancel continues where it stopped
when you start it again. the history remembers a playlist by its folder. a stream
that is live right now is left out, because the list would wait for its end.

a clip or a stream picked by hand belongs to one item, so paste the link of that
item instead. a video link that also names a playlist downloads that video alone.

some sites keep full tracks for subscribers and give everyone else a short
preview. caxxxd says so and marks those files `preview` in their names. if you
are a subscriber, choose your signed-in browser under **Browser cookies**.

### capture media from a web page · beta

requires Google Chrome, Chromium, Microsoft Edge, or Helium in `/Applications` or
`~/Applications`; the first three are also found on `PATH`. the menu names the one it
will open. no browser is installed automatically.

1. choose **Web page · beta**, enter the page address, and choose a browser.
2. play the media in the capture tab; sign in there if needed.
3. return to the terminal; the captured list updates automatically.
4. choose a captured resource, review the format, and download. keep the
   browser open until the download finishes. **Back** leaves the capture list;
   a browser needed by queued downloads stays connected until they finish.

capture watches network responses, including embedded players and new tabs,
for direct video/audio files, HLS playlists, and DASH manifests. a playlist is
also recognised by its text when its address and type do not name it. the
pieces of a stream are left out, and one file asked for in many requests is one
row. up to 200 resources are kept; after that the smallest files make way.
capture continues if the page opens the player in a new tab and redirects the
original tab to advertising, and ends when its last tab is closed. streams come
first, then files from largest to smallest. direct files use HTTP `Content-Length` or the full `Content-Range`
total, rather than the size of a downloaded range. HLS/DASH sizes use complete
playlist byte ranges or duration and bitrate where available; `~` marks an
estimate. a playlist's own text size is never shown as the video's size.
unknown and live-stream totals remain **size unknown**. larger size is a useful
clue, but does not establish which resource is the original video.
the list also shows resolution, duration, codecs, and the player/source host
when available. playback properties come from captured players, including
embedded frames; codecs come from manifests. an HLS master is one row: its
qualities are offered in the next steps, each with its sound. updates preserve
the row you moved to while new resources arrive or sizes change. type to filter
the list.
discovery follows the approach of [cat-catch](https://github.com/xifangczy/cat-catch),
implemented independently in Go using Chromium's DevTools Protocol;
cat-catch source code is not bundled.

**Separate browser** uses a disposable profile.
**My running Chrome** connects to the existing Chrome profile and opens a new
capture tab. first enable remote debugging in
`chrome://inspect/#remote-debugging`, then allow Chrome's connection dialog.
this requires a Chrome version that exposes the opted-in debugging endpoint;
Chrome 144 introduced this flow, but some later versions do not publish the
endpoint. caxxxd reports that condition rather than restarting your browser.
see [Chrome's connection documentation](https://developer.chrome.com/blog/chrome-devtools-mcp-debug-your-browser-session).

**Chrome debugging port** also connects to a browser you already started with
a loopback remote-debugging port. enter its port in the terminal. modern Chrome
requires a non-default profile for command-line remote debugging; for example:

```bash
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --remote-debugging-port=9222 \
  --user-data-dir="$HOME/Library/Application Support/caxxxd-chrome"
```

this profile is managed by you and can keep your sign-in between runs. caxxxd
only disconnects when capture ends: it leaves the browser, tabs, and profile
open. connected capture watches its new tab and related players/popups, not
unrelated existing tabs. endpoints must be on loopback. Safari does not expose
a supported equivalent for capturing an ordinary open tab; its cookies can
still be used through **Link** and `--cookies`.

captured addresses stay out of the resource menu. the address, request context,
and domain-scoped cookies are passed to yt-dlp through private temporary files,
removed on normal exit or Ctrl+C. disposable profiles are also removed;
connected browser profiles are retained. a forced process kill or power loss can
leave the temporary profile in the system temporary directory; the next capture
removes it. captured downloads are named after the page, or **Browser media**
when it has no usable title.

for a clip or a live stream yt-dlp starts ffmpeg with the address and cookies
among its arguments. other accounts on the same Mac can see them while it runs.

this does not guarantee every page: DRM, browser-only blobs without a reusable
media URL, expiring links, partitioned cookies, and custom authorization headers
may prevent downloads. play or refresh the page and select a fresh resource
when a link expires. existing `--cookies` settings apply to **Link**;
browser capture uses the selected capture session.
connected sessions export cookies only for the selected media address; a
stream needing cookies on additional CDN hosts may need **Separate browser**.

### queue, history, and recovery

choose **Add to queue** on the review screen to save that selection. add more
links or captured streams, then choose **Queue** in the opening menu and
**Start queue**. downloads run in order using each item's reviewed format,
folder, and time range. you can inspect or remove waiting items. an item that
fails does not hold up the others: at the end every item is listed with its file or
the reason, and the unfinished ones can be tried again. what can still be saved goes
back to the queue when you leave that screen. a full disk stops the queue. cancelling
a download holds the rest. the same link with the same settings is not added twice.
two windows can download at the same time, but not the same file.
the queue is held only in memory; caxxxd asks before it quits with items waiting.
source addresses are not saved.

**Download history** lists the last 100 verified local outputs, newest first.
open a file, show it in Finder, or repeat its format, resolution, and folder with
a new link. files that are gone are marked **missing**. history is stored in
private `history.json` beside the preferences; it contains local paths and
format choices, without source addresses or cookies. a settings or history file
that cannot be read is kept as `config.json.broken` or `history.json.broken`, and
a new one is started.

partial media downloads use `.part` files and resume where supported by
yt-dlp. HTTP and fragment failures receive up to five retries with a bounded
delay. unavailable fragments still fail the download. **Recapture stream**
returns a failed browser download to the captured list: play or reload the
page and choose a fresh resource if the old address has expired.

### choose a clip

choose **Save only a part** on the review and enter where it starts and where it
ends: seconds (`90`) or a timecode (`1:30`, `0:01:30`). the second is the ending
position, not the length of the clip. the end must follow the start and fit inside
the item. **Change the part** lets you revise it before downloading.

for a range you already know:

```bash
caxxxd --section 90-120 "https://www.youtube.com/watch?v=..."
```

a range supplied with `--section` stays fixed for that run. clips are copied,
not re-encoded, so a picture can only begin at a keyframe. nothing you asked for
is lost, but MKV and WebM may open a few seconds early. MP4 usually hides that
part, and audio clips begin on time. the menus say which. some sites give a video in
pieces that cannot be cut, and then no part is offered.

### live streams

a stream that is live now is recorded from the moment the download starts until it
ends. `Ctrl+C` stops the recording and saves what there is, in the format you chose.
every recording is a file of its own, with the time it began in its name. when the
connection is lost, caxxxd tries again for about six minutes, and what comes after the
break goes into another file.

### browser cookies

choose **Browser cookies** in the opening menu, or start there:

```bash
caxxxd --cookies
```

choose the local browser where you are signed in. the list shows the browsers in
`/Applications`, `/Applications/Setapp`, and `~/Applications` that caxxxd can work with:
Safari, Google Chrome, Firefox, Brave Browser, Microsoft Edge, Chromium, Opera,
Vivaldi, Helium, Arc, Dia, Comet, Zen, LibreWolf, Waterfox, and Floorp. the choice is
remembered; select **Off** to disable it. cookies are off by default.

yt-dlp reads cookies for each lookup and download. caxxxd saves only the browser
name, never a cookie export. macOS may ask for browser-data or Keychain access; for a
browser built on Chromium it asks for the key that browser keeps its cookies under,
such as `Helium Storage Key`.
global yt-dlp configuration is ignored to keep this flow predictable.

if caxxxd reports **Browser cookies unavailable** for a browser you use, macOS
may be blocking your terminal. turn the terminal on in **System Settings >
Privacy & Security > Full Disk Access**, then quit and reopen it. this gives
every command run in that terminal access to your files.

if a site returns HTTP 403, try updating `yt-dlp` with `brew upgrade yt-dlp`
and selecting a signed-in browser. cookies cannot guarantee access to every item.

### controls and output

- `↑` / `↓` select; `Enter` confirms; typing filters long menus.
- in a text field, `Option` with an arrow or Backspace works by whole words.
- `Ctrl+U` clears a text field; `Ctrl+C` exits from any prompt or menu,
  including after Escape or a partial paste. during a download, it cancels
  the operation. closing the window stops the download as well, and nothing is left
  running.
- video preserves its codecs; MKV is the default. MKV, MP4, and WebM take the
  best picture they can hold, which in 4K is usually AV1 or VP9. **MP4 · H.264**
  stays with H.264 and AAC for QuickTime and older devices; many sites, YouTube
  included, offer it only up to 1080p, and it is not available where a site does
  not name its codecs. the container menu shows the resolution, codecs, and size
  each choice gives for the selected item.
- a file is named after its title, ID, and what was chosen for it, such as the
  resolution or the audio format, so different downloads of one item are kept
  side by side. when the file is there already, caxxxd shows it and downloads it
  again only if you ask. a very long title is shortened, and one that starts with dots
  loses them, because Finder hides such a file.
- **Original audio** keeps the sound as the site has it. Opus and M4A are copied when
  the site has them, and the menu says when a format means encoding again. FLAC and
  WAV made from a lossy source are larger and no better.
- audio files get the title, artist, album, date, and track number the site gives,
  and its best cover. **Cover** on the review switches between inside the file,
  inside and next to it as an image, and none; a WAV file has no place for one. a
  cover or tag that fails is noted, and the sound is kept.
- **Cover** as the first choice saves the picture alone, the way the site has it. for an
  album or a playlist it is one file when the items share it.
- SoundCloud, Bandcamp, and YouTube Music keep the cover the artist uploaded next to the
  small ones they show, and that one is taken. a song gets it as a JPEG and up to 10 MB;
  if it does not load, the best listed one takes its place. other sites give the largest
  picture they list, since enlarging it would add nothing.
- subtitles are uploaded or automatic tracks, in one language or several: UTF-8
  `.txt` without times, or `.srt` with them. no speech transcription is performed.
- the review says when the disk has too little space for the download.
- cancelling a media download may leave a resumable `.part` file.
- completion requires a nonempty output file, not just a successful tool exit.
- missing HLS/DASH fragments fail the download instead of silently leaving gaps.

downloads run one at a time, without DRM bypass. an interactive terminal is
required. download only media you are authorised to save.

## build and check

requires Go 1.26 and the external tools above.

```bash
go install github.com/ballisarium/caxxxd/cmd/caxxxd@latest
```

from a checkout:

```bash
gofmt -l .
go vet ./...
go test ./... -race -count=1
go build -o .scratch/caxxxd ./cmd/caxxxd
git diff --check
```

optional local integration check (Chrome, yt-dlp, ffmpeg, and ffprobe required):

```bash
mkdir -p .scratch
CAXXXD_BROWSER_TEST=1 TMPDIR="$PWD/.scratch" go test ./internal/browser -run TestLiveCapture -v -count=1
```

it generates short fixtures and verifies real downloads from local MP4, M4A, HLS,
DASH, and embedded players.

the normal test suite uses fixtures and fake services, without a network account.

### GitHub Actions

**CI** checks formatting, runs vet and race tests, and builds both macOS
architectures on main pushes and pull requests. It also supports manual runs.
**Release** runs the same checks, publishes tagged `v*` releases, updates the
Homebrew cask, and generates GitHub build attestations for the release archives.
The release job needs `HOMEBREW_TAP_TOKEN` with write access to
`ballisarium/homebrew-tap`; the token is stored only in GitHub Actions secrets.

A manual **Release** run builds an attested preview, available under the run's
artifacts for seven days. It does not publish a release or update Homebrew.

To verify an archive built by this workflow:

```bash
gh attestation verify caxxxd_VERSION_darwin_arm64.tar.gz --repo ballisarium/caxxxd
```

Earlier releases built locally do not have GitHub Actions attestations.

## license

MIT. see [LICENSE](LICENSE).
