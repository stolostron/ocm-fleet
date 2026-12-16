package bootstrap

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func extensionMountAssembly(mounts ...HTTPMount) AddonAssemblyFunc {
	return func(context.Context, AddonDeps) ([]AddonSpec, error) {
		return []AddonSpec{{HTTPMounts: mounts}}, nil
	}
}

// startServerExpectStartError runs Start with the hermetic test composition
// and the given assembly, returning the Start error. Start failures clean up
// after themselves, so no server handle is returned.
func startServerExpectStartError(t *testing.T, assembly AddonAssemblyFunc) error {
	t.Helper()
	cfg, err := NewConfig(ConfigInput{
		GRPCAddr:             "127.0.0.1:0",
		HTTPAddr:             "127.0.0.1:0",
		DBPath:               filepath.Join(t.TempDir(), "resource-manager.db"),
		OIDCIssuer:           "https://test-issuer.example",
		OIDCResourceAudience: "resource-manager",
	})
	if err != nil {
		t.Fatalf("NewConfig: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	_, err = Start(ctx, cfg, testLogger(),
		WithWorkflowRegistry(NewMemWorkflowRegistry()),
		WithOIDCDeps(OIDCDeps{Discovery: testDiscovery{}, Verifier: testVerifier{}}),
		WithAddonAssembly(assembly),
	)
	return err
}

func TestAddonHTTPMounts_ServedBehindAuthn(t *testing.T) {
	srv := startTestServer(t, WithAddonAssembly(extensionMountAssembly(HTTPMount{
		Prefix: "/api/test-extension/",
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "extension-ok")
		}),
	})))
	base := "http://" + srv.Endpoints().HTTP.Dial
	client := &http.Client{Timeout: 2 * time.Second}

	// The hermetic composition installs an initial OIDC AuthMethod, so an
	// extension mount must reject anonymous requests like every other
	// authenticated surface.
	resp, err := client.Get(base + "/api/test-extension/ping")
	if err != nil {
		t.Fatalf("GET mount: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 without a bearer token", resp.StatusCode)
	}

	req, err := http.NewRequest(http.MethodGet, base+"/api/test-extension/ping", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET mount with token: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 with a bearer token", resp.StatusCode)
	}
	if string(body) != "extension-ok" {
		t.Fatalf("body = %q, want extension-ok", body)
	}
}

func TestAdditionalAddonAssembly_AppendsSpecAndMounts(t *testing.T) {
	srv := startTestServer(t,
		WithAddonAssembly(func(context.Context, AddonDeps) ([]AddonSpec, error) {
			return nil, nil
		}),
		WithAdditionalAddonAssembly(extensionMountAssembly(HTTPMount{
			Prefix: "/api/test-extension/",
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "appended-ok")
			}),
		})),
	)
	req, err := http.NewRequest(http.MethodGet, "http://"+srv.Endpoints().HTTP.Dial+"/api/test-extension/ping", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET appended mount: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if string(body) != "appended-ok" {
		t.Fatalf("body = %q, want appended-ok", body)
	}
}

func TestAddonHTTPMounts_RejectPrefixWithoutTrailingSlash(t *testing.T) {
	err := startServerExpectStartError(t, extensionMountAssembly(HTTPMount{
		Prefix:  "/api/test-extension",
		Handler: http.NotFoundHandler(),
	}))
	if err == nil {
		t.Fatal("expected Start to reject a prefix without a trailing slash")
	}
	if !strings.Contains(err.Error(), `must start and end with "/"`) {
		t.Fatalf("error = %v, want prefix validation message", err)
	}
}

func TestAddonHTTPMounts_RejectRootPrefix(t *testing.T) {
	err := startServerExpectStartError(t, extensionMountAssembly(HTTPMount{
		Prefix:  "/",
		Handler: http.NotFoundHandler(),
	}))
	if err == nil {
		t.Fatal("expected Start to reject the root prefix")
	}
	if !strings.Contains(err.Error(), `must start and end with "/"`) {
		t.Fatalf("error = %v, want prefix validation message", err)
	}
}

func TestAddonHTTPMounts_RejectDuplicatePrefix(t *testing.T) {
	mount := HTTPMount{Prefix: "/api/test-extension/", Handler: http.NotFoundHandler()}
	err := startServerExpectStartError(t, extensionMountAssembly(mount, mount))
	if err == nil {
		t.Fatal("expected Start to reject a duplicate mount prefix")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("error = %v, want duplicate prefix message", err)
	}
}

func TestAddonHTTPMounts_RejectNilHandler(t *testing.T) {
	err := startServerExpectStartError(t, extensionMountAssembly(HTTPMount{
		Prefix: "/api/test-extension/",
	}))
	if err == nil {
		t.Fatal("expected Start to reject a nil handler")
	}
	if !strings.Contains(err.Error(), "nil handler") {
		t.Fatalf("error = %v, want nil handler message", err)
	}
}
