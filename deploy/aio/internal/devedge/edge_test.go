package devedge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stolostron/ocm-fleet/deploy/aio/internal/aioproxy"
)

const (
	testOrigin = "https://ocm-fleet.localhost:8085"
	testHost   = "ocm-fleet.localhost:8085"
)

// newTestEdge builds an Edge with a loopback upstream and a routes directory.
func newTestEdge(t *testing.T, upstream, routesDir string) *Edge {
	t.Helper()
	e, err := New(Config{
		ListenAddr:   "127.0.0.1:0",
		CertFile:     "test.crt",
		KeyFile:      "test.key",
		PublicOrigin: testOrigin,
		Upstream:     upstream,
		RoutesDir:    routesDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// recordingServer serves 200 with the receiving upstream's path, query, and
// Host in response headers, named by name.
func recordingServer(t *testing.T, name string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", name)
		w.Header().Set("X-Seen-Path", r.URL.Path)
		w.Header().Set("X-Query", r.URL.RawQuery)
		w.Header().Set("X-Host-Seen", r.Host)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// blockingUpstream serves requests named by name only after release is
// closed, signalling each arrival on entered without blocking, so a health
// probe can be held in flight and completed deterministically.
func blockingUpstream(t *testing.T, name string, entered chan<- struct{}, release <-chan struct{}) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", name)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// serveRequest runs one request through h with the canonical test Host.
func serveRequest(t *testing.T, h http.Handler, method, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "https://"+testHost+path, body)
	req.Host = testHost
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// writeClaimFile writes one claim JSON file into dir.
func writeClaimFile(t *testing.T, dir, name, prefix, upstream string) {
	t.Helper()
	data, err := json.Marshal(map[string]string{"prefix": prefix, "upstream": upstream})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureLogs redirects the standard logger for the test's duration.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

// writeFile writes content to name in a fresh temp dir and returns its path.
func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitFor polls cond every few milliseconds until true or a 2s deadline.
func waitFor(t *testing.T, message string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s (waited 2s)", message)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestNew_RejectsBadConfig(t *testing.T) {
	base := Config{
		ListenAddr:   "127.0.0.1:8085",
		CertFile:     "test.crt",
		KeyFile:      "test.key",
		PublicOrigin: testOrigin,
		Upstream:     "http://127.0.0.1:8444",
		RoutesDir:    t.TempDir(),
	}
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"missing origin", func(c *Config) { c.PublicOrigin = "" }, "origin is required"},
		{"origin scheme", func(c *Config) { c.PublicOrigin = "http://" + testHost }, "origin scheme must be https"},
		{"origin path", func(c *Config) { c.PublicOrigin = testOrigin + "/idp" }, "origin path must be empty or /"},
		{"origin userinfo", func(c *Config) { c.PublicOrigin = "https://u:p@" + testHost }, "origin must not include userinfo"},
		{"origin query", func(c *Config) { c.PublicOrigin = testOrigin + "?x=1" }, "origin must not include query or fragment"},
		{"origin host", func(c *Config) { c.PublicOrigin = "https://" }, "origin host is required"},
		{"missing listen", func(c *Config) { c.ListenAddr = "" }, "listen address is required"},
		{"missing cert", func(c *Config) { c.CertFile = "" }, "cert file is required"},
		{"missing key", func(c *Config) { c.KeyFile = "" }, "key file is required"},
		{"missing routes dir", func(c *Config) { c.RoutesDir = "" }, "routes directory is required"},
		{"missing upstream", func(c *Config) { c.Upstream = "" }, "upstream is required"},
		{"upstream scheme", func(c *Config) { c.Upstream = "ftp://127.0.0.1:8444" }, "upstream scheme must be http or https"},
		{"upstream userinfo", func(c *Config) { c.Upstream = "http://u:p@127.0.0.1:1" }, "upstream must not include userinfo"},
		{"upstream path", func(c *Config) { c.Upstream = "https://127.0.0.1:8444/idp" }, "upstream path must be empty or /"},
		{"upstream query", func(c *Config) { c.Upstream = "http://127.0.0.1?x=1" }, "upstream must not include query or fragment"},
		{"https upstream without name", func(c *Config) {
			c.Upstream = "https://127.0.0.1:8444"
			c.UpstreamCAFile = "unused-ca.crt"
		}, "upstream-server-name is required for https upstream"},
		{"https upstream without ca", func(c *Config) {
			c.Upstream = "https://127.0.0.1:8444"
			c.UpstreamServerName = "ocm-fleet.localhost"
		}, "upstream-ca is required for https upstream"},
		{"https upstream unreadable ca", func(c *Config) {
			c.Upstream = "https://127.0.0.1:8444"
			c.UpstreamServerName = "ocm-fleet.localhost"
			c.UpstreamCAFile = filepath.Join(t.TempDir(), "missing-ca.crt")
		}, "read upstream CA"},
		{"https upstream invalid ca", func(c *Config) {
			c.Upstream = "https://127.0.0.1:8444"
			c.UpstreamServerName = "ocm-fleet.localhost"
			c.UpstreamCAFile = writeFile(t, "bad-ca.crt", "not a pem")
		}, "no PEM certificates found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			tt.mutate(&cfg)
			_, err := New(cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("New() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestNew_DefaultIntervals(t *testing.T) {
	e := newTestEdge(t, "http://127.0.0.1:1", t.TempDir())
	if e.routesPollInterval != routesPollInterval || e.probeInterval != healthProbeInterval || e.probeClient.Timeout != healthProbeTimeout {
		t.Fatalf("defaults not applied: poll=%s probe=%s timeout=%s", e.routesPollInterval, e.probeInterval, e.probeClient.Timeout)
	}
	e, err := New(Config{
		ListenAddr:          "127.0.0.1:0",
		CertFile:            "test.crt",
		KeyFile:             "test.key",
		PublicOrigin:        testOrigin,
		Upstream:            "http://127.0.0.1:1",
		RoutesDir:           t.TempDir(),
		RoutesPollInterval:  -1,
		HealthProbeInterval: 10 * time.Millisecond,
		HealthProbeTimeout:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.routesPollInterval != routesPollInterval || e.probeInterval != 10*time.Millisecond || e.probeClient.Timeout != 20*time.Millisecond {
		t.Fatalf("configurable intervals not applied: poll=%s probe=%s timeout=%s", e.routesPollInterval, e.probeInterval, e.probeClient.Timeout)
	}
}

func TestEdge_WrongHost421(t *testing.T) {
	aio := recordingServer(t, "aio")
	e := newTestEdge(t, aio.URL, t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "https://127.0.0.1:8085/", nil)
	req.Host = "127.0.0.1:8085"
	rr := httptest.NewRecorder()
	e.ServeHTTP(rr, req)
	if rr.Code != http.StatusMisdirectedRequest {
		t.Fatalf("status = %d, want 421", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), testOrigin) {
		t.Fatalf("body = %q, want public origin", rr.Body.String())
	}
	if rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q", rr.Header().Get("Content-Type"))
	}
	if rr.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("421 must not emit HSTS")
	}
}

func TestEdge_RoutesByLongestPrefix(t *testing.T) {
	aio := recordingServer(t, "aio")
	appDev := recordingServer(t, "app-dev")
	pluginsDev := recordingServer(t, "plugins-dev")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", appDev.URL)
	writeClaimFile(t, dir, "plugins.json", "/app/plugins/", pluginsDev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	tests := []struct {
		path string
		want string
	}{
		{"/app", "app-dev"},
		{"/app/", "app-dev"},
		{"/app/style.css", "app-dev"},
		{"/app/plugins", "plugins-dev"},
		{"/app/plugins/", "plugins-dev"},
		{"/app/plugins/remoteEntry.js", "plugins-dev"},
		{"/app/plugins/nested/asset.js", "plugins-dev"},
		{"/api/ui/config", "aio"},
		{"/", "aio"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rr := serveRequest(t, e, http.MethodGet, tt.path, nil, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rr.Code, rr.Body.Bytes())
			}
			if got := rr.Header().Get("X-Upstream"); got != tt.want {
				t.Fatalf("X-Upstream = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEdge_PrefixSlashBoundary(t *testing.T) {
	aio := recordingServer(t, "aio")
	pluginsDev := recordingServer(t, "plugins-dev")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "plugins.json", "/app/plugins/", pluginsDev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	tests := []struct {
		path     string
		want     string
		wantPath string
	}{
		// /app/plugins-evil must not match /app/plugins/: the AIO upstream
		// serves it, not the plugins dev server.
		{"/app/plugins-evil", "aio", "/app/plugins-evil"},
		// The no-trailing-slash form matches, mirroring the AIO edge.
		{"/app/plugins", "plugins-dev", "/app/plugins"},
		// An encoded slash does not cross the prefix boundary.
		{"/app/plugins%2Fevil", "aio", "/app/plugins/evil"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rr := serveRequest(t, e, http.MethodGet, tt.path, nil, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rr.Code, rr.Body.Bytes())
			}
			if got := rr.Header().Get("X-Upstream"); got != tt.want {
				t.Fatalf("X-Upstream = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEdge_DropsSpoofedForwardingHeaders(t *testing.T) {
	// Rewrite already deletes these; assert they still never reach upstream.
	rewriteDropped := []string{
		"Forwarded",
		"X-Forwarded-For",
		"X-Forwarded-Host",
		"X-Forwarded-Proto",
	}
	spoofed := append(append([]string{}, rewriteDropped...), aioproxy.ForwardingHeaders...)
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range spoofed {
			if v := r.Header.Get(h); v != "" {
				t.Errorf("upstream saw %s=%q", h, v)
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(dev.Close)
	aio := recordingServer(t, "aio")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	headers := make(map[string]string, len(spoofed))
	for _, h := range spoofed {
		headers[h] = "spoofed"
	}
	rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rr.Code, rr.Body.Bytes())
	}
}

func TestEdge_PreservesMethodPathQueryBodyHost(t *testing.T) {
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Method", r.Method)
		w.Header().Set("X-Seen-Path", r.URL.Path)
		w.Header().Set("X-Query", r.URL.RawQuery)
		w.Header().Set("X-Body", string(body))
		w.Header().Set("X-Host-Seen", r.Host)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(dev.Close)
	aio := recordingServer(t, "aio")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	rr := serveRequest(t, e, http.MethodPost, "/app/api?code=x&state=y", strings.NewReader("a=1&b=2"), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rr.Code, rr.Body.Bytes())
	}
	for _, tt := range []struct{ header, want string }{
		{"X-Method", http.MethodPost},
		{"X-Seen-Path", "/app/api"},
		{"X-Query", "code=x&state=y"},
		{"X-Body", "a=1&b=2"},
		{"X-Host-Seen", testHost},
	} {
		if got := rr.Header().Get(tt.header); got != tt.want {
			t.Fatalf("%s = %q, want %q", tt.header, got, tt.want)
		}
	}
}

func TestEdge_StripsHSTS(t *testing.T) {
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(dev.Close)
	aio := recordingServer(t, "aio")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())
	rr := serveRequest(t, e, http.MethodGet, "/app/", nil, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rr.Code, rr.Body.Bytes())
	}
	if rr.Header().Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS leaked: %q", rr.Header().Get("Strict-Transport-Security"))
	}
}

func TestEdge_UpstreamDown502(t *testing.T) {
	e := newTestEdge(t, "http://127.0.0.1:1", t.TempDir())
	rr := serveRequest(t, e, http.MethodGet, "/api/ui/config", nil, nil)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rr.Code)
	}
	if got := rr.Body.String(); got != "bad gateway: upstream\n" {
		t.Fatalf("body = %q, want short upstream message", got)
	}
}

func TestEdge_RouteUpstreamDown502(t *testing.T) {
	aio := recordingServer(t, "aio")
	dev := recordingServer(t, "dev")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "dev.json", "/app/plugins/", dev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	// The route is still marked active because no probe ran since the dev
	// server went away; the failed proxy attempt surfaces as a 502 that
	// names the route.
	dev.Close()
	rr := serveRequest(t, e, http.MethodGet, "/app/plugins/remoteEntry.js", nil, nil)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "/app/plugins/") {
		t.Fatalf("body = %q, want route prefix", rr.Body.String())
	}
}

func TestEdge_WebSocketOriginRules(t *testing.T) {
	aio := recordingServer(t, "aio")
	e := newTestEdge(t, aio.URL, t.TempDir())
	upgradeHeaders := map[string]string{
		"Connection": "Upgrade",
		"Upgrade":    "websocket",
		"Origin":     "https://evil.example",
	}

	t.Run("rejects hostile origin", func(t *testing.T) {
		rr := serveRequest(t, e, http.MethodGet, "/api/ui/events/ws", nil, upgradeHeaders)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rr.Code)
		}
	})

	t.Run("upgrade without connection is a plain request", func(t *testing.T) {
		rr := serveRequest(t, e, http.MethodGet, "/api/ui/events/ws", nil, map[string]string{
			"Upgrade": "websocket",
			"Origin":  "https://evil.example",
		})
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (origin check applies only to websocket upgrades)", rr.Code)
		}
		if got := rr.Header().Get("X-Upstream"); got != "aio" {
			t.Fatalf("X-Upstream = %q, want aio", got)
		}
	})
}

func TestEdge_WebSocketPassthrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isWebSocket(r) {
			w.Header().Set("X-Upstream", "hmr")
			w.WriteHeader(http.StatusOK)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("hijack unsupported")
			return
		}
		conn, bufrw, err := hj.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = bufrw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = bufrw.Flush()
		buf := make([]byte, 4)
		n, _ := conn.Read(buf)
		_, _ = conn.Write(buf[:n])
	}))
	t.Cleanup(upstream.Close)
	aio := recordingServer(t, "aio")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "hmr.json", "/app/plugins/", upstream.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	t.Run("canonical origin", func(t *testing.T) {
		status, echo, err := websocketRoundTrip(t, e, testOrigin)
		if err != nil {
			t.Fatal(err)
		}
		if status != http.StatusSwitchingProtocols {
			t.Fatalf("status = %d, want 101", status)
		}
		if echo != "ping" {
			t.Fatalf("post-upgrade echo = %q, want ping", echo)
		}
	})

	t.Run("allows missing origin", func(t *testing.T) {
		status, echo, err := websocketRoundTrip(t, e, "")
		if err != nil {
			t.Fatal(err)
		}
		if status != http.StatusSwitchingProtocols {
			t.Fatalf("status = %d, want 101", status)
		}
		if echo != "ping" {
			t.Fatalf("post-upgrade echo = %q, want ping", echo)
		}
	})

	t.Run("rejects hostile origin", func(t *testing.T) {
		status, _, err := websocketRoundTrip(t, e, "https://evil.example")
		if err != nil {
			t.Fatal(err)
		}
		if status != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", status)
		}
	})
}

func TestEdge_ListenAndServe_TLSH2AndGracefulShutdown(t *testing.T) {
	aio := recordingServer(t, "aio")
	certFile, keyFile := writeGatewayCert(t, t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	e, err := New(Config{
		ListenAddr:   addr,
		CertFile:     certFile,
		KeyFile:      keyFile,
		PublicOrigin: testOrigin,
		Upstream:     aio.URL,
		RoutesDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.ListenAndServe(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ListenAndServe: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("ListenAndServe did not return after cancel")
		}
	})

	caPool := x509.NewCertPool()
	pemBytes, err := os.ReadFile(certFile)
	if err != nil {
		t.Fatal(err)
	}
	if !caPool.AppendCertsFromPEM(pemBytes) {
		t.Fatal("append leaf as test trust root")
	}
	transport := func() *http.Transport {
		return &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: caPool, ServerName: "ocm-fleet.localhost"},
		}
	}
	h2Client := &http.Client{Transport: transport()}
	h2Client.Transport.(*http.Transport).ForceAttemptHTTP2 = true
	h1Client := &http.Client{Transport: transport()}

	assertResponse := func(client *http.Client, wantProto string) {
		t.Helper()
		var resp *http.Response
		deadline := time.Now().Add(2 * time.Second)
		for {
			req, err := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Host = testHost
			resp, err = client.Do(req)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("https request: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if got := resp.Header.Get("X-Upstream"); got != "aio" {
			t.Fatalf("X-Upstream = %q, want aio", got)
		}
		if resp.Header.Get("Strict-Transport-Security") != "" {
			t.Fatal("TLS response emitted HSTS")
		}
		if resp.Proto != wantProto {
			t.Fatalf("proto = %s, want %s", resp.Proto, wantProto)
		}
	}

	// One listener negotiates HTTP/2 and HTTP/1.1; HMR sockets ride the
	// HTTP/1.1 connections.
	assertResponse(h2Client, "HTTP/2.0")
	assertResponse(h1Client, "HTTP/1.1")
}

func TestEdge_ListenAndServeMissingCertReturns(t *testing.T) {
	// A fixed address lets the test observe whether the listener stays
	// bound after ListenAndServe returns.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	e, err := New(Config{
		ListenAddr:   addr,
		CertFile:     filepath.Join(t.TempDir(), "missing.crt"),
		KeyFile:      "missing.key",
		PublicOrigin: testOrigin,
		Upstream:     "http://127.0.0.1:1",
		RoutesDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// ServeTLS fails immediately on the missing certificate pair:
	// ListenAndServe must return rather than hang on its loops.
	done := make(chan error, 1)
	go func() { done <- e.ListenAndServe(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ListenAndServe with missing certificate = nil, want error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ListenAndServe did not return after ServeTLS failed")
	}
	// ServeTLS cannot close the listener when the certificate pair fails
	// to load, so ListenAndServe has to close it itself: the address
	// must be bindable again once it has returned.
	ln, err = net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("listener stayed bound after failed ServeTLS: %v", err)
	}
	_ = ln.Close()
}

func TestEdge_HTTPSUpstreamVerification(t *testing.T) {
	aioTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tls-ok")
	}))
	t.Cleanup(aioTLS.Close)
	caFile := writeFile(t, "ca.crt", string(pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: aioTLS.Certificate().Raw,
	})))
	newEdge := func(serverName string) *Edge {
		e, err := New(Config{
			ListenAddr:         "127.0.0.1:0",
			CertFile:           "test.crt",
			KeyFile:            "test.key",
			PublicOrigin:       testOrigin,
			Upstream:           aioTLS.URL,
			UpstreamCAFile:     caFile,
			UpstreamServerName: serverName,
			RoutesDir:          t.TempDir(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	// The CA file and server name flags drive connection verification
	// against a certificate issued for a name, not the dialed address.
	rr := serveRequest(t, newEdge("example.com"), http.MethodGet, "/", nil, nil)
	if rr.Code != http.StatusOK || rr.Body.String() != "tls-ok" {
		t.Fatalf("status = %d body %q, want 200 tls-ok", rr.Code, rr.Body.String())
	}

	// A name the certificate does not cover fails closed as a 502.
	rr = serveRequest(t, newEdge("unmatched.example"), http.MethodGet, "/", nil, nil)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 on upstream certificate mismatch", rr.Code)
	}
}

// websocketRoundTrip upgrades a WebSocket request through h and echoes one
// post-upgrade frame back through the hijacked connection.
func websocketRoundTrip(t *testing.T, h http.Handler, origin string) (int, string, error) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	t.Cleanup(func() { _ = server.Close() })

	go func() {
		rw := &pipeResponseWriter{conn: server, header: make(http.Header)}
		req := httptest.NewRequest(http.MethodGet, "https://"+testHost+"/app/plugins/ws", nil)
		req.Host = testHost
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		h.ServeHTTP(rw, req)
	}()

	br := bufio.NewReader(client)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return resp.StatusCode, "", nil
	}
	if err := client.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return resp.StatusCode, "", err
	}
	if _, err := client.Write([]byte("ping")); err != nil {
		return resp.StatusCode, "", err
	}
	echo := make([]byte, len("ping"))
	if _, err := io.ReadFull(client, echo); err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(echo), nil
}

// pipeResponseWriter feeds proxy responses into a net.Pipe end and supports
// the hijack ReverseProxy needs for HTTP/1.1 upgrades.
type pipeResponseWriter struct {
	conn        net.Conn
	header      http.Header
	wroteHeader bool
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.conn.Write(p)
}

func (w *pipeResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	_, _ = fmt.Fprintf(w.conn, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	_ = w.header.Write(w.conn)
	_, _ = w.conn.Write([]byte("\r\n"))
}

func (w *pipeResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.wroteHeader = true
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

// writeGatewayCert writes a self-signed server certificate for the public
// dev host and returns the certificate and key paths.
func writeGatewayCert(t *testing.T, dir string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "OCM Fleet dev-edge gateway"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"ocm-fleet.localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile = filepath.Join(dir, "server.crt")
	keyFile = filepath.Join(dir, "server.key")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o400); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}
