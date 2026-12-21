package store

import "testing"

func TestParseSimpleLineSeparators(t *testing.T) {
	cases := []struct {
		line string
		user string
		pass string
	}{
		{"zachary.sims8465@gmx.us---aF^VEqpLIdm@*E", "zachary.sims8465@gmx.us", "aF^VEqpLIdm@*E"},
		{"zachary.sims8465@gmx.us----aF^VEqpLIdm@*E", "zachary.sims8465@gmx.us", "aF^VEqpLIdm@*E"},
		{"zachary.sims8465@gmx.us--aF^VEqpLIdm@*E", "zachary.sims8465@gmx.us", "aF^VEqpLIdm@*E"},
		{"zachary.sims8465@gmx.us-----aF^VEqpLIdm@*E", "zachary.sims8465@gmx.us", "aF^VEqpLIdm@*E"},
		{"a@gmx.net\tpass", "a@gmx.net", "pass"},
		{"a@gmx.net|pass", "a@gmx.net", "pass"},
		{"a@gmx.net,pass", "a@gmx.net", "pass"},
		{"  a@gmx.net --- pass  ", "a@gmx.net", "pass"},
		// A single dash inside the address must not be taken as separator.
		{"first-last@gmx.net---pass-word", "first-last@gmx.net", "pass-word"},
	}
	for _, c := range cases {
		user, pass, ok := ParseSimpleLine(c.line)
		if !ok {
			t.Fatalf("ParseSimpleLine(%q) failed", c.line)
		}
		if user != c.user || pass != c.pass {
			t.Fatalf("ParseSimpleLine(%q) = %q / %q, want %q / %q", c.line, user, pass, c.user, c.pass)
		}
	}
}

func TestParseImportLineDashRuns(t *testing.T) {
	fields, ok := ParseImportLine("alice@gmail.com---pw---SECRET---apppass")
	if !ok {
		t.Fatal("three-dash four-field line should parse")
	}
	if fields[0] != "alice@gmail.com" || fields[1] != "pw" || fields[2] != "SECRET" || fields[3] != "apppass" {
		t.Fatalf("unexpected fields: %#v", fields)
	}
	// Classic four dashes keep working.
	fields, ok = ParseImportLine("alice@gmail.com----pw----SECRET----apppass")
	if !ok || fields[3] != "apppass" {
		t.Fatalf("classic line broken: %#v ok=%v", fields, ok)
	}
	// Missing trailing fields are padded.
	fields, ok = ParseImportLine("alice@gmail.com---pw")
	if !ok || fields[0] != "alice@gmail.com" || fields[1] != "pw" || fields[2] != "" || fields[3] != "" {
		t.Fatalf("two-field three-dash line: %#v ok=%v", fields, ok)
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, line := range []string{"", "   ", "# comment", "no-separator-here", "---pass", "user@gmx.net---"} {
		if _, _, ok := ParseSimpleLine(line); ok {
			t.Errorf("ParseSimpleLine(%q) should fail", line)
		}
	}
}
