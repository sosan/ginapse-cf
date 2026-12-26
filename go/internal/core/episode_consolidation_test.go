package core

import (
	"fmt"
	"strings"
	"testing"
)

// El episodio de un room debe incluir TODOS los turnos y quedar por debajo de
// la ventana de 512 tokens de TEI (~1900 chars), para que drawer/root no
// truncen silenciosamente los turnos finales de la sesión.
func TestBuildEpisodeContentFitsTEIWindowAndCoversAllTurns(t *testing.T) {
	for _, nTurns := range []int{5, 20, 30, 60} {
		list := make([]Observation, 0, nTurns)
		for i := 1; i <= nTurns; i++ {
			list = append(list, Observation{
				Title:   fmt.Sprintf("D1:%d Speaker%d", i, i),
				Content: strings.Repeat(fmt.Sprintf("turn %d uniqueword%d ", i, i), 20),
			})
		}
		content := buildEpisodeContent("session_1", list)
		if len(content) > episodeMaxChars {
			t.Fatalf("nTurns=%d: len=%d > episodeMaxChars=%d", nTurns, len(content), episodeMaxChars)
		}
		if !strings.Contains(content, "D1:1 Speaker1") || !strings.Contains(content, fmt.Sprintf("D1:%d Speaker%d", nTurns, nTurns)) {
			t.Fatalf("nTurns=%d: faltan turnos primero/último: %.300s", nTurns, content)
		}
		lines := strings.Split(strings.TrimSpace(content), "\n")
		if len(lines) != nTurns+1 { // header + un línea por turno
			t.Fatalf("nTurns=%d: líneas=%d, want %d", nTurns, len(lines), nTurns+1)
		}
	}
}
