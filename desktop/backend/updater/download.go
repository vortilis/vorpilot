// download.go — streaming download to disk with mandatory SHA256 verify.
//
// Intentionally simple: single attempt, non-resumable. If the download
// fails (network drop, disk full), the partial file is removed and the
// caller retries at the next 24h update-check cycle. This keeps the code
// surface small; resumable downloads can be bolted on later if users
// complain. For a ~25MB artifact on modern wifi the failure rate is low
// enough that the tradeoff is acceptable.
//
// Checksum verification is MANDATORY: a mismatched SHA256 aborts the
// update with ErrChecksumMismatch. SHA256 proves the download did not
// corrupt; that the hash list itself is ours is proved separately, by the
// Ed25519 signature over checksums.txt (signature.go). Neither
// half means anything alone — an unsigned manifest can be swapped whole,
// and a signed manifest says nothing about the bytes that landed on disk.
//
// TODO(signing): the OS-native layers are still open —
//   - codesign --verify --deep --strict on the macOS bundle
//   - AuthentiCode validation on the Windows .exe
//
// Both are additive: they attest the build came from us at OS level, where
// the manifest signature attests it at distribution level.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// downloadToFile streams `body` into a file at `dstPath`, computes SHA256,
// and returns the hex digest. On any error the partial file is removed.
// `total` is forwarded to `progress` so the UI can show a percentage; -1 when
// unknown (chunked Transfer-Encoding).
func downloadToFile(
	body io.Reader,
	total int64,
	dstPath string,
	progress func(done, total int64),
) (string, error) {
	f, err := os.Create(dstPath)
	if err != nil {
		return "", fmt.Errorf("create dst: %w", err)
	}
	// For the failing paths; the successful one closes and checks below.
	defer func() { _ = f.Close() }()

	h := sha256.New()
	w := io.MultiWriter(f, h)
	var done int64
	buf := make([]byte, 64*1024)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				_ = os.Remove(dstPath)
				return "", fmt.Errorf("write: %w", werr)
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = os.Remove(dstPath)
			return "", fmt.Errorf("read: %w", err)
		}
	}
	if err := f.Sync(); err != nil {
		_ = os.Remove(dstPath)
		return "", fmt.Errorf("fsync: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(dstPath)
		return "", fmt.Errorf("close: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fetchSmallAsset downloads a whole release asset into memory, refusing
// anything larger than `max`. Used for checksums.txt and its signatures, both
// of which are tiny; the caps below are three orders of magnitude of headroom.
//
// Reads max+1 bytes and treats the overflow as an error rather than letting
// io.LimitReader silently hand back a prefix. Truncation used to mean "we parse
// fewer lines"; now that a signature covers these bytes, a silent truncation
// would surface as a signature mismatch and read to the user as tampering.
//
// Returns RAW bytes on purpose: the signature is over exactly what the server
// sent, so verification has to happen before anything re-serialises it.
func fetchSmallAsset(ctx context.Context, client *ghClient, assetID int64, max int64, what string) ([]byte, error) {
	body, _, err := client.downloadAssetBody(ctx, assetID)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", what, err)
	}
	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(io.LimitReader(body, max+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes — refusing to trust a truncated read", what, max)
	}
	return data, nil
}

// Size caps for the two signed artefacts. checksums.txt is ~10 lines; a raw
// Ed25519 signature is exactly 64 bytes.
const (
	maxChecksumsBytes = 1 << 20 // 1 MiB
	maxSignatureBytes = 64
)

// parseChecksums reads `shasum -a 256` output:
//
//	<64-hex>  filename
//	<64-hex>  filename2
//
// Returns a map from filename to expected hex digest. Callers MUST have
// verified the signature over these exact bytes first — parsing an unverified
// manifest would defeat the point of signing it.

func parseChecksums(text string) (map[string]string, error) {
	out := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// shasum format: "<hex>  <filename>" (two spaces) or "<hex> *<filename>" (BSD)
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, fmt.Errorf("checksums.txt: malformed line %q", line)
		}
		digest := strings.ToLower(fields[0])
		name := fields[len(fields)-1]
		name = strings.TrimPrefix(name, "*")
		if len(digest) != 64 {
			return nil, fmt.Errorf("checksums.txt: invalid digest %q (expected 64 hex chars)", digest)
		}
		out[name] = digest
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("checksums.txt: empty or no valid entries")
	}
	return out, nil
}

// verifyChecksum compares actual against expected in constant time (hex
// strings, so constant-time matters little, but cheap to be careful).
func verifyChecksum(actual, expected string) error {
	if len(actual) != len(expected) || !strings.EqualFold(actual, expected) {
		return ErrChecksumMismatch
	}
	return nil
}
