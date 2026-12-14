package devedge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseClaimFile(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name    string
		content string
		wantErr string
		check   func(t *testing.T, c claim, err error)
	}{
		{
			name:    "valid",
			content: `{"prefix": "/app/plugins/", "upstream": "http://127.0.0.1:9301"}`,
			check: func(t *testing.T, c claim, err error) {
				if err != nil {
					t.Fatal(err)
				}
				if c.prefix != "/app/plugins/" || c.upstreamText != "http://127.0.0.1:9301" || c.source != "claim.json" {
					t.Fatalf("claim = %+v", c)
				}
			},
		},
		{
			name:    "root prefix",
			content: `{"prefix": "/", "upstream": "https://dev.example"}`,
			check: func(t *testing.T, c claim, err error) {
				if err != nil {
					t.Fatal(err)
				}
				if c.prefix != "/" || c.upstreamText != "https://dev.example" {
					t.Fatalf("claim = %+v", c)
				}
			},
		},
		{
			name:    "upstream trailing slash is accepted and canonicalized",
			content: `{"prefix": "/app/", "upstream": "http://127.0.0.1:9301/"}`,
			check: func(t *testing.T, c claim, err error) {
				if err != nil {
					t.Fatal(err)
				}
				if c.upstreamText != "http://127.0.0.1:9301" {
					t.Fatalf("upstreamText = %q, want canonical origin", c.upstreamText)
				}
			},
		},
		{name: "not json", content: "{", wantErr: "parse JSON"},
		{name: "array", content: "[]", wantErr: "parse JSON"},
		{name: "prefix without trailing slash", content: `{"prefix": "/app/plugins", "upstream": "http://127.0.0.1:1"}`, wantErr: "must start and end with /"},
		{name: "prefix not rooted", content: `{"prefix": "app/plugins/", "upstream": "http://127.0.0.1:1"}`, wantErr: "must start and end with /"},
		{name: "empty prefix", content: `{"prefix": "", "upstream": "http://127.0.0.1:1"}`, wantErr: "must start and end with /"},
		{name: "missing upstream", content: `{"prefix": "/app/"}`, wantErr: "upstream is required"},
		{name: "upstream scheme", content: `{"prefix": "/app/", "upstream": "ftp://127.0.0.1:1"}`, wantErr: "upstream scheme must be http or https"},
		{name: "upstream userinfo", content: `{"prefix": "/app/", "upstream": "http://u:p@127.0.0.1:1"}`, wantErr: "upstream must not include userinfo"},
		{name: "upstream path", content: `{"prefix": "/app/", "upstream": "http://127.0.0.1:1/base"}`, wantErr: "upstream path must be empty or /"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, "claim.json")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			c, err := parseClaimFile(path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseClaimFile() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			tt.check(t, c, err)
		})
	}
}

func TestLoadRoutes_Lifecycle(t *testing.T) {
	buf := captureLogs(t)
	aio := recordingServer(t, "aio")
	dev1 := recordingServer(t, "dev1")
	dev2 := recordingServer(t, "dev2")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)

	// No claims yet: everything reaches the AIO upstream.
	e.loadRoutes()
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio", rr.Header().Get("X-Upstream"))
	}

	// A claim file appears and becomes healthy.
	writeClaimFile(t, dir, "plugins.json", "/app/plugins/", dev1.URL)
	e.loadRoutes()
	if e.active["/app/plugins/"] {
		t.Fatal("new route must start inactive until a probe succeeds")
	}
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio while inactive", rr.Header().Get("X-Upstream"))
	}
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "dev1" {
		t.Fatalf("X-Upstream = %q, want dev1", rr.Header().Get("X-Upstream"))
	}

	// Rewriting the file to another dev server resets the route: baked AIO
	// assets serve the prefix until the new upstream answers a probe.
	writeClaimFile(t, dir, "plugins.json", "/app/plugins/", dev2.URL)
	e.loadRoutes()
	if e.active["/app/plugins/"] {
		t.Fatal("changed route must start inactive")
	}
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio after claim change", rr.Header().Get("X-Upstream"))
	}
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "dev2" {
		t.Fatalf("X-Upstream = %q, want dev2", rr.Header().Get("X-Upstream"))
	}

	// A disappearing file removes the route.
	if err := os.Remove(filepath.Join(dir, "plugins.json")); err != nil {
		t.Fatal(err)
	}
	e.loadRoutes()
	if rr := serveRequest(t, e, http.MethodGet, "/app/plugins/x.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio after claim removal", rr.Header().Get("X-Upstream"))
	}

	for _, want := range []string{
		"route added prefix=/app/plugins/",
		"route changed prefix=/app/plugins/",
		"route active prefix=/app/plugins/",
		"route removed prefix=/app/plugins/",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("logs %q missing %q", buf.String(), want)
		}
	}
}

func TestLoadRoutes_SkipsInvalidClaimFiles(t *testing.T) {
	buf := captureLogs(t)
	aio := recordingServer(t, "aio")
	devA := recordingServer(t, "dev-a")
	devB := recordingServer(t, "dev-b")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)

	// Sorted first, a-claim.json wins the duplicate /app/ prefix.
	writeClaimFile(t, dir, "a-claim.json", "/app/", devA.URL)
	writeClaimFile(t, dir, "b-claim.json", "/app/", devB.URL)
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prefix.json"), []byte(`{"prefix":"no-slash","upstream":"http://127.0.0.1:1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not-json.txt"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	e.loadRoutes()
	if len(e.claims) != 1 {
		t.Fatalf("claims = %v, want exactly /app/", e.claims)
	}
	if c := e.claims["/app/"]; c.source != "a-claim.json" || c.upstreamText != devA.URL {
		t.Fatalf("claim = %+v, want a-claim.json at %s", c, devA.URL)
	}
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/x.js", nil, nil); rr.Header().Get("X-Upstream") != "dev-a" {
		t.Fatalf("X-Upstream = %q, want dev-a", rr.Header().Get("X-Upstream"))
	}

	for _, want := range []string{"skip broken.json", "skip prefix.json", "duplicate prefix /app/"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("logs %q missing %q", buf.String(), want)
		}
	}
	if strings.Contains(buf.String(), "not-json.txt") {
		t.Fatalf("non-json file logged: %q", buf.String())
	}
}

func TestLoadRoutes_RoutesDirOutageKeepsServing(t *testing.T) {
	aio := recordingServer(t, "aio")
	dev := recordingServer(t, "dev")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/x.js", nil, nil); rr.Header().Get("X-Upstream") != "dev" {
		t.Fatalf("X-Upstream = %q, want dev", rr.Header().Get("X-Upstream"))
	}

	buf := captureLogs(t)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	e.loadRoutes()
	e.loadRoutes()
	// The outage warns once and the last known claims keep serving.
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/x.js", nil, nil); rr.Header().Get("X-Upstream") != "dev" {
		t.Fatalf("X-Upstream = %q, want dev during routes dir outage", rr.Header().Get("X-Upstream"))
	}
	if got := strings.Count(buf.String(), "routes dir "+dir+" unavailable"); got != 1 {
		t.Fatalf("outage logged %d times, want 1: %q", got, buf.String())
	}

	// When the directory returns empty, the claims clear.
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.loadRoutes()
	if rr := serveRequest(t, e, http.MethodGet, "/app/x.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio after dir recovery", rr.Header().Get("X-Upstream"))
	}
	for _, want := range []string{"routes dir " + dir + " available again", "route removed prefix=/app/"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("logs %q missing %q", buf.String(), want)
		}
	}
}

func TestEdge_HealthGatingFallback(t *testing.T) {
	buf := captureLogs(t)
	aio := recordingServer(t, "aio")
	dev := recordingServer(t, "dev")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	e.loadRoutes()

	// Before the first successful probe the claim is inactive: baked AIO
	// assets serve the path.
	if rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio while route unprobed", rr.Header().Get("X-Upstream"))
	}

	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil); rr.Header().Get("X-Upstream") != "dev" {
		t.Fatalf("X-Upstream = %q, want dev while healthy", rr.Header().Get("X-Upstream"))
	}

	// Killing the dev server transparently falls back to the AIO upstream.
	dev.Close()
	e.probeHealth(context.Background())
	if rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
		t.Fatalf("X-Upstream = %q, want aio while dev server down", rr.Header().Get("X-Upstream"))
	}

	for _, want := range []string{"route active prefix=/app/ upstream=" + dev.URL, "route inactive prefix=/app/ upstream=" + dev.URL} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("logs %q missing %q", buf.String(), want)
		}
	}
}

func TestEdge_HealthProbeAnyResponseCounts(t *testing.T) {
	// A dev server that rejects the probe path with 404 is still healthy:
	// dev servers answer unknown paths with an index or SPA fallback, so
	// only connection errors gate the route.
	dev404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "dev404")
		http.NotFound(w, r)
	}))
	t.Cleanup(dev404.Close)
	aio := recordingServer(t, "aio")
	dir := t.TempDir()
	e := newTestEdge(t, aio.URL, dir)
	writeClaimFile(t, dir, "app.json", "/app/", dev404.URL)
	e.loadRoutes()
	e.probeHealth(context.Background())

	if !e.active["/app/"] {
		t.Fatal("route inactive despite probe response")
	}
	rr := serveRequest(t, e, http.MethodGet, "/app/style.css", nil, nil)
	if rr.Code != http.StatusNotFound || rr.Header().Get("X-Upstream") != "dev404" {
		t.Fatalf("status = %d X-Upstream = %q, want 404 from dev404", rr.Code, rr.Header().Get("X-Upstream"))
	}
}

func TestEdge_HealthProbeStaleAfterClaimReadd(t *testing.T) {
	// While a probe is in flight, the claim file is removed and re-added;
	// the stale probe's success must not activate the replacement, because
	// a result applies only to the claim incarnation it probed.
	run := func(t *testing.T, readd func(oldUpstream string) string, wantServed string) {
		aio := recordingServer(t, "aio")
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		// An abort while the probe is parked in dev-old must still
		// release it before cleanup closes that server, whose Close
		// waits for the parked request to complete.
		releaseOnce := sync.OnceFunc(func() { close(release) })
		devOld := blockingUpstream(t, "dev-old", entered, release)
		t.Cleanup(releaseOnce)
		dir := t.TempDir()
		e := newTestEdge(t, aio.URL, dir)
		writeClaimFile(t, dir, "app.json", "/app/", devOld.URL)
		e.loadRoutes()
		probedRevision := e.claims["/app/"].revision

		probeDone := make(chan struct{})
		go func() {
			e.probeHealth(context.Background())
			close(probeDone)
		}()
		// The blocked handler proves the probe captured the claim and is
		// in flight against dev-old.
		<-entered

		if err := os.Remove(filepath.Join(dir, "app.json")); err != nil {
			t.Fatal(err)
		}
		e.loadRoutes()
		writeClaimFile(t, dir, "app.json", "/app/", readd(devOld.URL))
		e.loadRoutes()
		if e.active["/app/"] {
			t.Fatal("re-added claim must start inactive until its own probe succeeds")
		}
		if e.claims["/app/"].revision == probedRevision {
			t.Fatal("removal and re-addition must produce a distinct claim revision")
		}

		releaseOnce()
		<-probeDone
		if e.active["/app/"] {
			t.Fatal("stale probe success activated the re-added claim")
		}
		if rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil); rr.Header().Get("X-Upstream") != "aio" {
			t.Fatalf("X-Upstream = %q, want aio after the stale probe success", rr.Header().Get("X-Upstream"))
		}

		// The replacement activates once its own probe answers.
		e.probeHealth(context.Background())
		if rr := serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil); rr.Header().Get("X-Upstream") != wantServed {
			t.Fatalf("X-Upstream = %q, want %q after the replacement's own probe", rr.Header().Get("X-Upstream"), wantServed)
		}
	}
	t.Run("re-added with another upstream", func(t *testing.T) {
		devNew := recordingServer(t, "dev-new")
		run(t, func(string) string { return devNew.URL }, "dev-new")
	})
	t.Run("re-added with the same upstream", func(t *testing.T) {
		run(t, func(old string) string { return old }, "dev-old")
	})
}

func TestEdge_RouteClaimPolling(t *testing.T) {
	aio := recordingServer(t, "aio")
	dev := recordingServer(t, "dev")
	dir := t.TempDir()
	e, err := New(Config{
		ListenAddr:          "127.0.0.1:0",
		CertFile:            "test.crt",
		KeyFile:             "test.key",
		PublicOrigin:        testOrigin,
		Upstream:            aio.URL,
		RoutesDir:           dir,
		RoutesPollInterval:  10 * time.Millisecond,
		HealthProbeInterval: 10 * time.Millisecond,
		HealthProbeTimeout:  500 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.routesLoop(ctx)
	go e.probeLoop(ctx)

	// A claim file written while the loops run is picked up by polling and
	// activated by probes.
	writeClaimFile(t, dir, "app.json", "/app/", dev.URL)
	waitFor(t, "route did not become active via polling", func() bool {
		return serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil).Header().Get("X-Upstream") == "dev"
	})

	if err := os.Remove(filepath.Join(dir, "app.json")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "route removal did not take effect via polling", func() bool {
		return serveRequest(t, e, http.MethodGet, "/app/index.js", nil, nil).Header().Get("X-Upstream") == "aio"
	})
}
