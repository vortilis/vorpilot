// registered_handlers_test.go — tracked handler registrations for tests of a
// ManagedInformer built without an inner informer (error broadcast, revive):
// what AddEventHandlerWithRegistration records, without the client-go half.
package informer

import "testing"

// mustRegister registers handler on an informer with an inner informer.
func mustRegister(t *testing.T, mi *ManagedInformer, handler EventHandler) {
	t.Helper()
	if _, err := mi.AddEventHandlerWithRegistration(handler); err != nil {
		t.Fatalf("AddEventHandlerWithRegistration: %v", err)
	}
}

// registeredForTest wraps handlers as tracked registrations.
func registeredForTest(handlers ...EventHandler) []registeredHandler {
	out := make([]registeredHandler, 0, len(handlers))
	for _, handler := range handlers {
		out = append(out, registeredHandler{holder: newStableRegistration(nil), handler: handler})
	}
	return out
}
