// cluster_client_probeinteractive_test.go — unit coverage for
// probeExecInteractive, a regression guard. It ensures
// the explicit ProbeCluster path keeps the kubeconfig InteractiveMode (and marks
// the launch interactive) for ANY plugin that may need an interactive acquire —
// LikelyInteractive or Unknown (the latter now also covers the former cache
// plugins) — so the probe can re-authenticate AND shares the data-path Authenticator/token
// (same fork cache key) instead of forcing InteractiveMode=Never (which split the
// cache key and left the cluster "sign-in required" forever). Only definitely-
// silent plugins keep Never. Same predicate as the no-acquire gate.
package kubernetes

import (
	"testing"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"vortilis.com/vorpilot/internal/config"
)

func TestProbeExecInteractive(t *testing.T) {
	tests := []struct {
		name            string
		exec            *clientcmdapi.ExecConfig
		wantForceNever  bool
		wantInteractive bool
	}{
		{
			name:            "nil exec (token/cert auth) — no-op",
			exec:            nil,
			wantForceNever:  false,
			wantInteractive: false,
		},
		{
			name:            "LikelyInteractive kubelogin --login=interactive shares data-path",
			exec:            &clientcmdapi.ExecConfig{Command: "kubelogin", Args: []string{"get-token", "--login=interactive"}},
			wantForceNever:  false,
			wantInteractive: true,
		},
		{
			name:            "Silent aws eks forces Never",
			exec:            &clientcmdapi.ExecConfig{Command: "aws", Args: []string{"eks", "get-token", "--cluster-name", "x"}},
			wantForceNever:  true,
			wantInteractive: false,
		},
		{
			// An Unknown plugin (an unrecognized CLI) may prompt, so the
			// probe MUST keep InteractiveMode (interactive=true) — both to open the
			// browser AND to share the data-path Authenticator/token. The earlier
			// Unknown→forceNever split left such clusters un-re-authable by the click.
			name:            "Unknown plugin keeps InteractiveMode (re-authable)",
			exec:            &clientcmdapi.ExecConfig{Command: "totally-unrecognized-plugin"},
			wantForceNever:  false,
			wantInteractive: true,
		},
		{
			// Former cache plugin tsh now classifies Unknown → interactive
			// (the probe can re-auth), consistent with the no-acquire gate.
			name:            "former cache plugin tsh (now Unknown) → interactive",
			exec:            &clientcmdapi.ExecConfig{Command: "tsh", Args: []string{"kube", "credentials"}},
			wantForceNever:  false,
			wantInteractive: true,
		},
		{
			// By basename: a full-path interactive plugin classifies LikelyInteractive
			// and keeps InteractiveMode (shares the data-path Authenticator).
			name:            "full-path kubelogin --login=interactive shares data-path",
			exec:            &clientcmdapi.ExecConfig{Command: "/opt/homebrew/bin/kubelogin", Args: []string{"get-token", "--login=interactive"}},
			wantForceNever:  false,
			wantInteractive: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := newTestCM(t)
			cm.appConfig = &config.Config{}
			gotForceNever, gotInteractive := cm.probeExecInteractive(tt.exec)
			if gotForceNever != tt.wantForceNever || gotInteractive != tt.wantInteractive {
				t.Errorf("probeExecInteractive() = (forceNever=%v, interactive=%v), want (forceNever=%v, interactive=%v)",
					gotForceNever, gotInteractive, tt.wantForceNever, tt.wantInteractive)
			}
		})
	}
}
