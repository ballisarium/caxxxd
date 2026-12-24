package ytdlp

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// original turns the address of a cover into that of the picture the site made it
// from. The replacement is written the way Python reads it.
type original struct {
	pattern, replacement string
}

// originals are the picture servers known to keep what was uploaded. SoundCloud is
// not here because yt-dlp asks it for the original by itself, and neither are the
// sites that only enlarge what they have.
var originals = []original{
	// Bandcamp: the number is a size, and 0 is the upload.
	{`^(https://f4\.bcbits\.com/img/a\d+)_[1-9]\d*\.jpg$`, `\1_0.jpg`},
	// The album cover of a song on YouTube Music, which YouTube lists after the still of
	// its video. What follows the equals sign is a size, and s0 is the upload.
	{`^(https://(?:yt3|lh3)\.googleusercontent\.com/[^=?#]+)=w\d+-h\d+-l90-rj$`, `\1=s0-rj`},
}

// originalSites are the beginnings of the names of the extractors those covers come from.
var originalSites = []string{"Bandcamp", "Youtube"}

const (
	originalHelper = "CaxxxdCover"
	// largestInside is as much as a sound file is given to carry. FLAC holds 16 MB.
	largestInside = 10 << 20
)

//go:embed original.py
var originalSource string

// originalArgs asks for the original of the cover, of any size when limit is zero.
func originalArgs(request DownloadRequest, limit int) []string {
	fits := func(site string) bool { return strings.HasPrefix(request.Site, site) }
	if request.ListedCover || !slices.ContainsFunc(originalSites, fits) {
		return nil
	}
	return []string{
		"--use-postprocessor", originalHelper + ":when=pre_process;limit=" + strconv.Itoa(limit),
		// Once more when the pictures have come, to clear up after one that has not.
		"--use-postprocessor", originalHelper + ":when=before_dl",
	}
}

// WithoutOriginals reports whether this yt-dlp could not take the helper that finds
// the original of a cover, in which case nothing was downloaded at all.
func WithoutOriginals(logs []string) bool {
	return slices.ContainsFunc(logs, func(line string) bool {
		return strings.Contains(line, originalHelper) || strings.Contains(line, "--plugin-dirs")
	})
}

// hasOriginal reports whether the address is one the rules above know.
func hasOriginal(address string) bool {
	return slices.ContainsFunc(originals, func(rule original) bool {
		known, err := regexp.MatchString(rule.pattern, address)
		return err == nil && known
	})
}

// lendHelper gives yt-dlp the helper when the arguments ask for it. The returned
// function takes it back.
func lendHelper(cmd *exec.Cmd) (func(), error) {
	none := func() {}
	if !slices.ContainsFunc(cmd.Args, func(argument string) bool { return strings.HasPrefix(argument, originalHelper+":") }) {
		return none, nil
	}
	rules := make([][]string, 0, len(originals))
	for _, rule := range originals {
		rules = append(rules, []string{rule.pattern, rule.replacement})
	}
	written, err := json.Marshal(rules) // a list of strings reads the same in Python
	if err != nil {
		return none, fmt.Errorf("prepare the original cover: %w", err)
	}
	folder, err := os.MkdirTemp("", "caxxxd-cover-")
	if err != nil {
		return none, fmt.Errorf("prepare the original cover: %w", err)
	}
	remove := func() { _ = os.RemoveAll(folder) }
	module := filepath.Join(folder, "caxxxd", "yt_dlp_plugins", "postprocessor")
	err = os.MkdirAll(module, 0o700)
	if err == nil {
		source := strings.Replace(originalSource, "RULES = []", "RULES = "+string(written), 1)
		err = os.WriteFile(filepath.Join(module, originalHelper+".py"), []byte(source), 0o600)
	}
	if err != nil {
		remove()
		return none, fmt.Errorf("prepare the original cover: %w", err)
	}
	cmd.Args = slices.Insert(cmd.Args, 1, "--plugin-dirs", folder)
	return remove, nil
}

// lend gives one run of yt-dlp what caxxxd keeps for it. The returned function takes
// all of it back.
func lend(cmd *exec.Cmd) (func(), error) {
	returnKey, err := lendKey(cmd)
	if err != nil {
		return nil, err
	}
	returnHelper, err := lendHelper(cmd)
	if err != nil {
		returnKey()
		return nil, err
	}
	return func() { returnKey(); returnHelper() }, nil
}
