package ytdlp

import "github.com/ballisarium/caxxxd/internal/domain"

// tagArgs corrects what yt-dlp writes into a file. Its own choice suits an archive
// of web pages: the uploader as the artist, the day of the upload, the categories
// of a video site as the genre, and the address the media was loaded from. A music
// library needs what the site says about the music, and nothing where it says
// nothing.
//
// Each rule is "FROM:TO". The first is one of yt-dlp's templates, and the second a
// pattern for Python whose groups name the fields to set. A group that matches
// nothing empties its field. A "video:" in front waits until the streams are chosen.
func tagArgs(container string) []string {
	rules := []string{
		// The day of the release, or its year, or the day of the upload. For a plain
		// file yt-dlp takes the day the server last changed it, which means nothing.
		`%(extractor_key)s|%(release_date>%Y-%m-%d,release_year,upload_date>%Y-%m-%d|)s:^(?!Generic\|)[^|]*\|(?P<meta_date>.+)`,
		`video:%(extractor_key)s:^Generic$(?P<upload_date>)`,
		// "l" joins several names and leaves a comma inside one alone.
		`%(artists,creators|)l:(?P<artist>.*)`,
		// These sites belong to musicians: whoever uploads there is the artist.
		`%(extractor_key)s %(artist|)s|%(uploader|)s:^(?:Soundcloud|Audiomack|ReverbNation|HypeM|Eggs|Myspace)\w* \|(?P<artist>.+)`,
		`%(album_artists|)l:(?P<album_artist>.*)`,
		`%(composers|)l:(?P<composer>.*)`,
		`%(genres|)l:(?P<genre>.*)`,
		// A list somebody made on SoundCloud is not an album.
		`%(album_type|)s:^playlist$(?P<album>)(?P<album_artist>)`,
		// "3/12" where the list is the album.
		`%(album|)s|%(playlist_title|)s|%(disc_number|)s|%(track_number|)s/%(playlist_count|)s:^(.+)\|(?:Album - )?\1\|\|(?P<meta_track>\d+/\d+)$`,
		`%(license|)s:(?P<meta_copyright>.+)`,
		// The title of a plain file is its name, so the file keeps its own.
		`%(direct|)s:^True$(?P<track>)`,
	}
	switch container {
	case "m4a", "mp4", "wav":
		rules = append(rules, pageRule("meta_comment"))
	case "":
		// What the site has decides, and that is known once the streams are chosen.
		rules = append(rules, pageRule("meta_purl"),
			`video:%(ext)s|%(meta_purl|)s:^(?:m4a|mp4|m4v|mov|wav)\|(?P<meta_comment>.+)`)
	default:
		rules = append(rules, pageRule("meta_purl"))
	}
	// Last, because the rules above read the address: what is not written at all.
	rules = append(rules, `:(?P<webpage_url>)(?P<meta_synopsis>)(?P<meta_major_brand>)(?P<meta_minor_version>)(?P<meta_compatible_brands>)`)

	args := []string{"--embed-metadata"}
	for _, rule := range rules {
		args = append(args, "--parse-metadata", rule)
	}
	return args
}

// pageRule writes the address of the page an item is on. "Generic" means that
// yt-dlp knows no page: the address may be that of the media itself, with a key in
// it that opens it for anyone the file is given to. The same goes for a SoundCloud
// address that ends in "/s-", which is a private link.
func pageRule(tag string) string {
	return `%(extractor_key)s|%(webpage_url|)s:^(?!Generic\|)[^|]*\|(?P<` + tag + `>https?://[^/@\s]+/(?!\S*/s-\w{8,})\S+)`
}

// tagContainer is the file the tags go into, or nothing when the site decides.
func tagContainer(format domain.AudioFormat) string {
	if format == domain.AudioFormatSource {
		return ""
	}
	return string(format)
}
