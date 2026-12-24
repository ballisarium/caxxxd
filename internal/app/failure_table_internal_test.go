package app

import (
	"errors"
	"testing"
)

func TestFailuresNameTheirReason(t *testing.T) {
	// What yt-dlp and the sites write, from real runs where there was one.
	tests := []struct {
		output string
		want   FailureCategory
	}{
		{"ERROR: [youtube] abc: Video unavailable. This video is unavailable", FailureUnavailable},
		{"ERROR: [youtube:tab] abc: YouTube said: The playlist does not exist.", FailureUnavailable},
		{"ERROR: [generic] Unable to download webpage: HTTP Error 404: Not Found", FailureUnavailable},
		{"ERROR: [ard] 1: This video is not available from your location due to geo restriction", FailureRestricted},
		{"ERROR: [youtube] abc: The uploader has not made this video available in your country", FailureRestricted},
		{"ERROR: [youtube] abc: This live event will begin in 3 hours.", FailureNotStarted},
		{"ERROR: [youtube] abc: Private video. Sign in if you've been granted access to this video", FailurePrivate},
		{"ERROR: [youtube] abc: Join this channel to get access to members-only content", FailureMembers},
		{"ERROR: [vimeo] 1: This video is only available for registered users. Use --cookies-from-browser", FailureSignIn},
		{"ERROR: [youtube] abc: Sign in to confirm your age. Use --cookies-from-browser", FailureSignIn},
		{"ERROR: [youtube] abc: Sign in to confirm you\u2019re not a bot. Use --cookies-from-browser", FailureRobot},
		{"ERROR: [site] 1: This video is DRM protected", FailureProtected},
		{"ERROR: [site] 1: Unable to download JSON metadata: HTTP Error 429: Too Many Requests", FailureTooMany},
		{"ERROR: [site] 1: Unable to download webpage: HTTP Error 403: Forbidden", FailureAccess},
		{"ERROR: [TikTok] 1: Your IP address is blocked from accessing this post", FailureAccess},
		{"ERROR: Unsupported URL: https://example.test/about", FailureUnsupported},
		{"ERROR: [twitter] 1: No video could be found in this tweet", FailureNoFormats},
		{"ERROR: [generic] Unable to download webpage: [Errno 8] nodename nor servname provided", FailureNetwork},
		{"ERROR: [generic] Unable to download webpage: HTTP Error 503: Service Unavailable", FailureNetwork},
		{"ERROR: Postprocessing: Error opening output files: Invalid argument", FailureProcessing},
		{"ERROR: ffmpeg not found. Please install or provide the path using --ffmpeg-location", FailureNoFFmpeg},
		{"yt-dlp: error: no such option: --new", FailureOldTool},

		// The name of a file must not pass for a reason.
		{"ERROR: unable to open for writing: [Errno 13] Permission denied: '/x/The Social Network.mp4.part'", FailureOutputDirectory},
		{"ERROR: unable to write data: [Errno 28] No space left on device: '/x/DRM protected, a connection.mp4.part'", FailureDiskFull},
		{"ERROR: something new happened to '/x/Private video.mp4'", FailureTool},
		{"WARNING: [youtube] HTTP Error 429: Too Many Requests\nERROR: something new", FailureTool},
	}
	for _, test := range tests {
		if got := classifyDownloadError(errors.New("exit status 1"), []string{test.output}); got.Category != test.want {
			t.Errorf("%s\ndownload: got %q, want %q", test.output, got.Category, test.want)
		}
		if got := classifyMetadataError(errors.New(test.output)); got.Category != test.want {
			t.Errorf("%s\nlookup: got %q, want %q", test.output, got.Category, test.want)
		}
	}
}
