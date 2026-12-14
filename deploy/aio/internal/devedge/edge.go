// Package devedge serves the local-development public origin. It terminates
// the gateway TLS, forwards URL prefixes claimed for host dev servers to
// their upstreams while they are healthy, and sends everything else to the
// AIO edge. Claims live in *.json files under a polled directory, so dev
// servers join and leave the origin without restarting the process.
package devedge

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownTimeout   = 5 * time.Second
)

// Config is the dev-edge configuration. Upstream is the AIO edge origin.
// When it is https, UpstreamCAFile and UpstreamServerName are required: the
// AIO certificate is issued for the public name while dev-edge dials a
// loopback address. Zero intervals select the production defaults.
type Config struct {
	ListenAddr          string
	CertFile            string
	KeyFile             string
	PublicOrigin        string
	Upstream            string
	UpstreamCAFile      string
	UpstreamServerName  string
	RoutesDir           string
	RoutesPollInterval  time.Duration
	HealthProbeInterval time.Duration
	HealthProbeTimeout  time.Duration
}

// Edge serves the public dev origin. Requests under a claimed prefix go to
// that claim's upstream while its last health probe received a response;
// every other request is forwarded unchanged to the AIO upstream.
type Edge struct {
	certFile      string
	keyFile       string
	publicOrigin  string
	canonicalHost string
	routesDir     string

	upstream      *url.URL
	upstreamText  string
	upstreamProxy *httputil.ReverseProxy

	routeTransport http.RoundTripper
	probeClient    *http.Client

	routesPollInterval time.Duration
	probeInterval      time.Duration

	mu            sync.Mutex
	claimRevision uint64
	claims        map[string]claim
	proxies       map[string]*httputil.ReverseProxy
	active        map[string]bool

	routesDirUnavailable bool

	server *http.Server
}

// New constructs an Edge for cfg. The routes directory is not read until the
// polling loops run, and every route starts inactive until its first
// successful health probe.
func New(cfg Config) (*Edge, error) {
	origin, host, err := parseOrigin(cfg.PublicOrigin)
	if err != nil {
		return nil, err
	}
	switch {
	case cfg.ListenAddr == "":
		return nil, errors.New("listen address is required")
	case cfg.CertFile == "":
		return nil, errors.New("cert file is required")
	case cfg.KeyFile == "":
		return nil, errors.New("key file is required")
	case cfg.RoutesDir == "":
		return nil, errors.New("routes directory is required")
	}
	upstream, err := parseUpstream(cfg.Upstream)
	if err != nil {
		return nil, err
	}
	upstreamTransport := newTransport()
	if upstream.Scheme == "https" {
		if cfg.UpstreamServerName == "" {
			return nil, errors.New("upstream-server-name is required for https upstream")
		}
		if cfg.UpstreamCAFile == "" {
			return nil, errors.New("upstream-ca is required for https upstream")
		}
		pool, err := loadCertPool(cfg.UpstreamCAFile)
		if err != nil {
			return nil, err
		}
		upstreamTransport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
			ServerName: cfg.UpstreamServerName,
		}
	}
	probeTimeout := cfg.HealthProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = healthProbeTimeout
	}
	e := &Edge{
		certFile:           cfg.CertFile,
		keyFile:            cfg.KeyFile,
		publicOrigin:       origin,
		canonicalHost:      host,
		routesDir:          cfg.RoutesDir,
		upstream:           upstream,
		upstreamText:       originText(upstream),
		routeTransport:     newTransport(),
		routesPollInterval: configuredInterval(cfg.RoutesPollInterval, routesPollInterval),
		probeInterval:      configuredInterval(cfg.HealthProbeInterval, healthProbeInterval),
		claims:             map[string]claim{},
		proxies:            map[string]*httputil.ReverseProxy{},
		active:             map[string]bool{},
	}
	e.probeClient = &http.Client{Transport: e.routeTransport, Timeout: probeTimeout}
	e.upstreamProxy = newProxy(upstream, upstreamTransport, "upstream")
	e.server = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           e,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ErrorLog:          log.New(untrustedCertFilter{w: os.Stderr}, "", log.LstdFlags),
	}
	return e, nil
}

// ServeHTTP enforces the public Host and WebSocket origin, then routes to
// the longest healthy claimed prefix or the AIO upstream. Paths are
// classified with EscapedPath, mirroring the AIO edge, so a cleaned or
// encoded path cannot cross a prefix boundary.
func (e *Edge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != e.canonicalHost {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusMisdirectedRequest)
		_, _ = fmt.Fprintf(w, "use %s\n", e.publicOrigin)
		return
	}
	if isWebSocket(r) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin != e.publicOrigin {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
	}
	if proxy := e.match(r.URL.EscapedPath()); proxy != nil {
		proxy.ServeHTTP(w, r)
		return
	}
	e.upstreamProxy.ServeHTTP(w, r)
}

// match returns the proxy for the longest claimed prefix matching path while
// that route is active, or nil to route the request to the AIO upstream.
func (e *Edge) match(path string) *httputil.ReverseProxy {
	e.mu.Lock()
	defer e.mu.Unlock()
	best := ""
	for prefix := range e.claims {
		// Plugin assets without their own dev claim still come from AIO
		// when the shell's /app/ route is active.
		if prefix == "/app/" && matchesPrefix(path, "/app/plugins/") {
			continue
		}
		if len(prefix) > len(best) && matchesPrefix(path, prefix) {
			best = prefix
		}
	}
	if best == "" || !e.active[best] {
		return nil
	}
	return e.proxies[best]
}

// matchesPrefix reports whether path routes to prefix: the no-trailing-slash
// form also matches, so /app/plugins reaches /app/plugins/ while
// /app/plugins-evil does not.
func matchesPrefix(path, prefix string) bool {
	return path == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(path, prefix)
}

// ListenAndServe polls route claims and health until ctx is cancelled and
// serves HTTPS on the configured address, negotiating HTTP/2 with clients
// that offer it.
func (e *Edge) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", e.server.Addr)
	if err != nil {
		return err
	}
	// ServeTLS closes the listener only through Serve; when it fails
	// before serving starts, for example on an unreadable certificate
	// pair, the listener is closed here instead.
	defer ln.Close()
	srvCtx, stop := context.WithCancel(ctx)
	var loops sync.WaitGroup
	// Loops are cancelled before they are joined: an immediately failed
	// ServeTLS must return instead of hanging on loops that only stop
	// once their context is cancelled.
	defer func() {
		stop()
		loops.Wait()
	}()
	loops.Add(2)
	go func() {
		defer loops.Done()
		e.routesLoop(srvCtx)
	}()
	go func() {
		defer loops.Done()
		e.probeLoop(srvCtx)
	}()

	log.Printf("dev-edge: origin=%s listen=%s routes=%s upstream=%s", e.publicOrigin, e.server.Addr, e.routesDir, e.upstreamText)
	errc := make(chan error, 1)
	go func() {
		err := e.server.ServeTLS(ln, e.certFile, e.keyFile)
		if err == http.ErrServerClosed {
			err = nil
		}
		errc <- err
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = e.server.Shutdown(shutdownCtx)
		return <-errc
	case err := <-errc:
		return err
	}
}

// routesLoop applies one routes sweep immediately and then once per routes
// poll interval until ctx is cancelled.
func (e *Edge) routesLoop(ctx context.Context) {
	e.loadRoutes()
	ticker := time.NewTicker(e.routesPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.loadRoutes()
		}
	}
}

// probeLoop applies one health sweep immediately and then once per probe
// interval until ctx is cancelled.
func (e *Edge) probeLoop(ctx context.Context) {
	e.probeHealth(ctx)
	ticker := time.NewTicker(e.probeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.probeHealth(ctx)
		}
	}
}

// parseOrigin validates that raw is an absolute https origin with no
// userinfo, query, fragment, or path other than "/". It returns the
// canonical origin and the URL host (name + port), which is the only
// accepted Host header.
func parseOrigin(raw string) (origin, host string, err error) {
	if raw == "" {
		return "", "", errors.New("origin is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("origin: %w", err)
	}
	if u.Scheme != "https" {
		return "", "", errors.New("origin scheme must be https")
	}
	if u.User != nil {
		return "", "", errors.New("origin must not include userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", errors.New("origin must not include query or fragment")
	}
	if u.Host == "" {
		return "", "", errors.New("origin host is required")
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", errors.New("origin path must be empty or /")
	}
	return "https://" + u.Host, u.Host, nil
}

// parseUpstream validates that raw is an absolute http or https origin with
// no userinfo, query, fragment, or path other than "/", and normalizes the
// path away.
func parseUpstream(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errors.New("upstream is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return nil, errors.New("upstream scheme must be http or https")
	}
	if u.User != nil {
		return nil, errors.New("upstream must not include userinfo")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("upstream must not include query or fragment")
	}
	if u.Host == "" {
		return nil, errors.New("upstream host is required")
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("upstream path must be empty or /")
	}
	u.Path = ""
	u.RawPath = ""
	return u, nil
}

// loadCertPool reads PEM certificates from path into a root CA pool.
func loadCertPool(path string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read upstream CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("upstream CA %s: no PEM certificates found", path)
	}
	return pool, nil
}

// configuredInterval returns d, or the default for a zero or negative d.
func configuredInterval(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}
