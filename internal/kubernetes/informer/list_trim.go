// list_trim.go — what a list entry's cache does not keep: the
// values of a Secret's and a ConfigMap's data, and the
// kubectl.kubernetes.io/last-applied-configuration annotation of any object.
// A list never shows them — the DATA column counts keys, which stay — and they
// are most of the bytes on a cluster with Helm releases or kubectl apply. An
// object entry (a detail page) and a live GET still carry the whole object.
//
// trimForList edits the object in place, so it is called only on an object
// just decoded from the wire and held by nothing else: in the protobuf client
// before the compact form is built, and in the informer transform before the
// store takes it. This file is the one place of that edit.
package informer

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// trimForList drops from a freshly decoded object what a list entry does not
// keep. Values become empty, keys stay; only the core-group Secret and
// ConfigMap are trimmed, never a custom resource of the same kind.
func trimForList(obj interface{}) {
	switch o := obj.(type) {
	case *corev1.Secret:
		for key := range o.Data {
			o.Data[key] = []byte{}
		}
	case *corev1.ConfigMap:
		for key := range o.Data {
			o.Data[key] = ""
		}
		for key := range o.BinaryData {
			o.BinaryData[key] = []byte{}
		}
	case *unstructured.Unstructured:
		trimUnstructured(o)
		return
	}
	dropLastApplied(obj)
}

// dropLastApplied removes the annotation from a typed object, whose
// GetAnnotations returns its own map.
func dropLastApplied(obj interface{}) {
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return
	}
	annotations := accessor.GetAnnotations()
	if _, ok := annotations[lastAppliedAnnotation]; !ok {
		return
	}
	delete(annotations, lastAppliedAnnotation)
	if len(annotations) == 0 {
		accessor.SetAnnotations(nil)
	}
}

func trimUnstructured(u *unstructured.Unstructured) {
	if u.GetAPIVersion() == "v1" {
		switch u.GetKind() {
		case "Secret":
			emptyValues(u.Object["data"])
		case "ConfigMap":
			emptyValues(u.Object["data"])
			emptyValues(u.Object["binaryData"])
		}
	}
	metadata, _ := u.Object["metadata"].(map[string]interface{})
	annotations, _ := metadata["annotations"].(map[string]interface{})
	if _, ok := annotations[lastAppliedAnnotation]; !ok {
		return
	}
	delete(annotations, lastAppliedAnnotation)
	if len(annotations) == 0 {
		delete(metadata, "annotations")
	}
}

// emptyValues keeps the keys of a JSON data map and empties its values ("" is
// valid base64 for binary values too).
func emptyValues(field interface{}) {
	values, _ := field.(map[string]interface{})
	for key := range values {
		values[key] = ""
	}
}
