package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"igloo/cmd/internal/must"
)

// resolveClientIP runs one request through clientIPMiddleware and returns
// what clientIP saw, along with RemoteAddr as the handler received it.
func resolveClientIP(t *testing.T, trustedProxies string, remoteAddr string, headers http.Header) (ip string, seenRemoteAddr string) {
	t.Helper()

	prefixes, err := parseTrustedProxies(trustedProxies)
	if err != nil {
		t.Fatalf("parseTrustedProxies(%q): %v", trustedProxies, err)
	}

	handler := clientIPMiddleware(prefixes)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip = clientIP(r)
		seenRemoteAddr = r.RemoteAddr
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = remoteAddr
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	handler.ServeHTTP(httptest.NewRecorder(), req)
	return ip, seenRemoteAddr
}

func TestClientIPMiddleware(t *testing.T) {
	spoofed := http.Header{
		"X-Forwarded-For": {"203.0.113.44"},
		"X-Real-Ip":       {"203.0.113.45"},
		"True-Client-Ip":  {"203.0.113.46"},
	}

	tests := []struct {
		name           string
		trustedProxies string
		remoteAddr     string
		headers        http.Header
		want           string
	}{
		{
			name:       "no trusted proxies ignores forwarded headers",
			remoteAddr: "198.51.100.7:54321",
			headers:    spoofed,
			want:       "198.51.100.7",
		},
		{
			name:       "no trusted proxies reads an IPv6 peer",
			remoteAddr: "[2001:db8::1]:12345",
			want:       "2001:db8::1",
		},
		{
			name:       "IPv4-mapped peer folds to IPv4",
			remoteAddr: "[::ffff:198.51.100.7]:54321",
			want:       "198.51.100.7",
		},
		{
			name:           "untrusted peer ignores forwarded headers",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "198.51.100.7:54321",
			headers:        spoofed,
			want:           "198.51.100.7",
		},
		{
			name:           "trusted peer names its client",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"203.0.113.10"}},
			want:           "203.0.113.10",
		},
		{
			name:           "trusted peer behind an IPv4-mapped listener",
			trustedProxies: "127.0.0.1",
			remoteAddr:     "[::ffff:127.0.0.1]:40000",
			headers:        http.Header{"X-Forwarded-For": {"203.0.113.10"}},
			want:           "203.0.113.10",
		},
		{
			name:           "client-sent entries left of the client are ignored",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"192.0.2.99, 203.0.113.10"}},
			want:           "203.0.113.10",
		},
		{
			name:           "trusted inner proxy is skipped",
			trustedProxies: "10.0.0.0/24",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"192.0.2.99, 203.0.113.10, 10.0.0.3"}},
			want:           "203.0.113.10",
		},
		{
			name:           "duplicate headers merge in order",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"192.0.2.99", "203.0.113.10"}},
			want:           "203.0.113.10",
		},
		{
			name:           "trusted peer ignores other forwarded headers",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Real-Ip": {"203.0.113.45"}, "True-Client-Ip": {"203.0.113.46"}},
			want:           "10.0.0.2",
		},
		{
			name:           "trusted peer without X-Forwarded-For stays the client",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			want:           "10.0.0.2",
		},
		{
			name:           "fallback to an IPv4-mapped trusted peer folds to IPv4",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "[::ffff:10.0.0.2]:40000",
			want:           "10.0.0.2",
		},
		{
			name:           "chain of only trusted hops stays the peer",
			trustedProxies: "10.0.0.0/24",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"10.0.0.3"}},
			want:           "10.0.0.2",
		},
		{
			name:           "malformed entry fails closed to the peer",
			trustedProxies: "10.0.0.2",
			remoteAddr:     "10.0.0.2:40000",
			headers:        http.Header{"X-Forwarded-For": {"203.0.113.10, not-an-ip"}},
			want:           "10.0.0.2",
		},
		{
			name:           "IPv6 trusted proxy",
			trustedProxies: "::1",
			remoteAddr:     "[::1]:40000",
			headers:        http.Header{"X-Forwarded-For": {"2001:db8::44"}},
			want:           "2001:db8::44",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, seenRemoteAddr := resolveClientIP(t, tt.trustedProxies, tt.remoteAddr, tt.headers)
			if got != tt.want {
				t.Fatalf("clientIP() = %q, want %q", got, tt.want)
			}
			if seenRemoteAddr != tt.remoteAddr {
				t.Fatalf("RemoteAddr rewritten to %q, want %q", seenRemoteAddr, tt.remoteAddr)
			}
		})
	}
}

func TestFromTrustedProxy(t *testing.T) {
	prefixes, err := parseTrustedProxies("10.0.0.0/24, fe80::1")
	must.NoErr(t, err)
	for _, tt := range []struct {
		remoteAddr string
		want       bool
	}{
		{"10.0.0.5:51234", true},
		{"[::ffff:10.0.0.5]:51234", true},
		{"[fe80::1%eth0]:51234", true},
		{"10.0.1.5:51234", false},
		{"[fe80::2%eth0]:51234", false},
		{"not an address", false},
	} {
		got := fromTrustedProxy(&http.Request{RemoteAddr: tt.remoteAddr}, prefixes)
		must.Eq(t, tt.remoteAddr, got, tt.want)
	}
}

func TestClientIPFallsBackToRemoteAddr(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "[2001:db8::1]:12345"

	if got := clientIP(req); got != "2001:db8::1" {
		t.Fatalf("clientIP() = %q, want parsed RemoteAddr host", got)
	}
}
