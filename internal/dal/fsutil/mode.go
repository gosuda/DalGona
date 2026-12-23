package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

const specialBits = fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky

const ModeBits = fs.ModePerm | specialBits

var ErrModeNotKept = errors.New("the system did not keep a file mode bit")

var specialModes = [...]struct {
	unix uint32
	mode fs.FileMode
}{{0o4000, fs.ModeSetuid}, {0o2000, fs.ModeSetgid}, {0o1000, fs.ModeSticky}}

var statAfterChmod = (*os.File).Stat

func UnixMode(mode fs.FileMode) uint32 {
	bits := uint32(mode.Perm())
	for _, special := range specialModes {
		if mode&special.mode != 0 {
			bits |= special.unix
		}
	}
	return bits
}

func FromUnixMode(bits uint32) fs.FileMode {
	mode := fs.FileMode(bits) & fs.ModePerm
	for _, special := range specialModes {
		if bits&special.unix != 0 {
			mode |= special.mode
		}
	}
	return mode
}

func ChmodKept(file *os.File, mode fs.FileMode) error {
	if err := file.Chmod(mode); err != nil {
		return err
	}
	if mode&specialBits == 0 {
		return nil
	}
	info, err := statAfterChmod(file)
	if err != nil {
		return err
	}
	if got := info.Mode(); got&ModeBits != mode&ModeBits {
		return fmt.Errorf("%w: wanted %04o, got %04o", ErrModeNotKept, UnixMode(mode), UnixMode(got))
	}
	return nil
}
