package app

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestMetadataCancellationIsNotAToolFailure(t *testing.T) {
	if failure := classifyMetadataError(context.Canceled); failure.Category != FailureCancelled {
		t.Fatalf("cancellation category = %s", failure.Category)
	}
}

func TestCookieSuccessDoesNotHideDownloadFailure(t *testing.T) {
	failure := classifyDownloadError(errors.New("exit status 1"), []string{
		"Extracted 42 cookies from chrome", "ERROR: HTTP Error 403: Forbidden",
	})
	if failure.Category != FailureNetwork {
		t.Fatalf("category = %s, want access error", failure.Category)
	}
}

func TestUnreadableBrowserCookiesNameTheMacOSSetting(t *testing.T) {
	for _, output := range []string{
		`ERROR: could not find chrome cookies database in "/Users/me/Library/Application Support/Google/Chrome"`,
		`ERROR: [Errno 1] Operation not permitted: '/Users/me/Library/Containers/com.apple.Safari/Data/Library/Cookies/Cookies.binarycookies'`,
	} {
		for _, failure := range []Failure{
			classifyMetadataError(errors.New(output)),
			classifyDownloadError(errors.New("exit status 1"), []string{output}),
		} {
			if failure.Category != FailureCookies || !strings.Contains(failure.NextStep, "Full Disk Access") {
				t.Errorf("%s\ngot %s: %s", output, failure.Category, failure.NextStep)
			}
		}
	}
}

func TestSiteCookieRequestIsNotACookieReadFailure(t *testing.T) {
	for _, output := range []string{
		"ERROR: [Site] abc: This video is only available for registered users. Use --cookies-from-browser or --cookies for the authentication.",
		"ERROR: [Site] abc: Fresh cookies (not necessarily logged in) are needed",
	} {
		for _, failure := range []Failure{
			classifyMetadataError(errors.New(output)),
			classifyDownloadError(errors.New("exit status 1"), []string{
				"Extracted 42 cookies from chrome (3 could not be decrypted)", output,
			}),
		} {
			if failure.Category != FailureUnavailable || !strings.Contains(failure.NextStep, "caxxxd --cookies") {
				t.Errorf("%s\ngot %s: %s", output, failure.Category, failure.NextStep)
			}
		}
	}
}
