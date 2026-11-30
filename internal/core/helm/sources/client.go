// client.go is the only HTTP client chart traffic goes through. A server
// reaches nothing but the hosts of its administrator's sources: a chart
// repository's address can come from a request and a subchart's from a
// release Secret anyone with write access could forge, so every connection is
// checked — the host against the list, and the address it resolves to against
// internal ranges (loopback, private, link-local and so cloud metadata,
// carrier-grade NAT, unspecified, multicast), unless the source allows
// internal addresses — and a cloud's metadata addresses stay refused even
// then. The check runs at dial time, after DNS, so a name that resolves
// inside is refused too; redirects are checked the same way, and none may go
// from https to http (the credentials would follow in clear). Chart
// archives, whose address a configured source's index gives, may also come
// from any public host (Guard.ForArchives). Desktop requests leave from the
// user's machine and are not restricted beyond that.
package sources

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// Limits bound what one request may cost.
type Limits struct {
	// Timeout bounds one request, body included.
	Timeout time.Duration
	// MaxIndexBytes bounds a repository index (or an OCI tag list);
	// MaxChartBytes a chart archive.
	MaxIndexBytes int64
	MaxChartBytes int64
	// MaxRedirects bounds the redirects one request follows.
	MaxRedirects int
}

// ErrNotAllowed reports a request outside the allowed sources or ranges.
var ErrNotAllowed = errors.New("address not allowed for chart requests")

// Guard decides which addresses chart requests may reach.
type Guard struct {
	// open: Desktop — any host, internal addresses included.
	open bool
	// public: hosts outside the list are allowed when they resolve to public
	// addresses only (ForArchives).
	public bool
	// hosts maps an allowed host[:port] (lower case) to whether it may
	// resolve to internal addresses.
	hosts map[string]bool
	// current, when set, is the list in effect now (DynamicGuard): its hosts
	// are read at every check, so sources added at run time are reachable
	// and removed ones are not.
	current func() []Source
}

// DynamicGuard allows the hosts of the sources current returns at the time
// of each check (a server whose list an administrator extends at run time).
func DynamicGuard(current func() []Source) *Guard {
	return &Guard{current: current}
}

// hostsNow is the host map in effect: the fixed one, or the current list's.
func (g *Guard) hostsNow() map[string]bool {
	if g.current == nil {
		return g.hosts
	}
	return SourcesGuard(g.current()).hosts
}

// OpenGuard allows everything (Desktop).
func OpenGuard() *Guard { return &Guard{open: true} }

// ForArchives is the guard for chart archives: the sources' hosts as g
// allows them, and any other host that resolves to public addresses only.
// An archive's address comes from the index of a configured source — the
// administrator trusts that index — and public repositories serve archives
// from elsewhere (GitHub releases, a registry's CDN behind a redirect).
// Internal addresses stay refused outside the sources that allow them.
func (g *Guard) ForArchives() *Guard {
	if g.open {
		return g
	}
	return &Guard{public: true, hosts: g.hosts, current: g.current}
}

// SourcesGuard allows the hosts of sources only (a server). A source written
// with its scheme's default port is kept without it, as one written without
// a port: a redirect to the same host names no port.
func SourcesGuard(list []Source) *Guard {
	g := &Guard{hosts: map[string]bool{}}
	for _, source := range list {
		host := strings.ToLower(source.Host())
		if name, port, err := net.SplitHostPort(host); err == nil && (port == "443" || port == "80") {
			host = name
		}
		if host != "" {
			g.hosts[host] = g.hosts[host] || source.AllowInternal
		}
	}
	return g
}

// allowedHost reports whether host[:port] is a source's and whether it may
// resolve inside. A source written without a port allows the default ones.
func (g *Guard) allowedHost(hostport string) (allowed, internal bool) {
	if g.open {
		return true, true
	}
	hosts := g.hostsNow()
	hostport = strings.ToLower(hostport)
	if internal, ok := hosts[hostport]; ok {
		return true, internal
	}
	host, port, err := net.SplitHostPort(hostport)
	if err == nil && (port == "443" || port == "80") {
		if internal, ok := hosts[host]; ok {
			return true, internal
		}
	}
	return g.public, false
}

// CheckURL refuses a URL whose host is not a source's (before any I/O).
func (g *Guard) CheckURL(host string) error {
	if ok, _ := g.allowedHost(host); !ok {
		return fmt.Errorf("%w: %s is not a configured source", ErrNotAllowed, host)
	}
	return nil
}

// specialRanges are the ranges net.IP's predicates leave out that a server
// must not reach either: carrier-grade NAT, IETF protocol assignments (a
// cloud's metadata service lives there), benchmarking, reserved and
// broadcast, and NAT64 prefixes (which reach IPv4, private ranges included,
// from an IPv6-only cluster).
var specialRanges = func() []*net.IPNet {
	var out []*net.IPNet
	for _, cidr := range []string{
		"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "255.255.255.255/32",
		"64:ff9b::/96", "64:ff9b:1::/48",
	} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err) // a typo in the list above
		}
		out = append(out, network)
	}
	return out
}()

// neverRanges are refused on a server even for a source that allows internal
// addresses: allowInternal is for a chart repository inside the cluster or
// the network, never for a cloud's instance metadata service, which hands out
// the node's credentials (link-local, AWS's IPv6 one, Alibaba's inside
// carrier-grade NAT).
var neverRanges = func() []*net.IPNet {
	var out []*net.IPNet
	for _, cidr := range []string{"169.254.0.0/16", "fe80::/10", "fd00:ec2::254/128", "100.100.100.200/32"} {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err) // a typo in the list above
		}
		out = append(out, network)
	}
	return out
}()

// isNever: an address no server source may reach.
func isNever(ip net.IP) bool {
	for _, network := range neverRanges {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// isInternal: an address a server must not reach unless allowed.
func isInternal(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, network := range specialRanges {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// resolver is net.DefaultResolver's lookup (tests replace it).
type resolver func(ctx context.Context, host string) ([]net.IPAddr, error)

// dialer returns a DialContext that checks host and resolved address.
func (g *Guard) dialer(resolve resolver) func(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		allowed, internal := g.allowedHost(addr)
		if !allowed {
			return nil, fmt.Errorf("%w: %s is not a configured source", ErrNotAllowed, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := resolve(ctx, host)
		if err != nil {
			return nil, err
		}
		lastErr := fmt.Errorf("%w: %s resolves to no address", ErrNotAllowed, host)
		for _, ip := range ips {
			if !g.open && isNever(ip.IP) {
				lastErr = fmt.Errorf("%w: %s resolves to a link-local or metadata address", ErrNotAllowed, host)
				continue
			}
			if !internal && isInternal(ip.IP) {
				lastErr = fmt.Errorf("%w: %s resolves to an internal address", ErrNotAllowed, host)
				continue
			}
			conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// NewHTTPClient is the chart client of guard with limits.
func NewHTTPClient(guard *Guard, limits Limits) *http.Client {
	return newHTTPClient(guard, limits, net.DefaultResolver.LookupIPAddr)
}

func newHTTPClient(guard *Guard, limits Limits, resolve resolver) *http.Client {
	transport := &http.Transport{
		DialContext:           guard.dialer(resolve),
		TLSHandshakeTimeout:   limits.Timeout,
		ResponseHeaderTimeout: limits.Timeout,
		MaxIdleConns:          4,
		IdleConnTimeout:       limits.Timeout,
	}
	// A proxy would dial on the server's behalf, past the check; Desktop uses
	// the user's proxy settings like any other program there.
	if guard.open {
		transport.Proxy = http.ProxyFromEnvironment
	}
	return &http.Client{
		Transport: transport,
		Timeout:   limits.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= limits.MaxRedirects {
				return fmt.Errorf("more than %d redirects", limits.MaxRedirects)
			}
			// Go keeps the Authorization header on a redirect to the same host,
			// so an https source sent to http would hand its password over in
			// clear.
			if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return fmt.Errorf("redirect from https to %s refused", req.URL.Scheme)
			}
			return guard.CheckURL(req.URL.Host)
		},
	}
}
