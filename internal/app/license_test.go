// license_test.go covers the License seam of the App: an Extension
// that provides a License gets it built, the free core has none (and so no
// LicenseService), a provider without a license is refused, the license
// registers its service (and that error stops construction), a nil License reads
// as "no license" without typed nils, and the App starts and stops the license.
// testLicense is the shared fake. The licensing-backed License itself is an
// extension's.
package app

import (
	"context"
	"errors"
	"sync"
	"testing"

	"vortilis.com/vorpilot/internal/server"
	"vortilis.com/vorpilot/internal/service"
)

// testLicense is a License with fixed answers that records its life cycle.
type testLicense struct {
	active           bool
	started, stopped int
	registered       int
	registerErr      error
	policy           server.DeploymentPolicy
	mu               sync.Mutex // guards started for startedCount
}

func (l *testLicense) Active() bool                              { return l.active }
func (l *testLicense) OnChange(func())                           {}
func (l *testLicense) DeploymentPolicy() server.DeploymentPolicy { return l.policy }
func (l *testLicense) Diagnostics() service.LicenseDiagnostics   { return nil }
func (l *testLicense) RegisterServices(Registrar) error {
	l.registered++
	return l.registerErr
}
func (l *testLicense) Start(context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.started++
}
func (l *testLicense) Stop() { l.stopped++ }

// startedCount reads started while Start may run on another goroutine.
func (l *testLicense) startedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

// licenseExtension is an Extension that provides a License (or an error).
type licenseExtension struct {
	license *testLicense
	err     error
	deps    []LicenseDeps
}

func (e *licenseExtension) Prepare(PrepareDeps) (Instance, error) { return nil, nil }
func (e *licenseExtension) License(deps LicenseDeps) (License, error) {
	e.deps = append(e.deps, deps)
	if e.err != nil {
		return nil, e.err
	}
	return e.license, nil
}

func TestBuildLicense_ExtensionProvidesItsOwn(t *testing.T) {
	ext := &licenseExtension{license: &testLicense{}}
	cfg := DefaultConfig()
	got, err := buildLicense(ext, LicenseDeps{Config: cfg})
	if err != nil || got != License(ext.license) {
		t.Fatalf("buildLicense = %v, %v; want the extension's license", got, err)
	}
	if len(ext.deps) != 1 || ext.deps[0].Config != cfg {
		t.Fatalf("License calls = %d, want one with the App's config", len(ext.deps))
	}
}

func TestBuildLicense_ExtensionWithoutLicenseIsRefused(t *testing.T) {
	// license is a nil *testLicense: the provider hands back a typed nil.
	if got, err := buildLicense(&licenseExtension{}, LicenseDeps{Config: DefaultConfig()}); err == nil {
		t.Fatalf("buildLicense = %v, want an error for a provider without a license", got)
	}
}

func TestBuildLicense_FreeCoreHasNone(t *testing.T) {
	got, err := buildLicense(nil, LicenseDeps{Config: DefaultConfig()})
	if err != nil || got != nil {
		t.Fatalf("buildLicense without a provider = %v, %v; want no license", got, err)
	}
}

// The free core serves no LicenseService: registering one is still possible,
// so nothing registered it. Clients get Unimplemented.
func TestNewWithConfig_FreeCoreServesNoLicenseService(t *testing.T) {
	application, err := NewWithConfig(loadTestConfig(t), newIsolatedClusterManager(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Shutdown() }()
	desc, impl := extensionServiceProbe("scout.v1.LicenseService")
	if err := application.server.RegisterService(desc, impl); err != nil {
		t.Fatalf("LicenseService is already registered in the free core: %v", err)
	}
}

func TestNewWithConfigAndExtension_RegisterServicesErrorStopsConstruction(t *testing.T) {
	license := &testLicense{registerErr: errors.New("register refused")}
	if _, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), &licenseExtension{license: license}); err == nil {
		t.Fatal("a RegisterServices error must stop the App's construction")
	}
	if license.started != 0 {
		t.Fatal("a license that failed to register was started")
	}
}

func TestNewWithConfigAndExtension_LicenseErrorStopsConstruction(t *testing.T) {
	ext := &licenseExtension{err: errors.New("license refused")}
	if _, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), ext); err == nil {
		t.Fatal("a license error must stop the App's construction")
	}
}

func TestNewWithConfigAndExtension_LicenseRegisteredStartedAndStopped(t *testing.T) {
	license := &testLicense{active: true}
	application, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), &licenseExtension{license: license})
	if err != nil {
		t.Fatal(err)
	}
	if license.registered != 1 {
		t.Fatalf("RegisterServices calls = %d, want 1", license.registered)
	}
	application.startLicense(context.Background())
	if err := application.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if license.started != 1 || license.stopped != 1 {
		t.Fatalf("Start/Stop = %d/%d, want 1/1", license.started, license.stopped)
	}
}

func TestLicenseAccessors_NilIsNoLicense(t *testing.T) {
	if diagnosticsOf(nil) != nil || deploymentPolicyOf(nil) != nil {
		t.Fatal("a nil License must read as no diagnostics and no policy")
	}
}
