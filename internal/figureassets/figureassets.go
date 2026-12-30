package figureassets

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
)

//go:embed js
var Files embed.FS

//go:embed js/SHA256SUMS
var sums []byte

func Manifest() []byte {
	return bytes.Clone(sums)
}

func Read(name string) ([]byte, error) {
	return Files.ReadFile("js/" + name)
}

func Verify() error {
	return verifyOnce()
}

var verifyOnce = sync.OnceValue(verify)

func verify() error {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	listed := 0
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			return fmt.Errorf("engine manifest line %q is malformed", sc.Text())
		}
		data, err := Read(name)
		if err != nil {
			return fmt.Errorf("engine file %s is missing from the build", name)
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != sum {
			return fmt.Errorf("engine file %s does not match its pinned SHA-256", name)
		}
		listed++
	}
	if listed == 0 {
		return fmt.Errorf("engine manifest lists no files")
	}
	return nil
}
