// licensing_test.go pins the one licensing setting the core reads:
// LicensingRequired, off by default, on with SCOUT_LICENSING_REQUIRED=true. The licence's own settings are the
// extension's, and the core reads none of them.
package config

import (
	"strings"
	"testing"
)

func TestLicensingRequired_DefaultAndEnv(t *testing.T) {
	defaults, err := Defaults()
	if err != nil {
		t.Fatal(err)
	}
	if defaults.LicensingRequired {
		t.Fatal("the free core must not require a licence by default")
	}
	t.Setenv("SCOUT_LICENSING_REQUIRED", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.LicensingRequired {
		t.Fatal("SCOUT_LICENSING_REQUIRED=true must turn licensing on")
	}
}

func TestLoad_ReadsNoLicenceSetting(t *testing.T) {
	seen := map[string]bool{}
	if _, err := loadFrom(func(key string) (string, bool) {
		seen[key] = true
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	for key := range seen {
		if strings.HasPrefix(key, "SCOUT_LICENSE_") {
			t.Errorf("the core reads %s", key)
		}
	}
	if !seen["SCOUT_LICENSING_REQUIRED"] {
		t.Error("the core must read SCOUT_LICENSING_REQUIRED")
	}
}
