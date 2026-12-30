//go:build !unix

package patch

import (
	"fmt"
	"io/fs"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type dirPin = rootPin

func pinVerifiedComponents(env tool.Env, display, absolute string) (*dirPin, error) {
	return pinRoot(env, display, absolute)
}

func (p *rootPin) parentPins() []*rootPin { return nil }

func (p *rootPin) leafMode(base string) (fs.FileMode, error) {
	info, err := p.root.Lstat(base)
	if err != nil {
		return 0, fmt.Errorf("patch: inspect path %s: %w", base, err)
	}
	return info.Mode() & fsutil.ModeBits, nil
}
