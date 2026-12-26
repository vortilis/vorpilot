// Package logs - PodWatcher for dynamic pod discovery through an informer
//
// PodWatcher tracks changes to a controller's pods in real time
// using a Kubernetes SharedInformer. It provides callbacks for
// pod lifecycle events (Add/Update/Delete).
//
// It uses the label selector from ControllerPodFinder for consistency
// with the existing pod lookup logic.
package logs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"vortilis.com/vorpilot/internal/clusteraccess"
	_ "vortilis.com/vorpilot/internal/kubernetes/kubefeatures" // reflectors: initial LIST, not streaming list
)

var ErrPodWatcherTerminal = errors.New("controller pod watcher terminated")

// PodWatcher watches a controller's pods and reports changes.
// It uses a K8s informer for an efficient watch.
type PodWatcher struct {
	client    kubernetes.Interface
	namespace string
	selector  string // Label selector of the controller

	// Informer infrastructure
	informerFactory       informers.SharedInformerFactory
	podInformer           cache.SharedIndexInformer
	handlers              cache.ResourceEventHandlerRegistration
	runDone               chan struct{}
	terminalErrors        chan error
	credentialMayRotate   bool
	unavailableMu         sync.Mutex
	unavailableTimer      *time.Timer
	unavailableGeneration uint64
	unavailableTimeout    time.Duration

	// Callbacks for pod lifecycle events
	onPodAdded   func(*corev1.Pod)
	onPodUpdated func(*corev1.Pod, *corev1.Pod) // old, new
	onPodDeleted func(*corev1.Pod)
	callbackMu   sync.Mutex
	callbackWG   sync.WaitGroup
	stopping     bool

	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.RWMutex
}

// NewPodWatcher creates a new PodWatcher.
//
// It uses the label selector from ControllerPodFinder for consistency.
func NewPodWatcher(
	client kubernetes.Interface,
	namespace string,
	controllerType string,
	controllerName string,
	resyncPeriod time.Duration,
) (*PodWatcher, error) {
	return NewPodWatcherWithClientProvider(context.Background(), client, nil, false, namespace, controllerType, controllerName, resyncPeriod)
}

// requestValuesContext carries the request's values (the OIDC identity that
// impersonation reads) with the informer's deadline and cancellation.
type requestValuesContext struct {
	context.Context
	values context.Context
}

func (c requestValuesContext) Value(key any) any { return c.values.Value(key) }

// NewPodWatcherWithClientProvider obtains a current client on every informer
// List/Watch retry, from a context that keeps parentCtx's request identity.
// The initial client is still used for selector discovery.
func NewPodWatcherWithClientProvider(
	parentCtx context.Context,
	client kubernetes.Interface,
	clientForAttempt func(context.Context) (kubernetes.Interface, error),
	credentialMayRotate bool,
	namespace string,
	controllerType string,
	controllerName string,
	resyncPeriod time.Duration,
) (*PodWatcher, error) {
	// Build the label selector using the existing logic
	finder := NewControllerPodFinder(client)
	labelSelector, err := finder.getLabelSelector(parentCtx, namespace, controllerType, controllerName)
	if err != nil {
		return nil, fmt.Errorf("failed to build selector: %w", err)
	}

	ctx, cancel := context.WithCancel(parentCtx)
	var pw *PodWatcher

	var informerFactory informers.SharedInformerFactory
	var podInformer cache.SharedIndexInformer
	if clientForAttempt == nil {
		informerFactory = informers.NewSharedInformerFactoryWithOptions(
			client,
			resyncPeriod,
			informers.WithNamespace(namespace),
			informers.WithTweakListOptions(func(options *metav1.ListOptions) {
				options.LabelSelector = labelSelector
			}),
		)
		podInformer = informerFactory.Core().V1().Pods().Informer()
	} else {
		// The informer hands List/Watch its own context, which has none of the
		// request's values. Acquiring the client from it would drop the OIDC
		// identity and silently fall back to Scout's own credential:
		// a remote cluster's access account (forbidden) or a direct cluster's
		// kubeconfig (bypassing the user's RBAC).
		listWatch := &cache.ListWatch{
			ListWithContextFunc: func(ctx context.Context, options metav1.ListOptions) (runtime.Object, error) {
				current, err := clientForAttempt(requestValuesContext{Context: ctx, values: parentCtx})
				if err != nil {
					pw.reportTerminal(err)
					return nil, err
				}
				options.LabelSelector = labelSelector
				result, err := current.CoreV1().Pods(namespace).List(ctx, options)
				pw.reportTerminal(err)
				return result, err
			},
			WatchFuncWithContext: func(ctx context.Context, options metav1.ListOptions) (watch.Interface, error) {
				current, err := clientForAttempt(requestValuesContext{Context: ctx, values: parentCtx})
				if err != nil {
					pw.reportTerminal(err)
					return nil, err
				}
				options.LabelSelector = labelSelector
				result, err := current.CoreV1().Pods(namespace).Watch(ctx, options)
				pw.reportTerminal(err)
				return result, err
			},
		}
		podInformer = cache.NewSharedIndexInformer(listWatch, &corev1.Pod{}, resyncPeriod,
			cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
	}

	pw = &PodWatcher{
		client:              client,
		namespace:           namespace,
		selector:            labelSelector,
		informerFactory:     informerFactory,
		podInformer:         podInformer,
		terminalErrors:      make(chan error, 1),
		credentialMayRotate: credentialMayRotate,
		unavailableTimeout:  30 * time.Second,
		ctx:                 ctx,
		cancel:              cancel,
	}

	if err := pw.registerHandlers(); err != nil {
		cancel()
		return nil, err
	}

	return pw, nil
}

func (pw *PodWatcher) registerHandlers() error {
	handlers, err := pw.podInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			pod := obj.(*corev1.Pod)
			pw.handlePodAdded(pod)
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			oldPod := oldObj.(*corev1.Pod)
			newPod := newObj.(*corev1.Pod)
			pw.handlePodUpdated(oldPod, newPod)
		},
		DeleteFunc: func(obj interface{}) {
			// Handle DeletedFinalStateUnknown wrapper
			// This happens when informer cache is out of sync
			pod, ok := obj.(*corev1.Pod)
			if !ok {
				tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
				if !ok {
					return
				}
				pod, ok = tombstone.Obj.(*corev1.Pod)
				if !ok {
					return
				}
			}
			pw.handlePodDeleted(pod)
		},
	})
	if err != nil {
		return fmt.Errorf("failed to add event handler: %w", err)
	}
	pw.handlers = handlers
	return nil
}

func (pw *PodWatcher) reportTerminal(err error) {
	if err == nil {
		pw.resetUnavailable()
		return
	}
	if errors.Is(err, clusteraccess.ErrRevoked) || apierrors.IsForbidden(err) ||
		(!pw.credentialMayRotate && apierrors.IsUnauthorized(err)) {
		pw.resetUnavailable()
		pw.terminate(err)
		return
	}
	if errors.Is(err, clusteraccess.ErrUnavailable) {
		pw.scheduleUnavailable(err)
		return
	}
	// A transient error is not proof of recovery from an unavailable credential.
}

func (pw *PodWatcher) terminate(err error) {
	select {
	case pw.terminalErrors <- fmt.Errorf("%w: %w", ErrPodWatcherTerminal, err):
	default:
	}
	pw.cancel()
}

func (pw *PodWatcher) SetUnavailableTimeout(timeout time.Duration) {
	if timeout > 0 {
		pw.unavailableTimeout = timeout
	}
}

func (pw *PodWatcher) scheduleUnavailable(err error) {
	pw.unavailableMu.Lock()
	defer pw.unavailableMu.Unlock()
	if pw.unavailableTimer != nil || pw.ctx.Err() != nil {
		return
	}
	pw.unavailableGeneration++
	generation := pw.unavailableGeneration
	pw.unavailableTimer = time.AfterFunc(pw.unavailableTimeout, func() {
		pw.unavailableMu.Lock()
		if pw.unavailableTimer != nil && pw.unavailableGeneration == generation && pw.ctx.Err() == nil {
			pw.unavailableTimer = nil
			pw.terminate(fmt.Errorf("credential unavailable for %s: %w", pw.unavailableTimeout, err))
		}
		pw.unavailableMu.Unlock()
	})
}

func (pw *PodWatcher) resetUnavailable() {
	pw.unavailableMu.Lock()
	pw.unavailableGeneration++
	if pw.unavailableTimer != nil {
		pw.unavailableTimer.Stop()
		pw.unavailableTimer = nil
	}
	pw.unavailableMu.Unlock()
}

func (pw *PodWatcher) Errors() <-chan error {
	return pw.terminalErrors
}

// Start starts watching. It returns once the callbacks have run for every pod
// of the first list.
func (pw *PodWatcher) Start() error {
	// Start the informer factory
	if pw.informerFactory != nil {
		pw.informerFactory.Start(pw.ctx.Done())
	} else {
		pw.runDone = make(chan struct{})
		go func() {
			defer close(pw.runDone)
			pw.podInformer.Run(pw.ctx.Done())
		}()
	}

	// Wait for the sync
	if !cache.WaitForCacheSync(pw.ctx.Done(), pw.handlers.HasSynced) {
		select {
		case err := <-pw.terminalErrors:
			return err
		default:
		}
		return fmt.Errorf("failed to sync pod cache")
	}

	return nil
}

// Stop stops watching.
func (pw *PodWatcher) Stop() {
	pw.cancel()
	pw.resetUnavailable()
	pw.callbackMu.Lock()
	pw.stopping = true
	pw.callbackMu.Unlock()
	if pw.runDone != nil {
		<-pw.runDone
	}
	pw.callbackWG.Wait()
}

// runCallback runs a callback on the informer's goroutine: the changes of a pod
// reach the receiver in the order they happened.
func (pw *PodWatcher) runCallback(callback func()) {
	pw.callbackMu.Lock()
	if pw.stopping {
		pw.callbackMu.Unlock()
		return
	}
	pw.callbackWG.Add(1)
	pw.callbackMu.Unlock()
	defer pw.callbackWG.Done()
	callback()
}

// SetCallbacks sets the callbacks for pod events. They run one at a time and
// must not block: the next change waits for them.
func (pw *PodWatcher) SetCallbacks(
	onAdded func(*corev1.Pod),
	onUpdated func(*corev1.Pod, *corev1.Pod),
	onDeleted func(*corev1.Pod),
) {
	pw.mu.Lock()
	defer pw.mu.Unlock()

	pw.onPodAdded = onAdded
	pw.onPodUpdated = onUpdated
	pw.onPodDeleted = onDeleted
}

// handlePodAdded handles a pod being added.
func (pw *PodWatcher) handlePodAdded(pod *corev1.Pod) {
	pw.mu.RLock()
	callback := pw.onPodAdded
	pw.mu.RUnlock()

	if callback != nil {
		pw.runCallback(func() { callback(pod) })
	}
}

// handlePodUpdated handles a pod being updated.
func (pw *PodWatcher) handlePodUpdated(oldPod, newPod *corev1.Pod) {
	pw.mu.RLock()
	callback := pw.onPodUpdated
	pw.mu.RUnlock()

	if callback != nil {
		pw.runCallback(func() { callback(oldPod, newPod) })
	}
}

// handlePodDeleted handles a pod being deleted.
func (pw *PodWatcher) handlePodDeleted(pod *corev1.Pod) {
	pw.mu.RLock()
	callback := pw.onPodDeleted
	pw.mu.RUnlock()

	if callback != nil {
		pw.runCallback(func() { callback(pod) })
	}
}
