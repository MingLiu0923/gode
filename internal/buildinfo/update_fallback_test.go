package buildinfo

import (
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const releaseWeb = "https://github.com/banmashushu/gode/releases/"
const releaseAPI = "https://api.github.com/repos/banmashushu/gode/releases/latest"

func mockUpdateWeb(t *testing.T, handle func(*http.Request) (int, string, http.Header)) *[]string {
	t.Helper()
	t.Setenv(ReleaseRepoEnv, "")
	old := updateRetryAt.Swap(0)
	t.Cleanup(func() { updateRetryAt.Store(old) })
	previous := http.DefaultClient
	var calls []string
	http.DefaultClient = &http.Client{Transport: fakeTransport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.String())
		if req.Header.Get("Authorization") != "" {
			t.Error("unexpected credentials")
		}
		status, body, headers := handle(req)
		return &http.Response{Request: req, StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: headers}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = previous })
	return &calls
}

func TestRateLimitedCheckStillSelectsVerifiedUpdate(t *testing.T) {
	reset := strconv.FormatInt(time.Now().Unix()+600, 10)
	name := "gode-0.7.4-" + runtime.GOOS + "-" + runtime.GOARCH
	switch runtime.GOOS {
	case "windows":
		name = "gode-setup-0.7.4-windows-" + runtime.GOARCH + ".exe"
	case "linux":
		name += ".tar.gz"
	case "darwin":
		name += ".zip"
	default:
		t.Skip("no release format")
	}
	prefix := releaseWeb + "download/v0.7.4/"
	calls := mockUpdateWeb(t, func(req *http.Request) (int, string, http.Header) {
		switch req.URL.String() {
		case releaseAPI:
			h := http.Header{}
			h.Set("X-RateLimit-Remaining", "0")
			h.Set("X-RateLimit-Reset", reset)
			return 403, `{"message":"API rate limit exceeded"}`, h
		case releaseWeb + "latest":
			if req.Method != "HEAD" {
				t.Error("version check should not scrape HTML")
			}
			return 302, "", http.Header{"Location": {releaseWeb + "tag/v0.7.4"}}
		case prefix + "SHA256SUMS.txt":
			return 200, strings.Repeat("a", 64) + "  " + name + "\n", nil
		default:
			t.Errorf("unexpected network request: %s", req.URL)
			return 500, "", nil
		}
	})
	for range 2 {
		got, err := CheckForUpdates(t.Context(), "0.7.2", "")
		if err != nil || !got.HasUpdate || got.Latest != "v0.7.4" || got.ReleaseURL != releaseWeb+"tag/v0.7.4" || got.AssetName != name || got.AssetURL != prefix+name || got.ChecksumURL != prefix+"SHA256SUMS.txt" {
			t.Fatalf("missing verified fallback %+v, err=%v", got, err)
		}
	}
	if n := strings.Count(strings.Join(*calls, "\n"), releaseAPI); n != 1 {
		t.Fatalf("%d calls to exhausted API: %v", n, *calls)
	}
}

func TestStartupSkipsAPIForCurrentVersion(t *testing.T) {
	calls := mockUpdateWeb(t, func(r *http.Request) (int, string, http.Header) {
		if r.URL.String() != releaseWeb+"latest" || r.Method != "HEAD" {
			t.Fatalf("extra request %v", r.URL)
		}
		return 302, "", http.Header{"Location": {"/banmashushu/gode/releases/tag/v0.7.4"}}
	})
	res, err := CheckForUpdatesOnStartup(t.Context(), "0.7.4", "")
	if err != nil || res.HasUpdate || res.Latest != "v0.7.4" || len(*calls) != 1 {
		t.Fatalf("got %+v err %v calls %v", res, err, *calls)
	}
}

func TestRateLimitRespectsReleaseBoundaries(t *testing.T) {
	for _, location := range []string{
		"https://other.example/banmashushu/gode/releases/tag/v0.7.4",
		"https://github.com/another/app/releases/tag/v0.7.4",
		"http://github.com/banmashushu/gode/releases/tag/v0.7.4",
		releaseWeb + "tag/v0.7.4-rc.1", releaseWeb + "tag/not-a-version", releaseWeb + "tag/v0.7.4/extra",
	} {
		t.Run(location, func(t *testing.T) {
			calls := mockUpdateWeb(t, func(r *http.Request) (int, string, http.Header) {
				if r.URL.String() == releaseAPI {
					return 429, "", http.Header{"Retry-After": {"90"}}
				}
				return 302, "", http.Header{"Location": {location}}
			})
			res, err := CheckForUpdates(t.Context(), "0.7.2", "")
			if err == nil || res.HasUpdate || len(*calls) != 2 || !strings.Contains(err.Error(), "GitHub") {
				t.Fatalf("res=%+v err=%v requests=%v", res, err, *calls)
			}
		})
	}
}

func TestWebUpdateWithoutChecksumOnlyLinksToRelease(t *testing.T) {
	for _, sums := range []string{"", strings.Repeat("z", 64) + "  gode-0.7.4-darwin-arm64.zip", strings.Repeat("a", 64) + "  gode-0.7.3-darwin-arm64.zip", strings.Repeat("b", 64) + "  ../gode-0.7.4-darwin-arm64.zip"} {
		t.Run("invalid sums", func(t *testing.T) {
			mockUpdateWeb(t, func(r *http.Request) (int, string, http.Header) {
				switch r.URL.String() {
				case releaseAPI:
					return 403, `{"message":"API rate limit exceeded for address"}`, nil
				case releaseWeb + "latest":
					return 302, "", http.Header{"Location": {releaseWeb + "tag/v0.7.4"}}
				default:
					return 200, sums, nil
				}
			})
			res, err := CheckForUpdates(t.Context(), "0.7.2", "")
			if err != nil || !res.HasUpdate || res.AssetURL != "" || res.ChecksumURL != "" || res.ReleaseURL != releaseWeb+"tag/v0.7.4" {
				t.Fatalf("res=%+v err=%v", res, err)
			}
		})
	}
}

func TestOrdinaryForbiddenIsNotRateLimited(t *testing.T) {
	calls := mockUpdateWeb(t, func(*http.Request) (int, string, http.Header) { return 403, `{"message":"Forbidden"}`, nil })
	_, err := CheckForUpdates(t.Context(), "0.7.2", "")
	if err == nil || !strings.Contains(err.Error(), "403") || len(*calls) != 1 {
		t.Fatalf("err=%v calls=%v", err, *calls)
	}
}

func TestUpdateRetryWindow(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	for _, tc := range []struct {
		retry, remaining, reset string
		want                    time.Duration
	}{
		{"", "0", "1800000133", 133 * time.Second},
		{"45", "10", "1800000100", 45 * time.Second},
		{now.Add(2 * time.Minute).Format(http.TimeFormat), "", "", 2 * time.Minute},
		{"invalid", "0", "1799900000", time.Minute},
	} {
		h := http.Header{}
		h.Set("Retry-After", tc.retry)
		h.Set("X-RateLimit-Remaining", tc.remaining)
		h.Set("X-RateLimit-Reset", tc.reset)
		got, ok := githubRateLimit(&http.Response{Header: h, StatusCode: 403, Body: http.NoBody}, now)
		if !ok || got.Sub(now) != tc.want {
			t.Errorf("headers %v: got %v, want %v", h, got, tc.want)
		}
	}
}

func TestStartupUsesMetadataForNewReleaseAndRetriesAfterCooldown(t *testing.T) {
	calls := mockUpdateWeb(t, func(r *http.Request) (int, string, http.Header) {
		if r.URL.String() == releaseWeb+"latest" {
			return 302, "", http.Header{"Location": {releaseWeb + "tag/v0.7.4"}}
		}
		if r.URL.String() != releaseAPI {
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return 200, releaseWithAssets("v0.7.4"), nil
	})
	updateRetryAt.Store(time.Now().Unix() - 1)
	got, err := CheckForUpdatesOnStartup(t.Context(), "0.7.2", "")
	if err != nil || len(*calls) != 2 || !got.HasUpdate || got.ReleaseNotes != "notes" || got.AssetName == "" {
		t.Fatalf("res=%+v err=%v requests=%v", got, err, *calls)
	}
}

func TestRateLimitedForkStaysInItsOwnRepo(t *testing.T) {
	const site = "https://github.com/example/gode/"
	calls := mockUpdateWeb(t, func(r *http.Request) (int, string, http.Header) {
		switch r.URL.String() {
		case "https://api.github.com/repos/example/gode/releases/latest":
			return 429, "", nil
		case site + "releases/latest":
			return 302, "", http.Header{"Location": {site + "releases/tag/v1.0.0"}}
		case site + "releases/download/v1.0.0/SHA256SUMS.txt":
			return 302, "", http.Header{"Location": {"https://unrelated.example/path"}}
		default:
			t.Errorf("unexpected URL %s", r.URL)
			return 404, "", nil
		}
	})
	t.Setenv(ReleaseRepoEnv, "example/gode")
	got, err := CheckForUpdates(t.Context(), "0.7.2", "")
	if err != nil || len(*calls) != 3 || !got.HasUpdate || got.ReleaseURL != site+"releases/tag/v1.0.0" || got.AssetURL != "" {
		t.Fatalf("res=%+v err=%v requests=%v", got, err, *calls)
	}
}
