package imapx

import (
	"strings"
	"testing"
)

func TestStripMIMENoise(t *testing.T) {
	raw := strings.Join([]string{
		"------=_Part_7287003_1110111081.1771912430508",
		"Content-Type: multipart/alternative;",
		` boundary="----=_Part_7287004_470955836.1771912430508"`,
		"",
		"Hello dasd das,",
		"Your verification code : 923684",
		"Content-Transfer-Encoding: quoted-printable",
		"------=_Part_7287004_470955836.1771912430508--",
	}, "\n")
	snippet := makeSnippet(raw)
	if strings.Contains(snippet, "Content-Type") || strings.Contains(snippet, "_Part_") {
		t.Fatalf("MIME framing leaked into snippet: %q", snippet)
	}
	if !strings.Contains(snippet, "923684") {
		t.Fatalf("snippet lost the code: %q", snippet)
	}
}

// The raw preview fragment of these real messages began with MIME framing
// whose boundary hex happens to contain six digits; the cleaned snippet must
// not report that as a code.
func TestSnippetCodesIgnoreMIMEFraming(t *testing.T) {
	raw := "--000000000000f7da020661e1f7da Content-Type: text/plain; charset=\"UTF-8\" 1212 Hello there"
	snippet := makeSnippet(raw)
	codes := findCodes(snippet)
	if len(codes) != 0 {
		t.Fatalf("MIME boundary digits leaked as codes: %v (snippet %q)", codes, snippet)
	}
}
