//go:build linux

package figure

import (
	"bytes"
	"os"
	"strconv"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	idx := bytes.LastIndexByte(data, ')')
	if idx < 0 || idx+2 >= len(data) {
		return false
	}
	switch data[idx+2] {
	case 'Z', 'X', 'x':
		return false
	}
	return true
}
