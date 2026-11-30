// server_warnings.go keeps what a cluster's API server said in Warning
// headers during one health check, and adds it to the check's error.
//
// client-go replaces the message of a refused request with a generic text
// ("the server has asked for the client to provide credentials" for any 401
// of discovery), so the reason a server gives in its Status body is lost. A
// server that wants a client to see why — for example a proxy in front of the
// cluster that asks for a renewal at a given address — repeats it in a
// "299" Warning header, the standard Kubernetes channel every client receives;
// kubectl prints it. Without this the health check would drop it into klog.
package kubernetes

import (
	"strings"
	"sync"
)

// maxServerWarnings bounds the texts kept for one check.
const maxServerWarnings = 3

// maxServerWarningLength bounds one kept text.
const maxServerWarningLength = 512

// serverWarnings is a rest.WarningHandler for one health check. Safe for
// concurrent use.
type serverWarnings struct {
	mu    sync.Mutex
	texts []string
}

// HandleWarningHeader keeps up to maxServerWarnings distinct texts.
func (w *serverWarnings) HandleWarningHeader(_ int, _ string, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if len(text) > maxServerWarningLength {
		text = strings.ToValidUTF8(text[:maxServerWarningLength], "") + "…"
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.texts) >= maxServerWarnings {
		return
	}
	for _, kept := range w.texts {
		if kept == text {
			return
		}
	}
	w.texts = append(w.texts, text)
}

// annotate returns err with the kept texts in its message; err itself stays
// reachable through errors.Is / errors.As. A nil err or no text returns err.
func (w *serverWarnings) annotate(err error) error {
	if err == nil || w == nil {
		return err
	}
	w.mu.Lock()
	texts := append([]string(nil), w.texts...)
	w.mu.Unlock()
	if len(texts) == 0 {
		return err
	}
	return &serverWarningError{err: err, texts: texts}
}

// serverWarningError is an error with what the server said about it.
type serverWarningError struct {
	err   error
	texts []string
}

func (e *serverWarningError) Error() string {
	return e.err.Error() + " (the server says: " + strings.Join(e.texts, "; ") + ")"
}

func (e *serverWarningError) Unwrap() error { return e.err }
