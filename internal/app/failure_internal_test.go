package app

import (
	"context"
	"errors"
	"slices"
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
	if failure.Category != FailureAccess {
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

func TestARefusedKeyIsNotBlamedOnTheSite(t *testing.T) {
	warnings := []string{"WARNING: find-generic-password failed", "WARNING: cannot decrypt v10 cookies: no key found"}
	refused := append(slices.Clone(warnings), "ERROR: [generic] Unable to download webpage: HTTP Error 403: Forbidden (caused by <HTTPError 403: Forbidden>)")
	for _, failure := range []Failure{
		classifyMetadataError(errors.New(strings.Join(refused, "\n"))),
		classifyDownloadError(errors.New("exit status 1"), refused),
	} {
		if failure.Category != FailureCookies || !strings.Contains(failure.NextStep, "choose Allow") {
			t.Errorf("got %s: %s", failure.Category, failure.NextStep)
		}
	}
	gone := classifyMetadataError(errors.New(strings.Join(append(warnings, "ERROR: [generic] HTTP Error 404: Not Found"), "\n")))
	if gone.Category != FailureUnavailable {
		t.Errorf("a page that is gone was reported as %s", gone.Category)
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
			if failure.Category != FailureSignIn || !strings.Contains(failure.NextStep, "under Browser cookies") {
				t.Errorf("%s\ngot %s: %s", output, failure.Category, failure.NextStep)
			}
		}
	}
}
