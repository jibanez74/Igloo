package main

import (
	"net"
	"net/http"
	"net/netip"
	"slices"

	"github.com/go-chi/chi/v5/middleware"
)

// Any client can send X-Forwarded-For, so it is ignored unless the TCP peer is a
// trusted proxy; then the client is its right-most entry that is not itself
// trusted. RemoteAddr is never rewritten, so the request log keeps the real peer.
func clientIPMiddleware(trustedProxies []netip.Prefix) func(http.Handler) http.Handler {
	if len(trustedProxies) == 0 {
		return middleware.ClientIPFromRemoteAddr
	}

	prefixes := make([]string, len(trustedProxies))
	for i, prefix := range trustedProxies {
		prefixes[i] = prefix.String()
	}
	return middleware.ClientIPFromXFF(prefixes...)
}

// When none was resolved (a trusted proxy sent no usable X-Forwarded-For) the
// peer stands in: the proxy's shared bucket is safe, a header value never is.
func clientIP(r *http.Request) string {
	if ip := middleware.GetClientIP(r.Context()); ip != "" {
		return ip
	}
	return remoteAddrIP(r.RemoteAddr)
}

// IPv4-mapped addresses fold to IPv4 as clientIPMiddleware stores them, so the
// fallback keys a client the same way.
func remoteAddrIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// Like chi's own check, it ignores an IPv6 zone, which no prefix contains.
func fromTrustedProxy(r *http.Request, trustedProxies []netip.Prefix) bool {
	peer, err := netip.ParseAddr(remoteAddrIP(r.RemoteAddr))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(trustedProxies, func(proxy netip.Prefix) bool { return proxy.Contains(peer.WithZone("")) })
}
