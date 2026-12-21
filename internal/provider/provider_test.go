package provider

import "testing"

func TestAllProvidersAreConsistent(t *testing.T) {
	defs := All()
	if len(defs) != 5 {
		t.Fatalf("expected 5 providers, got %d", len(defs))
	}
	seen := map[Key]bool{}
	for _, d := range defs {
		if seen[d.Key] {
			t.Errorf("duplicate key %q", d.Key)
		}
		seen[d.Key] = true
		if d.Label == "" || d.Short == "" || d.Host == "" {
			t.Errorf("incomplete definition: %+v", d)
		}
		if d.Port != DefaultPort {
			t.Errorf("%s port = %d, want %d", d.Key, d.Port, DefaultPort)
		}
		if d.PasswordLabel == "" || d.Hint == "" {
			t.Errorf("%s missing help text", d.Key)
		}
		// Every provider must expose at least one IMAP endpoint.
		if eps := Endpoints(d.Key, "someone@"+d.Host); len(eps) == 0 {
			t.Errorf("%s has no endpoint", d.Key)
		}
	}
	for _, key := range Keys() {
		if !Valid(key) {
			t.Errorf("Keys() returned unknown provider %q", key)
		}
	}
}

func TestGetFallsBackToGmail(t *testing.T) {
	if got := Get("nope"); got.Key != Gmail {
		t.Fatalf("Get(unknown) = %q, want %q", got.Key, Gmail)
	}
	if got := Get(GMX); got.Key != GMX {
		t.Fatalf("Get(gmx) = %q", got.Key)
	}
}

func TestDomain(t *testing.T) {
	cases := map[string]string{
		"a@b.com":       "b.com",
		" A@GMX.NET ":   "gmx.net",
		"no-at-sign":    "",
		"trailing@":     "",
		"multi@at@x.de": "x.de",
	}
	for in, want := range cases {
		if got := Domain(in); got != want {
			t.Errorf("Domain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMailboxCandidates(t *testing.T) {
	for _, key := range Keys() {
		spam, trash := MailboxCandidates(key)
		if len(spam) == 0 || len(trash) == 0 {
			t.Errorf("%s has no folder candidates", key)
		}
		for _, name := range append(append([]string{}, spam...), trash...) {
			if name == "" {
				t.Errorf("%s contains an empty folder name", key)
			}
		}
	}
	// Gmail uses its [Gmail]/ prefixed folders first.
	spam, _ := MailboxCandidates(Gmail)
	if spam[0] != "[Gmail]/Spam" {
		t.Errorf("gmail spam candidate[0] = %q", spam[0])
	}
	// Outlook uses Microsoft's folder names.
	ospam, otrash := MailboxCandidates(Outlook)
	if ospam[0] != "Junk Email" || otrash[0] != "Deleted Items" {
		t.Errorf("outlook folders = %q / %q", ospam[0], otrash[0])
	}
}
