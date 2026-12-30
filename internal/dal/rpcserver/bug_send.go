package rpcserver

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	bugSendSuffix    = ".sent"
	bugSendAttempts  = 2
	bugUpdateClient  = "nothing sent: the client sent no previewed bundlePath and digest, update the client"
	bugBundleMissing = "preview bundle missing or replaced, nothing sent: build a new preview"
)

var ErrBugNotSent = errors.New("nothing sent")

var bugSends singleflight.Group

type BugSubmitRequest struct {
	Title      string
	Body       string
	BundlePath string
	ThreadID   string
}

type BugLookupRequest struct {
	Marker string
	Since  time.Time
}

type bugSendRecord struct {
	Path     string    `json:"path"`
	Marker   string    `json:"marker"`
	Redacted int       `json:"redacted"`
	Started  time.Time `json:"started"`
	Attempts int       `json:"attempts"`
	IssueURL string    `json:"issueUrl,omitzero"`
}

type bugBundleDraft struct {
	path          string
	title         string
	body          string
	marker        string
	redactedCount int
}

func (s *server) submitBugBundle(ctx context.Context, p rpc.BugBundleParams) (jsontext.Value, error) {
	if s.opts.BugSubmit == nil {
		return nil, invalidRequest("bug submission requires dalgona daemon with failure reporting configured")
	}
	p.Digest = strings.ToLower(strings.TrimSpace(p.Digest))
	p.BundlePath = strings.TrimSpace(p.BundlePath)
	if raw, err := hex.DecodeString(p.Digest); err != nil || len(raw) != 32 || p.BundlePath == "" {
		return nil, invalidParams(bugUpdateClient)
	}
	home := s.host.Config().Home
	record := bugSendPath(home, p.Digest)
	outcome, err, _ := bugSends.Do(record, func() (any, error) {
		return s.sendBugBundle(ctx, home, p)
	})
	if err != nil {
		return nil, err
	}
	sent := outcome.(bugSendRecord)
	return rpc.Marshal(rpc.BugBundleResult{
		BundlePath:    sent.Path,
		IssueURL:      sent.IssueURL,
		RedactedCount: sent.Redacted,
		Digest:        p.Digest,
	})
}

func (s *server) sendBugBundle(ctx context.Context, home string, p rpc.BugBundleParams) (bugSendRecord, error) {
	record := bugSendPath(home, p.Digest)
	sent, err := readBugSendRecord(record)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s.startBugSend(ctx, home, p, 1)
	case err != nil:
		s.log.Warn("rpc: read bug send record", "error", err)
		return bugSendRecord{}, bugOutcomeUnknown("")
	case sent.IssueURL != "":
		return sent, nil
	}
	found, err := s.findBugIssue(ctx, sent)
	switch {
	case err != nil:
		s.log.Warn("rpc: look up a bug report", "error", err)
		return bugSendRecord{}, bugOutcomeUnknown(sent.Marker)
	case found != "":
		sent.IssueURL = found
		s.keepBugSend(record, sent)
		return sent, nil
	case sent.Attempts >= bugSendAttempts:
		return bugSendRecord{}, bugOutcomeUnknown(sent.Marker)
	}
	return s.startBugSend(ctx, home, p, sent.Attempts+1)
}

func (s *server) findBugIssue(ctx context.Context, sent bugSendRecord) (string, error) {
	if s.opts.BugLookup == nil {
		return "", errors.New("this daemon cannot look up sent reports")
	}
	return s.opts.BugLookup(ctx, BugLookupRequest{Marker: sent.Marker, Since: sent.Started})
}

func (s *server) startBugSend(ctx context.Context, home string, p rpc.BugBundleParams, attempt int) (bugSendRecord, error) {
	record := bugSendPath(home, p.Digest)
	draft, err := s.readApprovedBugBundle(home, p.BundlePath, p.Digest)
	if err != nil {
		return bugSendRecord{}, err
	}
	sent := bugSendRecord{
		Path: draft.path, Marker: draft.marker, Redacted: draft.redactedCount,
		Started: time.Now().UTC(), Attempts: attempt,
	}
	if writeErr := writeBugSendRecord(record, sent); writeErr != nil {
		return bugSendRecord{}, invalidRequest("nothing sent: the send could not be recorded: " + writeErr.Error())
	}
	sending, cancel := context.WithTimeout(context.WithoutCancel(ctx), PageDeadline)
	defer cancel()
	sent.IssueURL, err = s.opts.BugSubmit(sending, BugSubmitRequest{
		Title:      draft.title,
		Body:       draft.body,
		BundlePath: draft.path,
		ThreadID:   p.ThreadID,
	})
	switch {
	case errors.Is(err, ErrBugNotSent):
		if removeErr := os.Remove(record); removeErr != nil {
			s.log.Warn("rpc: forget a refused bug send", "error", removeErr)
		}
		return bugSendRecord{}, invalidRequest(err.Error())
	case err != nil:
		s.log.Warn("rpc: send a bug report", "error", err)
		return bugSendRecord{}, bugOutcomeUnknown(sent.Marker)
	}
	s.keepBugSend(record, sent)
	return sent, nil
}

func (s *server) keepBugSend(record string, sent bugSendRecord) {
	if err := writeBugSendRecord(record, sent); err != nil {
		s.log.Warn("rpc: record a sent bug report", "error", err)
	}
}

func bugSendPath(home, digest string) string {
	return filepath.Join(home, bugBundleDirName, digest+bugSendSuffix)
}

func bugOutcomeUnknown(marker string) error {
	unknown := rpc.NativeKind(rpc.ErrorUnknownOutcome)
	unknown.Message = "the report may or may not have been sent: search the dalgona issues for " +
		cmp.Or(marker, "the Report ID shown in the preview") + ", or check again"
	return unknown
}

func readBugSendRecord(path string) (bugSendRecord, error) {
	var sent bugSendRecord
	data, err := os.ReadFile(path)
	if err != nil {
		return sent, err
	}
	if err := json.Unmarshal(data, &sent); err != nil {
		return sent, fmt.Errorf("decode bug send record: %w", err)
	}
	if sent.Attempts < 1 {
		return sent, errors.New("bug send record is incomplete")
	}
	return sent, nil
}

func writeBugSendRecord(path string, sent bugSendRecord) error {
	data, err := json.Marshal(sent)
	if err != nil {
		return fmt.Errorf("encode bug send record: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".send-*")
	if err != nil {
		return fmt.Errorf("create bug send record: %w", err)
	}
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return errors.Join(fmt.Errorf("write bug send record: %w", err), os.Remove(tmp.Name()))
	}
	if err := publishReceipt(tmp.Name(), path); err != nil {
		return errors.Join(fmt.Errorf("publish bug send record: %w", err), removeReceipt(tmp.Name()))
	}
	return nil
}

func (s *server) readApprovedBugBundle(home, rawPath, wantDigest string) (bugBundleDraft, error) {
	targetReal, err := verifyBugBundlePath(home, rawPath)
	if err != nil {
		return bugBundleDraft{}, err
	}
	data, err := os.ReadFile(targetReal)
	if err != nil {
		return bugBundleDraft{}, invalidParams(bugBundleMissing)
	}
	body := string(data)
	if !digestsEqual(bugBundleDigest(body), wantDigest) {
		return bugBundleDraft{}, invalidParams("preview bundle changed, nothing sent: build a new preview")
	}
	redacted, _, err := redactBugBundle(body, s.host.Auth(), s.host.Config())
	if err != nil {
		return bugBundleDraft{}, internalError(err)
	}
	if redacted != body {
		return bugBundleDraft{}, invalidParams("bug bundle contains unredacted content")
	}
	heading, _, _ := strings.Cut(body, "\n")
	_, marked, _ := strings.Cut(body, bugMarkerLabel)
	marker, _, _ := strings.Cut(marked, "\n")
	_, counted, _ := strings.Cut(body, bugBundleRedactedLabel)
	line, _, _ := strings.Cut(counted, "\n")
	redactedCount, _ := strconv.Atoi(line)
	return bugBundleDraft{
		path:          targetReal,
		title:         strings.TrimPrefix(heading, bugBundleTitleMark),
		body:          body,
		marker:        marker,
		redactedCount: redactedCount,
	}, nil
}

func verifyBugBundlePath(home, rawPath string) (string, error) {
	dirReal, err := evalAbsPath(filepath.Join(home, bugBundleDirName))
	if err != nil {
		return "", invalidParams(bugBundleMissing)
	}
	parent, err := evalAbsPath(filepath.Dir(rawPath))
	if err != nil || parent != dirReal {
		return "", invalidParams("bundlePath must be inside bug-bundles, nothing sent: build a new preview")
	}
	name := filepath.Base(rawPath)
	if !strings.HasPrefix(name, bugBundlePrefix) || filepath.Ext(name) != bugBundleExt {
		return "", invalidParams("bundlePath is not a preview bundle, nothing sent: build a new preview")
	}
	info, err := os.Lstat(rawPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", invalidParams(bugBundleMissing)
	}
	targetReal, err := evalAbsPath(rawPath)
	if err != nil {
		return "", invalidParams(bugBundleMissing)
	}
	return targetReal, nil
}
