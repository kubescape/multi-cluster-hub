package ingest

import (
	"encoding/json"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

var secrets = hub.Kind{Version: "v1", Resource: "secrets"}

// kubectl apply keeps the whole object in this annotation, values included.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// IsSecret reports whether objects of kind hold the values of Secrets.
func IsSecret(kind hub.Kind) bool {
	return kind == secrets
}

// Redact returns a Secret without its values: data, stringData and the annotation of
// kubectl apply go, the rest stays. It returns objects of other kinds as they are.
// It also takes a merge patch of a Secret.
func Redact(kind hub.Kind, object []byte) ([]byte, error) {
	if !IsSecret(kind) {
		return object, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(object, &fields); err != nil {
		return nil, err
	}
	delete(fields, "data")
	delete(fields, "stringData")
	var metadata struct {
		Annotations map[string]json.RawMessage `json:"annotations"`
	}
	if raw, ok := fields["metadata"]; ok {
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
	}
	if _, ok := metadata.Annotations[lastAppliedAnnotation]; ok {
		redacted, err := withoutAnnotation(fields["metadata"], lastAppliedAnnotation)
		if err != nil {
			return nil, err
		}
		fields["metadata"] = redacted
	}
	return json.Marshal(fields)
}

// withoutAnnotation returns the metadata of an object without one annotation.
func withoutAnnotation(raw json.RawMessage, name string) (json.RawMessage, error) {
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, err
	}
	var annotations map[string]json.RawMessage
	if err := json.Unmarshal(metadata["annotations"], &annotations); err != nil {
		return nil, err
	}
	delete(annotations, name)
	encoded, err := json.Marshal(annotations)
	if err != nil {
		return nil, err
	}
	metadata["annotations"] = encoded
	return json.Marshal(metadata)
}
