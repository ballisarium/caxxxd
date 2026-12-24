package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // the formats a cover is saved in
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ballisarium/caxxxd/internal/ui"
)

// isPicture reports whether the file can be drawn. A site can answer with a page
// where the picture should be.
func isPicture(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	// AVIF, which Go cannot read, names itself in the first bytes: a size, then this.
	start := make([]byte, 12)
	if _, err := io.ReadFull(file, start); err == nil && bytes.HasPrefix(start[4:], []byte("ftypavi")) {
		return true
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return false
	}
	picture, _, err := image.DecodeConfig(file)
	return err == nil && picture.Width > 0 && picture.Height > 0
}

// pictureSize says how large a saved picture is, or nothing when it cannot be told.
func pictureSize(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	picture, _, err := image.DecodeConfig(file)
	stat, statErr := file.Stat()
	if err != nil || statErr != nil {
		return ""
	}
	return fmt.Sprintf("%d×%d · %s", picture.Width, picture.Height, ui.FormatSize(stat.Size(), false))
}

// finishCovers takes the pictures out of the private folder they were loaded into.
func (a *App) finishCovers(private string) error {
	if len(a.covers) == 0 {
		return explain(Failure{
			Category: FailureNoCover,
			NextStep: "The site names a picture, but it did not load. Try again later.",
			Detail:   strings.Join(a.logs, "\n"),
		})
	}
	for index, source := range a.covers {
		relative, err := filepath.Rel(private, source)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("yt-dlp saved a cover outside its folder: %s", source)
		}
		target := filepath.Join(a.outputDir, relative)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return &outputDirError{err: err}
		}
		if a.covers[index], err = moveWithoutReplacing(source, target); err != nil {
			return fmt.Errorf("save cover: %w", err)
		}
	}
	if !a.info.Playlist {
		a.completedPath = a.covers[0]
		return nil
	}
	err := a.settleCovers()
	for _, cover := range a.covers {
		if !slices.Contains(a.playlist.files, cover) {
			a.playlist.files = append(a.playlist.files, cover)
		}
	}
	return err
}

// settleCovers keeps one cover file in a folder where all pictures are the same,
// as they are on an album.
func (a *App) settleCovers() error {
	folders := map[string][]int{}
	for index, path := range a.covers {
		folder := filepath.Dir(path)
		folders[folder] = append(folders[folder], index)
	}
	for folder, members := range folders {
		first := a.covers[members[0]]
		shared := filepath.Join(folder, "cover"+strings.ToLower(filepath.Ext(first)))
		_, err := os.Lstat(shared)
		there := err == nil
		if !there && (len(members) < 2 || !errors.Is(err, fs.ErrNotExist)) {
			continue
		}

		same := !there || sameContent(first, shared)
		for _, index := range members {
			same = same && sameContent(first, a.covers[index])
		}
		if !same {
			continue
		}
		if !there {
			if err := os.Rename(first, shared); err != nil {
				return fmt.Errorf("save cover: %w", err)
			}
		}
		for _, index := range members {
			if path := a.covers[index]; path != shared {
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return fmt.Errorf("remove a second copy of the cover: %w", err)
				}
			}
			a.covers[index] = shared
		}
	}
	return nil
}

// moveWithoutReplacing gives a file its name, or the same name with a number when
// another file has it already. The same file is not kept twice.
func moveWithoutReplacing(source, target string) (string, error) {
	extension := filepath.Ext(target)
	base := strings.TrimSuffix(target, extension)
	for number := 2; ; number++ {
		_, err := os.Lstat(target)
		if errors.Is(err, fs.ErrNotExist) {
			return target, os.Rename(source, target)
		}
		if err != nil {
			return "", err
		}
		if sameContent(source, target) {
			return target, os.Remove(source)
		}
		target = fmt.Sprintf("%s %d%s", base, number, extension)
	}
}

// sameContent compares files piece by piece. A video does not fit into memory.
func sameContent(first, second string) bool {
	one, err := os.Open(first)
	if err != nil {
		return false
	}
	defer one.Close()
	two, err := os.Open(second)
	if err != nil {
		return false
	}
	defer two.Close()

	oneInfo, oneErr := one.Stat()
	twoInfo, twoErr := two.Stat()
	if oneErr != nil || twoErr != nil || oneInfo.Size() != twoInfo.Size() {
		return false
	}
	if os.SameFile(oneInfo, twoInfo) {
		return first == second
	}
	const piece = 256 << 10
	left, right := make([]byte, piece), make([]byte, piece)
	for {
		read, err := io.ReadFull(one, left)
		if _, otherErr := io.ReadFull(two, right[:read]); otherErr != nil && read > 0 || !bytes.Equal(left[:read], right[:read]) {
			return false
		}
		if err != nil {
			return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		}
	}
}
