package fontfaces

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sync"
)

const stixTwoMathDigest = "3a5f3f26f40d5698b3c62dd085d48d6663696a3f80825aab8b553d5097518e8c"

//go:embed fontfaces
var assets embed.FS

var faceFiles = sync.OnceValues(func() (map[string][]byte, error) {
	entries, err := fs.ReadDir(assets, "fontfaces")
	if err != nil {
		return nil, fmt.Errorf("read embedded font directory: %w", err)
	}
	files := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := assets.ReadFile("fontfaces/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read embedded font %s: %w", entry.Name(), err)
		}
		files[entry.Name()] = data
	}
	return files, nil
})

func Face(name string) ([]byte, error) {
	files, err := faceFiles()
	if err != nil {
		return nil, err
	}
	data, ok := files[name]
	if !ok {
		return nil, fmt.Errorf("embedded font %s is missing", name)
	}
	return data, nil
}

var MathFontData = sync.OnceValues(func() ([]byte, error) {
	data, err := Face("STIXTwoMath-Regular.otf")
	if err != nil {
		return nil, err
	}
	if err := verifiedFace("STIX Two Math", data, stixTwoMathDigest); err != nil {
		return nil, err
	}
	return data, nil
})

func verifiedFace(name string, data []byte, digest string) error {
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != digest {
		return fmt.Errorf("bundled font %s has SHA-256 %s instead of %s", name, got, digest)
	}
	return nil
}

var FacesDigest = sync.OnceValue(func() string {
	files, err := faceFiles()
	if err != nil {
		panic(fmt.Sprintf("fontfaces: embedded assets are unavailable: %v", err))
	}
	sum := sha256.Sum256(files["SHA256SUMS"])
	return hex.EncodeToString(sum[:])
})

func MathTextFaces() ([][]byte, error) {
	hanken, err := Face("HankenGrotesk-400.ttf")
	if err != nil {
		return nil, err
	}
	pretendard, err := Face("Pretendard-400.otf")
	if err != nil {
		return nil, err
	}
	return [][]byte{hanken, pretendard}, nil
}
