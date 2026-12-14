package buildinfo

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// GitHub's anonymous API quota is shared by all windows, including those
// checking different repositories. Never copy credentials from Git or gh.
var updateRetryAt atomic.Int64

// RateLimitError is reported only when neither the API nor the release
// page can tell us what the latest stable version is.
type RateLimitError struct{ RetryAt time.Time }

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("GitHub API rate limit reached. Retry after %s", e.RetryAt.Local().Format("15:04:05"))
}

func githubRateLimit(resp *http.Response, now time.Time) (time.Time, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return time.Time{}, false
	}
	h := resp.Header
	retry := h.Get("Retry-After")
	exhausted := h.Get("X-RateLimit-Remaining") == "0"
	if resp.StatusCode == http.StatusForbidden && !exhausted && retry == "" {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if !strings.Contains(strings.ToLower(string(body)), "rate limit") {
			return time.Time{}, false
		}
	}
	var until time.Time
	if seconds, err := strconv.ParseUint(retry, 10, 32); err == nil {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if t, err := http.ParseTime(retry); err == nil {
		until = t
	}
	if exhausted {
		if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > until.Unix() {
			until = time.Unix(reset, 0)
		}
	}
	if !until.After(now) {
		until = now.Add(time.Minute)
	}
	return until, true
}

// CheckForUpdates prefers the API for full release metadata. When GitHub
// limits that API, use the repository's public latest-release redirect.
func CheckForUpdates(ctx context.Context, currentVersion, repoDir string) (UpdateResult, error) {
	return checkUpdates(ctx, currentVersion, repoDir, false)
}

// CheckForUpdatesOnStartup skips the REST API when the published release is
// already installed. Keep the manual path for new releases and missing tags.
func CheckForUpdatesOnStartup(ctx context.Context, currentVersion, repoDir string) (UpdateResult, error) {
	return checkUpdates(ctx, currentVersion, repoDir, true)
}

func checkUpdates(ctx context.Context, currentVersion, repoDir string, startup bool) (UpdateResult, error) {
	slug, err := ReleaseRepo()
	if err != nil {
		return UpdateResult{}, err
	}
	cur := "v" + strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	v, ok := parseSemver(cur)
	includePre := ok && v.prerelease()
	until := time.Unix(updateRetryAt.Load(), 0)
	paused := time.Now().Before(until)

	var tag string
	if startup || paused {
		tag = publicReleaseTag(ctx, cur, slug, includePre)
		if tag != "" && CompareVersions(cur, tag) >= 0 {
			return newResult(cur, tag, ""), nil
		}
	}
	if !paused {
		result, err := checkReleaseAPI(ctx, cur, slug, repoDir, includePre)
		var limit *RateLimitError
		if !errors.As(err, &limit) {
			return result, err
		}
		until = limit.RetryAt
		for old := updateRetryAt.Load(); old < until.Unix(); old = updateRetryAt.Load() {
			if updateRetryAt.CompareAndSwap(old, until.Unix()) {
				break
			}
		}
		if !startup {
			tag = publicReleaseTag(ctx, cur, slug, includePre)
		}
	}
	if ctx.Err() != nil {
		return UpdateResult{}, ctx.Err()
	}
	if tag == "" {
		return UpdateResult{}, &RateLimitError{RetryAt: until}
	}
	res := newResult(cur, tag, "https://github.com/"+slug+"/releases/tag/"+url.PathEscape(tag))
	if res.HasUpdate {
		// A missing or malformed checksum list still permits a manual download
		// from the verified release page, never an unchecked self-update.
		res.AssetName, res.AssetURL, res.ChecksumURL = publicReleaseAsset(ctx, cur, slug, tag)
	}
	return res, nil
}

// Only read Location, without following redirects or parsing release HTML.
func publicReleaseTag(ctx context.Context, cur, slug string, includePre bool) string {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodHead, "https://github.com/"+slug+"/releases/latest", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "gode/"+strings.TrimPrefix(cur, "v"))
	client := &http.Client{Transport: http.DefaultClient.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
	default:
		return ""
	}
	u, err := req.URL.Parse(resp.Header.Get("Location"))
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	tag, found := strings.CutPrefix(u.Path, "/"+slug+"/releases/tag/")
	v, valid := parseSemver(tag)
	if !found || !valid || tag != strings.TrimSpace(tag) || (!includePre && v.prerelease()) {
		return ""
	}
	return tag
}

// Derive the platform package from the same tag's published SHA256SUMS.
func publicReleaseAsset(ctx context.Context, cur, slug, tag string) (name, assetURL, checksumURL string) {
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	base := "https://github.com/" + slug + "/releases/download/" + url.PathEscape(tag) + "/"
	sums := base + "SHA256SUMS.txt"
	req, err := http.NewRequestWithContext(c, http.MethodGet, sums, nil)
	if err != nil {
		return "", "", ""
	}
	req.Header.Set("User-Agent", "gode/"+strings.TrimPrefix(cur, "v"))
	client := &http.Client{Transport: http.DefaultClient.Transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) <= 3 && r.URL.Scheme == "https" && r.URL.User == nil {
			switch r.URL.Host {
			case "release-assets.githubusercontent.com", "github-releases.githubusercontent.com", "objects.githubusercontent.com":
				return nil
			}
		}
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", ""
	}
	const maxList = 256 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxList+1))
	if err != nil || len(data) > maxList {
		return "", "", ""
	}
	version := strings.TrimPrefix(tag, "v")
	suffix := version + "-" + runtime.GOOS + "-" + runtime.GOARCH
	var assets []ReleaseAsset
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || len(f[0]) != 64 {
			continue
		}
		if _, err := hex.DecodeString(f[0]); err != nil {
			continue
		}
		file := strings.TrimPrefix(f[1], "*")
		switch file {
		case "gode-" + suffix + ".zip", "gode-" + suffix + ".tar.gz", "gode-setup-" + suffix + ".exe", "gode-" + version + "-darwin-universal.zip":
			assets = append(assets, ReleaseAsset{Name: file, URL: base + url.PathEscape(file)})
		}
	}
	asset, _ := selectPlatformAsset(assets, runtime.GOOS, runtime.GOARCH)
	if asset.URL == "" {
		return "", "", ""
	}
	return asset.Name, asset.URL, sums
}
