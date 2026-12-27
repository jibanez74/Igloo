package main

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"igloo/cmd/internal/must"
)

func TestIsAllowedWatchRoomOrigin(t *testing.T) {
	tests := []struct {
		name          string
		requestURL    string
		host          string
		origin        string
		viteDevServer string
		tls           bool
		want          bool
	}{
		{
			name:       "allows same origin request",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://localhost:8080",
			want:       true,
		},
		{
			name:       "rejects unrelated origin by default",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://evil.example",
			want:       false,
		},
		{
			name:          "allows configured vite dev origin",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "http://localhost:3000",
			viteDevServer: "http://localhost:3000",
			want:          true,
		},
		{
			name:          "requires exact configured vite dev origin",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "http://127.0.0.1:3000",
			viteDevServer: "http://localhost:3000",
			want:          false,
		},
		{
			name:       "rejects the local dev origin without vite env",
			requestURL: "http://localhost:8080/api/watch-rooms/2/ws",
			host:       "localhost:8080",
			origin:     "http://localhost:3000",
			want:       false,
		},
		{
			// Vite's proxy sends Host 127.0.0.1 for a page opened there.
			name:          "allows the local dev origin on another name than the vite env's",
			requestURL:    "http://127.0.0.1:8080/api/watch-rooms/2/ws",
			host:          "127.0.0.1:8080",
			origin:        "http://127.0.0.1:3000",
			viteDevServer: "http://localhost:3000",
			want:          true,
		},
		{
			name:       "allows same origin https request",
			requestURL: "https://igloo.tailnet/api/watch-rooms/2/ws",
			host:       "igloo.tailnet",
			origin:     "https://igloo.tailnet",
			tls:        true,
			want:       true,
		},
		{
			// A TLS-terminating proxy (Caddy, nginx, tailscale serve) that
			// keeps the Host header: the page is https, the hop to Igloo http.
			name:       "allows the same host behind a TLS-terminating proxy",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example",
			want:       true,
		},
		{
			name:       "rejects another host behind a TLS-terminating proxy",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://evil.example",
			want:       false,
		},
		{
			name:       "rejects the same host on another port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example:8443",
			want:       false,
		},
		{
			name:       "rejects a non-web scheme on the same host",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "file://igloo.example",
			want:       false,
		},
		{
			name:       "allows a host that names the https default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "IGLOO.example:443",
			origin:     "https://igloo.example",
			want:       true,
		},
		{
			name:       "allows a host that names the http default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:80",
			origin:     "http://igloo.example",
			want:       true,
		},
		{
			name:       "allows an origin that names its default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example",
			origin:     "https://igloo.example:443",
			want:       true,
		},
		{
			name:       "allows an IPv6 host that names the default port",
			requestURL: "http://[2001:db8::1]/api/watch-rooms/2/ws",
			host:       "[2001:db8::1]:443",
			origin:     "https://[2001:db8::1]",
			want:       true,
		},
		{
			name:       "rejects an http page when the host names the https port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:443",
			origin:     "http://igloo.example",
			want:       false,
		},
		{
			name:       "rejects an https page when the host names the http port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:80",
			origin:     "https://igloo.example",
			want:       false,
		},
		{
			name:       "rejects a default-port page when the host names another port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:8443",
			origin:     "https://igloo.example",
			want:       false,
		},
		{
			name:       "rejects a host with a second port after its own",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:8443:443",
			origin:     "https://igloo.example:8443",
			want:       false,
		},
		{
			name:       "rejects another host that names the default port",
			requestURL: "http://igloo.example/api/watch-rooms/2/ws",
			host:       "igloo.example:443",
			origin:     "https://evil.example",
			want:       false,
		},
		{
			name:          "allows a configured vite dev origin that names the default port",
			requestURL:    "http://localhost:8080/api/watch-rooms/2/ws",
			host:          "localhost:8080",
			origin:        "https://igloo.test",
			viteDevServer: "https://igloo.test:443",
			want:          true,
		},
		{
			name:          "allows an IPv6 local dev origin when the server is on port 80",
			requestURL:    "http://[::1]/api/watch-rooms/2/ws",
			host:          "[::1]",
			origin:        "http://[::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          true,
		},
		{
			name:          "allows an IPv6 local dev origin when the host has a port",
			requestURL:    "http://[::1]:8080/api/watch-rooms/2/ws",
			host:          "[::1]:8080",
			origin:        "http://[::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          true,
		},
		{
			name:          "rejects another local name as the local dev origin",
			requestURL:    "http://[::1]/api/watch-rooms/2/ws",
			host:          "[::1]",
			origin:        "http://localhost:3000",
			viteDevServer: "http://dev.test:3000",
			want:          false,
		},
		{
			name:          "rejects port 3000 of an IPv6 host that is not local",
			requestURL:    "http://[2001:db8::1]/api/watch-rooms/2/ws",
			host:          "[2001:db8::1]",
			origin:        "http://[2001:db8::1]:3000",
			viteDevServer: "http://dev.test:3000",
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.requestURL, nil)
			req.Host = tt.host
			req.Header.Set("Origin", tt.origin)
			if tt.tls {
				req.TLS = &tls.ConnectionState{}
			}
			t.Setenv("VITE_DEV_SERVER", tt.viteDevServer)

			got := isAllowedWatchRoomOrigin(req, nil)
			must.Eq(t, "isAllowedWatchRoomOrigin()", got, tt.want)
		})
	}
}

// A router can forward public port 8443 to a proxy on 443, which then names its
// own port in Host and the public one in X-Forwarded-Host.
func TestIsAllowedWatchRoomOrigin_ForwardedPortDiffersFromHost(t *testing.T) {
	tests := []struct {
		name    string
		trusted string
		origin  string
		want    bool
	}{
		{"the forwarded port", "127.0.0.1", "https://igloo.example:8443", true},
		{"another app on the default port", "127.0.0.1", "https://igloo.example", false},
		{"an origin equal to Host as written", "127.0.0.1", "https://igloo.example:443", true},
		{"a non-web origin equal to Host", "127.0.0.1", "file://igloo.example:443", false},
		{"a proxy not listed leaves only Host", "10.0.0.1", "https://igloo.example", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prefixes, err := parseTrustedProxies(tt.trusted)
			must.NoErr(t, err)
			req := httptest.NewRequest(http.MethodGet, "/api/watch-rooms/2/ws", nil)
			req.RemoteAddr = "127.0.0.1:40000"
			req.Host = "igloo.example:443"
			req.Header.Set("Origin", tt.origin)
			req.Header.Set("X-Forwarded-Host", "igloo.example:8443")

			got := isAllowedWatchRoomOrigin(req, prefixes)
			must.Eq(t, "isAllowedWatchRoomOrigin()", got, tt.want)
		})
	}
}
