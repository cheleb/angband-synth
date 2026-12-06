package e2e

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDenyReason(t *testing.T) {
	for body, want := range map[string]string{
		"angband-authz: no grant for agent a\n": "no grant for agent a",
		`{"message":"API rate limit exceeded"}`: "", // GitHub's own 403: not ours
		"":                                      "",
		"Angband-authz: x":                      "", // exact prefix only
	} {
		got, ok := DenyReason(body)
		if got != want || ok != (want != "") {
			t.Errorf("DenyReason(%q) = %q, %v", body, got, ok)
		}
	}
}

func TestParseLogs(t *testing.T) {
	raw := `{"msg":"deny","detail":"token exchange: \"quoted\" error","reason":"x"}
[2026-12-04T10:00:00Z] "GET /zen HTTP/1.1" 200 - envoy text line
panic: boom
{"msg":"allow"}
`
	ls := ParseLogs(raw)
	if len(ls) != 2 || ls[0].Str("detail") != `token exchange: "quoted" error` || ls[1].Str("msg") != "allow" {
		t.Fatalf("%v", ls)
	}
}

func TestEvidence(t *testing.T) {
	if _, err := Evidence("issuer", "  \n"); err == nil {
		t.Fatal("blank evidence accepted")
	}
	if s, err := Evidence("issuer", " CN=Angband CA \n"); err != nil || s != "CN=Angband CA" {
		t.Fatalf("%q %v", s, err)
	}
}

func TestDetector(t *testing.T) {
	dir := t.TempDir()
	write := func(name, v string) string {
		p := filepath.Join(dir, name)
		_ = os.WriteFile(p, []byte(v), 0o600)
		return p
	}
	pem := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("A", 64) + "\n" + strings.Repeat("B", 64) + "\nCC\n-----END PRIVATE KEY-----\n"
	d, err := NewDetector(map[string]string{
		"GITHUB_TOKEN": write("pat", "ghp_secretvalue123\n"),
		"APP_KEY":      write("app.pem", pem),
		"MISSING":      filepath.Join(dir, "nope"),
	})
	if err != nil {
		t.Fatal(err)
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:ghp_secretvalue123"))
	// An injected user:password is sent as the plain value's base64. (It also appears inside git's form: the 15 bytes
	// of "x-access-token:" are a multiple of 3, so the line above matches it too.)
	plain := base64.StdEncoding.EncodeToString([]byte("ghp_secretvalue123"))
	text := "clean line\nAuthorization: token ghp_secretvalue123\nAuthorization: Basic " + basic + "\n" + strings.Repeat("B", 64) + "\nCC\nAuthorization: Basic " + plain + "\n"
	n, which := d.Count(text)
	if n != 4 || strings.Join(which, ",") != "GITHUB_TOKEN,GITHUB_TOKEN (Basic),GITHUB_TOKEN (base64),APP_KEY" {
		t.Fatalf("lines %d which %v", n, which)
	}
	if r := d.Redact(text); strings.Contains(r, "ghp_secretvalue123") || strings.Contains(r, basic) || strings.Contains(r, plain) || !strings.Contains(r, "[REDACTED:GITHUB_TOKEN]") {
		t.Fatalf("redacted: %q", r)
	}
	if n, _ := d.Count("nothing here\nANGBAND_PH_GITHUB_TOKEN"); n != 0 {
		t.Fatalf("false positive: %d", n)
	}
	if _, err := NewDetector(map[string]string{"EMPTY": write("empty", "\n")}); err == nil {
		t.Fatal("an empty value must be refused (it matches every line)")
	}
	if _, err := NewDetector(map[string]string{"MISSING": filepath.Join(dir, "nope")}); err == nil {
		t.Fatal("no file at all must be refused")
	}
}
