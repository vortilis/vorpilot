// app_free_core_test.go pins that the free core starts without build secrets:
// it has no licence to protect — licensing and its build-secret
// gate live in the extension.
package app

import "testing"

// Unlicensed the free core runs as Server CE; a licensed standalone Scout is
// refused for its OIDC guard, not for secrets (app_oidc_test.go).
func TestNewWithConfig_FreeCoreStartsWithoutBuildSecrets(t *testing.T) {
	cfg := loadTestConfig(t)
	cfg.LicensingRequired = false

	application, err := NewWithConfig(cfg, newIsolatedClusterManager(t))
	if err != nil {
		t.Fatalf("the free core refused to start: %v", err)
	}
	t.Cleanup(func() { _ = application.Shutdown() })
	if application.licence != nil {
		t.Fatalf("the free core built a licence: %T", application.licence)
	}
}
