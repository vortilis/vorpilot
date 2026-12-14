// security_policy_test.go — SECURITY.md names the release key the app is built
// with: the key file's path, its SHA-256 fingerprint (over the DER key, as
// `openssl pkey -pubin -outform DER | openssl dgst -sha256` prints it) and its
// id in the signature's file name. It is the copy of the key outside the
// download site that a reader checks the site's against, so a rotation that
// forgets SECURITY.md fails here.
package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecurityPolicy_NamesTheReleaseKey(t *testing.T) {
	policy, err := os.ReadFile(filepath.Join("..", "..", "..", "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := keyFS.ReadFile("keys/release.pub.pem")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatal("keys/release.pub.pem is not PEM")
	}
	key, err := parsePublicKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(block.Bytes)
	for _, want := range []string{
		"desktop/backend/updater/keys/release.pub.pem", hex.EncodeToString(sum[:]), "checksums.txt." + keyID(key) + ".sig",
	} {
		if !strings.Contains(string(policy), want) {
			t.Errorf("SECURITY.md does not name %s", want)
		}
	}
}
