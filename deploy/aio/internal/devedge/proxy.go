package devedge

import (
	"crypto/tls"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/stolostron/ocm-fleet/deploy/aio/internal/aioproxy"
)

// newTransport clones the default transport for upstreams reached from the
// edge: environment proxies are ignored, and outbound HTTP/2 stays disabled
// because WebSocket upgrades need the connection-oriented HTTP/1.1 hop to
// the upstream.
func newTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return t
}

// newProxy forwards requests unchanged to an AIO or dev server target.
func newProxy(target *url.URL, transport http.RoundTripper, label string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite:        rewriteTo(target),
		Transport:      transport,
		FlushInterval:  -1,
		ModifyResponse: modifyResponse,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("dev-edge: %s error method=%s path=%s: %v", label, r.Method, r.URL.Path, err)
			http.Error(w, "bad gateway: "+label, http.StatusBadGateway)
		},
	}
}

// rewriteTo rewrites proxied requests to the target origin. The outbound
// path, query, and Host stay exactly as received: dev servers serve claimed
// paths at their public paths, and the AIO edge serves the same origin.
// ReverseProxy strips Forwarded and X-Forwarded-For/Host/Proto before
// Rewrite runs; spoofable forwarding and identity headers are dropped here.
func rewriteTo(target *url.URL) func(*httputil.ProxyRequest) {
	return func(pr *httputil.ProxyRequest) {
		dropForwardingHeaders(pr.Out.Header)
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.Host = pr.In.Host
	}
}

// modifyResponse strips response headers that must not cross the dev edge.
func modifyResponse(resp *http.Response) error {
	resp.Header.Del("Strict-Transport-Security")
	return nil
}

// dropForwardingHeaders removes client-supplied forwarding and identity
// headers, matching the AIO edge's security intent.
func dropForwardingHeaders(h http.Header) {
	for _, name := range aioproxy.ForwardingHeaders {
		h.Del(name)
	}
}

// originText returns u as an origin string (scheme://host).
func originText(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// isWebSocket reports whether r is a WebSocket upgrade request.
func isWebSocket(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, v := range r.Header.Values("Connection") {
		for part := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				return true
			}
		}
	}
	return false
}

// untrustedCertFilter drops http.Server ErrorLog lines for an untrusted
// certificate or CA and forwards every other line to w.
type untrustedCertFilter struct {
	w io.Writer
}

// Write drops untrusted-certificate handshake logs and forwards all other
// bytes to the wrapped writer. Dropped writes still report len(p) so the
// stdlib logger does not treat them as short writes.
func (f untrustedCertFilter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "tls: unknown certificate") {
		return len(p), nil
	}
	return f.w.Write(p)
}
