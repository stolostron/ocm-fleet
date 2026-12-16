package bootstrap

import (
	"fmt"
	"net/http"
	"strings"

	transporthttp "github.com/stolostron/ocm-fleet/server/internal/transport/http"
)

// HTTPMount contributes an authenticated HTTP route prefix from an add-on
// to the server's public HTTP surface. Out-of-tree extensions mount their
// API handlers this way instead of editing bootstrap routes.
type HTTPMount struct {
	Prefix  string
	Handler http.Handler
}

// mountAddonHTTP mounts each spec's HTTPMounts on mux behind the standard
// HTTP authn middleware. It runs after add-on assembly and before serving
// starts, so mounts are in place for the first request.
func mountAddonHTTP(mux *http.ServeMux, deps uiHTTPDeps, specs []AddonSpec) error {
	authn := &transporthttp.AuthnMiddleware{
		Methods:  deps.authMethods,
		Verifier: deps.verifier,
		Logger:   deps.logger.With("component", "authn-http"),
	}
	seen := make(map[string]struct{})
	for _, spec := range specs {
		for _, mount := range spec.HTTPMounts {
			if !strings.HasPrefix(mount.Prefix, "/") || !strings.HasSuffix(mount.Prefix, "/") || len(mount.Prefix) < 2 {
				return fmt.Errorf("addon %q HTTP mount prefix %q must start and end with %q",
					spec.Descriptor.ID, mount.Prefix, "/")
			}
			if mount.Handler == nil {
				return fmt.Errorf("addon %q HTTP mount %q has a nil handler", spec.Descriptor.ID, mount.Prefix)
			}
			if _, exists := seen[mount.Prefix]; exists {
				return fmt.Errorf("duplicate add-on HTTP mount prefix %q", mount.Prefix)
			}
			seen[mount.Prefix] = struct{}{}
			mux.Handle(mount.Prefix, authn.Wrap(mount.Handler))
		}
	}
	return nil
}
