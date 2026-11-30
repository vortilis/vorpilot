// error_monitoring_test_helpers_test.go contains the convenience constructor used by tests.
package informer

import "k8s.io/apimachinery/pkg/watch"

func newErrorMonitoringWatchWrapper(
	w watch.Interface,
	informer *ManagedInformer,
	classifiers ...func(error) error,
) *errorMonitoringWatchWrapper {
	var classifier func(error) error
	if len(classifiers) > 0 {
		classifier = classifiers[0]
	}
	return newErrorMonitoringWatchWrapperForGeneration(
		w, informer, informer.watchGeneration.Load(), classifier, nil,
	)
}
