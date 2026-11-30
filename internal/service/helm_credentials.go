// Package service - helm_credentials.go: where a server's chart sources get
// their credentials. A source names a Secret (credentialsSecret); Scout reads
// it from its own namespace through the Kubernetes API with its own
// ServiceAccount, which the charts allow to get exactly those Secrets. Read
// outside a cluster (no ServiceAccount), such a source fails with a reason
// rather than going out anonymously.
package service

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sclient "k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"vortilis.com/vorpilot/internal/core/helm"
	"vortilis.com/vorpilot/internal/core/helm/sources"
	logpkg "vortilis.com/vorpilot/pkg/logger"
)

// namesCredentials: some source of list reads its credentials from a Secret.
func namesCredentials(list []sources.Source) bool {
	for _, source := range list {
		if source.CredentialsSecret != "" {
			return true
		}
	}
	return false
}

// inClusterSecrets reads Secrets of this pod's namespace with its
// ServiceAccount; nil outside a cluster (the caller's sources then fail with
// a reason).
func inClusterSecrets(logger *logpkg.Logger) sources.SecretReader {
	namespace := helm.DetectSelf().Namespace
	config, err := rest.InClusterConfig()
	if err == nil && namespace != "" {
		var client k8sclient.Interface
		if client, err = k8sclient.NewForConfig(config); err == nil {
			return func(ctx context.Context, name string) (map[string][]byte, error) {
				secret, err := client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
				if err != nil {
					return nil, err
				}
				return secret.Data, nil
			}
		}
	}
	if logger != nil {
		fields := map[string]any{}
		if err != nil {
			fields["error"] = err.Error()
		}
		logger.TypedWithFields(logpkg.LogTypeConfig, fields).
			Error("chart sources name credentials Secrets, but Scout cannot read Secrets of its namespace: those sources fail")
	}
	return nil
}
