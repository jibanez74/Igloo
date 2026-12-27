package main

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

func isAllowedWatchRoomOrigin(r *http.Request, trustedProxies []netip.Prefix) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}

	originURL, err := url.Parse(origin)
	if err != nil {
		return false
	}

	// Behind a TLS-terminating proxy the page is https while this hop is http, so
	// match the page's own host, not r.TLS; a cross-site page cannot put this host in
	// its Origin.
	isWebOrigin := originURL.Scheme == "http" || originURL.Scheme == "https"
	matchesHost := isWebOrigin && strings.EqualFold(originURL.Host, r.Host)
	if matchesHost {
		return true
	}

	pageHost := r.Host
	// A trusted proxy that rewrites Host sends the page's in X-Forwarded-Host, and
	// later proxies may append theirs. A page cannot: browsers add no headers of
	// its choosing to a WebSocket handshake. The port the proxy put in Host may then
	// be its own, so Host counts only as written, above.
	forwardedHost, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	forwardedHost = strings.TrimSpace(forwardedHost)
	if forwardedHost != "" && fromTrustedProxy(r, trustedProxies) {
		pageHost = forwardedHost
	}
	return sameWatchRoomOrigin(originURL, "https", pageHost) ||
		sameWatchRoomOrigin(originURL, "http", pageHost) ||
		isAllowedWatchRoomDevOrigin(originURL) ||
		isAllowedWatchRoomLocalDevOrigin(originURL, r.Host)
}

// A browser leaves its scheme's default port out of Origin, while a proxy may
// spell it out in the host it sends.
func sameWatchRoomOrigin(originURL *url.URL, expectedScheme string, expectedHost string) bool {
	defaultPort := ""
	switch expectedScheme {
	case "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	}
	return strings.EqualFold(originURL.Scheme, expectedScheme) &&
		strings.EqualFold(trimPort(originURL.Host, defaultPort), trimPort(expectedHost, defaultPort))
}

// A host that is not a valid host:port, such as "h:8443:443", stays as it is.
func trimPort(host string, port string) string {
	_, _, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	return strings.TrimSuffix(host, ":"+port)
}

func isLocalWatchRoomDevHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func isAllowedWatchRoomDevOrigin(originURL *url.URL) bool {
	viteURL := viteDevServerURL()
	if viteURL == "" {
		return false
	}

	viteOrigin, err := url.Parse(viteURL)
	if err != nil {
		return false
	}

	if viteOrigin.Scheme == "" || viteOrigin.Host == "" {
		return false
	}
	return sameWatchRoomOrigin(originURL, viteOrigin.Scheme, viteOrigin.Host)
}

func isAllowedWatchRoomLocalDevOrigin(originURL *url.URL, requestHost string) bool {
	if viteDevServerURL() == "" {
		return false
	}

	if originURL.Scheme != "http" {
		return false
	}

	if originURL.Port() != "3000" {
		return false
	}

	requestHostName := requestHost
	parsedHost, _, err := net.SplitHostPort(requestHost)
	switch {
	case err == nil:
		requestHostName = parsedHost
	case requestHost == "[::1]":
		requestHostName = "::1"
	}
	return isLocalWatchRoomDevHost(originURL.Hostname()) &&
		isLocalWatchRoomDevHost(requestHostName) &&
		strings.EqualFold(originURL.Hostname(), requestHostName)
}
