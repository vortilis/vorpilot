// managed_informer_test_helpers_test.go contains state mutation helpers used only by tests.
package informer

func (mi *ManagedInformer) setStatus(status InformerStatus) {
	mi.mutex.Lock()
	defer mi.mutex.Unlock()
	mi.status = status
}
