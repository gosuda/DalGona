package mcp

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestRotatedCredentialReusesOAuthSource(t *testing.T) {
	home := t.TempDir()
	store, err := auth.Load(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://example.org"
	const resource = issuer + "/mcp"
	if err = WriteRegistration(home, "web", Registration{
		Resource: resource, ClientID: "web", Issuer: issuer,
		AuthorizationEndpoint: issuer + "/login", TokenEndpoint: issuer + "/token",
	}); err != nil {
		t.Fatal(err)
	}
	credential := auth.Credential{Type: "oauth", Account: resource, Refresh: "old-refresh"}
	if err = store.SetCredential(CredentialKey("web"), credential); err != nil {
		t.Fatal(err)
	}
	source := oauthSource{name: "web", resource: resource, home: home, store: store}
	entry, err := source.current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	credential.Refresh = "rotated-refresh"
	if err = source.save(entry, credential); err != nil {
		t.Fatal(err)
	}
	next, err := source.current(t.Context())
	if err != nil || next.source != entry.source || next.stored.Refresh != credential.Refresh {
		t.Fatal("rotated token lost its shared refresh source", err)
	}
}
