// errors_test.go pins the short reasons a page shows for a source that could
// not be read: a registry's 401 with and without credentials, rate limits,
// timeouts, unknown hosts, refused addresses and connections, an index's
// status, and a long unknown error cut short on a character boundary.
package sources

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"unicode/utf8"

	"oras.land/oras-go/v2/registry/remote/errcode"
)

func TestDescribe(t *testing.T) {
	anonymous := Source{Name: "hub"}
	withPassword := Source{Name: "private", Username: "u", Password: "p"}
	registry401 := fmt.Errorf("source %q: %w", "hub", &errcode.ErrorResponse{StatusCode: 401, URL: nil})
	for _, tc := range []struct {
		source Source
		err    error
		want   string
	}{
		{anonymous, registry401, "asks for credentials (401)"},
		{withPassword, registry401, "refused the credentials (401)"},
		{anonymous, &errcode.ErrorResponse{StatusCode: 429}, "rate limit reached, try later (429)"},
		{anonymous, fmt.Errorf("source %q: index %w", "x", &StatusError{Code: 503}), "server error (503)"},
		{anonymous, fmt.Errorf("x: %w", context.DeadlineExceeded), "did not answer in time"},
		{anonymous, &net.DNSError{Name: "charts.example.invalid", IsNotFound: true}, "host charts.example.invalid not found"},
		{anonymous, fmt.Errorf("%w: elsewhere", ErrNotAllowed), "its address is not allowed for chart requests"},
	} {
		if got := Describe(tc.source, tc.err); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, got, tc.want)
		}
	}
	long := errors.New(strings.Repeat("x", 500))
	if got := Describe(anonymous, long); len(got) > maxDescribed+len("…") {
		t.Fatalf("not cut: %d", len(got))
	}
	if Describe(anonymous, nil) != "" {
		t.Fatal("no error, no reason")
	}
}

func TestDescribeKeepsUTF8AndPlatformWordingOut(t *testing.T) {
	// A localised system message cut near the bound must stay valid UTF-8:
	// protobuf refuses a string that is not, and the whole answer with it.
	for offset := 0; offset < 4; offset++ {
		// Two- and three-byte characters, as a localised message has.
		text := strings.Repeat("a", maxDescribed-3+offset) + strings.Repeat("échec €… ", 20)
		if got := Describe(Source{}, errors.New(text)); !utf8.ValidString(got) {
			t.Fatalf("offset %d: invalid UTF-8 %q", offset, got)
		}
	}
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connectex: connexion refusée")}
	if got := Describe(Source{}, fmt.Errorf("get index: %w", refused)); got != "could not connect" {
		t.Fatalf("a refused dial: %q", got)
	}
	if got := Describe(Source{}, &net.DNSError{Name: "x.example.com", Err: "server misbehaving"}); got != "could not resolve host x.example.com" {
		t.Fatalf("a DNS failure that is not a missing name: %q", got)
	}
}
