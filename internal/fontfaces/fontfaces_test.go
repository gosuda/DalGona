package fontfaces

import (
	"bytes"
	"strings"
	"testing"
)

func TestTamperedBundledFaceIsRefused(t *testing.T) {
	data, err := MathFontData()
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Clone(data)
	tampered[len(tampered)/2] ^= 1
	err = verifiedFace("STIX Two Math", tampered, stixTwoMathDigest)
	if err == nil || !strings.Contains(err.Error(), "STIX Two Math") {
		t.Fatalf("verifiedFace accepted a changed face or did not name it: %v", err)
	}
}
