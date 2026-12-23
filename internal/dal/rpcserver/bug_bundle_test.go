package rpcserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	bugIssue   = "https://github.com/gosuda/dalgona/issues/7"
	bugRefused = "bug bundle: submission needs failure reporting consent"
)

var errBugLookupDown = errors.New("github: search issues: status 503")

type bugSpy struct {
	mu      sync.Mutex
	sent    []BugSubmitRequest
	fail    func(context.Context, BugSubmitRequest) error
	lookups []BugLookupRequest
	found   func(BugLookupRequest) (string, error)
}

func (s *bugSpy) submit(ctx context.Context, req BugSubmitRequest) (string, error) {
	s.mu.Lock()
	s.sent = append(s.sent, req)
	fail := s.fail
	s.mu.Unlock()
	if fail != nil {
		if err := fail(ctx, req); err != nil {
			return "", err
		}
	}
	return bugIssue, nil
}

func (s *bugSpy) lookup(_ context.Context, req BugLookupRequest) (string, error) {
	s.mu.Lock()
	s.lookups = append(s.lookups, req)
	found := s.found
	s.mu.Unlock()
	if found == nil {
		return "", errBugLookupDown
	}
	return found(req)
}

func (s *bugSpy) requests() []BugSubmitRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

func bugPreviewRig(t *testing.T) (*rig, *wireClient, *bugSpy) {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	spy := &bugSpy{}
	return r, r.connectWith(ServeOptions{BugSubmit: spy.submit, BugLookup: spy.lookup}), spy
}

func previewBug(c *wireClient, note string) rpc.BugBundleResult {
	c.t.Helper()
	var preview rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, map[string]any{"note": note}, &preview)
	return preview
}

func approvedBug(preview rpc.BugBundleResult) map[string]any {
	return map[string]any{"submit": true, "bundlePath": preview.BundlePath, "digest": preview.Digest}
}

func TestBugSubmitSendsNothingWithoutAnApprovedPreview(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	linked := preview.BundlePath + ".link"
	if err := os.Symlink(preview.BundlePath, linked); err != nil {
		t.Fatal(err)
	}
	for name, refusal := range map[string]struct {
		params map[string]any
		advice string
	}{
		"unbound":   {map[string]any{"submit": true, "note": "dock drift"}, "update the client"},
		"no digest": {map[string]any{"submit": true, "bundlePath": preview.BundlePath}, "update the client"},
		"no path":   {map[string]any{"submit": true, "digest": preview.Digest}, "update the client"},
		"missing":   {map[string]any{"submit": true, "bundlePath": preview.BundlePath + ".gone", "digest": preview.Digest}, "build a new preview"},
		"symlink":   {map[string]any{"submit": true, "bundlePath": linked, "digest": preview.Digest}, "build a new preview"},
	} {
		reply := c.call(rpc.MethodBugBundle, refusal.params)
		if reply.Error == nil || reply.Error.Code != rpc.CodeInvalidParams || !strings.Contains(reply.Error.Message, refusal.advice) {
			t.Errorf("%s submit = %+v, want -32602 that says %q", name, reply.Error, refusal.advice)
		}
	}
	if sent := spy.requests(); len(sent) != 0 {
		t.Fatalf("a refused submit was sent: %+v", sent)
	}
}

func TestBugSubmitRefusesFilesThatAreNotPreviewBundles(t *testing.T) {
	r, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	if err := os.WriteFile(filepath.Join(r.home, "outside.md"), []byte("never previewed"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.ok(rpc.MethodBugBundle, approvedBug(preview), nil)
	sent := filepath.Join(r.home, bugBundleDirName, preview.Digest+bugSendSuffix)
	if err := os.WriteFile(filepath.Join(r.home, "never-sent.md"), []byte("never previewed"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"record": sent, "outside": filepath.Join(r.home, "never-sent.md")} {
		reply := c.call(rpc.MethodBugBundle, map[string]any{
			"submit": true, "bundlePath": path, "digest": bugBundleDigest(readFileText(t, path)),
		})
		if reply.Error == nil || reply.Error.Code != rpc.CodeInvalidParams {
			t.Errorf("%s file = %+v, want a refusal", name, reply.Error)
		}
	}
	requireNonBundleRefusals(t, c, r.home, preview)
	if len(spy.requests()) != 1 {
		t.Fatalf("a non-bundle file was sent: %+v", spy.requests())
	}
}

func requireNonBundleRefusals(t *testing.T, c *wireClient, home string, preview rpc.BugBundleResult) {
	t.Helper()
	missing := c.call(rpc.MethodBugBundle, map[string]any{
		"submit": true, "bundlePath": filepath.Join(home, "absent.md"), "digest": strings.Repeat("0", 64),
	})
	outside := c.call(rpc.MethodBugBundle, map[string]any{
		"submit": true, "bundlePath": filepath.Join(home, "outside.md"), "digest": strings.Repeat("0", 64),
	})
	if missing.Error == nil || missing.Error.Message != outside.Error.Message {
		t.Fatalf("an absent file answers %q while an existing file answers %q", missing.Error, outside.Error)
	}
	renamed := filepath.Join(home, bugBundleDirName, "renamed.txt")
	if err := os.WriteFile(renamed, []byte(readFileText(t, preview.BundlePath)+"\nextra\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply := c.call(rpc.MethodBugBundle, map[string]any{
		"submit": true, "bundlePath": renamed, "digest": bugBundleDigest(readFileText(t, renamed)),
	})
	if reply.Error == nil || reply.Error.Code != rpc.CodeInvalidParams {
		t.Errorf("renamed file = %+v, want a refusal", reply.Error)
	}
}

func TestBugSubmitSendsExactlyThePreviewedTitleAndBody(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift\nsecond line")
	requirePreviewedReport(t, preview)
	params := approvedBug(preview)
	params["note"] = "unreviewed words"
	var submitted rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, params, &submitted)
	sent := spy.requests()
	if len(sent) != 1 || sent[0].Title != preview.Title || sent[0].Body != preview.Body {
		t.Fatalf("sent = %+v, want the previewed title and body once", sent)
	}
	if submitted.RedactedCount != preview.RedactedCount || submitted.IssueURL != bugIssue {
		t.Fatalf("submit reply = %+v, want redactedCount %d", submitted, preview.RedactedCount)
	}
}

func requirePreviewedReport(t *testing.T, preview rpc.BugBundleResult) {
	t.Helper()
	if file := readFileText(t, preview.BundlePath); preview.Body != file || preview.Digest != bugBundleDigest(file) {
		t.Fatalf("preview body or digest differs from the bundle file:\n%s", file)
	}
	if !strings.Contains(preview.Title, "bug report: dock drift") || !strings.HasPrefix(preview.Body, "# "+preview.Title+"\n") {
		t.Fatalf("title %q is not the one the body shows:\n%s", preview.Title, preview.Body)
	}
	_, marked, _ := strings.Cut(preview.Body, bugMarkerLabel)
	marker, _, _ := strings.Cut(marked, "\n")
	if !strings.HasPrefix(marker, bugMarkerPrefix) || len(marker) != len(bugMarkerPrefix)+32 {
		t.Fatalf("report marker = %q, want a random id in the previewed body", marker)
	}
}

func TestBugPreviewRefusesAnOversizedNoteWithoutCuttingIt(t *testing.T) {
	r, c, _ := bugPreviewRig(t)
	base := len(previewBug(c, "x\ny").Body)
	longest := "x\n" + strings.Repeat("y", rpc.BugBundleMaxBytes-base+1)
	if preview := previewBug(c, longest); len(preview.Body) != rpc.BugBundleMaxBytes || !strings.Contains(preview.Body, longest) {
		t.Fatalf("a note that fits gave %d bytes, want all %d", len(preview.Body), rpc.BugBundleMaxBytes)
	}
	before, err := filepath.Glob(filepath.Join(r.home, bugBundleDirName, "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	reply := c.call(rpc.MethodBugBundle, map[string]any{"note": longest + strings.Repeat("x", 321)})
	want := fmt.Sprintf("the note is %d bytes over", 321)
	if reply.Error == nil || reply.Error.Code != rpc.CodeInvalidParams || !strings.Contains(reply.Error.Message, want) {
		t.Fatalf("oversized note = %+v, want -32602 with %q", reply.Error, want)
	}
	after, err := filepath.Glob(filepath.Join(r.home, bugBundleDirName, "*.md"))
	if err != nil || len(after) != len(before) {
		t.Fatalf("a refused preview wrote a bundle: %v %v", after, err)
	}
}

func TestBugTitleOfAKoreanNoteIsCutOnACharacter(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	for _, note := range []string{strings.Repeat("가", 200), "a" + strings.Repeat("가", 200)} {
		preview := previewBug(c, note)
		if !utf8.ValidString(preview.Title) || len(preview.Title) > rpc.BugBundleMaxTitleBytes || !strings.Contains(preview.Body, note) {
			t.Fatalf("title = %d bytes, valid=%v", len(preview.Title), utf8.ValidString(preview.Title))
		}
		c.ok(rpc.MethodBugBundle, approvedBug(preview), nil)
		if sent := spy.requests(); sent[len(sent)-1].Title != preview.Title {
			t.Fatalf("sent title %q, want %q", sent[len(sent)-1].Title, preview.Title)
		}
	}
}

func TestBugPreviewMasksAssignedSecretsAndShowsTheTextItSends(t *testing.T) {
	_, c, _ := bugPreviewRig(t)
	note := "login failed\npassword=made-up-password-1 \"AWS_SECRET_ACCESS_KEY\" = 'made-up-aws-value-2' client_secret: made-up-secret-3 max_tokens=4096 TOKEN := made-up-token-4\nbidi \u202ehidden\u202c ends\nesc \x1b]0;made-up-title\x07 after"
	preview := previewBug(c, note)
	for _, secret := range []string{"made-up-password-1", "made-up-aws-value-2", "made-up-secret-3", "made-up-token-4"} {
		if strings.Contains(preview.Body, secret) || strings.Contains(preview.Title, secret) {
			t.Fatalf("assigned secret %q is in the preview:\n%s", secret, preview.Body)
		}
	}
	for _, kept := range []string{"max_tokens=4096", "bidi hidden ends", "esc ]0;made-up-title after", "[REDACTED:secret_assignment]"} {
		if !strings.Contains(preview.Body, kept) {
			t.Fatalf("preview lacks %q:\n%s", kept, preview.Body)
		}
	}
	requireNoHiddenRunes(t, preview.Title+preview.Body)
}

func requireNoHiddenRunes(t *testing.T, text string) {
	t.Helper()
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r) {
			t.Fatalf("rune %U hides text in the preview:\n%s", r, text)
		}
	}
}

func TestBugSendIsRecordedBeforeItReachesGitHub(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	record := filepath.Join(filepath.Dir(preview.BundlePath), preview.Digest+bugSendSuffix)
	spy.fail = func(_ context.Context, req BugSubmitRequest) error {
		_, err := os.ReadFile(record)
		if err != nil {
			return fmt.Errorf("no start record when the send began: %w", err)
		}
		return fmt.Errorf("send refused: %w", ErrBugNotSent)
	}
	if reply := c.call(rpc.MethodBugBundle, approvedBug(preview)); reply.Error == nil || reply.Error.Code != rpc.CodeInvalidRequest {
		t.Fatalf("a refused send = %+v, want a refusal", reply.Error)
	}
	if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused send left its record: %v", err)
	}
	spy.fail = nil
	c.ok(rpc.MethodBugBundle, approvedBug(preview), nil)
	if len(spy.requests()) != 2 {
		t.Fatalf("a refused report was not sent on retry: %d attempts", len(spy.requests()))
	}
}

func TestBugBundleIsSentOnce(t *testing.T) {
	r, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	var reply rpc.BugBundleResult
	for _, client := range []*wireClient{c, c, r.connectWith(ServeOptions{BugSubmit: spy.submit, BugLookup: spy.lookup})} {
		client.ok(rpc.MethodBugBundle, approvedBug(preview), &reply)
		if reply.IssueURL != bugIssue {
			t.Fatalf("repeat = %+v, want the first issue link", reply)
		}
	}
	if sent := spy.requests(); len(sent) != 1 {
		t.Fatalf("one bundle was sent %d times", len(sent))
	}
}

func TestBugSendWithAnUnknownOutcomeStopsUntilTheIssueIsFound(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	spy.fail = func(context.Context, BugSubmitRequest) error { return os.ErrDeadlineExceeded }
	if reply := c.call(rpc.MethodBugBundle, approvedBug(preview)); reply.Error == nil {
		t.Fatal("a failed send was reported as sent")
	}
	_, marked, _ := strings.Cut(preview.Body, bugMarkerLabel)
	marker, _, _ := strings.Cut(marked, "\n")
	requireUnknownRepeats(t, c, preview, marker)
	if len(spy.requests()) != 1 || len(spy.lookups) != 2 {
		t.Fatalf("an unknown outcome was sent %d times and looked up %d times", len(spy.requests()), len(spy.lookups))
	}
	spy.found = func(BugLookupRequest) (string, error) { return bugIssue, nil }
	var found rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, approvedBug(preview), &found)
	if found.IssueURL != bugIssue || len(spy.requests()) != 1 {
		t.Fatalf("found = %+v after %d sends, want the link without another send", found, len(spy.requests()))
	}
	record := readFileText(t, filepath.Join(filepath.Dir(preview.BundlePath), preview.Digest+bugSendSuffix))
	if !strings.Contains(record, bugIssue) {
		t.Fatalf("record = %s, want the found link", record)
	}
}

func requireUnknownRepeats(t *testing.T, c *wireClient, preview rpc.BugBundleResult, marker string) {
	t.Helper()
	for range 2 {
		reply := c.call(rpc.MethodBugBundle, approvedBug(preview))
		if reply.Error == nil || reply.Error.Data == nil || !strings.Contains(reply.Error.Message, marker) {
			t.Fatalf("repeat = %+v, want unknown outcome with the marker %q", reply.Error, marker)
		}
	}
}

func TestBugSendResendsOnceWhenTheIssueIsProvenAbsent(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	attempts := 0
	spy.fail = func(context.Context, BugSubmitRequest) error {
		attempts++
		if attempts == 1 {
			return os.ErrDeadlineExceeded
		}
		return nil
	}
	if reply := c.call(rpc.MethodBugBundle, approvedBug(preview)); reply.Error == nil {
		t.Fatal("a failed send was reported as sent")
	}
	spy.found = func(req BugLookupRequest) (string, error) {
		if req.Marker == "" || req.Since.IsZero() {
			t.Fatalf("lookup = %+v, want the marker and the start time", req)
		}
		return "", nil
	}
	var resent rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, approvedBug(preview), &resent)
	if resent.IssueURL != bugIssue || len(spy.requests()) != 2 {
		t.Fatalf("reply = %+v after %d sends, want one resend", resent, len(spy.requests()))
	}
}

func TestBugSendIsMadeAtMostTwice(t *testing.T) {
	_, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	spy.fail = func(context.Context, BugSubmitRequest) error { return os.ErrDeadlineExceeded }
	spy.found = func(BugLookupRequest) (string, error) { return "", nil }
	for range 3 {
		reply := c.call(rpc.MethodBugBundle, approvedBug(preview))
		if reply.Error == nil || reply.Error.Data == nil {
			t.Fatalf("reply = %+v, want an unknown outcome", reply.Error)
		}
	}
	if sent := spy.requests(); len(sent) != 2 {
		t.Fatalf("an unproven report was sent %d times, want 2", len(sent))
	}
}

func TestBugSendOutlivesACancelledRequest(t *testing.T) {
	r, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	started := make(chan struct{})
	lost := r.connectNative(ServeOptions{BugSubmit: func(ctx context.Context, req BugSubmitRequest) (string, error) {
		issueURL, err := spy.submit(ctx, req)
		close(started)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
			return issueURL, err
		}
	}})
	raw, err := json.Marshal(approvedBug(preview))
	if err != nil {
		t.Fatal(err)
	}
	lost.send(message{ID: jsontext.Value("99"), Method: rpc.MethodBugBundle, Params: raw})
	<-started
	lost.send(message{Method: rpc.MethodCancelRequest, Params: jsontext.Value(`{"id":99}`)})
	var retry rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, approvedBug(preview), &retry)
	if sent := spy.requests(); len(sent) != 1 || retry.IssueURL != bugIssue {
		t.Fatalf("retry after a lost reply: sent %d times, reply %+v", len(sent), retry)
	}
}

func TestBugSendRecordThatCannotBeReadIsUnknown(t *testing.T) {
	r, c, spy := bugPreviewRig(t)
	preview := previewBug(c, "dock drift")
	c.ok(rpc.MethodBugBundle, approvedBug(preview), nil)
	record := filepath.Join(r.home, bugBundleDirName, preview.Digest+bugSendSuffix)
	for name, content := range map[string]string{"empty": "", "partial": `{"path":"/x","marker":"dalg`, "truncated": `{"path":"/x","attempts":0}`} {
		if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		reply := c.call(rpc.MethodBugBundle, approvedBug(preview))
		if reply.Error == nil || reply.Error.Data == nil {
			t.Errorf("%s record answered %+v, want unknown outcome", name, reply.Error)
		}
	}
	if len(spy.requests()) != 1 {
		t.Fatalf("a damaged record caused another send: %d attempts", len(spy.requests()))
	}
}

func TestBugBundleSubmitRefusesTamperedUnredactedBundle(t *testing.T) {
	parallelRig(t)
	r := newRig(t, config.ApprovalYolo)
	var submitCalls atomic.Int32
	var submittedBody string
	c := r.connectNative(ServeOptions{
		BugSubmit: func(_ context.Context, req BugSubmitRequest) (string, error) {
			submitCalls.Add(1)
			submittedBody = req.Body
			return "https://github.com/gosuda/dalgona/issues/7", nil
		},
	})
	var preview rpc.BugBundleResult
	c.ok(rpc.MethodBugBundle, map[string]any{"note": "tamper-note", "submit": false}, &preview)

	fakeGitHub := "ghp_" + "0123456789abcdef0123456789abcdef0123"
	tampered := "planted " + fakeGitHub + "\n"
	if err := os.WriteFile(preview.BundlePath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(tampered))

	resp := c.call(rpc.MethodBugBundle, map[string]any{
		"submit":     true,
		"note":       "tamper-note",
		"bundlePath": preview.BundlePath,
		"digest":     hex.EncodeToString(sum[:]),
	})
	if strings.Contains(submittedBody, fakeGitHub) {
		t.Fatalf("submitted issue body leaked stored secret: %q", submittedBody)
	}
	if resp.Error == nil || resp.Error.Code != rpc.CodeInvalidParams || submitCalls.Load() != 0 {
		t.Fatalf("tampered bundle submit = %+v calls=%d, want -32602 and no BugSubmit", resp, submitCalls.Load())
	}
}
