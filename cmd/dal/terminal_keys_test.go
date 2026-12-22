package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartupMasksRejectedTerminalKeys(t *testing.T) {
	const secret = `synthetic"binding-secret`
	t.Setenv("DAL_TEST_API_KEY", secret)
	for _, tc := range []struct{ binding, action, cause, hidden string }{
		{`review = '` + secret + `'`, "review", "unsupported key", "binding-secret"},
		{`history = 'Ctrl+` + secret + `'`, "history", "unsupported key", "binding-secret"},
		{`'bad-` + secret + `' = 'F2'`, "bad-", "unknown action", "binding-secret"},
		{`review = 'stored-secret'`, "review", "unsupported key", "stored-secret"},
		{`review = 'project-private'`, "review", "unsupported key", "project-private"},
		{`'stored-secret' = 42`, "[keys]", "cannot decode", "stored-secret"},
	} {
		home := t.TempDir()
		t.Setenv("DAL_HOME", home)
		writeKeyFixture(t, home, "auth.json", `{"openai":{"id":"0123456789abcdef","type":"api_key","key":"stored-secret"}}`)
		writeKeyFixture(t, home, "settings.toml", "[secrets]\npatterns = ['project-[a-z]+']\n")
		writeKeyFixture(t, home, "config.toml", "[keys]\n"+tc.binding+"\n")
		assertStartupKeyError(t, tc.action, tc.cause, tc.hidden)
	}
}

func TestStartupMissingTerminalBindingKeepsOnlyKnownAction(t *testing.T) {
	for _, tc := range []struct{ doc, location, action string }{
		{"[keys]\nhistory = \n", "config.toml:2", "history"},
		{"keys.'history' =", "config.toml:1", "history"},
		{"[keys]\nhistory = 'F2'\n\"rev\\u0069ew\" = \t", "config.toml:3", "review"},
		{"# bindings\nkeys.'private-text=history' =", "config.toml:2", "<redacted>"},
		{"[keys]\n\"rev\\u0069ew\" = # private-text\n", "config.toml:2", "review"},
		{"keys.'private-text=history' = \n", "config.toml:1", "<redacted>"},
		{"keys = { history = }", "config.toml:1", "history"},
		{"keys = { 'private-text' = }", "config.toml:1", "<redacted>"},
		{"# bindings\nkeys = { history = 'F2', \"rev\\u0069ew\" = }", "config.toml:2", "review"},
		{"keys = { history = '''F2\n''', \"rev\\u0069ew\" = }", "config.toml:2", "review"},
	} {
		home := t.TempDir()
		t.Setenv("DAL_HOME", home)
		writeKeyFixture(t, home, "config.toml", tc.doc)
		msg := assertStartupKeyError(t, tc.action, "missing value", "private-text")
		if !strings.Contains(msg, tc.location) || !strings.Contains(msg, "[keys]") || strings.Contains(msg, ": toml: ") {
			t.Errorf("missing binding context or exposed parser diagnostic: %q", msg)
		}
	}
}

func TestStartupMissingNonKeyValueKeepsTOMLError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DAL_HOME", home)
	writeKeyFixture(t, home, "config.toml", "[keys]\nhistory = 'F2'\n[web]\nlisten = \n")
	assertStartupKeyError(t, "config.toml", ": toml: ", "[keys]")
}

func TestStartupKeepsFirstErrorBeforeMissingBinding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DAL_HOME", home)
	writeKeyFixture(t, home, "config.toml", "keys.review = 'F2'\nkeys.review = 'F3'\nkeys.history =")
	msg := assertStartupKeyError(t, "review", "already defined", "history")
	if !strings.Contains(msg, "config.toml:2") || !strings.Contains(msg, "[keys]") {
		t.Errorf("lost first duplicate location: %q", msg)
	}
	writeKeyFixture(t, home, "config.toml", "web.listen = 'a'\nweb.listen = 'b'\nkeys.history =")
	assertStartupKeyError(t, ": toml: ", "already defined", "[keys]")
}

func TestStartupMasksDuplicateTerminalKeys(t *testing.T) {
	for _, doc := range []string{
		"keys.'stored-secret' = 'F2'\nkeys.'stored-secret' = 'F3'\n",
		"[keys]\n'stored-secret' = 'F2'\n'stored-secret' = 'F3'\n",
	} {
		home := t.TempDir()
		t.Setenv("DAL_HOME", home)
		writeKeyFixture(t, home, "auth.json", `{"openai":{"id":"0123456789abcdef","type":"api_key","key":"stored-secret"}}`)
		writeKeyFixture(t, home, "config.toml", doc)
		assertStartupKeyError(t, "[keys]", "already defined", "stored-secret")
		writeKeyFixture(t, home, "config.toml", strings.ReplaceAll(doc, "stored-secret", "review"))
		assertStartupKeyError(t, "review", "already defined", "stored-secret")
	}
}

func TestStartupKeyDiagnosticLeavesLegacyCredentialsUntouched(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DAL_HOME", home)
	const legacyJSON = `{"custom":{"type":"api_key","key":"legacy-secret"},"openai":{"type":"api_key","key":"another-secret"}}`
	writeKeyFixture(t, home, "auth.json", legacyJSON)
	writeKeyFixture(t, home, "config.toml", "[keys]\nreview = 'legacy-secret'\n")
	assertStartupKeyError(t, "review", "unsupported key", "legacy-secret")
	got, err := os.ReadFile(filepath.Join(home, "auth.json"))
	if err != nil || string(got) != legacyJSON {
		t.Fatalf("startup modified legacy credentials: %v", err)
	}
	for _, name := range []string{"auth-slots.key", "auth.lock", "secrets.json"} {
		if _, err := os.Stat(filepath.Join(home, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected startup file %s, stat: %v", name, err)
		}
	}
}

func TestStartupRedactsBindingWhenAuthUnreadable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DAL_HOME", home)
	writeKeyFixture(t, home, "auth.json", `{`)
	writeKeyFixture(t, home, "config.toml", "[keys]\nreview = 'possibly-private'\n")
	assertStartupKeyError(t, "review", "unsupported key", "possibly-private")
}

func writeKeyFixture(t *testing.T, home, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertStartupKeyError(t *testing.T, action, cause, hidden string) string {
	t.Helper()
	var stderr bytes.Buffer
	code := run(t.Context(), nil, strings.NewReader(""), io.Discard, &stderr)
	msg := stderr.String()
	if _, err := os.Stat(filepath.Join(os.Getenv("DAL_HOME"), "dal.log")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected rejection before opening terminal log, stat: %v", err)
	}
	if code != 1 || !strings.Contains(msg, action) || !strings.Contains(msg, cause) {
		t.Errorf("exit %d, want masked %s diagnostic for %s, got %q", code, cause, action, msg)
	}
	if strings.Contains(msg, hidden) {
		t.Errorf("%s diagnostic exposed rejected secret", action)
	}
	return msg
}
