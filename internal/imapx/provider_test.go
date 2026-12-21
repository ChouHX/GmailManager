package imapx

import (
	"context"
	"strings"
	"testing"
	"time"

	"gmailmanager/internal/imapx/imaptest"
	"gmailmanager/internal/provider"
)

// TestGenericProviderFolders covers GMX / mail.com / web.de style servers: the
// spam and trash folders are plain names without special-use flags.
func TestGenericProviderFolders(t *testing.T) {
	addr, _ := startTestServer(t, imaptest.GenericBoxes())
	f := newTestFetcher(addr)

	// The test server was started with user@gmail.com / apppass.
	cred := Credentials{
		Email: "user@gmail.com", Secret: "apppass", Provider: provider.GMX,
		Host: hostOf(addr), Port: portOf(addr),
	}
	res, err := f.Latest(context.Background(), cred, 10, FolderAuto)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected ok, got %q", res.Error)
	}
	if len(res.Messages) != 4 {
		t.Fatalf("expected 4 messages across inbox+spam+trash, got %d: %+v", len(res.Messages), res.Messages)
	}
	labels := map[string]int{}
	for _, m := range res.Messages {
		labels[m.FolderLabel]++
	}
	if labels["收件箱"] != 2 || labels["垃圾邮件"] != 1 || labels["已删除"] != 1 {
		t.Fatalf("unexpected folder labels: %#v", labels)
	}

	// The code in the subject must be picked up for the summary.
	var coded *Summary
	for i := range res.Messages {
		if strings.Contains(res.Messages[i].Subject, "Bestätigungscode") {
			coded = &res.Messages[i]
		}
	}
	if coded == nil {
		t.Fatalf("inbox message missing: %+v", res.Messages)
	}
	if len(coded.Codes) == 0 || coded.Codes[0] != "483920" {
		t.Fatalf("expected code 483920, got %#v", coded.Codes)
	}
}

func TestProviderEndpointsPerDomain(t *testing.T) {
	cases := []struct {
		key   provider.Key
		email string
		want  string
	}{
		{provider.Gmail, "a@gmail.com", "imap.gmail.com"},
		{provider.GMX, "a@gmx.de", "imap.gmx.net"},
		{provider.GMX, "a@gmx.com", "imap.gmx.com"},
		{provider.GMX, "a@gmx.us", "imap.gmx.com"},
		{provider.MailCom, "a@mail.com", "imap.mail.com"},
		{provider.WebDe, "a@web.de", "imap.web.de"},
		{provider.Outlook, "a@outlook.com", "outlook.office365.com"},
	}
	for _, c := range cases {
		eps := provider.Endpoints(c.key, c.email)
		if len(eps) == 0 || eps[0].Host != c.want {
			t.Errorf("%s/%s => %#v, want %s first", c.key, c.email, eps, c.want)
		}
	}
}

func TestProviderDetection(t *testing.T) {
	cases := map[string]provider.Key{
		"a@gmail.com":         provider.Gmail,
		"a@googlemail.com":    provider.Gmail,
		"a@gmx.fr":            provider.GMX,
		"a@gmx.net":           provider.GMX,
		"a@gmx.us":            provider.GMX,
		"a@mail.com":          provider.MailCom,
		"a@web.de":            provider.WebDe,
		"a@outlook.com":       provider.Outlook,
		"a@hotmail.com":       provider.Outlook,
		"a@live.com":          provider.Outlook,
		"a@msn.com":           provider.Outlook,
		"a@outlook.de":        provider.Outlook,
		"something@example.x": "",
	}
	for email, want := range cases {
		if got := provider.Detect(email); got != want {
			t.Errorf("Detect(%q) = %q, want %q", email, got, want)
		}
	}
	if got := provider.DetectOr("someone@example.org", provider.GMX); got != provider.GMX {
		t.Errorf("DetectOr fallback = %q", got)
	}
	if got := provider.DetectOr("a@outlook.com", provider.GMX); got != provider.Outlook {
		t.Errorf("DetectOr should keep the detected provider, got %q", got)
	}
}

func TestFindCodes(t *testing.T) {
	cases := []struct {
		name  string
		parts []string
		want  string
	}{
		{"keyword wins", []string{"随机数字 111222 与验证码 987654"}, "987654"},
		{"plain", []string{"Your code is 654321"}, "654321"},
		{"subject", []string{"Ihr Code: 246810", ""}, "246810"},
		{"ignore repeated digits", []string{"订单 000000 验证码 135791"}, "135791"},
		{"none", []string{"hello world"}, ""},
	}
	for _, c := range cases {
		got := FirstCode(c.parts...)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	// Every candidate is returned in order, keyword hits first.
	codes := FindCodes("订单 111222", "验证码 987654")
	if len(codes) != 2 || codes[0] != "987654" || codes[1] != "111222" {
		t.Errorf("unexpected candidates: %#v", codes)
	}
}

// hostOf / portOf split the test server address.
func hostOf(addr string) string {
	i := strings.LastIndex(addr, ":")
	return addr[:i]
}

func portOf(addr string) int {
	i := strings.LastIndex(addr, ":")
	p := 0
	for _, r := range addr[i+1:] {
		p = p*10 + int(r-'0')
	}
	return p
}

// guard against an accidentally slow test suite.
var _ = time.Second
