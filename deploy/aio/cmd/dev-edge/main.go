// Command dev-edge terminates the public TLS origin for local development
// and routes claimed URL prefixes to host dev servers, forwarding every
// other path to the AIO edge.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/stolostron/ocm-fleet/deploy/aio/internal/devedge"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "dev-edge: %v\n", err)
		os.Exit(1)
	}
}

// run parses the CLI flags, constructs the dev edge, and serves until SIGINT
// or SIGTERM.
func run() error {
	var (
		listen             = flag.String("listen", "", "public TLS listen address (host:port)")
		origin             = flag.String("origin", "", "absolute https origin browsers use; its host is the only accepted Host header")
		certFile           = flag.String("cert", "", "TLS certificate file for the public origin")
		keyFile            = flag.String("key", "", "TLS key file for the public origin")
		upstream           = flag.String("upstream", "", "AIO edge upstream origin (absolute http or https URL)")
		upstreamCAFile     = flag.String("upstream-ca", "", "CA file verifying the https upstream certificate")
		upstreamServerName = flag.String("upstream-server-name", "", "TLS server name for certificate verification when the https upstream is dialed by address")
		routesDir          = flag.String("routes", "", "directory of route claim *.json files, polled for changes")
	)
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flag.Args(), " "))
	}
	required := []struct{ name, value string }{
		{"listen", *listen},
		{"origin", *origin},
		{"cert", *certFile},
		{"key", *keyFile},
		{"upstream", *upstream},
		{"routes", *routesDir},
	}
	for _, f := range required {
		if f.value == "" {
			return fmt.Errorf("-%s is required", f.name)
		}
	}
	edge, err := devedge.New(devedge.Config{
		ListenAddr:         *listen,
		CertFile:           *certFile,
		KeyFile:            *keyFile,
		PublicOrigin:       *origin,
		Upstream:           *upstream,
		UpstreamCAFile:     *upstreamCAFile,
		UpstreamServerName: *upstreamServerName,
		RoutesDir:          *routesDir,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return edge.ListenAndServe(ctx)
}
