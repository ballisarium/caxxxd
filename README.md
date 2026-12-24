# caxxxd

> media downloads without the flag maze

a small terminal frontend for `yt-dlp` and `ffmpeg` on macOS. download video,
audio, or plain-text subtitles through a short conversation.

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

paste a link into the opening menu, or choose **Media URL** or **Web page ·
beta** there. **Supported sources** explains the available sources. after
selecting media, choose the whole item or a clip, pick video, audio, or
subtitles, then review and download. the bar at the top shows which step you
are on. **Download folder** and **Browser cookies** in the opening menu show the
current settings and are remembered. passing a URL on the command line goes
straight to the media URL prompt.

use the arrow keys and Enter to choose; Esc goes back and Ctrl+C exits.
Esc cancels a URL, folder, browser port, or clip edit without applying it.
an empty media URL also returns to the opening menu. long lists support
typing to filter, and Esc clears the filter before it goes back. a list that
does not fit the window scrolls and shows your position; Page Up, Page Down,
Home, and End move through it. when a row is shortened, its selected
description appears below the list. the interface supports terminals from 40
columns wide; the animated wave needs 65 and is left out of smaller windows.
after a successful download, **Open file** launches the default app and
**Reveal in Finder** shows the saved file.

```bash
caxxxd
caxxxd "https://www.youtube.com/watch?v=..."
caxxxd --help
```

### playlists

paste the link of a playlist, an album, or an artist's page, such as a
SoundCloud set, to download all of it with one choice of quality or audio
format. the files go into a folder named after the playlist and its ID, inside
your download folder. a playlist found inside another one gets a folder of its
own.

an item that cannot be downloaded does not stop the others. caxxxd says how many
were saved, shows the errors yt-dlp reported under **Show details**, and lets you
try again or keep what is there. a download you cancel continues where it stopped
when you start it again. the history remembers a playlist by its folder.

a clip, a stream picked by hand, or a transcript belongs to one item, so paste
the link of that item instead. a video link that also names a playlist downloads
that video alone.

some sites keep full tracks for subscribers and give everyone else a short
preview. caxxxd says so and marks those files `preview` in their names. if you
are a subscriber, choose your signed-in browser with `caxxxd --cookies`.

### capture media from a web page · beta

requires Google Chrome, Chromium, or Microsoft Edge in `/Applications`,
`~/Applications`, or on `PATH`. no browser is installed automatically.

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

**Separate browser** uses a disposable Chrome, Chromium, or Edge profile.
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
still be used through **Media URL** and `--cookies`.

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
when a link expires. existing `--cookies` settings apply to **Media URL**;
browser capture uses the selected capture session.
connected sessions export cookies only for the selected media address; a
stream needing cookies on additional CDN hosts may need **Separate browser**.

### queue, history, and recovery

choose **Add to queue** on the review screen to save that selection. add more
links or captured streams, then choose **Queue** in the opening menu and
**Start queue**. downloads run in order using each item's reviewed format,
folder, and time range. you can inspect or remove waiting items. a failure
pauses for recovery; remaining items stay available. cancelling returns to
the review, where the same download can be resumed. the queue is held only
in memory and is discarded when caxxxd exits; source addresses are not saved.

**Download history** lists the last 100 verified local outputs, newest first.
open a file, show it in Finder, or repeat its format and folder settings with
a new URL. missing files remain marked **unavailable**. history is stored in
private `history.json` beside the preferences; it contains local paths and
format choices, without source addresses or cookies.

partial media downloads use `.part` files and resume where supported by
yt-dlp. HTTP and fragment failures receive up to five retries with a bounded
delay. unavailable fragments still fail the download. **Recapture stream**
returns a failed browser download to the captured list: play or reload the
page and choose a fresh resource if the old address has expired.

### choose a clip

select **Choose a range**, then follow three screens:

1. **Start at** — enter seconds (`90`) or a timecode (`1:30`, `0:01:30`).
2. **End at** — enter the ending position, not the clip length.
3. **Confirm this clip?** — check the start, end, and length, then select
   **Use this clip**. you can change either endpoint or cancel your edits.

the end must follow the start and fit inside the video. **Change time range**
on the review screen lets you revise the clip before downloading.

for a range you already know:

```bash
caxxxd --section 90-120 "https://www.youtube.com/watch?v=..."
```

a range supplied with `--section` stays fixed for that run. clips are copied,
not re-encoded, so a picture can only begin at a keyframe. nothing you asked for
is lost, but MKV and WebM may open a few seconds early. MP4 usually hides that
part, and audio clips begin on time.

### browser cookies

choose **Browser cookies** in the opening menu, or start there:

```bash
caxxxd --cookies
```

choose the local browser where you are signed in. the choice is remembered;
select **Off** to disable it. cookies are off by default.

yt-dlp reads cookies for each lookup and download. caxxxd saves only the browser
name, never a cookie export. macOS may ask for browser-data or Keychain access.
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
  the operation and returns to the review screen.
- video preserves its codecs; MKV is the default. MKV, MP4, and WebM take the
  best picture they can hold, which in 4K is usually AV1 or VP9. **MP4 · H.264**
  stays with H.264 and AAC for QuickTime and older devices; many sites, YouTube
  included, offer it only up to 1080p, and it is not available where a site does
  not name its codecs. the container menu shows the resolution, codecs, and size
  each choice gives for the selected item.
- a file is named after its title, ID, and what was chosen for it, such as the
  resolution or the audio format, so different downloads of one item are kept
  side by side. a very long title is shortened, and one that starts with dots
  loses them, because Finder hides such a file.
- audio defaults to the source format; MP3, M4A, Opus, FLAC, and WAV are available.
- subtitles produce one UTF-8 `.txt` from an uploaded or automatic track.
  no speech transcription is performed.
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
