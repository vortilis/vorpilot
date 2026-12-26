// apply_warnings.go — the warnings the API server sends while ApplyManifest
// applies a document (a Warning header with code 299): Pod Security "warn",
// deprecated APIs and fields, a ValidatingAdmissionPolicy with Warn, an
// admission webhook. kubectl prints them; the UI showed nothing, so a user
// learned of a "warn" policy only when it became "enforce".
//
// How a warning reaches its document: applyClient (apply.go) and
// GetDynamicClient (handler.go) install contextWarningHandler on every config
// they build, and client-go hands it the context of the request that got the
// header. documentResult gives each document a context with its own
// warningCollector, so a warning lands on the document whose request drew it —
// the GET before the write, the write itself and the wait for a CRD of the same
// manifest all count. A request
// without a collector (GetManifest, PatchResource, a request of an older path)
// logs the warning as client-go's default handler did.
//
// Limits keep a chatty policy from growing the response without bound: a text
// is cut at 4 KiB, a document keeps 5 distinct texts, the response keeps 64 KiB
// of texts (applyManifestResources), and every distinct text left out is
// counted in the document's warnings_omitted. A repeat is never counted: the
// GET before an SSA usually draws the same warnings as the write.
package operations

import (
	"context"
	"hash/fnv"
	"strings"
	"sync"
	"unicode/utf8"

	"k8s.io/client-go/rest"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

const (
	// warningCode is the only code RFC 7234 / Kubernetes use for API warnings;
	// client-go's own WarningLogger keeps only this one too.
	warningCode = 299

	// maxWarningTextBytes caps one text, the "…" that marks a cut included.
	maxWarningTextBytes = 4 << 10
	// maxWarningsPerDocument caps the distinct texts a document keeps.
	maxWarningsPerDocument = 5
	// maxWarningBytesPerResponse caps the texts of one ApplyManifest response.
	maxWarningBytesPerResponse = 64 << 10
	// maxSeenWarnings bounds the hashes a document remembers to tell a repeat
	// from a new text. Past it a text is counted as omitted even if it repeats
	// one seen before: only a document drawing hundreds of distinct warnings
	// gets there, and then the count is approximate anyway.
	maxSeenWarnings = 256

	warningCutMark = "…"
)

// warningCollector gathers the warnings of one document. Safe for concurrent
// use: client-go calls the handler from the goroutine of each request, and
// nothing guarantees one document's requests never overlap. The zero value is
// ready and allocates nothing until the first warning.
type warningCollector struct {
	mu      sync.Mutex
	texts   []string
	seen    map[uint64]struct{}
	omitted int32
}

func (c *warningCollector) add(code int, text string) {
	if code != warningCode || text == "" {
		return
	}
	text = cutWarningText(text)
	key := warningHash(text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, repeat := c.seen[key]; repeat {
		return
	}
	if len(c.seen) >= maxSeenWarnings {
		c.omitted++
		return
	}
	if c.seen == nil {
		c.seen = make(map[uint64]struct{})
	}
	c.seen[key] = struct{}{}
	if len(c.texts) >= maxWarningsPerDocument {
		c.omitted++
		return
	}
	c.texts = append(c.texts, text)
}

// result returns the kept texts (nil when none) and the count left out.
func (c *warningCollector) result() ([]string, int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.texts) == 0 {
		return nil, c.omitted
	}
	return append([]string(nil), c.texts...), c.omitted
}

// cutWarningText cuts a text longer than maxWarningTextBytes at a UTF-8
// boundary and marks the cut, so the result is valid UTF-8 (protobuf refuses
// anything else) and never longer than the cap.
func cutWarningText(text string) string {
	if len(text) <= maxWarningTextBytes {
		return text
	}
	cut := maxWarningTextBytes - len(warningCutMark)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.ToValidUTF8(text[:cut], "") + warningCutMark
}

func warningHash(text string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return h.Sum64()
}

type warningCollectorKey struct{}

func withWarningCollector(ctx context.Context, c *warningCollector) context.Context {
	return context.WithValue(ctx, warningCollectorKey{}, c)
}

func warningCollectorFrom(ctx context.Context) *warningCollector {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(warningCollectorKey{}).(*warningCollector)
	return c
}

// contextWarningHandler routes a warning to the collector of the request's
// context, or logs it as client-go's default handler does when there is none.
type contextWarningHandler struct{}

var _ rest.WarningHandlerWithContext = contextWarningHandler{}

// source names who sent the header (usually "-"); only the log uses it.
func (contextWarningHandler) HandleWarningHeaderWithContext(ctx context.Context, code int, source, text string) {
	if c := warningCollectorFrom(ctx); c != nil {
		c.add(code, text)
		return
	}
	rest.WarningLogger{}.HandleWarningHeaderWithContext(ctx, code, source, text)
}

// installWarningHandler makes config's clients report warnings to
// contextWarningHandler. WarningHandlerWithContext wins over a WarningHandler
// set before, and survives rest.CopyConfig and dynamic.ConfigFor.
func installWarningHandler(config *rest.Config) {
	if config != nil {
		config.WarningHandlerWithContext = contextWarningHandler{}
	}
}

// warningBudget is the response-wide cap on warning texts. Texts are taken in
// document order while they fit; the first that does not and every one after
// it — in that document and the next — move to their document's
// warnings_omitted, so the same response always keeps the same texts.
type warningBudget struct {
	remaining int
	exhausted bool
}

func newWarningBudget() *warningBudget {
	return &warningBudget{remaining: maxWarningBytesPerResponse}
}

func (b *warningBudget) trim(result *scoutv1.ResourceApplyResult) {
	if len(result.Warnings) == 0 {
		return
	}
	kept := result.Warnings[:0]
	for _, text := range result.Warnings {
		if !b.exhausted && len(text) <= b.remaining {
			b.remaining -= len(text)
			kept = append(kept, text)
			continue
		}
		b.exhausted = true
		result.WarningsOmitted++
	}
	if len(kept) == 0 {
		kept = nil
	}
	result.Warnings = kept
}
