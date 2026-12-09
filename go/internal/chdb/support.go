package chdb

import (
	"os"
	"runtime"
	"strings"
)

// CPUHasAVX2 — the embedded libchdb is compiled with AVX2; on a CPU without
// it the dlopen crashes with SIGILL (an illegal instruction, NOT a
// recoverable Go error — the process dies). Linux/amd64: parse /proc/cpuinfo
// flags. Other platforms: assume supported (previous behavior).
func CPUHasAVX2() bool { return cpuHasAVX2(os.ReadFile) }

func cpuHasAVX2(readFile func(string) ([]byte, error)) bool {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return true
	}
	raw, err := readFile("/proc/cpuinfo")
	if err != nil {
		return true // cannot tell → let chdb try (previous behavior)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "flags") && !strings.HasPrefix(line, "Features") {
			continue
		}
		for _, f := range strings.Fields(line) {
			if f == "avx2" {
				return true
			}
		}
	}
	return false
}
