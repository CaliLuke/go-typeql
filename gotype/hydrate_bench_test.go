package gotype

import (
	"testing"
)

// Benchmark entity for hydration tests
type benchEntity struct {
	BaseEntity
	Name  string `typedb:"name,key"`
	Email string `typedb:"email"`
	Age   int    `typedb:"age"`
	City  string `typedb:"city"`
	Score int    `typedb:"score"`
}

func BenchmarkHydrate_100Rows(b *testing.B)   { benchmarkHydrateRows(b, 100) }
func BenchmarkHydrate_1000Rows(b *testing.B)  { benchmarkHydrateRows(b, 1000) }
func BenchmarkHydrate_10000Rows(b *testing.B) { benchmarkHydrateRows(b, 10000) }

func benchmarkHydrateRows(b *testing.B, count int) {
	ClearRegistry()
	if err := Register[benchEntity](); err != nil {
		b.Fatal(err)
	}

	results := make([]map[string]any, count)
	for i := range results {
		results[i] = map[string]any{
			"_iid":  "0xABC123",
			"name":  "Person Name",
			"email": "person@example.com",
			"age":   30,
			"city":  "San Francisco",
			"score": 95,
		}
	}

	info, _ := LookupType(typeOf[benchEntity]())
	mgr := &Manager[benchEntity]{info: info, tx: &duplicateAnswerTx{rows: results}}

	b.ResetTimer()
	for b.Loop() {
		_, err := mgr.readHydrated(b.Context(), "")
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHydrate_SingleRow(b *testing.B) {
	ClearRegistry()
	if err := Register[benchEntity](); err != nil {
		b.Fatal(err)
	}

	result := map[string]any{
		"_iid":  "0xABC123",
		"name":  "Person Name",
		"email": "person@example.com",
		"age":   30,
		"city":  "San Francisco",
		"score": 95,
	}

	b.ResetTimer()
	for b.Loop() {
		var entity benchEntity
		err := Hydrate(&entity, result)
		if err != nil {
			b.Fatal(err)
		}
	}
}
