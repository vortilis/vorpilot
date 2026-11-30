// licence_test.go covers the Licence seam of the App: an Extension
// that provides a Licence gets it built, the free core has none (and so no
// LicenseService), a provider without a licence is refused, the licence
// registers its service (and that error stops construction), a nil Licence reads
// as "no licence" without typed nils, and the App starts and stops the licence.
// testLicence is the shared fake. The licensing-backed Licence itself is an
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

// testLicence is a Licence with fixed answers that records its life cycle.
type testLicence struct {
	active           bool
	started, stopped int
	registered       int
	registerErr      error
	policy           server.DeploymentPolicy
	mu               sync.Mutex // guards started for startedCount
}

func (l *testLicence) Active() bool                              { return l.active }
func (l *testLicence) OnChange(func())                           {}
func (l *testLicence) DeploymentPolicy() server.DeploymentPolicy { return l.policy }
func (l *testLicence) Diagnostics() service.LicenseDiagnostics   { return nil }
func (l *testLicence) RegisterServices(Registrar) error {
	l.registered++
	return l.registerErr
}
func (l *testLicence) Start(context.Context) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.started++
}
func (l *testLicence) Stop() { l.stopped++ }

// startedCount reads started while Start may run on another goroutine.
func (l *testLicence) startedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

// licenceExtension is an Extension that provides a Licence (or an error).
type licenceExtension struct {
	licence *testLicence
	err     error
	deps    []LicenceDeps
}

func (e *licenceExtension) Prepare(PrepareDeps) (Instance, error) { return nil, nil }
func (e *licenceExtension) Licence(deps LicenceDeps) (Licence, error) {
	e.deps = append(e.deps, deps)
	if e.err != nil {
		return nil, e.err
	}
	return e.licence, nil
}

func TestBuildLicence_ExtensionProvidesItsOwn(t *testing.T) {
	ext := &licenceExtension{licence: &testLicence{}}
	cfg := DefaultConfig()
	got, err := buildLicence(ext, LicenceDeps{Config: cfg})
	if err != nil || got != Licence(ext.licence) {
		t.Fatalf("buildLicence = %v, %v; want the extension's licence", got, err)
	}
	if len(ext.deps) != 1 || ext.deps[0].Config != cfg {
		t.Fatalf("Licence calls = %d, want one with the App's config", len(ext.deps))
	}
}

func TestBuildLicence_ExtensionWithoutLicenceIsRefused(t *testing.T) {
	// licence is a nil *testLicence: the provider hands back a typed nil.
	if got, err := buildLicence(&licenceExtension{}, LicenceDeps{Config: DefaultConfig()}); err == nil {
		t.Fatalf("buildLicence = %v, want an error for a provider without a licence", got)
	}
}

func TestBuildLicence_FreeCoreHasNone(t *testing.T) {
	got, err := buildLicence(nil, LicenceDeps{Config: DefaultConfig()})
	if err != nil || got != nil {
		t.Fatalf("buildLicence without a provider = %v, %v; want no licence", got, err)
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
	licence := &testLicence{registerErr: errors.New("register refused")}
	if _, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), &licenceExtension{licence: licence}); err == nil {
		t.Fatal("a RegisterServices error must stop the App's construction")
	}
	if licence.started != 0 {
		t.Fatal("a licence that failed to register was started")
	}
}

func TestNewWithConfigAndExtension_LicenceErrorStopsConstruction(t *testing.T) {
	ext := &licenceExtension{err: errors.New("licence refused")}
	if _, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), ext); err == nil {
		t.Fatal("a licence error must stop the App's construction")
	}
}

func TestNewWithConfigAndExtension_LicenceRegisteredStartedAndStopped(t *testing.T) {
	licence := &testLicence{active: true}
	application, err := NewWithConfigAndExtension(loadTestConfig(t), newIsolatedClusterManager(t), &licenceExtension{licence: licence})
	if err != nil {
		t.Fatal(err)
	}
	if licence.registered != 1 {
		t.Fatalf("RegisterServices calls = %d, want 1", licence.registered)
	}
	application.startLicence(context.Background())
	if err := application.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if licence.started != 1 || licence.stopped != 1 {
		t.Fatalf("Start/Stop = %d/%d, want 1/1", licence.started, licence.stopped)
	}
}

func TestLicenceAccessors_NilIsNoLicence(t *testing.T) {
	if diagnosticsOf(nil) != nil || deploymentPolicyOf(nil) != nil {
		t.Fatal("a nil Licence must read as no diagnostics and no policy")
	}
}
