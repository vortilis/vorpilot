// exec_exit_code_test.go verifies which exit event an exec session reports for
// a command's own non-zero exit and for a stream lost before its status.
package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"vortilis.com/vorpilot/internal/kubernetes"
)

type resultExecTransport struct{ result error }

func (t resultExecTransport) Stream(remotecommand.StreamOptions) error { return t.result }

func (t resultExecTransport) StreamWithContext(context.Context, remotecommand.StreamOptions) error {
	return t.result
}

func TestExecReportsCommandExitCodeAndLostStatus(t *testing.T) {
	for _, tt := range []struct {
		name     string
		result   error
		wantErr  bool
		wantCode int32
	}{
		{name: "success", result: nil, wantCode: 0},
		{name: "command exit code is kept", result: utilexec.CodeExitError{Err: errors.New("command terminated with exit code 3"), Code: 3}, wantErr: true, wantCode: 3},
		{name: "lost status is an error, not a success", result: kubernetes.ErrExecStatusMissing, wantErr: true, wantCode: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			es, err := NewExecSession(context.Background(), &ExecConfig{
				ClusterName: "remote-a", Namespace: "default", PodName: "pod",
				Command: []string{"sh"}, TTY: true, Clientset: fake.NewSimpleClientset(),
				RestConfig: &rest.Config{Host: "https://example.test"}, SkipExecutorSetup: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			es.executor = resultExecTransport{result: tt.result}
			if err := es.Start(); err != nil {
				t.Fatal(err)
			}
			var sawErr bool
			var exit *ExecOutputMessage
			timeout := time.After(2 * time.Second)
			for exit == nil {
				select {
				case msg, ok := <-es.OutputChan():
					if !ok {
						t.Fatal("output closed before the exit event")
					}
					switch msg.Type {
					case ExecOutputError:
						sawErr = true
						if tt.result != nil && !errors.Is(msg.Error, tt.result) && msg.Error.Error() != tt.result.Error() {
							t.Fatalf("error event = %v, want %v", msg.Error, tt.result)
						}
					case ExecOutputExit:
						exit = msg
					}
				case <-timeout:
					t.Fatal("no exit event")
				}
			}
			if sawErr != tt.wantErr || exit.ExitCode != tt.wantCode {
				t.Fatalf("error event = %v, exit code = %d; want error %v, code %d", sawErr, exit.ExitCode, tt.wantErr, tt.wantCode)
			}
			_ = es.Stop()
		})
	}
}
