package store

import (
	"strings"
	"testing"
)

func TestDuckIRSQLShape(t *testing.T) {
	ddl := duckIRTableDDL(768)
	if !strings.Contains(ddl, "FLOAT[768]") || !strings.Contains(ddl, duckIRVectorTable) {
		t.Fatalf("ddl inesperado: %s", ddl)
	}
	idx := duckIRIndexDDL()
	for _, want := range []string{"DUCKIR_VSS", "metric = 'cosine'", "quantization = 'u8'", duckIRVectorTable} {
		if !strings.Contains(idx, want) {
			t.Fatalf("índice sin %q: %s", want, idx)
		}
	}
	ins := duckIRInsertSQL(768)
	if !strings.Contains(ins, "FLOAT[768]") || !strings.Contains(ins, "INSERT OR REPLACE") {
		t.Fatalf("insert inesperado: %s", ins)
	}
	for _, hasThreshold := range []bool{false, true} {
		q := duckIRQuerySQL(768, hasThreshold)
		if !strings.Contains(q, "ORDER BY array_cosine_distance(vec, ?::FLOAT[768]) ASC LIMIT ?") {
			t.Fatalf("query sin forma optimizada por DuckIR: %s", q)
		}
		if strings.Contains(q, ">= ?") != hasThreshold {
			t.Fatalf("threshold incorrecto (want %v): %s", hasThreshold, q)
		}
	}
}
