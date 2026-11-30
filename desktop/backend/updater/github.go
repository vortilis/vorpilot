// github.go — GitHub Releases API client.
//
// Fetches release metadata from the public GitHub repository the build polls,
// anonymously: the build carries no credential, so only public releases are
// ever seen. A repository that cannot be read anonymously (401, 404, or a 403
// that is not a rate limit) surfaces as ErrReleasesUnavailable. The repository
// may also hold releases without Desktop files (a server-only release); the
// selection skips those (pickNewest with requireAsset).
//
// We list all releases instead of /releases/latest because the latest
// endpoint excludes pre-releases, and our testing-phase tags are often
// marked prerelease. Pick the newest by created_at server-side (GitHub
// already returns them in reverse chronological order).
package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	apiBaseURL       = "https://api.github.com"
	githubAPIVersion = "2022-11-28"
	userAgent        = "VorPilot-Updater"
)

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Prerelease  bool      `json:"prerelease"`
	Draft       bool      `json:"draft"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name string `json:"name"`
	ID   int64  `json:"id"`
	Size int64  `json:"size"`
	// URL returned by GitHub for asset metadata (not the binary content).
	URL string `json:"url"`
}

// ghClient fetches releases from a single repo.
type ghClient struct {
	repo string // "owner/name"
	http *http.Client
	// baseURL is the GitHub API root. Overridable in tests (point it at an
	// httptest.Server); newGHClient defaults it to apiBaseURL in production.
	baseURL string
}

func newGHClient(repo string) *ghClient {
	return &ghClient{
		repo:    repo,
		http:    &http.Client{Timeout: 30 * time.Second},
		baseURL: apiBaseURL,
	}
}

// isRateLimited reports a primary limit (X-RateLimit-Remaining: 0) or a
// secondary/abuse limit (Retry-After present). Either is transient and must not
// read as "the repository cannot be read".
func isRateLimited(resp *http.Response) bool {
	return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
}

// classifyStatus returns a user-actionable error for the response status.
// 200 → nil. 401, 404 and a 403 that is not a rate limit → ErrReleasesUnavailable
// (the repository is not anonymously readable — the frontend keys off its
// "unauthorized" substring to tell the user). A rate limit → ErrRateLimited; any
// other status → generic. Transient failures stay out of ErrReleasesUnavailable
// so the background check stays silent and the next poll retries.
func classifyStatus(resp *http.Response) error {
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusForbidden && isRateLimited(resp):
		return ErrRateLimited
	case resp.StatusCode == http.StatusUnauthorized,
		resp.StatusCode == http.StatusForbidden,
		resp.StatusCode == http.StatusNotFound:
		return ErrReleasesUnavailable
	default:
		return fmt.Errorf("github API unexpected status %d", resp.StatusCode)
	}
}

// doRequest performs one anonymous GET. On success returns a 200
// *http.Response with its Body OPEN (caller closes). On failure returns a
// closed-body error.
func (c *ghClient) doRequest(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
	req.Header.Set("Accept", accept)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github API request: %w", err)
	}
	if cerr := classifyStatus(resp); cerr != nil {
		_ = resp.Body.Close()
		return nil, cerr
	}
	return resp, nil
}

// listReleases fetches the 100 most recent releases (the API's largest page),
// newest first. The repository's server-only releases sit among them, so the
// newest Desktop release is found as long as fewer than 100 releases came
// after it; /releases/latest is added to the list besides (fetchCandidates).
func (c *ghClient) listReleases(ctx context.Context) ([]ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=100", c.baseURL, c.repo)
	resp, err := c.doRequest(ctx, url, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	var releases []ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&releases); err != nil {
		return nil, fmt.Errorf("github API decode: %w", err)
	}
	return releases, nil
}

// getLatestRelease fetches /repos/{repo}/releases/latest — GitHub's own
// "latest published, non-prerelease" release. listReleases sorts by created_at
// and, when several release tags share a commit (identical created_at), GitHub
// drops the newest tie-member from the LIST — so on our distribution repos the
// newest release can be MISSING from listReleases. /releases/latest is computed
// independently and reliably returns it. The updater unions the two so a
// dropped-from-list newest is still found. Best-effort: callers treat any error
// (no stable release yet, unreadable, transient) as "no latest" and fall back
// to the list alone.
func (c *ghClient) getLatestRelease(ctx context.Context) (*ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", c.baseURL, c.repo)
	resp, err := c.doRequest(ctx, url, "application/vnd.github+json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	var r ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("github API decode latest: %w", err)
	}
	return &r, nil
}

// downloadAssetBody starts streaming an asset body. Caller must close
// the returned reader. Uses the /releases/assets/{id} endpoint; GitHub
// redirects to the actual CDN URL transparently. Accept:
// application/octet-stream is required — without it GitHub returns JSON
// metadata instead of the binary.
func (c *ghClient) downloadAssetBody(ctx context.Context, assetID int64) (io.ReadCloser, int64, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/assets/%d", c.baseURL, c.repo, assetID)
	resp, err := c.doRequest(ctx, url, "application/octet-stream")
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}
