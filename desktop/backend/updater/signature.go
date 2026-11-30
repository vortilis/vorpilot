// signature.go — Ed25519 verification of the release checksum manifest.
//
// SHA256 alone never proved provenance: checksums.txt ships on the same GitHub
// release as the binaries, so whoever can swap an artefact can swap the hash
// beside it. Signing the manifest closes that with one link — signature valid →
// the hash list is ours; hash matches → the artefact is ours.
//
// Keys are embedded, not stamped through ldflags: a public key is not a secret,
// so it lives in git, and the ldflags route would have needed an OpenSSL 3 invocation on the parse path
// of every build (macOS ships LibreSSL, which cannot handle Ed25519 at all).
//
// One key verifies every update: the key of the public releases
// (keys/release.pub.pem), whatever public repository the build polls. The
// updater reads releases anonymously, so it only ever sees public ones, and only
// a release signed with that key installs; builds of any other origin (a fork,
// a private test repository) verify nothing and therefore install nothing.
//
// Rotation happens only on private-key compromise. The superseding key becomes
// release.pub.pem and the compromised one release-prev.pub.pem; a release
// then carries one signature per key, and holding either is enough to install
// it. Clients that skip the whole overlap window can no longer verify anything
// and must reinstall from the website — which is the intended outcome, since a
// compromised key has to stop being an authority.
package updater

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"strings"
)

//go:embed keys/*.pub.pem
var keyFS embed.FS

// checksumsAssetName is the manifest; its signatures are named
// "<checksumsAssetName>.<keyid>.sig" — see signatureAssetKeyID.
const checksumsAssetName = "checksums.txt"

const sigAssetSuffix = ".sig"

// signingKey pairs a public key with its id so a failure can say WHICH key was
// expected. The id is the first 8 hex chars of SHA256 over the raw key bytes,
// computed by the release signing and carried in the signature's filename.
type signingKey struct {
	id  string
	key ed25519.PublicKey
}

// releaseKeyFiles are the embedded keys of the public releases: the current
// one, and the superseded one during a rotation window if that file is present.
var releaseKeyFiles = []string{"release.pub.pem", "release-prev.pub.pem"}

// loadSigningKeys returns the keys of the public releases, current first.
//
// A malformed or wrong-length key is dropped with a log line rather than
// returned: ed25519.Verify PANICS on a public key of the wrong size, so nothing
// unvalidated may reach it.
func loadSigningKeys() []signingKey {
	var keys []signingKey
	for _, name := range releaseKeyFiles {
		raw, err := keyFS.ReadFile("keys/" + name)
		if err != nil {
			// Only the current key is mandatory; -prev exists during rotation.
			if !strings.HasSuffix(name, "-prev.pub.pem") {
				log.Printf("updater: no embedded signing key %s — updates will not verify", name)
			}
			continue
		}
		key, err := parsePublicKey(raw)
		if err != nil {
			log.Printf("updater: embedded key %s unusable: %v", name, err)
			continue
		}
		keys = append(keys, signingKey{id: keyID(key), key: key})
	}
	return keys
}

func parsePublicKey(raw []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("not a PEM block")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKIX public key: %w", err)
	}
	key, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("key is %T, not Ed25519", parsed)
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("key is %d bytes, expected %d", len(key), ed25519.PublicKeySize)
	}
	return key, nil
}

// signatureAssetKeyID extracts the key id from "checksums.txt.<keyid>.sig",
// returning "" for any other name. Matching on the full shape rather than a
// loose suffix keeps an unrelated ".sig" asset from being read as a manifest
// signature.
func signatureAssetKeyID(assetName string) string {
	rest, ok := strings.CutPrefix(assetName, checksumsAssetName+".")
	if !ok {
		return ""
	}
	id, ok := strings.CutSuffix(rest, sigAssetSuffix)
	if !ok || id == "" || strings.Contains(id, ".") {
		return ""
	}
	return id
}

// pickChecksumsSigAssets indexes a release's manifest signatures by key id.
// Names alone tell us WHICH keys signed, so an unknown-key release is detected
// without downloading anything.
func pickChecksumsSigAssets(assets []ghAsset) map[string]int64 {
	out := make(map[string]int64)
	for i := range assets {
		if id := signatureAssetKeyID(assets[i].Name); id != "" {
			out[id] = assets[i].ID
		}
	}
	return out
}

// requireSignedChecksums reports whether a release is structurally installable:
// it carries a manifest AND at least one signature over it. Key-independent by
// design, so it stays usable from pickNewest without threading this build's keys
// into a pure selection function.
func requireSignedChecksums(assets []ghAsset) error {
	if _, err := pickChecksumsAsset(assets); err != nil {
		return err
	}
	if len(pickChecksumsSigAssets(assets)) == 0 {
		return ErrNoChecksumsSignature
	}
	return nil
}

// selectSignature decides which signature to fetch: the first one made by a key
// this build carries, preferring the current key over the superseded one (keys
// are ordered current-first by loadSigningKeys).
//
// The two failure modes must stay distinct because they call for opposite
// advice. No key in common means this build predates the signing key, and the
// user should reinstall from the website. A key in common whose signature then
// fails means the manifest was altered, and the user should install nothing.
func selectSignature(sigs map[string]int64, keys []signingKey) (signingKey, int64, error) {
	if len(sigs) == 0 {
		return signingKey{}, 0, ErrNoChecksumsSignature
	}
	if len(keys) == 0 {
		return signingKey{}, 0, ErrChecksumsKeyUnknown
	}
	for _, k := range keys {
		if id, ok := sigs[k.id]; ok {
			return k, id, nil
		}
	}
	present := make([]string, 0, len(sigs))
	for id := range sigs {
		present = append(present, id)
	}
	log.Printf("updater: release signed by key(s) %s, this build holds %s",
		strings.Join(present, ","), strings.Join(keyIDs(keys), ","))
	return signingKey{}, 0, ErrChecksumsKeyUnknown
}

// verifyChecksumsSignature checks `sig` over the EXACT bytes that will be
// parsed. Callers must verify before parsing — a signature over re-serialised
// content would prove nothing about what was actually read.
func verifyChecksumsSignature(data, sig []byte, key signingKey) error {
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: signature is %d bytes, expected %d",
			ErrChecksumsSignatureInvalid, len(sig), ed25519.SignatureSize)
	}
	if !ed25519.Verify(key.key, data, sig) {
		return ErrChecksumsSignatureInvalid
	}
	return nil
}

// keyID must stay byte-identical to the release signing's keyid: the pipeline
// puts this value in the signature's filename and the client looks it up by that
// name (TestKeyID_PinnedForReleaseKey pins one known value).
func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:8]
}

func keyIDs(keys []signingKey) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k.id)
	}
	return out
}
