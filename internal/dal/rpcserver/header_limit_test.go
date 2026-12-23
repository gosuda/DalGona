package rpcserver

import (
	json "encoding/json/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func testHeader(it rpc.Item) (rpc.ItemHeader, error) {
	return (&server{}).itemHeader(it, nil, func(field itemField) (rpc.ContentReference, error) {
		return fieldReference(rpc.ContentSource{Kind: sourceLive, StreamID: "stream"}, "content-"+field.name, field)
	})
}

func TestMetadataStringAbove4096BytesBecomesAReference(t *testing.T) {
	t.Parallel()
	command := rpc.Item{Type: rpc.KindCommand, ID: "c1", Command: "ls", Status: rpc.StatusCompleted}
	command.Cwd = strings.Repeat("d", 4096)
	header, err := testHeader(command)
	if err != nil {
		t.Fatalf("header with a 4096-byte cwd: %v", err)
	}
	if string(header.Metadata["cwd"]) != `"`+command.Cwd+`"` {
		t.Fatalf("a 4096-byte cwd left the metadata: %v", header.Contents)
	}
	command.Cwd = strings.Repeat("d", 4097)
	header, err = testHeader(command)
	if err != nil {
		t.Fatalf("header with a 4097-byte cwd: %v", err)
	}
	if _, ok := header.Metadata["cwd"]; ok {
		t.Fatal("a 4097-byte cwd stayed in the metadata")
	}
	if ref, ok := contentField(header, "cwd"); !ok || ref.Total != "4097" {
		t.Fatalf("cwd reference = %+v, want total 4097", ref)
	}
}

func TestHeaderWithMembersAtTheStringLimitStaysInside64KiB(t *testing.T) {
	t.Parallel()
	near := strings.Repeat("s", 4096)
	header, err := testHeader(rpc.Item{Type: rpc.KindMCP, ID: "m1", Server: near, Tool: near, Arguments: []byte("{}"), Status: rpc.StatusInProgress})
	if err != nil {
		t.Fatalf("header with two 4096-byte members: %v", err)
	}
	if len(header.Metadata["server"]) != 4098 || len(header.Metadata["tool"]) != 4098 {
		t.Fatalf("members at the string limit left the metadata: %v", header.Contents)
	}
	encoded, err := json.Marshal(header)
	if err != nil || len(encoded) > 64<<10 {
		t.Fatalf("header encodes to %d bytes (%v), want at most 65536", len(encoded), err)
	}
}

func userImageHeader(t *testing.T, images ...rpc.ItemImage) rpc.ItemHeader {
	t.Helper()
	header, err := testHeader(rpc.Item{Type: rpc.KindUser, ID: "u1", Text: "look", Images: images})
	if err != nil {
		t.Fatalf("user header with %d images: %v", len(images), err)
	}
	return header
}

func TestUserImageEntriesAbove4096BytesBecomeAJSONReference(t *testing.T) {
	t.Parallel()
	overhead := len(userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: "p"}).Metadata["content"]) - 1
	at := userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4096-overhead)})
	if len(at.Metadata["content"]) != 4096 {
		t.Fatalf("image entries of %d bytes, want 4096 bytes in the metadata", len(at.Metadata["content"]))
	}
	if ref, ok := contentField(at, "content"); ok {
		t.Fatalf("image entries of 4096 bytes became the reference %+v", ref)
	}
	over := userImageHeader(t, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4097-overhead)})
	if _, ok := over.Metadata["content"]; ok {
		t.Fatal("image entries of 4097 bytes stayed in the metadata")
	}
	if ref, ok := contentField(over, "content"); !ok || ref.Total != "4097" || ref.Encoding != "json" {
		t.Fatalf("image entries reference = %+v, want a json reference of 4097 bytes", ref)
	}
	if ref, ok := contentField(over, "text"); !ok || ref.Total != "4" {
		t.Fatalf("text reference = %+v, want the 4-byte text", ref)
	}
}

func TestUserHeaderWithLargeImageEntriesStaysInside64KiB(t *testing.T) {
	t.Parallel()
	images := make([]rpc.ItemImage, 0, 20)
	for range 20 {
		images = append(images, rpc.ItemImage{Type: "localImage", Path: strings.Repeat("p", 4000)})
	}
	header := userImageHeader(t, images...)
	ref, ok := contentField(header, "content")
	if !ok {
		t.Fatalf("user header with 80000 bytes of image paths has no content reference: %v", header.Contents)
	}
	if total, err := strconv.Atoi(ref.Total); err != nil || total < 80000 {
		t.Fatalf("image entries reference total %q, want at least 80000 bytes", ref.Total)
	}
	encoded, err := json.Marshal(header)
	if err != nil || len(encoded) > 64<<10 {
		t.Fatalf("header encodes to %d bytes (%v), want at most 65536", len(encoded), err)
	}
}

func frozenCommandOutput() *frozenItem {
	return &frozenItem{
		id: "c1", turnID: "t1", kind: rpc.KindCommand, field: "aggregatedOutput",
		content: frozenContent{length: 99}, digest: strings.Repeat("f", 64),
	}
}

func frozenCommandPage(id string) pageItem {
	item := pageItem{item: rpc.Item{Type: rpc.KindCommand, ID: id, Command: "ls", Status: rpc.StatusInProgress}}
	item.frozen = frozenCommandOutput()
	return item
}

func mustSnapshotHeader(t *testing.T, item pageItem) rpc.ItemHeader {
	t.Helper()
	header, err := (&server{}).snapshotHeader(&historySnapshot{id: "hist-1"}, 0, 0, item)
	if err != nil {
		t.Fatalf("snapshot header: %v", err)
	}
	return header
}

func mustEncodeHeader(t *testing.T, header rpc.ItemHeader) []byte {
	t.Helper()
	raw, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("encode header: %v", err)
	}
	return raw
}

func checkFrozenReference(t *testing.T, header rpc.ItemHeader) {
	t.Helper()
	want := rpc.ContentReference{
		Source:    rpc.ContentSource{Kind: sourceSnapshot, HistoryID: "hist-1"},
		ContentID: "0.0.aggregatedOutput",
		Field:     "aggregatedOutput",
		Encoding:  encodingUTF8,
		Total:     "99",
		Digest:    strings.Repeat("f", 64),
	}
	count := 0
	var ref rpc.ContentReference
	for _, candidate := range header.Contents {
		if candidate.Field == "aggregatedOutput" {
			count++
			ref = candidate
		}
	}
	if count != 1 {
		t.Fatalf("aggregatedOutput references = %d, want exactly 1", count)
	}
	if ref != want {
		t.Fatalf("frozen reference = %+v, want %+v", ref, want)
	}
}

func checkPlainHeader(t *testing.T, header rpc.ItemHeader) {
	t.Helper()
	if _, ok := contentField(header, "aggregatedOutput"); ok {
		t.Fatal("header without the frozen output gained an aggregatedOutput reference")
	}
	if ref, ok := contentField(header, "command"); !ok || ref.Total != "2" {
		t.Fatalf("ordinary command reference = %+v (present %v), want total 2", ref, ok)
	}
}

func TestSnapshotHeaderOmittedFrozenOutputOverLimitFails(t *testing.T) {
	t.Parallel()
	probe := mustEncodeHeader(t, mustSnapshotHeader(t, frozenCommandPage("c1")))
	exactID := strings.Repeat("x", len("c1")+(64<<10-len(probe)))
	overID := exactID + "x"

	plainPage := frozenCommandPage(exactID)
	plainPage.frozen = nil
	plain := mustSnapshotHeader(t, plainPage)
	checkPlainHeader(t, plain)

	header := mustSnapshotHeader(t, frozenCommandPage(exactID))
	if raw := mustEncodeHeader(t, header); len(raw) != 64<<10 {
		t.Fatalf("frozen header encodes to %d bytes, want exactly 65536", len(raw))
	}
	checkFrozenReference(t, header)
	if header.ItemRevision == plain.ItemRevision {
		t.Fatal("frozen output reference did not participate in the item revision")
	}
	if header.ItemRevision != itemRevision(header) {
		t.Fatalf("frozen header revision = %q, want %q", header.ItemRevision, itemRevision(header))
	}

	plainOverPage := frozenCommandPage(overID)
	plainOverPage.frozen = nil
	checkPlainHeader(t, mustSnapshotHeader(t, plainOverPage))

	_, err := (&server{}).snapshotHeader(&historySnapshot{id: "hist-1"}, 0, 0, frozenCommandPage(overID))
	if err == nil {
		t.Fatal("frozen header one byte over 65536: want limit_exceeded, got a header")
	}
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorLimitExceeded {
		t.Fatalf("frozen header one byte over 65536: err = %v, want limit_exceeded", err)
	}
}

func TestSnapshotHeaderPresentFrozenOutputReplacedOnce(t *testing.T) {
	t.Parallel()
	snap := &historySnapshot{id: "hist-1"}
	item := pageItem{item: rpc.Item{Type: rpc.KindCommand, ID: "c1", Command: "ls", Status: rpc.StatusCompleted, Output: "stale output"}}
	item.frozen = frozenCommandOutput()
	header, err := (&server{}).snapshotHeader(snap, 0, 0, item)
	if err != nil {
		t.Fatalf("header with the present frozen output: %v", err)
	}
	checkFrozenReference(t, header)

	plain, err := (&server{}).snapshotHeader(snap, 0, 0, pageItem{item: item.item})
	if err != nil {
		t.Fatalf("same header without the frozen output: %v", err)
	}
	if ref, ok := contentField(plain, "aggregatedOutput"); !ok || ref.Total != "12" || ref.Digest != sha256Hex("stale output") {
		t.Fatalf("ordinary output reference = %+v (present %v), want the 12-byte stale output digest", ref, ok)
	}
	if header.ItemRevision == plain.ItemRevision {
		t.Fatal("substituted frozen reference did not participate in the item revision")
	}
	if header.ItemRevision != itemRevision(header) {
		t.Fatalf("substituted frozen header revision = %q, want %q", header.ItemRevision, itemRevision(header))
	}
}
