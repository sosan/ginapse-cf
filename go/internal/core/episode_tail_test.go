package core

import (
	"fmt"
	"strings"
	"testing"
)

// C2-lite: vectors_room debe recibir la segunda mitad de los turnos del
// episodio (los que drawer/root truncan a 512 tokens), sin tocar el texto de
// BM25 ni el esquema de vectores.
func TestEpisodeTailText(t *testing.T) {
	var b strings.Builder
	b.WriteString("Episode summary of session_1\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "- D1:%d Speaker%d: turno %d\n", i, i, i)
	}
	tail := episodeTailText("session_1", b.String())
	if !strings.HasPrefix(tail, "session_1:\n") {
		t.Fatalf("falta prefijo de room: %.100s", tail)
	}
	if !strings.Contains(tail, "D1:20 Speaker20") || !strings.Contains(tail, "D1:11 Speaker11") {
		t.Fatalf("falta segunda mitad: %.200s", tail)
	}
	if strings.Contains(tail, "D1:1 Speaker1:") || strings.Contains(tail, "D1:10 Speaker10:") {
		t.Fatalf("incluyó primera mitad: %.200s", tail)
	}
	if got := episodeTailText("session_1", "Episode summary of session_1\n- D1:1 A: x\n- D1:2 B: y\n"); got != "" {
		t.Fatalf("sesión corta no debe generar tail, got %q", got)
	}
}
