package chdb

import (
	"errors"
	"strings"
	"testing"
)

func TestCPUHasAVX2Parse(t *testing.T) {
	withAVX2 := "flags\t\t: fpu vme de pse avx avx2 sse4_2\n"
	without := "flags\t\t: fpu vme de pse avx sse4_2\n"
	if !cpuHasAVX2(func(string) ([]byte, error) { return []byte(withAVX2), nil }) {
		t.Fatal("flags con avx2 debe dar true")
	}
	if cpuHasAVX2(func(string) ([]byte, error) { return []byte(without), nil }) {
		t.Fatal("flags sin avx2 debe dar false (chdb haria SIGILL)")
	}
	// /proc/cpuinfo ilegible → asumir soportado (comportamiento previo).
	if !cpuHasAVX2(func(string) ([]byte, error) { return nil, errors.New("no proc") }) {
		t.Fatal("sin /proc/cpuinfo debe asumir true")
	}
	// "avx2" como subcadena de otro flag no debe dar falso positivo.
	tricky := "flags\t\t: avx512f avx2bw\n"
	if cpuHasAVX2(func(string) ([]byte, error) { return []byte(tricky), nil }) {
		t.Fatal("avx2bw no es avx2")
	}
	if !strings.Contains("", "") {
		t.Fatal("unreachable")
	}
}
