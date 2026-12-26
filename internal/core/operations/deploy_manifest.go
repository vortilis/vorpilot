// deploy_manifest.go — a manifest made ready for a deploy (deploy.go): without
// what the API server keeps for itself, a Secret's stringData as the data it
// becomes, and kubectl's record of the last manifest brought up to date.
package operations

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/structured-merge-diff/v6/fieldpath"

	"vortilis.com/vorpilot/internal/core/ownership"
)

// maxAnnotationsBytes is the API server's limit for all annotations together.
const maxAnnotationsBytes = 256 << 10

// writtenManifest is the manifest as it is compared and written.
func writtenManifest(manifest *unstructured.Unstructured) *unstructured.Unstructured {
	written := manifest.DeepCopy()
	dropServerFields(written)
	if isBuiltin(written) {
		dropNulls(written.Object)
	} else {
		dropNulls(written.Object["metadata"])
	}
	stringDataToData(written)
	joinBase64(written)
	return written
}

// isBuiltin says the object is of one of Kubernetes' own types and not a custom
// resource, whose schema is known to its cluster only.
func isBuiltin(object *unstructured.Unstructured) bool {
	return scheme.Scheme.Recognizes(object.GroupVersionKind())
}

// dropNulls drops the fields a manifest sets to null: in Kubernetes' own types
// that is a field not set, and the API server records it as ours all the same.
// In a custom resource null can be a value: Helm values in one drop a chart's
// default with it.
func dropNulls(node any) {
	switch node := node.(type) {
	case map[string]any:
		for name, v := range node {
			if v == nil {
				delete(node, name)
			} else {
				dropNulls(v)
			}
		}
	case []any:
		for _, v := range node {
			dropNulls(v)
		}
	}
}

// joinBase64 takes the line breaks out of base64 values, as the API server
// does: a value broken into lines would look changed by the cluster each time.
func joinBase64(object *unstructured.Unstructured) {
	name := "binaryData"
	if isSecret(object) {
		name = "data"
	} else if object.GetKind() != "ConfigMap" || object.GetAPIVersion() != "v1" {
		return
	}
	data, _ := object.Object[name].(map[string]any)
	for key, v := range data {
		if text, ok := v.(string); ok {
			data[key] = lineBreaks.Replace(text)
		}
	}
}

var lineBreaks = strings.NewReplacer("\r", "", "\n", "")

func isSecret(object *unstructured.Unstructured) bool {
	return object.GetKind() == "Secret" && object.GetAPIVersion() == "v1"
}

// secretTextError refuses a Secret one of whose values is not a text, mostly a
// number without quotes. The API server refuses it too, and repeats the value
// in its answer, which goes to the screen and to the log.
func secretTextError(object *unstructured.Unstructured) error {
	if !isSecret(object) {
		return nil
	}
	refuse := func(field, message string) error {
		return &errors.StatusError{ErrStatus: metav1.Status{
			Status: metav1.StatusFailure, Code: http.StatusBadRequest, Reason: metav1.StatusReasonBadRequest,
			Message: field + ": " + message,
			Details: &metav1.StatusDetails{Causes: []metav1.StatusCause{{
				Type: metav1.CauseTypeFieldValueInvalid, Field: field, Message: message,
			}}},
		}}
	}
	for _, name := range []string{"data", "stringData"} {
		values, ok := object.Object[name].(map[string]any)
		if !ok && object.Object[name] != nil {
			return refuse(name, "must be a map of keys and values")
		}
		for _, key := range slices.Sorted(maps.Keys(values)) {
			if _, ok := values[key].(string); !ok && values[key] != nil {
				return refuse(ownership.Render(fieldpath.MakePathOrDie(name, key)), "must be a text: put the value in quotes")
			}
		}
	}
	return nil
}

// dropServerFields drops what a manifest read in full brings along and an
// apply refuses or takes for a lock.
func dropServerFields(object *unstructured.Unstructured) {
	object.SetManagedFields(nil)
	object.SetUID("")
	object.SetCreationTimestamp(metav1.Time{})
	object.SetResourceVersion("")
}

// stringDataToData does what the API server does with a Secret's stringData.
// It never returns that field, so its lines would look lost; and it records
// their owner under stringData, so a key dropped from it would never go.
func stringDataToData(object *unstructured.Unstructured) {
	if !isSecret(object) {
		return
	}
	texts, ok := object.Object["stringData"].(map[string]any)
	if !ok {
		return
	}
	data, _ := object.Object["data"].(map[string]any)
	if data == nil {
		data = make(map[string]any, len(texts))
	}
	for key, v := range texts {
		text, _ := v.(string) // secretTextError refused anything else
		data[key] = base64.StdEncoding.EncodeToString([]byte(text))
	}
	delete(object.Object, "stringData")
	object.Object["data"] = data
}

var lastAppliedPath = fieldpath.MakePathOrDie("metadata", "annotations", ownership.LastApplied)

// setLastApplied keeps `kubectl apply` working on an object it made: next time
// it removes what is in this annotation and not in its file. An object without
// it, or with one another manager looks after, gets none. True: the manifest
// does not fit into the annotation, which therefore goes.
func setLastApplied(written, manifest, live *unstructured.Unstructured, manager string) bool {
	annotations := written.GetAnnotations()
	if _, pasted := annotations[ownership.LastApplied]; pasted {
		delete(annotations, ownership.LastApplied)
		written.SetAnnotations(annotations)
	}
	existing := live.GetAnnotations()
	if _, ok := existing[ownership.LastApplied]; !ok {
		return false
	}
	ours := ownership.Fields(live, func(e metav1.ManagedFieldsEntry) bool { return e.Manager == manager })
	others := ownership.Fields(live, func(e metav1.ManagedFieldsEntry) bool { return e.Manager != manager })
	if !ours.Has(lastAppliedPath) || others.Has(lastAppliedPath) {
		return false
	}
	record, err := lastAppliedRecord(manifest)
	if err != nil {
		return true
	}
	size := len(ownership.LastApplied) + len(record)
	for name, text := range annotations {
		size += len(name) + len(text)
	}
	for name, text := range existing {
		if _, replaced := annotations[name]; !replaced && name != ownership.LastApplied {
			size += len(name) + len(text)
		}
	}
	if size > maxAnnotationsBytes {
		return true
	}
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[ownership.LastApplied] = record
	written.SetAnnotations(annotations)
	return false
}

// lastAppliedRecord is the manifest as kubectl writes it there, to the byte: the
// same file is no change for it.
func lastAppliedRecord(manifest *unstructured.Unstructured) (string, error) {
	record := manifest.DeepCopy()
	dropServerFields(record)
	metadata, _ := record.Object["metadata"].(map[string]any)
	if metadata != nil {
		annotations, _ := metadata["annotations"].(map[string]any)
		if annotations == nil {
			annotations = map[string]any{}
		}
		delete(annotations, ownership.LastApplied)
		metadata["annotations"] = annotations
	}
	data, err := json.Marshal(record.Object)
	return string(data) + "\n", err
}
