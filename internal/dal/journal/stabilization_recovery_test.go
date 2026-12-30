package journal

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type syntheticChain struct {
	lines  [][]byte
	hashes []string
	evs    [][]byte
}

func makeSyntheticChain(n int) syntheticChain {
	var out syntheticChain
	prev := genesisPrev
	for i := 1; i <= n; i++ {
		ev := []byte(fmt.Sprintf(`{"type":"note","n":%d}`, i))
		hash := hexOfSum(hashRecord(prev, uint64(i), ev))
		line := encodeLine(nil, uint64(i), prev, hash, ev)
		out.lines = append(out.lines, line)
		out.hashes = append(out.hashes, hash)
		out.evs = append(out.evs, ev)
		prev = hash
	}
	return out
}

func (c syntheticChain) mirrorUpTo(head uint64) (*sessIndex, rowFetcher) {
	si := &sessIndex{head: head, hashes: make(map[uint64]string)}
	for i := uint64(1); i <= head; i++ {
		si.hashes[i] = c.hashes[i-1]
	}
	fetch := func(seq uint64) (fetchResult, error) {
		if seq < 1 || seq > head {
			return fetchResult{}, nil
		}
		return fetchResult{ok: true, hash: c.hashes[seq-1], ev: c.evs[seq-1]}, nil
	}
	return si, fetch
}

func TestRepairMissingLinePreservesUnmirroredContinuation(t *testing.T) {
	t.Parallel()
	chain := makeSyntheticChain(4)
	si, fetch := chain.mirrorUpTo(3)
	var disk bytes.Buffer
	disk.Write(chain.lines[0])
	disk.Write(chain.lines[2])
	disk.Write(chain.lines[3])

	scan, badSeq, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan: %v", err)
	}
	if err := completeJournalScan(&scan, badSeq, si, fetch); err != nil {
		t.Fatalf("completeJournalScan: %v", err)
	}
	if scan.damagedSeq != 0 || len(scan.emits) != 4 {
		t.Fatalf("repaired emits=%d damagedSeq=%d, want 4 and 0", len(scan.emits), scan.damagedSeq)
	}
	if !bytes.HasSuffix(scan.rebuilt, chain.lines[3]) {
		t.Fatalf("rebuilt suffix did not preserve original event 4 bytes")
	}
}

func TestRepairConsecutiveMirrorCoveredCorruptionsPreservesContinuation(t *testing.T) {
	t.Parallel()
	chain := makeSyntheticChain(4)
	si, fetch := chain.mirrorUpTo(3)
	corrupt := func(line []byte) []byte {
		out := bytes.Clone(line)
		return bytes.Replace(out, []byte(`"type"`), []byte(`"xype"`), 1)
	}
	var disk bytes.Buffer
	disk.Write(chain.lines[0])
	disk.Write(corrupt(chain.lines[1]))
	disk.Write(corrupt(chain.lines[2]))
	disk.Write(chain.lines[3])

	scan, badSeq, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan: %v", err)
	}
	if err := completeJournalScan(&scan, badSeq, si, fetch); err != nil {
		t.Fatalf("completeJournalScan: %v", err)
	}
	if scan.damagedSeq != 0 || len(scan.emits) != 4 {
		t.Fatalf("repaired emits=%d damagedSeq=%d, want 4 and 0", len(scan.emits), scan.damagedSeq)
	}
	if !bytes.HasSuffix(scan.rebuilt, chain.lines[3]) {
		t.Fatalf("rebuilt suffix did not preserve original event 4 bytes")
	}
}

func TestRepairDuplicateLineMarksAmbiguousContinuationDamaged(t *testing.T) {
	t.Parallel()
	chain := makeSyntheticChain(4)
	si, fetch := chain.mirrorUpTo(3)
	altEv := []byte(`{"type":"note","n":404}`)
	altHash := hexOfSum(hashRecord(chain.hashes[2], 4, altEv))
	altLine := encodeLine(nil, 4, chain.hashes[2], altHash, altEv)
	var disk bytes.Buffer
	disk.Write(chain.lines[0])
	disk.Write(chain.lines[2])
	disk.Write(chain.lines[2])
	disk.Write(chain.lines[3])
	disk.Write(altLine)

	scan, badSeq, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan: %v", err)
	}
	if err := completeJournalScan(&scan, badSeq, si, fetch); err != nil {
		t.Fatalf("completeJournalScan: %v", err)
	}
	if scan.damagedSeq != 4 || len(scan.emits) != 3 {
		t.Fatalf("ambiguous continuation emits=%d damagedSeq=%d, want 3 and 4", len(scan.emits), scan.damagedSeq)
	}
}

func TestRepairFinalOverlongFragmentAsTornTail(t *testing.T) {
	t.Parallel()
	chain := makeSyntheticChain(1)
	var disk bytes.Buffer
	disk.Write(chain.lines[0])
	disk.WriteString(strings.Repeat("x", maxLine+64))

	si, fetch := chain.mirrorUpTo(1)
	scan, badSeq, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan: %v", err)
	}
	if err := completeJournalScan(&scan, badSeq, si, fetch); err != nil {
		t.Fatalf("completeJournalScan: %v", err)
	}
	if !scan.torn || scan.damagedSeq != 0 || len(scan.emits) != 1 {
		t.Fatalf("final overlong fragment torn=%v emits=%d damagedSeq=%d, want torn with 1 and 0", scan.torn, len(scan.emits), scan.damagedSeq)
	}
}

func TestOverlongLineRecoversFromMirrorOrMarksDamagedWithoutUnboundedBuffer(t *testing.T) {
	t.Parallel()
	chain := makeSyntheticChain(3)
	overlong := strings.Repeat("x", maxLine+64) + "\n"
	var disk bytes.Buffer
	disk.Write(chain.lines[0])
	disk.WriteString(overlong)
	disk.Write(chain.lines[2])

	fullIndex, fullFetch := chain.mirrorUpTo(3)
	scan, badSeq, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan full mirror: %v", err)
	}
	if completeErr := completeJournalScan(&scan, badSeq, fullIndex, fullFetch); completeErr != nil {
		t.Fatalf("completeJournalScan full mirror: %v", completeErr)
	}
	if scan.damagedSeq != 0 || len(scan.emits) != 3 {
		t.Fatalf("full mirror emits=%d damagedSeq=%d, want 3 and 0", len(scan.emits), scan.damagedSeq)
	}

	partialIndex, partialFetch := chain.mirrorUpTo(1)
	scan2, badSeq2, err := scanJournalReader(bytes.NewReader(disk.Bytes()), int64(disk.Len()))
	if err != nil {
		t.Fatalf("streamJournalScan partial mirror: %v", err)
	}
	if err := completeJournalScan(&scan2, badSeq2, partialIndex, partialFetch); err != nil {
		t.Fatalf("completeJournalScan partial mirror: %v", err)
	}
	if scan2.damagedSeq != 2 || len(scan2.emits) != 1 {
		t.Fatalf("partial mirror emits=%d damagedSeq=%d, want 1 and 2", len(scan2.emits), scan2.damagedSeq)
	}
}

type failingTailReader struct {
	prefix []byte
	pos    int
	err    error
}

func (r *failingTailReader) Read(p []byte) (int, error) {
	if r.pos < len(r.prefix) {
		n := copy(p, r.prefix[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func TestReadJournalLineDistinguishesOverlongFromFilesystemError(t *testing.T) {
	t.Parallel()
	overlongReader := bufio.NewReaderSize(strings.NewReader(strings.Repeat("a", maxLine+16)+"\n"), 4096)
	var scratch []byte
	_, hadNL, err := readJournalLine(overlongReader, &scratch)
	if !errors.Is(err, errLineTooLong) || !hadNL {
		t.Fatalf("overlong readJournalLine err=%v hadNL=%v, want errLineTooLong and true", err, hadNL)
	}

	boom := errors.New("disk I/O failure")
	ioReader := bufio.NewReaderSize(&failingTailReader{prefix: bytes.Repeat([]byte("b"), maxLine+16), err: boom}, 4096)
	_, _, ioErr := readJournalLine(ioReader, &scratch)
	if !errors.Is(ioErr, boom) {
		t.Fatalf("filesystem error readJournalLine err=%v, want %v", ioErr, boom)
	}
}
