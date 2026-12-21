package mailauth

import (
	"testing"

	"gmailmanager/internal/secret"
	"gmailmanager/internal/store"
)

func newBox(t *testing.T) *secret.Box {
	t.Helper()
	box, err := secret.New("test-secret", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func enc(t *testing.T, box *secret.Box, v string) string {
	t.Helper()
	out, err := box.Encrypt(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestResolveOutlookOAuthPair(t *testing.T) {
	box := newBox(t)
	acc := store.Account{
		Email: "user@outlook.com", Provider: "outlook",
		GraphClientID:     enc(t, box, "client-1"),
		GraphRefreshToken: enc(t, box, "refresh-1"),
	}
	cred, err := Resolve(box, acc)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !cred.HasOAuth() || cred.OAuthClientID != "client-1" || cred.OAuthRefreshToken != "refresh-1" {
		t.Fatalf("unexpected credentials: %+v", cred)
	}
	if cred.HasGraph() {
		t.Fatalf("an OAuth pair must not be reported as Graph: %+v", cred)
	}
	if !HasGraphToken(acc) {
		t.Fatal("HasGraphToken should be true for an OAuth pair")
	}
}

func TestResolveOutlookStaticTokenStillWorks(t *testing.T) {
	box := newBox(t)
	acc := store.Account{
		Email: "user@outlook.com", Provider: "outlook",
		GraphToken: enc(t, box, "static-token"),
	}
	cred, err := Resolve(box, acc)
	if err != nil {
		t.Fatal(err)
	}
	if !cred.HasGraph() || cred.GraphToken != "static-token" {
		t.Fatalf("unexpected credentials: %+v", cred)
	}
}

func TestResolveOutlookFallsBackToIMAP(t *testing.T) {
	box := newBox(t)
	acc := store.Account{
		Email: "user@outlook.com", Provider: "outlook",
		Password: enc(t, box, "imap-pass"),
	}
	cred, err := Resolve(box, acc)
	if err != nil {
		t.Fatal(err)
	}
	if cred.HasGraph() {
		t.Fatalf("should not use graph without graph credentials: %+v", cred)
	}
	if cred.Secret != "imap-pass" {
		t.Fatalf("secret = %q", cred.Secret)
	}
}

func TestHasGraphTokenRequiresOutlook(t *testing.T) {
	acc := store.Account{Email: "a@gmail.com", Provider: "gmail", GraphToken: "x", GraphClientID: "c", GraphRefreshToken: "r"}
	if HasGraphToken(acc) {
		t.Fatal("non-outlook accounts must not be marked as graph")
	}
}
