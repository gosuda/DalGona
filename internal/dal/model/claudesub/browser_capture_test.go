package claudesub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/claudetest"
)

const testCaptureNonce = "0123456789abcdef0123456789abcdef"

func TestServeBrowserCaptureLeavesOtherCallsToTheProgram(t *testing.T) {
	address := "https://claude.ai/oauth/authorize?auto=1"
	tempDir, sink, nonce := newValidCapture(t)
	rows := []struct {
		name  string
		sink  string
		nonce string
		args  []string
	}{
		{name: "variable unset", args: []string{address}},
		{name: "sink without nonce", sink: sink, args: []string{address}},
		{name: "nonce without sink", nonce: nonce, args: []string{address}},
		{name: "no argument", sink: sink, nonce: nonce},
		{name: "two arguments", sink: sink, nonce: nonce, args: []string{address, address}},
		{name: "other scheme", sink: sink, nonce: nonce, args: []string{"file:///etc/passwd"}},
		{name: "quoted non-address", sink: sink, nonce: nonce, args: []string{`"claude.ai/oauth"`}},
		{name: "line break", sink: sink, nonce: nonce, args: []string{address + "\n" + address}},
		{name: "carriage return", sink: sink, nonce: nonce, args: []string{address + "\r"}},
		{name: "tab", sink: sink, nonce: nonce, args: []string{address + "\t1"}},
		{name: "nul", sink: sink, nonce: nonce, args: []string{address + "\x00"}},
		{name: "line separator", sink: sink, nonce: nonce, args: []string{address + "\u2028x"}},
		{name: "quoted line break", sink: sink, nonce: nonce, args: []string{`"` + address + "\n" + address + `"`}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			handled, err := serveBrowserCapture(envLookupFor(row.sink, row.nonce), tempDir, row.args)
			if handled || err != nil {
				t.Fatalf("handled, err = %v, %v; want the start left to the program", handled, err)
			}
			assertFileHolds(t, sink, "")
		})
	}
}

func TestServeBrowserCaptureRefusesForeignCapturePaths(t *testing.T) {
	address := "https://claude.ai/oauth/authorize?auto=1"
	t.Run("sink outside the temp folder", func(t *testing.T) {
		_, sink, nonce := newValidCapture(t)
		expectIgnored(t, t.TempDir(), sink, nonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("sink in a relative path", func(t *testing.T) {
		tempDir, _, nonce := newValidCapture(t)
		expectIgnored(t, tempDir, filepath.Join(captureDirPrefix+"x", captureSinkName), nonce, address)
	})
	t.Run("sink not named urls", func(t *testing.T) {
		tempDir, sink, nonce := newValidCapture(t)
		other := filepath.Join(filepath.Dir(sink), "capture")
		writeFile(t, other, "")
		expectIgnored(t, tempDir, other, nonce, address)
		assertFileHolds(t, other, "")
	})
	t.Run("folder without the prefix", func(t *testing.T) {
		tempDir := t.TempDir()
		sink, nonce := writeCapturePair(t, filepath.Join(tempDir, "claude-browser-x"), testCaptureNonce)
		expectIgnored(t, tempDir, sink, nonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("folder with only the prefix", func(t *testing.T) {
		tempDir := t.TempDir()
		sink, nonce := writeCapturePair(t, filepath.Join(tempDir, captureDirPrefix), testCaptureNonce)
		expectIgnored(t, tempDir, sink, nonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("sink in a nested folder", func(t *testing.T) {
		tempDir := t.TempDir()
		outer := filepath.Join(tempDir, captureDirPrefix+"outer")
		makeCaptureDir(t, outer)
		sink, nonce := writeCapturePair(t, filepath.Join(outer, "nested"), testCaptureNonce)
		expectIgnored(t, tempDir, sink, nonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("folder is missing", func(t *testing.T) {
		tempDir := t.TempDir()
		expectIgnored(t, tempDir, filepath.Join(tempDir, captureDirPrefix+"missing", captureSinkName), testCaptureNonce, address)
	})
	t.Run("folder is a file", func(t *testing.T) {
		tempDir := t.TempDir()
		folder := filepath.Join(tempDir, captureDirPrefix+"file")
		writeFile(t, folder, "")
		expectIgnored(t, tempDir, filepath.Join(folder, captureSinkName), testCaptureNonce, address)
	})
	t.Run("folder is a link", func(t *testing.T) {
		tempDir, sink, nonce := newValidCapture(t)
		link := filepath.Join(tempDir, captureDirPrefix+"link")
		if err := os.Symlink(filepath.Dir(sink), link); err != nil {
			t.Fatal(err)
		}
		expectIgnored(t, tempDir, filepath.Join(link, captureSinkName), nonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("sink is a link", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"linked")
		makeCaptureDir(t, dir)
		writeFile(t, filepath.Join(dir, captureNonceName), testCaptureNonce)
		target := filepath.Join(t.TempDir(), "target")
		writeFile(t, target, "")
		sink := filepath.Join(dir, captureSinkName)
		if err := os.Symlink(target, sink); err != nil {
			t.Fatal(err)
		}
		expectIgnored(t, tempDir, sink, testCaptureNonce, address)
		assertFileHolds(t, target, "")
	})
	t.Run("sink through a link and two dots", func(t *testing.T) {
		tempDir, sink, nonce := newValidCapture(t)
		elsewhere := t.TempDir()
		makeCaptureDir(t, filepath.Join(elsewhere, "inner"))
		target := filepath.Join(elsewhere, captureSinkName)
		writeFile(t, target, "")
		if err := os.Symlink(filepath.Join(elsewhere, "inner"), filepath.Join(filepath.Dir(sink), "jump")); err != nil {
			t.Fatal(err)
		}
		separator := string(filepath.Separator)
		crafted := filepath.Dir(sink) + separator + "jump" + separator + ".." + separator + captureSinkName
		expectIgnored(t, tempDir, crafted, nonce, address)
		assertFileHolds(t, target, "")
		assertFileHolds(t, sink, "")
	})
	t.Run("nonce file is a link", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"tokenlink")
		makeCaptureDir(t, dir)
		sink := filepath.Join(dir, captureSinkName)
		writeFile(t, sink, "")
		target := filepath.Join(t.TempDir(), "nonce")
		writeFile(t, target, testCaptureNonce)
		if err := os.Symlink(target, filepath.Join(dir, captureNonceName)); err != nil {
			t.Fatal(err)
		}
		expectIgnored(t, tempDir, sink, testCaptureNonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("nonce mismatch", func(t *testing.T) {
		tempDir, sink, _ := newValidCapture(t)
		expectIgnored(t, tempDir, sink, "fedcba9876543210fedcba9876543210", address)
		assertFileHolds(t, sink, "")
	})
	t.Run("nonce file missing", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"notoken")
		makeCaptureDir(t, dir)
		sink := filepath.Join(dir, captureSinkName)
		writeFile(t, sink, "")
		expectIgnored(t, tempDir, sink, testCaptureNonce, address)
		assertFileHolds(t, sink, "")
	})
	t.Run("nonce file is empty", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"emptytoken")
		makeCaptureDir(t, dir)
		writeFile(t, filepath.Join(dir, captureNonceName), "")
		sink := filepath.Join(dir, captureSinkName)
		writeFile(t, sink, "")
		expectIgnored(t, tempDir, sink, "", address)
		assertFileHolds(t, sink, "")
	})
	t.Run("nonce file is a directory", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"tokendir")
		makeCaptureDir(t, dir)
		writeFile(t, filepath.Join(dir, captureSinkName), "")
		makeCaptureDir(t, filepath.Join(dir, captureNonceName))
		expectIgnored(t, tempDir, filepath.Join(dir, captureSinkName), testCaptureNonce, address)
	})
	t.Run("sink is missing", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"nosink")
		makeCaptureDir(t, dir)
		writeFile(t, filepath.Join(dir, captureNonceName), testCaptureNonce)
		expectIgnored(t, tempDir, filepath.Join(dir, captureSinkName), testCaptureNonce, address)
	})
	t.Run("sink is a directory", func(t *testing.T) {
		tempDir := t.TempDir()
		dir := filepath.Join(tempDir, captureDirPrefix+"sinkdir")
		makeCaptureDir(t, dir)
		writeFile(t, filepath.Join(dir, captureNonceName), testCaptureNonce)
		makeCaptureDir(t, filepath.Join(dir, captureSinkName))
		expectIgnored(t, tempDir, filepath.Join(dir, captureSinkName), testCaptureNonce, address)
	})
}

func TestServeBrowserCaptureAppendsOneLineToTheLoginCapture(t *testing.T) {
	tempDir, sink, nonce := newValidCapture(t)
	var want strings.Builder
	for _, address := range []string{
		"https://claude.ai/oauth/authorize?auto=1",
		"https://claude.ai/oauth/authorize?auto=1&state=a^b%20c%2520d&name=유저-café😀",
	} {
		for _, arg := range []string{address, `"` + address + `"`} {
			handled, err := serveBrowserCapture(envLookupFor(sink, nonce), tempDir, []string{arg})
			if err != nil || !handled {
				t.Fatalf("handled, err = %v, %v; want the address captured", handled, err)
			}
			want.WriteString(address + "\n")
		}
	}
	assertFileHolds(t, sink, want.String())
}

func TestServeBrowserCaptureReportsWriteFailureWithoutTheAddress(t *testing.T) {
	address := "https://claude.ai/oauth/authorize?auto=1"
	tempDir, sink, nonce := newValidCapture(t)
	if err := os.Chmod(sink, 0o400); err != nil {
		t.Fatal(err)
	}
	handled, err := serveBrowserCapture(envLookupFor(sink, nonce), tempDir, []string{address})
	if !handled || err == nil {
		t.Fatalf("handled, err = %v, %v; want a reported write failure", handled, err)
	}
	if strings.Contains(err.Error(), address) {
		t.Fatal("the failure holds the address")
	}
	assertFileHolds(t, sink, "")
}

func TestServeBrowserCaptureAnswersOnlyWindowsBuilds(t *testing.T) {
	address := "https://claude.ai/oauth/authorize?auto=1"
	dir, err := os.MkdirTemp("", captureDirPrefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	writeFile(t, filepath.Join(dir, captureNonceName), testCaptureNonce)
	sink := filepath.Join(dir, captureSinkName)
	writeFile(t, sink, "")
	t.Setenv(browserSinkEnv, sink)
	t.Setenv(browserNonceEnv, testCaptureNonce)
	handled, _ := ServeBrowserCapture([]string{address})
	windows := runtime.GOOS == "windows"
	if handled != windows {
		t.Fatalf("handled = %v on %s", handled, runtime.GOOS)
	}
	if windows {
		assertFileHolds(t, sink, address+"\n")
	} else {
		assertFileHolds(t, sink, "")
	}
}

func TestBrowserCaptureDeliversOnlySignInAddresses(t *testing.T) {
	var delivered []string
	c, err := newBrowserCapture(LoginMethodBrowser, func(address string) { delivered = append(delivered, address) })
	if err != nil {
		t.Fatal(err)
	}
	captured := []string{
		"https://claude.ai/oauth/authorize?auto=1",
		"https://claude.com/oauth/authorize",
		"http://claude.ai/oauth/authorize",
		"https://claude.ai:8443/oauth/authorize",
		"https://user:pass@claude.ai/oauth/authorize",
		"https://evil.example/oauth/authorize",
		"not a url",
		"https://claude.ai/oauth/authorize?x=a'b",
		"https://claude.ai/oauth/authorize?x=a\"b",
		"https://claude.ai/oauth/authorize?x=a`b",
		"https://claude.ai/oauth/authorize?x=a\x00b",
		"https://claude.ai/oauth/authorize?x=a\x7fb",
		"https://claude.ai/oauth/authorize?x=a\u0085b",
		"https://claude.ai/oauth/authorize?x=a\u2028b",
		"https://claude.ai/oauth/authorize?x=a\u202eb",
		"https://claude.ai/oauth/authorize?x=a\u2066b",
		"https://claude.ai/oauth/authorize?state=" + strings.Repeat("a", 2100),
	}
	writeFile(t, c.sink, strings.Join(captured, "\n")+"\n")
	c.flush()
	if err := c.close(); err != nil {
		t.Fatal(err)
	}
	if want := captured[:2]; !slices.Equal(delivered, want) {
		t.Fatalf("delivered = %q, want %q", delivered, want)
	}
}

func TestSignInURLForbiddenRunes(t *testing.T) {
	forbidden := []rune{'\'', '"', '`', 0x00, 0x09, 0x1f, 0x7f, 0x80, 0x85, 0x9f, '\u2028', '\u2029', '\u202a', '\u202e', '\u2066', '\u2069'}
	for _, r := range forbidden {
		if validSignInURLChars("a" + string(r) + "b") {
			t.Errorf("rune U+%04X accepted in a sign-in URL", r)
		}
	}
	for _, r := range []rune{'a', 'Z', '0', '%', '^', '&', '=', '-', '_', '.', '~', '유', 'é'} {
		if !validSignInURLChars("a" + string(r) + "b") {
			t.Errorf("rune U+%04X refused in a sign-in URL", r)
		}
	}
}

type signInAddressCase struct {
	name    string
	address string
}

func refusedSignInAddresses() []signInAddressCase {
	userinfoURL := url.URL{Scheme: "https", Host: "claude.ai", Path: "/oauth/authorize"}
	userinfoURL.User = url.UserPassword("user", "pass")
	refused := []signInAddressCase{
		{name: "foreign host", address: "https://example.com/oauth/authorize?auto=1"},
		{name: "lookalike host", address: "https://claude.ai.evil.example/oauth/authorize"},
		{name: "http scheme", address: "http://claude.ai/oauth/authorize"},
		{name: "userinfo", address: userinfoURL.String()},
		{name: "port", address: "https://claude.ai:8443/oauth/authorize"},
		{name: "oversized", address: "https://claude.ai/oauth/authorize?state=" + strings.Repeat("a", 2049-len("https://claude.ai/oauth/authorize?state="))},
	}
	for _, r := range []rune{'\'', '"', '`', 0x00, 0x1f, 0x7f, 0x85, '\u2028', '\u2029', '\u202e', '\u2066'} {
		refused = append(refused, signInAddressCase{name: fmt.Sprintf("rune U+%04X", r), address: "https://claude.ai/oauth/authorize?x=a" + string(r) + "b"})
	}
	return refused
}

func assertSignInAddressRefused(t *testing.T, address string) {
	t.Helper()
	if isAllowedSignInURL(address) {
		t.Fatal("sign-in URL check accepted the address")
	}
	if isBrowserAddress(address) {
		t.Fatal("browser helper accepted the address")
	}
	if _, ok := extractManualURL("If the browser didn't open, visit: " + address + "\n"); ok {
		t.Fatal("manual sign-in URL was accepted")
	}
	var delivered []string
	if maybeEmitManualURL("If the browser didn't open, visit: "+address+"\n", false, func(u string) {
		delivered = append(delivered, u)
	}) || len(delivered) != 0 {
		t.Fatalf("manual sign-in URL was delivered: %q", delivered)
	}
}

func assertSignInAddressAccepted(t *testing.T, address string) {
	t.Helper()
	if !isAllowedSignInURL(address) || !isBrowserAddress(address) {
		t.Fatal("sign-in URL check refused a valid address")
	}
	if got, ok := extractManualURL("If the browser didn't open, visit: " + address + "\n"); !ok || got != address {
		t.Fatalf("manual sign-in URL = %q, %v; want the valid address", got, ok)
	}
	var delivered []string
	if !maybeEmitManualURL("If the browser didn't open, visit: "+address+"\n", false, func(u string) {
		delivered = append(delivered, u)
	}) || !slices.Equal(delivered, []string{address}) {
		t.Fatalf("manual sign-in URL delivered %q", delivered)
	}
}

func TestManualAndBrowserSignInURLsRefuseUnallowedAddresses(t *testing.T) {
	valid := "https://claude.ai/oauth/authorize?auto=1&state=a^b%20c&name=유저"
	for _, row := range refusedSignInAddresses() {
		t.Run(row.name, func(t *testing.T) {
			assertSignInAddressRefused(t, row.address)
		})
	}
	t.Run("valid address", func(t *testing.T) {
		assertSignInAddressAccepted(t, valid)
	})
	t.Run("exactly 2048 bytes", func(t *testing.T) {
		base := "https://claude.ai/oauth/authorize?state="
		exact := base + strings.Repeat("a", 2048-len(base))
		if len(exact) != 2048 || !isAllowedSignInURL(exact) || !isBrowserAddress(exact) {
			t.Fatal("sign-in URL check refused a 2048-byte address")
		}
	})
}

func TestServeBrowserCaptureRefusesUnallowedAddresses(t *testing.T) {
	tempDir, sink, nonce := newValidCapture(t)
	refused := []string{
		"https://example.com/oauth/authorize?auto=1",
		"http://claude.ai/oauth/authorize",
		"https://claude.ai/oauth/authorize?x=a'b",
		"https://claude.ai/oauth/authorize?x=a\"b",
		"https://claude.ai/oauth/authorize?x=a`b",
		"https://claude.ai/oauth/authorize?x=a\x00b",
		"https://claude.ai/oauth/authorize?x=a\x7fb",
		"https://claude.ai/oauth/authorize?x=a\u0085b",
		"https://claude.ai/oauth/authorize?x=a\u2028b",
		"https://claude.ai/oauth/authorize?x=a\u202eb",
		"https://claude.ai/oauth/authorize?x=a\u2066b",
		"https://claude.ai/oauth/authorize?state=" + strings.Repeat("a", 2100),
	}
	for _, address := range refused {
		expectIgnored(t, tempDir, sink, nonce, address)
	}
	assertFileHolds(t, sink, "")
	valid := "https://claude.ai/oauth/authorize?auto=1"
	handled, err := serveBrowserCapture(envLookupFor(sink, nonce), tempDir, []string{valid})
	if err != nil || !handled {
		t.Fatalf("handled, err = %v, %v; want the valid address captured", handled, err)
	}
	assertFileHolds(t, sink, valid+"\n")
}

func awaitCaptureEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("poller did not deliver the captured address")
	}
}

func expectCloseBlocked(t *testing.T, closed <-chan error, release chan struct{}) {
	t.Helper()
	select {
	case err := <-closed:
		close(release)
		t.Fatalf("close returned %v while the poller was still delivering", err)
	case <-time.After(500 * time.Millisecond):
	}
}

func awaitCaptureClose(t *testing.T, closed <-chan error) {
	t.Helper()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("close err = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("close did not finish after the poller was released")
	}
}

func TestBrowserCaptureCloseWaitsForThePoller(t *testing.T) {
	dir := filepath.Join(t.TempDir(), captureDirPrefix+"wait")
	makeCaptureDir(t, dir)
	c := &browserCapture{dir: dir, sink: filepath.Join(dir, captureSinkName), stop: make(chan struct{})}
	writeFile(t, c.sink, "https://claude.ai/oauth/authorize?auto=1\n")
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	c.onURL = func(string) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	c.startPoll()
	awaitCaptureEntered(t, entered)
	closed := make(chan error, 1)
	go func() { closed <- c.close() }()
	expectCloseBlocked(t, closed, release)
	close(release)
	awaitCaptureClose(t, closed)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("capture dir still present after close: %v", err)
	}
}

func TestCopyCodeCaptureDeliversNoAddress(t *testing.T) {
	var delivered []string
	locate := func() (string, error) { return `/installed/dal.exe`, nil }
	c, err := prepareBrowserCapture("windows", locate, LoginMethodCopyCode, func(address string) { delivered = append(delivered, address) })
	if err != nil {
		t.Fatal(err)
	}
	address := "https://claude.ai/oauth/authorize?auto=1"
	handled, err := serveBrowserCapture(environmentLookup(c.env), filepath.Dir(c.dir), []string{address})
	if err != nil || !handled {
		t.Fatalf("handled, err = %v, %v; want the helper to take the address", handled, err)
	}
	c.flush()
	if err := c.close(); err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 0 {
		t.Fatalf("a copy-code login delivered %q", delivered)
	}
}

func TestPrepareBrowserCaptureBuildsTheHelperForWindows(t *testing.T) {
	self := `/installed/dal.exe`
	locate := func() (string, error) { return self, nil }
	c, err := prepareBrowserCapture("windows", locate, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.close() })
	nonce := assertProgramHelperEnv(t, c, self)
	assertEmptyProgramCapture(t, c, nonce)
	address := "https://claude.ai/oauth/authorize?auto=1"
	handled, err := serveBrowserCapture(environmentLookup(c.env), filepath.Dir(c.dir), []string{address})
	if err != nil || !handled {
		t.Fatalf("handled, err = %v, %v; want the built capture accepted", handled, err)
	}
	assertFileHolds(t, c.sink, address+"\n")
	other, err := prepareBrowserCapture("windows", locate, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.close() })
	if other.env[browserNonceEnv] == nonce {
		t.Fatal("two captures shared one nonce")
	}
}

func assertProgramHelperEnv(t *testing.T, c *browserCapture, self string) string {
	t.Helper()
	nonce := c.env[browserNonceEnv]
	if len(nonce) != 32 || strings.Trim(nonce, "0123456789abcdef") != "" {
		t.Fatalf("capture nonce = %q, want 32 hex characters", nonce)
	}
	want := map[string]string{"BROWSER": self, browserSinkEnv: c.sink, browserNonceEnv: nonce}
	if !maps.Equal(c.env, want) {
		t.Fatalf("login environment = %v, want %v", c.env, want)
	}
	if c.onURL != nil {
		t.Fatal("nil callback was wrapped")
	}
	return nonce
}

func assertEmptyProgramCapture(t *testing.T, c *browserCapture, nonce string) {
	t.Helper()
	info, err := os.Stat(c.sink)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("sink = %v, %v; want an empty regular file", info, err)
	}
	assertFileHolds(t, filepath.Join(c.dir, captureNonceName), nonce)
	if entries := captureDirNames(t, c.dir); !slices.Equal(entries, []string{captureNonceName, captureSinkName}) {
		t.Fatalf("capture directory holds %q, want only the nonce and the sink", entries)
	}
	assertOwnerOnlyMode(t, c.dir)
}

func TestPrepareBrowserCaptureKeepsTheUnixHelper(t *testing.T) {
	locate := func() (string, error) { return "", errors.New("the running program is not the helper") }
	helper, err := prepareBrowserCapture("linux", locate, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = helper.close() })
	script := filepath.Join(helper.dir, "browser")
	if want := map[string]string{"BROWSER": script}; !maps.Equal(helper.env, want) {
		t.Fatalf("login environment = %v, want %v", helper.env, want)
	}
	assertFileHolds(t, script, fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$1\" >> '%s'\n", helper.sink))
	assertOwnerOnlyMode(t, script)
	assertOwnerOnlyMode(t, helper.dir)
	if entries := captureDirNames(t, helper.dir); !slices.Equal(entries, []string{"browser"}) {
		t.Fatalf("capture directory holds %q, want only the helper", entries)
	}
	noOp, err := prepareBrowserCapture("darwin", locate, LoginMethodCopyCode, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = noOp.close() })
	for _, key := range []string{browserSinkEnv, browserNonceEnv} {
		if _, set := noOp.env[key]; set {
			t.Fatalf("unix capture environment names %s: %v", key, noOp.env)
		}
	}
	assertFileHolds(t, filepath.Join(noOp.dir, "browser"), "#!/bin/sh\nexit 0\n")
	assertOwnerOnlyMode(t, filepath.Join(noOp.dir, "browser"))
}

func TestPrepareBrowserCaptureRemovesItsDirectoryWhenLocateFails(t *testing.T) {
	scratch := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, scratch)
	}
	locate := func() (string, error) { return "", errors.New("executable gone") }
	if _, err := prepareBrowserCapture("windows", locate, LoginMethodBrowser, nil); err == nil {
		t.Fatal("prepareBrowserCapture hid the locate failure")
	}
	if entries := captureDirNames(t, scratch); len(entries) != 0 {
		t.Fatalf("a failed capture left %q behind", entries)
	}
}

func TestBrowserCaptureCloseReportsFailedRemoval(t *testing.T) {
	scratch := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, scratch)
	}
	c, err := prepareBrowserCapture(runtime.GOOS, os.Executable, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	release := forceRemovalFailure(t, c.dir, c.sink)
	defer release()
	if err := c.close(); err == nil {
		t.Fatal("close reported success for a directory it kept")
	}
}

func TestFinishedLoginSurvivesFailedCaptureRemoval(t *testing.T) {
	scratch := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, scratch)
	}
	c, err := prepareBrowserCapture(runtime.GOOS, os.Executable, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	release := forceRemovalFailure(t, c.dir, c.sink)
	defer release()
	if err := closeBrowserCapture(c, nil); err != nil {
		t.Fatalf("a finished login failed on cleanup: %v", err)
	}
	if !strings.Contains(logs.String(), "remove browser capture dir") {
		t.Fatalf("the failed removal was not reported: %q", logs.String())
	}
}

func TestLoginReportsFailedCaptureRemoval(t *testing.T) {
	recordPath := filepath.Join(t.TempDir(), "record.txt")
	fake := claudetest.Install(t, claudetest.ModeLogin, recordPath)
	configDir := filepath.Join(t.TempDir(), "acct")
	scratch := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, scratch)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := startWaitingLogin(ctx, t, LoginOptions{Binary: fake, ConfigDir: configDir, Method: LoginMethodBrowser})
	dirs, err := filepath.Glob(filepath.Join(scratch, captureDirPrefix+"*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("capture dirs = %q, %v; want one", dirs, err)
	}
	release := forceRemovalFailure(t, dirs[0], filepath.Join(dirs[0], captureSinkName))
	defer release()
	cancel()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "remove browser capture dir") {
			t.Fatalf("login err = %v, want the failed capture removal", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled login did not stop")
	}
}

func startWaitingLogin(ctx context.Context, t *testing.T, opts LoginOptions) <-chan error {
	t.Helper()
	started := make(chan struct{})
	var once sync.Once
	opts.OnURL = func(string) {}
	opts.OnManual = func(string) { once.Do(func() { close(started) }) }
	opts.CodeInput = make(chan string)
	result := make(chan error, 1)
	go func() {
		_, err := Login(ctx, opts)
		result <- err
	}()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("login finished before the fake started: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("fake login did not start")
	}
	return result
}

func TestForeignGrantsReadsTheDirectoryAccessList(t *testing.T) {
	home := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;LA)"
	rows := []struct {
		name string
		dir  string
		want []string
	}{
		{name: "inherited", dir: "D:AI(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FA;;;LA)"},
		{name: "explicit", dir: "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;LA)"},
		{name: "users", dir: "D:AI(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FR;;;BU)(A;OICIID;FA;;;LA)", want: []string{"A;OICIID;FR;;;BU"}},
		{name: "everyone", dir: "D:P(A;;FA;;;WD)(A;;FA;;;SY)", want: []string{"A;;FA;;;WD"}},
		{name: "malformed", dir: "D:P(A;FA)", want: []string{"A;FA"}},
		{name: "null DACL", dir: "D:NO_ACCESS_CONTROL", want: []string{"no DACL entries"}},
		{name: "no DACL", dir: "O:SY", want: []string{"no DACL entries"}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			if got := foreignGrants(home, row.dir); !slices.Equal(got, row.want) {
				t.Fatalf("foreign grants = %q, want %q", got, row.want)
			}
		})
	}
}

func foreignGrants(homeSDDL, dirSDDL string) []string {
	home := map[string]bool{}
	for _, entry := range daclEntries(homeSDDL) {
		if trustee, allows, ok := aceTrusteeOf(entry); ok && allows {
			home[trustee] = true
		}
	}
	entries := daclEntries(dirSDDL)
	if len(entries) == 0 {
		return []string{"no DACL entries"}
	}
	var foreign []string
	for _, entry := range entries {
		trustee, allows, ok := aceTrusteeOf(entry)
		if !ok || (allows && !home[trustee]) {
			foreign = append(foreign, entry)
		}
	}
	return foreign
}

func aceTrusteeOf(entry string) (trustee string, allows, ok bool) {
	fields := strings.SplitN(entry, ";", 7)
	if len(fields) < 6 {
		return "", false, false
	}
	return fields[5], fields[0] == "A" || fields[0] == "OA", true
}

func daclEntries(sddl string) []string {
	_, section, found := strings.Cut(sddl, "D:")
	if !found {
		return nil
	}
	_, body, found := strings.Cut(section, "(")
	if !found {
		return nil
	}
	body, _, _ = strings.Cut(body, "S:")
	parts := strings.Split(body, ")(")
	entries := make([]string, 0, len(parts))
	for _, part := range parts {
		part, _, _ = strings.Cut(part, ")")
		entries = append(entries, part)
	}
	return entries
}

func environmentLookup(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

func envLookupFor(sink, nonce string) func(string) string {
	env := map[string]string{}
	if sink != "" {
		env[browserSinkEnv] = sink
	}
	if nonce != "" {
		env[browserNonceEnv] = nonce
	}
	return environmentLookup(env)
}

func expectIgnored(t *testing.T, tempDir, sink, nonce string, args ...string) {
	t.Helper()
	handled, err := serveBrowserCapture(envLookupFor(sink, nonce), tempDir, args)
	if handled || err != nil {
		t.Fatalf("handled, err = %v, %v; want the start left to the program", handled, err)
	}
}

func newValidCapture(t *testing.T) (string, string, string) {
	t.Helper()
	tempDir := t.TempDir()
	sink, nonce := writeCapturePair(t, filepath.Join(tempDir, captureDirPrefix+"valid"), testCaptureNonce)
	return tempDir, sink, nonce
}

func writeCapturePair(t *testing.T, dir, nonce string) (string, string) {
	t.Helper()
	makeCaptureDir(t, dir)
	writeFile(t, filepath.Join(dir, captureNonceName), nonce)
	sink := filepath.Join(dir, captureSinkName)
	writeFile(t, sink, "")
	return sink, nonce
}

func makeCaptureDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFileHolds(t *testing.T, path, want string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil || string(content) != want {
		t.Fatalf("%s holds %q, %v; want %q", filepath.Base(path), content, err, want)
	}
}

func captureDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func modeOf(info os.FileInfo) os.FileMode {
	if info == nil {
		return 0
	}
	return info.Mode().Perm()
}

func assertOwnerOnlyMode(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("%s mode = %v, %v; want 0700", filepath.Base(path), modeOf(info), err)
	}
}
