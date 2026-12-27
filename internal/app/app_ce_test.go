// app_ce_test.go pins how the core tells its deployment apart without a CE
// flag: Server CE is the free core without licensing, and nothing
// overrides the licensing a config asks for. Covers NewEmbedded having no
// licence whatever the host passed.
//
// The core reads no SCOUT_CE (config.TestLoad_SCOUT_CEIsIgnored
// pins that); the tests of a stale SCOUT_CE reaching an extension live
// with the extension.
package app

import "testing"

// TestNewEmbedded_HasNoLicence: Desktop is free and built from the free core.
// Even when the host asks for licensing, an embedded Scout has no licence:
// no impersonation, no block, no licence in the diagnostics. Its port-forward is local and asks
// no licence (the authority runs only on a hub).
func TestNewEmbedded_HasNoLicence(t *testing.T) {
	cfg := DefaultConfig()
	cfg.LicensingRequired = true // a stale host setting must not bring licensing back
	cfg.Lifecycle.ClusterManager.InitialValidationOnDemand = true

	application, err := NewEmbeddedWithConfig(cfg)
	if err != nil {
		t.Fatalf("NewEmbeddedWithConfig: %v", err)
	}
	t.Cleanup(func() { _ = application.Shutdown() })

	if cfg.LicensingRequired {
		t.Error("NewEmbedded left LicensingRequired on")
	}
	if application.licence != nil {
		t.Fatalf("embedded Scout licence = %T, want none", application.licence)
	}
}
