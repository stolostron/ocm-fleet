package devedge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	routesPollInterval  = 500 * time.Millisecond
	healthProbeInterval = time.Second
	healthProbeTimeout  = 2 * time.Second
)

// claim is one routed prefix: requests under prefix go to upstream while the
// last health probe received a response. source is the claim file name for
// diagnostics.
type claim struct {
	prefix       string
	upstream     *url.URL
	upstreamText string
	source       string
	// revision identifies one incarnation of the claim. Removal and
	// re-addition of the same prefix, or a changed upstream, produce a
	// new revision, and a probe result applies only to the incarnation
	// it probed.
	revision uint64
}

// loadRoutes reads the routes directory once and applies the resulting claim
// set: added, changed, and removed prefixes take effect immediately, and new
// or changed routes start inactive until a probe succeeds. Newly loaded
// claims receive a fresh revision so probes still in flight for a removed or
// rewritten claim cannot speak for the replacement.
func (e *Edge) loadRoutes() {
	entries, err := os.ReadDir(e.routesDir)
	if err != nil {
		e.markRoutesDir(err)
		return
	}
	e.markRoutesDir(nil)
	next := make(map[string]claim)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		c, err := parseClaimFile(filepath.Join(e.routesDir, entry.Name()))
		if err != nil {
			log.Printf("dev-edge: skip %s: %v", entry.Name(), err)
			continue
		}
		if existing, ok := next[c.prefix]; ok {
			log.Printf("dev-edge: skip %s: duplicate prefix %s (already claimed by %s)", c.source, c.prefix, existing.source)
			continue
		}
		next[c.prefix] = c
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for prefix, c := range next {
		old, claimed := e.claims[prefix]
		if claimed && old.upstreamText == c.upstreamText {
			c.revision = old.revision
			next[prefix] = c
			continue
		}
		e.claimRevision++
		c.revision = e.claimRevision
		next[prefix] = c
		if claimed {
			log.Printf("dev-edge: route changed prefix=%s upstream %s -> %s", prefix, old.upstreamText, c.upstreamText)
		} else {
			log.Printf("dev-edge: route added prefix=%s upstream=%s (%s)", prefix, c.upstreamText, c.source)
		}
		e.proxies[prefix] = newProxy(c.upstream, e.routeTransport, "route "+prefix)
		e.active[prefix] = false
	}
	for prefix, old := range e.claims {
		if _, keep := next[prefix]; !keep {
			log.Printf("dev-edge: route removed prefix=%s upstream=%s", prefix, old.upstreamText)
			delete(e.claims, prefix)
			delete(e.proxies, prefix)
			delete(e.active, prefix)
		}
	}
	e.claims = next
}

// markRoutesDir records routes directory availability so a missing or
// unreadable directory warns once per outage instead of once per poll, and
// the last known claims keep serving until the directory is readable again.
func (e *Edge) markRoutesDir(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	unavailable := err != nil
	if e.routesDirUnavailable == unavailable {
		return
	}
	e.routesDirUnavailable = unavailable
	if unavailable {
		log.Printf("dev-edge: routes dir %s unavailable: %v", e.routesDir, err)
	} else {
		log.Printf("dev-edge: routes dir %s available again", e.routesDir)
	}
}

// parseClaimFile reads one route claim file. Claim files are JSON objects
// naming a URL prefix and the dev server origin serving it:
//
//	{"prefix": "/app/plugins/", "upstream": "http://127.0.0.1:9301"}
func parseClaimFile(path string) (claim, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return claim{}, err
	}
	var f struct {
		Prefix   string `json:"prefix"`
		Upstream string `json:"upstream"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return claim{}, fmt.Errorf("parse JSON: %w", err)
	}
	if !strings.HasPrefix(f.Prefix, "/") || !strings.HasSuffix(f.Prefix, "/") {
		return claim{}, fmt.Errorf("prefix %q must start and end with /", f.Prefix)
	}
	upstream, err := parseUpstream(f.Upstream)
	if err != nil {
		return claim{}, err
	}
	return claim{
		prefix:       f.Prefix,
		upstream:     upstream,
		upstreamText: originText(upstream),
		source:       filepath.Base(path),
	}, nil
}

// probeHealth probes every claimed upstream once and applies the resulting
// active/inactive transitions.
func (e *Edge) probeHealth(ctx context.Context) {
	e.mu.Lock()
	type target struct {
		prefix   string
		revision uint64
		url      string
	}
	targets := make([]target, 0, len(e.claims))
	for prefix, c := range e.claims {
		targets = append(targets, target{prefix: prefix, revision: c.revision, url: c.upstreamText + prefix})
	}
	e.mu.Unlock()

	var wg sync.WaitGroup
	results := make([]bool, len(targets))
	for i := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = e.probe(ctx, targets[i].url)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	for i, t := range targets {
		e.setActive(t.prefix, t.revision, results[i])
	}
}

// probe reports whether any HTTP response was received for GET url. Dev
// servers answer unknown paths with an index or SPA fallback, so every
// status code counts as healthy; only a connection error or timeout
// deactivates the route.
func (e *Edge) probe(ctx context.Context, url string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := e.probeClient.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return true
}

// setActive records a probe result for one claim incarnation, logging
// transitions with the prefix and upstream. A claim whose revision moved on
// was removed and re-added, or pointed elsewhere, while the probe was in
// flight; its result is discarded rather than applied to the replacement.
func (e *Edge) setActive(prefix string, revision uint64, active bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, claimed := e.claims[prefix]
	if !claimed || c.revision != revision || e.active[prefix] == active {
		return
	}
	e.active[prefix] = active
	state := "inactive"
	if active {
		state = "active"
	}
	log.Printf("dev-edge: route %s prefix=%s upstream=%s", state, prefix, c.upstreamText)
}
