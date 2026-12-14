// exec_exit_code_test.go verifies the one terminal message an exec session
// ends its output with: EXIT with the command's own code (non-zero included),
// ERROR alone for a stream lost before its status.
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

func TestExecEndsWithOneTerminalMessage(t *testing.T) {
	for _, tt := range []struct {
		name     string
		result   error
		wantType ExecOutputType
		wantCode int32
	}{
		{name: "success", result: nil, wantType: ExecOutputExit, wantCode: 0},
		{name: "the command's exit code is an exit, not an error", result: utilexec.CodeExitError{Err: errors.New("command terminated with exit code 3"), Code: 3}, wantType: ExecOutputExit, wantCode: 3},
		{name: "lost status is an error, not a success", result: kubernetes.ErrExecStatusMissing, wantType: ExecOutputError},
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
			var terminal []*ExecOutputMessage
			timeout := time.After(2 * time.Second)
		collect:
			for {
				select {
				case msg, ok := <-es.OutputChan():
					if !ok {
						break collect
					}
					if msg.Type == ExecOutputExit || msg.Type == ExecOutputError {
						terminal = append(terminal, msg)
					}
				case <-timeout:
					t.Fatal("the output did not end")
				}
			}
			if len(terminal) != 1 {
				t.Fatalf("terminal messages = %d, want exactly one", len(terminal))
			}
			got := terminal[0]
			if got.Type != tt.wantType {
				t.Fatalf("terminal message type = %d, want %d", got.Type, tt.wantType)
			}
			if got.Type == ExecOutputExit && got.ExitCode != tt.wantCode {
				t.Fatalf("exit code = %d, want %d", got.ExitCode, tt.wantCode)
			}
			if got.Type == ExecOutputError && !errors.Is(got.Error, tt.result) {
				t.Fatalf("error = %v, want %v", got.Error, tt.result)
			}
			_ = es.Stop()
		})
	}
}
