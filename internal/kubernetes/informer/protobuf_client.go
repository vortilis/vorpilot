// protobuf_client.go — informer LIST and WATCH in protobuf for built-in API types.
// Decoding protobuf into the typed object
// and converting it to Unstructured costs a quarter of the CPU of decoding JSON
// into Unstructured, and half the garbage (1000 pods: 87 vs 362 ms, 130 vs 285 MB).
// The reflector still receives Unstructured: nothing after the ListWatch changes.
// CRDs and aggregated APIs (not in client-go's scheme) keep reading JSON.
package informer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"vortilis.com/vorpilot/internal/observability/perf"
)

const protobufContentType = "application/vnd.kubernetes.protobuf"

// Fallback reasons, the reason label of scout_informer_protobuf_fallbacks_total.
const (
	fallbackNotAcceptable = "not_acceptable"
	fallbackMediaType     = "unsupported_media_type"
	fallbackNotRegistered = "not_registered"
	fallbackUnconvertible = "unconvertible"
)

// resourceClient is what a reflector needs from its client. jsonClient wraps the
// dynamic client (an UnstructuredList); protobufClient hands out the same
// Unstructured, or with the compact cache a compactList.
type resourceClient interface {
	List(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error)
	Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error)
}

// jsonClient is the dynamic client as a resourceClient.
type jsonClient struct{ dynamic.ResourceInterface }

func (c jsonClient) List(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
	return c.ResourceInterface.List(ctx, opts)
}

// protobufBuiltIn reports whether gv is a built-in API that client-go can decode
// from protobuf. A resource of a newer server that client-go does not know in a
// registered version fails at decode time and falls back (fallbackNotRegistered).
func protobufBuiltIn(gv schema.GroupVersion) bool {
	return scheme.Scheme.IsVersionRegistered(gv)
}

// newProtobufRESTClient builds a REST client for gv over the informer's own HTTP
// client: the same transport, impersonation, remote Dial and idle-close as the
// dynamic client beside it. JSON stays acceptable in the Accept header.
func newProtobufRESTClient(cfg *rest.Config, httpClient *http.Client, gv schema.GroupVersion) (rest.Interface, error) {
	c := rest.CopyConfig(cfg)
	c.GroupVersion = &gv
	c.APIPath = "/apis"
	if gv.Group == "" {
		c.APIPath = "/api"
	}
	c.ContentType = protobufContentType
	c.AcceptContentTypes = protobufContentType + "," + runtime.ContentTypeJSON
	c.NegotiatedSerializer = scheme.Codecs.WithoutConversion()
	return rest.RESTClientForConfigAndClient(c, httpClient)
}

// protobufClient reads one resource in protobuf and falls back to json for good
// once the format itself fails (refuse).
type protobufClient struct {
	rest      rest.Interface
	gv        schema.GroupVersion
	resource  string
	namespace string
	json      resourceClient
	// compact: hand out compactObject instead of Unstructured.
	compact bool
	// trim: a list entry's client (ManagedInformer.trimsForList) —
	// the compact form is built without what a list never shows. Without the
	// compact form the informer transform trims the Unstructured instead.
	trim bool
	// refused reports whether this cluster/GVR already reads JSON; refuse switches
	// it to JSON for a format failure (logged and counted once per pair).
	refused func() bool
	refuse  func(reason string, err error)
}

// fallbackReason maps a format failure to its reason; "" for any other error,
// which the reflector handles as it always does.
func fallbackReason(err error) string {
	var unconvertible *unconvertibleError
	switch {
	case apierrors.IsNotAcceptable(err):
		return fallbackNotAcceptable
	case apierrors.IsUnsupportedMediaType(err):
		return fallbackMediaType
	case runtime.IsNotRegisteredError(err):
		return fallbackNotRegistered
	case errors.As(err, &unconvertible):
		return fallbackUnconvertible
	}
	return ""
}

func (c *protobufClient) request(opts *metav1.ListOptions) *rest.Request {
	return c.rest.Get().
		NamespaceIfScoped(c.namespace, c.namespace != "").
		Resource(c.resource).
		VersionedParams(opts, scheme.ParameterCodec)
}

// List returns the page as Unstructured, or compact; a format failure switches
// to JSON and serves the same page from it.
func (c *protobufClient) List(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
	if c.refused() {
		return c.json.List(ctx, opts)
	}
	obj, err := c.request(&opts).Do(ctx).Get()
	if err == nil {
		var list runtime.Object
		if c.compact {
			list, err = toCompactList(obj, c.gv, c.trim)
		} else {
			list, err = toUnstructuredList(obj, c.gv)
		}
		if err == nil {
			return list, nil
		}
	}
	reason := fallbackReason(err)
	if reason == "" {
		return nil, err
	}
	c.refuse(reason, err)
	return c.json.List(ctx, opts)
}

// Watch converts each event's object to Unstructured. ERROR events keep their
// *metav1.Status, as the dynamic client's do (errorMonitoringWatchWrapper reads
// it). An event that cannot be converted switches to JSON and closes the stream:
// the reflector watches again from its last resourceVersion, now in JSON, so the
// event is not lost.
func (c *protobufClient) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	if c.refused() {
		return c.json.Watch(ctx, opts)
	}
	opts.Watch = true
	inner, err := c.request(&opts).Watch(ctx)
	if err != nil {
		reason := fallbackReason(err)
		if reason == "" {
			return nil, err
		}
		c.refuse(reason, err)
		return c.json.Watch(ctx, opts)
	}
	return newConvertingWatch(inner, c.gv, c.compact, c.trim, func(err error) { c.refuse(fallbackUnconvertible, err) }), nil
}

// clientFormat is the wire format c reads right now, for the LIST metrics.
func clientFormat(c resourceClient) string {
	if p, ok := c.(*protobufClient); ok && !p.refused() {
		return perf.FormatProtobuf
	}
	return perf.FormatJSON
}

// unconvertibleError marks a decoded object that has no Unstructured form here
// (unknown kind, converter failure).
type unconvertibleError struct{ err error }

func (e *unconvertibleError) Error() string {
	return "protobuf object to unstructured: " + e.err.Error()
}

func (e *unconvertibleError) Unwrap() error { return e.err }

// objectGVK finds obj's kind in the scheme, preferring the client's version: a
// decoded typed object carries no TypeMeta.
func objectGVK(obj runtime.Object, gv schema.GroupVersion) (schema.GroupVersionKind, error) {
	gvks, _, err := scheme.Scheme.ObjectKinds(obj)
	if err != nil {
		return schema.GroupVersionKind{}, &unconvertibleError{err}
	}
	for _, gvk := range gvks {
		if gvk.GroupVersion() == gv {
			return gvk, nil
		}
	}
	return gvks[0], nil
}

// toUnstructured converts a freshly decoded typed object. managedFields are
// dropped before the conversion, which then skips them (the informer transform
// would drop them anyway); the object is ours alone, nothing else holds it.
func toUnstructured(obj runtime.Object, gv schema.GroupVersion) (*unstructured.Unstructured, error) {
	gvk, err := objectGVK(obj, gv)
	if err != nil {
		return nil, err
	}
	if accessor, err := meta.Accessor(obj); err == nil {
		accessor.SetManagedFields(nil)
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	content["apiVersion"], content["kind"] = gvk.GroupVersion().String(), gvk.Kind
	return &unstructured.Unstructured{Object: content}, nil
}

// toUnstructuredList converts a typed list page, keeping the list metadata the
// reflector's pager reads (resourceVersion, continue, remainingItemCount).
func toUnstructuredList(obj runtime.Object, gv schema.GroupVersion) (*unstructured.UnstructuredList, error) {
	gvk, err := objectGVK(obj, gv)
	if err != nil {
		return nil, err
	}
	items, err := meta.ExtractList(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	listMeta, err := meta.ListAccessor(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	out := &unstructured.UnstructuredList{
		Object: map[string]interface{}{"apiVersion": gvk.GroupVersion().String(), "kind": gvk.Kind},
		Items:  make([]unstructured.Unstructured, 0, len(items)),
	}
	out.SetResourceVersion(listMeta.GetResourceVersion())
	out.SetContinue(listMeta.GetContinue())
	if remaining := listMeta.GetRemainingItemCount(); remaining != nil {
		out.SetRemainingItemCount(remaining)
	}
	for _, item := range items {
		u, err := toUnstructured(item, gv)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, *u)
	}
	return out, nil
}

// toCompactList converts a typed list page to compact items:
// no Unstructured is built while receiving. The list metadata the pager reads
// is kept. trim: a list entry's page (toCompact).
func toCompactList(obj runtime.Object, gv schema.GroupVersion, trim bool) (*compactList, error) {
	gvk, err := objectGVK(obj, gv)
	if err != nil {
		return nil, err
	}
	items, err := meta.ExtractList(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	listMeta, err := meta.ListAccessor(obj)
	if err != nil {
		return nil, &unconvertibleError{err}
	}
	out := &compactList{
		TypeMeta: metav1.TypeMeta{APIVersion: gvk.GroupVersion().String(), Kind: gvk.Kind},
		ListMeta: metav1.ListMeta{
			ResourceVersion: listMeta.GetResourceVersion(), Continue: listMeta.GetContinue(),
			RemainingItemCount: listMeta.GetRemainingItemCount(),
		},
		Items: make([]runtime.Object, 0, len(items)),
	}
	for _, item := range items {
		c, err := toCompact(item, gv, trim)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, c)
	}
	return out, nil
}

// toCompact encodes a freshly decoded typed object; trim drops first what a
// list entry does not keep (list_trim.go). The object is ours alone. Only here:
// toUnstructured also materializes every read of the cache, object entries'
// included.
func toCompact(obj runtime.Object, gv schema.GroupVersion, trim bool) (*compactObject, error) {
	gvk, err := objectGVK(obj, gv)
	if err != nil {
		return nil, err
	}
	if trim {
		trimForList(obj)
	}
	return compactFromTyped(obj, gvk)
}

// compactList is a list page of compactObject: meta.ListAccessor and
// meta.ExtractList (the reflector, its pager, LenList) read it like any list.
type compactList struct {
	metav1.TypeMeta
	metav1.ListMeta
	Items []runtime.Object
}

func (l *compactList) DeepCopyObject() runtime.Object {
	out := *l
	out.Items = append([]runtime.Object(nil), l.Items...)
	return &out
}

// convertingWatch relays a typed watch with objects converted to Unstructured,
// or compact. BOOKMARK events always become Unstructured: they are never
// stored, and the reflector reads their annotations (WatchList's
// initial-events-end), which a compact object does not keep.
type convertingWatch struct {
	inner         watch.Interface
	gv            schema.GroupVersion
	compact       bool
	trim          bool // a list entry's watch: compact objects are trimmed (toCompact)
	result        chan watch.Event
	stop          chan struct{}
	once          sync.Once
	unconvertible func(error)
}

func newConvertingWatch(inner watch.Interface, gv schema.GroupVersion, compact, trim bool, unconvertible func(error)) *convertingWatch {
	w := &convertingWatch{
		inner: inner, gv: gv, compact: compact, trim: trim, unconvertible: unconvertible,
		result: make(chan watch.Event), stop: make(chan struct{}),
	}
	go w.run()
	return w
}

func (w *convertingWatch) convert(event watch.Event) (runtime.Object, error) {
	if w.compact && event.Type != watch.Bookmark {
		return toCompact(event.Object, w.gv, w.trim)
	}
	return toUnstructured(event.Object, w.gv)
}

// run ends when the inner stream closes, Stop is called, or an event cannot be
// converted; result is closed then, and the reflector watches again.
func (w *convertingWatch) run() {
	defer close(w.result)
	for {
		select {
		case <-w.stop:
			return
		case event, ok := <-w.inner.ResultChan():
			if !ok {
				return
			}
			if event.Type != watch.Error {
				obj, err := w.convert(event)
				if err != nil {
					w.unconvertible(fmt.Errorf("watch %s event: %w", event.Type, err))
					w.inner.Stop()
					return
				}
				event.Object = obj
			}
			select {
			case w.result <- event:
			case <-w.stop:
				return
			}
		}
	}
}

func (w *convertingWatch) Stop() {
	w.once.Do(func() {
		close(w.stop)
		w.inner.Stop()
	})
}

func (w *convertingWatch) ResultChan() <-chan watch.Event { return w.result }
