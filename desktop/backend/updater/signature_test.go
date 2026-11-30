// signature_test.go — manifest-signature verification.
//
// The interesting cases are the refusals, not the happy path: every one of them
// is a state in which the updater must NOT install, and two of them must stay
// distinguishable because they call for opposite user advice.
package updater

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestLoadSigningKeys_TheReleaseKey(t *testing.T) {
	keys := loadSigningKeys()
	if len(keys) != 1 {
		t.Fatalf("got %d keys, want exactly 1 (current, no -prev)", len(keys))
	}
	if len(keys[0].key) != ed25519.PublicKeySize {
		t.Errorf("key is %d bytes, want %d", len(keys[0].key), ed25519.PublicKeySize)
	}
	if len(keys[0].id) != 8 {
		t.Errorf("keyid %q is not 8 chars", keys[0].id)
	}
}

// Only the public releases' keys are embedded: a key of releases published in a
// private repository would let a build verify releases the anonymous updater
// can never read, and a test key would let anyone holding it sign an update.
func TestEmbeddedKeys_OnlyThePublicReleases(t *testing.T) {
	entries, err := keyFS.ReadDir("keys")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !slices.Contains(releaseKeyFiles, entry.Name()) {
			t.Errorf("keys/%s is embedded — only %v may be", entry.Name(), releaseKeyFiles)
		}
	}
}

// The keyid is the contract between the release signing (which names the
// signature asset) and this package (which looks it up by that name). Pinning
// one known value catches the two implementations drifting apart — a drift that
// would otherwise surface as every release being rejected as "unknown key".
//
// Rotating the release key is expected to fail this test: update the constant
// deliberately, having confirmed the new value — the first 8 hex chars of
// SHA-256 over the raw 32-byte public key.
func TestKeyID_PinnedForReleaseKey(t *testing.T) {
	const want = "385ce08b"
	keys := loadSigningKeys()
	if len(keys) == 0 {
		t.Fatal("no embedded release key")
	}
	if keys[0].id != want {
		t.Errorf("release keyid = %q, want %q (sha256 of the raw key in keys/release.pub.pem, first 8 hex chars)", keys[0].id, want)
	}
}

func TestSignatureAssetKeyID(t *testing.T) {
	cases := map[string]string{
		"checksums.txt.385ce08b.sig":           "385ce08b",
		"checksums.txt.sig":                    "", // no keyid — not our naming
		"checksums.txt.a.b.sig":                "", // ambiguous, refuse rather than guess
		"checksums.txt":                        "",
		"vorpilot-v1.0.0-linux-amd64.AppImage": "",
		"other.txt.385ce08b.sig":               "",
		"checksums.txt..sig":                   "",
	}
	for name, want := range cases {
		if got := signatureAssetKeyID(name); got != want {
			t.Errorf("signatureAssetKeyID(%q) = %q, want %q", name, got, want)
		}
	}
}

// testKey mints a throwaway keypair and returns it in the package's own shape.
func testKey(t *testing.T) (signingKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return signingKey{id: keyID(pub), key: pub}, priv
}

func TestSelectSignature_NoSignaturesAtAll(t *testing.T) {
	k, _ := testKey(t)
	_, _, err := selectSignature(map[string]int64{}, []signingKey{k})
	if !errors.Is(err, ErrNoChecksumsSignature) {
		t.Fatalf("got %v, want ErrNoChecksumsSignature", err)
	}
}

func TestSelectSignature_SignedByKeyWeDoNotCarry(t *testing.T) {
	// The stranded-client case: the release is signed, correctly, by a key this
	// build has never seen. Must NOT be reported as tampering.
	mine, _ := testKey(t)
	theirs, _ := testKey(t)
	_, _, err := selectSignature(map[string]int64{theirs.id: 42}, []signingKey{mine})
	if !errors.Is(err, ErrChecksumsKeyUnknown) {
		t.Fatalf("got %v, want ErrChecksumsKeyUnknown", err)
	}
}

func TestSelectSignature_NoKeysEmbedded(t *testing.T) {
	_, _, err := selectSignature(map[string]int64{"deadbeef": 1}, nil)
	if !errors.Is(err, ErrChecksumsKeyUnknown) {
		t.Fatalf("got %v, want ErrChecksumsKeyUnknown", err)
	}
}

func TestSelectSignature_PrefersCurrentKeyOverPrevious(t *testing.T) {
	// During a rotation window the release carries both signatures. The current
	// key must win, so the retired one stops being exercised as soon as possible.
	current, _ := testKey(t)
	previous, _ := testKey(t)
	sigs := map[string]int64{current.id: 11, previous.id: 22}

	got, assetID, err := selectSignature(sigs, []signingKey{current, previous})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.id != current.id || assetID != 11 {
		t.Fatalf("picked key %s (asset %d), want current key %s (asset 11)", got.id, assetID, current.id)
	}
}

func TestSelectSignature_FallsBackToPreviousKey(t *testing.T) {
	// Mirror image: a release signed only by the retired key must still install
	// for a build that still carries it — that is the whole point of the window.
	current, _ := testKey(t)
	previous, _ := testKey(t)

	got, assetID, err := selectSignature(map[string]int64{previous.id: 22}, []signingKey{current, previous})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.id != previous.id || assetID != 22 {
		t.Fatalf("picked key %s (asset %d), want previous key %s (asset 22)", got.id, assetID, previous.id)
	}
}

func TestVerifyChecksumsSignature_Valid(t *testing.T) {
	key, priv := testKey(t)
	data := []byte("abc  vorpilot-v1.2.3-linux-amd64.AppImage\n")
	if err := verifyChecksumsSignature(data, ed25519.Sign(priv, data), key); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
}

func TestVerifyChecksumsSignature_TamperedManifest(t *testing.T) {
	key, priv := testKey(t)
	data := []byte("abc  vorpilot-v1.2.3-linux-amd64.AppImage\n")
	sig := ed25519.Sign(priv, data)

	tampered := []byte("evil  vorpilot-v1.2.3-linux-amd64.AppImage\n")
	if err := verifyChecksumsSignature(tampered, sig, key); !errors.Is(err, ErrChecksumsSignatureInvalid) {
		t.Fatalf("got %v, want ErrChecksumsSignatureInvalid", err)
	}
}

func TestVerifyChecksumsSignature_WrongSizedSignature(t *testing.T) {
	// Must be rejected as an invalid signature, never passed to ed25519.Verify
	// unchecked — a truncated read is a plausible way to reach this.
	key, _ := testKey(t)
	for _, n := range []int{0, 1, ed25519.SignatureSize - 1, ed25519.SignatureSize + 1} {
		err := verifyChecksumsSignature([]byte("data"), make([]byte, n), key)
		if !errors.Is(err, ErrChecksumsSignatureInvalid) {
			t.Errorf("%d-byte signature: got %v, want ErrChecksumsSignatureInvalid", n, err)
		}
	}
}

func TestRequireSignedChecksums(t *testing.T) {
	sig := ghAsset{Name: "checksums.txt.385ce08b.sig", ID: 2}
	manifest := ghAsset{Name: checksumsAssetName, ID: 1}

	if err := requireSignedChecksums([]ghAsset{manifest, sig}); err != nil {
		t.Errorf("complete release rejected: %v", err)
	}
	if err := requireSignedChecksums([]ghAsset{sig}); !errors.Is(err, ErrNoChecksumsFile) {
		t.Errorf("missing manifest: got %v, want ErrNoChecksumsFile", err)
	}
	if err := requireSignedChecksums([]ghAsset{manifest}); !errors.Is(err, ErrNoChecksumsSignature) {
		t.Errorf("missing signature: got %v, want ErrNoChecksumsSignature", err)
	}
}

// An unsigned release must be invisible to CheckForUpdate rather than offered
// and then refused at install time.
func TestPickNewest_SkipsUnsignedRelease(t *testing.T) {
	platformAsset := ghAsset{
		Name: fmt.Sprintf("vorpilot-v9.9.9-%s%s", platformAssetName(), expectedExtension()),
		ID:   1,
	}
	unsigned := ghRelease{
		TagName: "v9.9.9",
		Assets:  []ghAsset{platformAsset, {Name: checksumsAssetName, ID: 2}},
	}
	if got := pickNewest([]ghRelease{unsigned}, "0.1.0", true); got != nil {
		t.Fatalf("unsigned release was offered: %+v", got)
	}
	// Same release, now signed → installable.
	signed := unsigned
	signed.Assets = append(append([]ghAsset{}, unsigned.Assets...),
		ghAsset{Name: "checksums.txt.385ce08b.sig", ID: 3})
	if got := pickNewest([]ghRelease{signed}, "0.1.0", true); got == nil {
		t.Fatal("signed release was not offered")
	}
}
