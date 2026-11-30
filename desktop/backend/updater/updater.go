// updater.go — auto-update orchestration for VorPilot desktop.
//
// Public API (Wails-exposed via bindings.go):
//
//	CheckForUpdate(ctx)     → *ReleaseInfo or ErrUpToDate
//	DownloadAndApply(ctx)   → runs full update flow; app must restart
//	CurrentVersion()        → string
//
// Design: keep this file free of platform-specific code so the flow
// is readable in one pass. Platform work lives in apply_{darwin,linux,
// windows}.go. Test-time swappable hooks aren't provided yet — add
// interface wrappers if we write updater_test.go later.
//
// Dependencies (all stdlib or pre-existing module deps):
//   - archive/tar, compress/gzip (tarball.go)
//   - crypto/sha256, encoding/hex (download.go)
//   - crypto/ed25519, crypto/x509, embed (signature.go)
//   - net/http, encoding/json (github.go)
//   - golang.org/x/sys/unix (xattr_darwin.go only, via indirect from k8s.io)
package updater

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Well-known error values the UI layer can match against for user-actionable
// messages. All other errors are generic "update failed: %w".
var (
	ErrUpToDate          = errors.New("already on the latest version")
	ErrNoCompatibleAsset = errors.New("release has no asset for this platform")
	ErrNoChecksumsFile   = errors.New("release is missing checksums.txt")
	ErrChecksumMismatch  = errors.New("downloaded asset failed SHA256 verification")
	// ErrNoChecksumsSignature and the two below are the signing outcomes.
	// They stay separate because the advice differs: a missing
	// signature is a broken publish, an unknown key means this build predates
	// the signing key and needs a fresh install from the website, and a bad
	// signature means the manifest was altered and nothing should be installed.
	//
	// ⚠️ The wording is load-bearing. Only the message survives the Wails
	// boundary (InstallResult.Error is a plain string), so the frontend tells
	// these apart by substring — "missing a signature", "does not carry",
	// "tampered with". Rewording one without updating
	// frontend/src/composables/useAutoUpdateNotifications.ts silently degrades
	// it to the generic "Update install failed" toast, which for the tampering
	// case is exactly the wrong thing to show. Its unit test pins the tokens.
	ErrNoChecksumsSignature      = errors.New("release is missing a signature for checksums.txt")
	ErrChecksumsKeyUnknown       = errors.New("release is signed with a key this build does not carry — reinstall from vortilis.com")
	ErrChecksumsSignatureInvalid = errors.New("checksums.txt failed signature verification — the release may have been tampered with")
	// ErrReleasesUnavailable: the release repository cannot be read anonymously. The
	// word "unauthorized" is load-bearing — useAutoUpdateNotifications.ts matches it.
	ErrReleasesUnavailable = errors.New("update check unauthorized (release repository is not publicly readable)")
	ErrRateLimited         = errors.New("github API rate limit — check later")
	ErrBundleNotFound      = errors.New("running binary is not inside a recognizable install layout")
)

// ReleaseInfo is the Wails-safe (no unexported fields, primitive types)
// view of a release. Returned by CheckForUpdate when a newer version exists.
type ReleaseInfo struct {
	Version     string `json:"version"`     // "0.1.2" (no "v" prefix)
	TagName     string `json:"tag_name"`    // "v0.1.2"
	PublishedAt string `json:"publishedAt"` // RFC3339
	Notes       string `json:"notes"`       // the release text's Desktop subsections (desktopNotes)
	AssetName   string `json:"assetName"`   // the .tar.gz / .exe / .AppImage we'd download
	AssetSize   int64  `json:"assetSize"`
}

// Updater holds configuration for a single repo + current-version pair.
// One instance lives for the app's lifetime; instantiated in main.go
// alongside the Scout backend.
type Updater struct {
	repo       string // the public release repository (owner/name), from main.updateRepo
	currentVer string // from main.version
	client     *ghClient
	// The keys of the public releases (signature.go). Empty means nothing can
	// be verified and therefore nothing can be installed — deliberately
	// fail-closed.
	signingKeys []signingKey
}

// NewUpdater wires up an anonymous client against the public `repo`
// (owner/name).
func NewUpdater(repo, currentVersion string) *Updater {
	return &Updater{
		repo:        repo,
		currentVer:  strings.TrimPrefix(currentVersion, "v"),
		client:      newGHClient(repo),
		signingKeys: loadSigningKeys(),
	}
}

// CurrentVersion returns the version this binary was built with.
func (u *Updater) CurrentVersion() string { return u.currentVer }

// platformAssetName returns the substring every asset for the current
// platform contains. Matching is lenient: we look for the triple
// "<os>-<arch>" inside asset filenames, so naming changes (e.g. switching
// from .tar.gz to .zip) don't break matching.
func platformAssetName() string {
	return fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
}

// expectedExtension returns the file extension our release pipeline
// produces for this platform. Used to distinguish the main asset from
// checksums.txt and any other artifacts.
func expectedExtension() string {
	switch runtime.GOOS {
	case "darwin":
		return ".tar.gz"
	case "linux":
		return ".AppImage"
	case "windows":
		return ".exe"
	default:
		return ""
	}
}

// pickPlatformAsset finds the asset matching runtime GOOS+GOARCH.
// Returns ErrNoCompatibleAsset when nothing matches.
//
// Windows carries two .exe artefacts per release:
//   - vorpilot-vX.Y.Z-windows-amd64.exe         (raw exe, auto-update)
//   - vorpilot-vX.Y.Z-windows-amd64-setup.exe   (NSIS first-install)
//
// Both contain "windows-amd64" and end in ".exe"; naive substring
// matching picks whichever GitHub returns first (alphabetical, so the
// installer). Auto-update needs the RAW exe so apply_windows.go can
// rename it into place over the running binary — otherwise the user
// ends up launching the NSIS wizard post-restart. Skip any name with
// "-setup" before ".exe" on this path. Other platforms are
// unambiguous: .tar.gz (darwin), .AppImage (linux).
func pickPlatformAsset(assets []ghAsset) (*ghAsset, error) {
	needle := platformAssetName()
	ext := expectedExtension()
	for i := range assets {
		a := &assets[i]
		if !strings.Contains(a.Name, needle) || !strings.HasSuffix(a.Name, ext) {
			continue
		}
		if runtime.GOOS == "windows" && strings.Contains(a.Name, "-setup.") {
			continue
		}
		return a, nil
	}
	return nil, ErrNoCompatibleAsset
}

// pickChecksumsAsset finds checksums.txt among release assets.
// Convention enforced by the release pipeline: filename "checksums.txt".
func pickChecksumsAsset(assets []ghAsset) (*ghAsset, error) {
	for i := range assets {
		if assets[i].Name == "checksums.txt" {
			return &assets[i], nil
		}
	}
	return nil, ErrNoChecksumsFile
}

// CheckForUpdate returns the newest release tag that's strictly newer
// than the currently running version. When the app is already up-to-date,
// returns (nil, ErrUpToDate). When the remote has no releases or we can't
// talk to GitHub, returns a wrapped error.
func (u *Updater) CheckForUpdate(ctx context.Context) (*ReleaseInfo, error) {
	releases, err := u.fetchCandidates(ctx)
	if err != nil {
		return nil, err
	}
	// Pick the HIGHEST-version non-draft release strictly newer than current
	// that carries a usable platform asset. Max-by-version (not first-in-order):
	// the candidate order is unreliable — listReleases sorts by created_at,
	// which ties across releases sharing a commit, and fetchCandidates appends
	// /releases/latest at the end. Prereleases are still accepted during the
	// testing phase (parseVersion sorts them below the same stable version).
	best := pickNewest(releases, u.currentVer, true)
	if best == nil {
		return nil, ErrUpToDate
	}
	// requireAsset=true guarantees this succeeds; re-resolved only to read it.
	asset, err := pickPlatformAsset(best.Assets)
	if err != nil {
		return nil, ErrUpToDate
	}
	return &ReleaseInfo{
		Version:     strings.TrimPrefix(best.TagName, "v"),
		TagName:     best.TagName,
		PublishedAt: best.PublishedAt.Format("2006-01-02T15:04:05Z07:00"),
		Notes:       desktopNotes(best.Body),
		AssetName:   asset.Name,
		AssetSize:   asset.Size,
	}, nil
}

// fetchCandidates returns the release list unioned with /releases/latest.
// listReleases sorts by created_at and drops the newest release when several
// tags share a commit (identical created_at) — a real failure mode on our
// distribution repos, where every release tag historically pointed at the
// static main HEAD. /releases/latest is computed independently and returns the
// true newest stable release, so unioning guarantees the newest is present even
// when the list drops it. The latest fetch is best-effort: any error logs and
// falls back to the list alone.
func (u *Updater) fetchCandidates(ctx context.Context) ([]ghRelease, error) {
	releases, err := u.client.listReleases(ctx)
	if err != nil {
		return nil, err
	}
	latest, lerr := u.client.getLatestRelease(ctx)
	if lerr != nil {
		log.Printf("updater: /releases/latest unavailable (using list only): %v", lerr)
		return releases, nil
	}
	if latest == nil {
		return releases, nil
	}
	for i := range releases {
		if releases[i].TagName == latest.TagName {
			return releases, nil // already in the list
		}
	}
	return append(releases, *latest), nil
}

// pickNewest returns the highest-version non-draft release strictly newer than
// `current`, or nil if none. When requireAsset is set, releases without a usable
// platform asset are skipped so the caller offers only an installable update.
// Max-by-version rather than first-in-slice: the candidate order is unreliable
// (see fetchCandidates), so relying on GitHub's list order would let a stale
// entry win over a newer one appended from /releases/latest.
func pickNewest(releases []ghRelease, current string, requireAsset bool) *ghRelease {
	var best *ghRelease
	for i := range releases {
		r := &releases[i]
		if r.Draft {
			continue
		}
		if !IsNewer(r.TagName, current) {
			continue
		}
		if requireAsset {
			if _, err := pickPlatformAsset(r.Assets); err != nil {
				continue
			}
			// A release we could never install must not be offered. Only
			// PRESENCE is checked here — whether the signature actually
			// verifies is settled at install time, on purpose: hiding a release
			// whose signature is bad would report "you are up to date" and bury
			// the very tampering this mechanism exists to surface.
			if err := requireSignedChecksums(r.Assets); err != nil {
				log.Printf("updater: skipping %s — %v", r.TagName, err)
				continue
			}
		}
		if best == nil || IsNewer(r.TagName, best.TagName) {
			best = r
		}
	}
	return best
}

// DownloadAndApply runs the full update flow for the newest release:
// fetch manifest + signature → verify signature → download asset → verify
// SHA256 → apply (platform-specific).
// On success the caller is expected to prompt the user to restart; this
// function does NOT terminate the process.
//
// Progress is currently a log-only affair (no callback parameter). When
// a progress UI lands, a variant that takes `func(bytesDone, bytesTotal)`
// will be added; keep the orchestration shape here compatible.
func (u *Updater) DownloadAndApply(ctx context.Context) error {
	log.Printf("updater: DownloadAndApply started (current=%s)", u.currentVer)
	releases, err := u.fetchCandidates(ctx)
	if err != nil {
		log.Printf("updater: fetchCandidates failed: %v", err)
		return err
	}
	// Same selection as CheckForUpdate (highest installable newer release) so we
	// download exactly what was offered, regardless of list order.
	target := pickNewest(releases, u.currentVer, true)
	if target == nil {
		log.Printf("updater: no newer release found")
		return ErrUpToDate
	}
	log.Printf("updater: target release %s (assets=%d)", target.TagName, len(target.Assets))

	asset, err := pickPlatformAsset(target.Assets)
	if err != nil {
		log.Printf("updater: pickPlatformAsset failed: %v", err)
		return err
	}
	checksumsAsset, err := pickChecksumsAsset(target.Assets)
	if err != nil {
		log.Printf("updater: pickChecksumsAsset failed: %v", err)
		return err
	}
	// Resolve the signature BEFORE any download. Which keys signed is readable
	// from asset names alone, so a release this build could never verify costs
	// zero bytes to reject.
	sigKey, sigAssetID, err := selectSignature(pickChecksumsSigAssets(target.Assets), u.signingKeys)
	if err != nil {
		log.Printf("updater: no usable signature on %s: %v", target.TagName, err)
		return err
	}
	log.Printf("updater: asset=%s (%d bytes) checksums=%s signed-by=%s",
		asset.Name, asset.Size, checksumsAsset.Name, sigKey.id)

	// 1. Fetch checksums.txt and its signature first — a release we cannot
	// trust never reaches the point of downloading a ~25MB artefact.
	checksumsRaw, err := fetchSmallAsset(ctx, u.client, checksumsAsset.ID, maxChecksumsBytes, "checksums.txt")
	if err != nil {
		log.Printf("updater: fetch checksums.txt failed: %v", err)
		return fmt.Errorf("fetch checksums: %w", err)
	}
	sigRaw, err := fetchSmallAsset(ctx, u.client, sigAssetID, maxSignatureBytes, "checksums.txt signature")
	if err != nil {
		log.Printf("updater: fetch signature failed: %v", err)
		return fmt.Errorf("fetch checksums signature: %w", err)
	}

	// 2. Verify the signature over the EXACT bytes received, before parsing
	// them. Hard refusal — there is no "install anyway".
	if err := verifyChecksumsSignature(checksumsRaw, sigRaw, sigKey); err != nil {
		log.Printf("updater: checksums.txt signature verification FAILED (key=%s): %v", sigKey.id, err)
		return err
	}
	log.Printf("updater: checksums.txt signature ok (key=%s)", sigKey.id)

	checksums, err := parseChecksums(string(checksumsRaw))
	if err != nil {
		log.Printf("updater: parseChecksums failed: %v", err)
		return fmt.Errorf("parse checksums: %w", err)
	}
	expected, ok := checksums[asset.Name]
	if !ok {
		log.Printf("updater: checksums.txt has no entry for %s", asset.Name)
		return fmt.Errorf("checksums.txt missing entry for %s", asset.Name)
	}

	// 3. Download the main asset to a temp file.
	stageDir, err := os.MkdirTemp("", "vorpilot-update-*")
	if err != nil {
		log.Printf("updater: mkdtemp failed: %v", err)
		return fmt.Errorf("mkdtemp: %w", err)
	}
	// Intentionally keep stageDir until applyPlatform finishes — the file
	// is mv'd out of it on success. If we crash halfway, /tmp janitor
	// will reclaim it.
	dst := filepath.Join(stageDir, asset.Name)
	log.Printf("updater: download -> %s", dst)

	body, total, err := u.client.downloadAssetBody(ctx, asset.ID)
	if err != nil {
		_ = os.RemoveAll(stageDir)
		log.Printf("updater: downloadAssetBody failed: %v", err)
		return fmt.Errorf("asset download: %w", err)
	}
	defer func() { _ = body.Close() }()

	actual, err := downloadToFile(body, total, dst, func(done, total int64) {
		// Log every ~10% so the debug log isn't spammed.
		if total > 0 && done%(total/10+1) < 65536 {
			log.Printf("updater: download %d / %d (%d%%)", done, total, done*100/total)
		}
	})
	if err != nil {
		_ = os.RemoveAll(stageDir)
		log.Printf("updater: downloadToFile failed: %v", err)
		return fmt.Errorf("download: %w", err)
	}
	log.Printf("updater: download complete, sha256=%s", actual)

	// 4. SHA256 verify — mandatory, no bypass.
	if err := verifyChecksum(actual, expected); err != nil {
		_ = os.RemoveAll(stageDir)
		log.Printf("updater: checksum mismatch (expected=%s actual=%s)", expected, actual)
		return err
	}
	log.Printf("updater: checksum ok, applying platform swap")

	// 5. Platform-specific apply. On success, dst has been consumed/moved
	// by applyPlatform — cleanup is best-effort.
	if err := applyPlatform(ctx, dst); err != nil {
		_ = os.RemoveAll(stageDir)
		log.Printf("updater: applyPlatform failed: %v", err)
		return fmt.Errorf("apply: %w", err)
	}
	_ = os.RemoveAll(stageDir)
	log.Printf("updater: apply succeeded, restart required")
	return nil
}
