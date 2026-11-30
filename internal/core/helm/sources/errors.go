// errors.go says in a few words why a source could not be read. The errors
// the chart client gets carry whole request URLs, registry scopes and nested
// causes — fine in a log, unreadable on a page that lists every source. The
// pages show Describe's line; the reason is the same for every chart of a
// source, so one line per source is enough.
//
// The line goes into protobuf strings, which must be valid UTF-8: an unknown
// error (on Windows often in the system's own language) is cut on a character
// boundary, never inside one.
package sources

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"unicode/utf8"

	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote/errcode"
)

// StatusError is an HTTP repository's answer other than 200.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("answered %d %s", e.Code, http.StatusText(e.Code))
}

// maxDescribed bounds a reason no case below recognises, in bytes.
const maxDescribed = 160

// Describe is why source could not be read, in a few words.
func Describe(source Source, err error) string {
	if err == nil {
		return ""
	}
	if reason := describeKnown(source, err); reason != "" {
		return reason
	}
	return cutUTF8(strings.ToValidUTF8(err.Error(), "?"), maxDescribed)
}

// describeKnown names the errors a source commonly ends with; "" for others.
func describeKnown(source Source, err error) string {
	var status *StatusError
	var registry *errcode.ErrorResponse
	var dns *net.DNSError
	var netErr net.Error
	var opErr *net.OpError
	switch {
	case errors.Is(err, ErrNotAllowed):
		return "its address is not allowed for chart requests"
	case errors.Is(err, ErrNotIndex):
		return "answers, but not with a chart repository index"
	case errors.Is(err, context.Canceled):
		return "the request was cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "did not answer in time"
	case errors.As(err, &dns) && dns.IsNotFound:
		return fmt.Sprintf("host %s not found", dns.Name)
	case errors.As(err, &dns):
		return fmt.Sprintf("could not resolve host %s", dns.Name)
	case errors.As(err, &opErr) && opErr.Op == "dial":
		// Refused, unreachable, reset: the platform's wording differs (on
		// Windows it is localised), the meaning does not.
		return "could not connect"
	case errors.As(err, &status):
		return describeStatus(source, status.Code)
	case errors.As(err, &registry):
		return describeStatus(source, registry.StatusCode)
	case errors.Is(err, errdef.ErrNotFound):
		return "nothing found at this address (404)"
	}
	return ""
}

// cutUTF8 is text cut to at most limit bytes on a character boundary, with
// an ellipsis when cut.
func cutUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// describeStatus names what an HTTP status means for a source.
func describeStatus(source Source, code int) string {
	switch code {
	case http.StatusUnauthorized:
		if anonymous(source) {
			return "asks for credentials (401)"
		}
		return "refused the credentials (401)"
	case http.StatusForbidden:
		return "refused access (403)"
	case http.StatusNotFound:
		return "has no index at this address (404)"
	case http.StatusTooManyRequests:
		return "rate limit reached, try later (429)"
	}
	if code >= 500 {
		return fmt.Sprintf("server error (%d)", code)
	}
	return fmt.Sprintf("answered %d %s", code, http.StatusText(code))
}
