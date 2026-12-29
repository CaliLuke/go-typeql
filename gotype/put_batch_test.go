package gotype

import (
	"context"
	"fmt"
	"testing"
)

func TestPutMany_BatchesAndMapsReorderedIIDs(t *testing.T) {
	tx := &batchTestTx{}
	mgr := batchTestManager(t, tx)
	instances := make([]*testCompany, 65)
	for i := range instances {
		instances[i] = &testCompany{Name: fmt.Sprintf("company-%d", i), Industry: "tools"}
	}
	if err := mgr.PutMany(context.Background(), instances); err != nil {
		t.Fatal(err)
	}
	if len(tx.rows) != 3 || len(tx.rows[0].Rows) != 32 || len(tx.rows[1].Rows) != 32 || len(tx.rows[2].Rows) != 1 {
		t.Fatalf("unexpected batch sizes: %d", len(tx.rows))
	}
	if len(tx.queries) != 0 || !tx.committed {
		t.Fatalf("fallback queries=%d committed=%v", len(tx.queries), tx.committed)
	}
	if instances[0].GetIID() != "0x0020" || instances[1].GetIID() != "0x0021" {
		t.Fatalf("incorrect reordered IID mapping: %s, %s", instances[0].GetIID(), instances[1].GetIID())
	}
	for _, query := range tx.queriesWithRows {
		assertContains(t, query, "put $e")
		assertContains(t, query, `"_key": $v0`)
	}
}

func TestPutMany_BatchCommitFailureLeavesIIDsUnset(t *testing.T) {
	tx := &batchTestTx{mockTx: mockTx{commitErr: fmt.Errorf("commit failed")}}
	mgr := batchTestManager(t, tx)
	instances := []*testCompany{{Name: "A", Industry: "tools"}, {Name: "B", Industry: "tools"}}
	if err := mgr.PutMany(context.Background(), instances); err == nil {
		t.Fatal("expected commit failure")
	}
	if instances[0].GetIID() != "" || instances[1].GetIID() != "" {
		t.Fatal("IIDs assigned before commit")
	}
}

func TestPutMany_BatchLaterChunkFailureRollsBackIIDs(t *testing.T) {
	tx := &batchTestTx{failAt: 2}
	mgr := batchTestManager(t, tx)
	instances := make([]*testCompany, 33)
	for i := range instances {
		instances[i] = &testCompany{Name: fmt.Sprintf("company-%d", i), Industry: "tools"}
	}
	if err := mgr.PutMany(context.Background(), instances); err == nil {
		t.Fatal("expected second chunk failure")
	}
	if tx.committed || len(tx.rows) != 2 {
		t.Fatalf("committed=%v batches=%d", tx.committed, len(tx.rows))
	}
	for i, instance := range instances {
		if instance.GetIID() != "" {
			t.Fatalf("instance %d assigned IID before failed commit", i)
		}
	}
}

func TestPutMany_BatchFallsBackForDuplicateAndOptional(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func() ([]*testCompany, [][]map[string]any)
	}{
		{"duplicate", func() ([]*testCompany, [][]map[string]any) {
			return []*testCompany{{Name: "A"}, {Name: "A"}}, [][]map[string]any{{{"_iid": "0x01"}}, {{"_iid": "0x01"}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instances, responses := tc.setup()
			tx := &batchTestTx{mockTx: mockTx{responses: responses}}
			mgr := batchTestManager(t, tx)
			if err := mgr.PutMany(context.Background(), instances); err != nil {
				t.Fatal(err)
			}
			if len(tx.rows) != 0 || len(tx.queries) != 2 || instances[0].GetIID() != instances[1].GetIID() {
				t.Fatalf("duplicate fallback: batch=%d legacy=%d IIDs=%s/%s", len(tx.rows), len(tx.queries), instances[0].GetIID(), instances[1].GetIID())
			}
		})
	}
	tx := &batchTestTx{mockTx: mockTx{responses: [][]map[string]any{{{"_iid": "0x01"}}, {{"_iid": "0x02"}}}}}
	ClearRegistry()
	MustRegister[testPerson]()
	mgr := MustNewManager[testPerson](NewDatabase(&batchTestConn{tx: tx}, "test_db"))
	if err := mgr.PutMany(context.Background(), []*testPerson{{Name: "A", Email: "a@test.com"}, {Name: "B", Email: "b@test.com"}}); err != nil {
		t.Fatal(err)
	}
	if len(tx.rows) != 0 || len(tx.queries) != 2 {
		t.Fatalf("optional field fallback: batch=%d legacy=%d", len(tx.rows), len(tx.queries))
	}
}

func TestBatchFallbackForUnsupportedModels(t *testing.T) {
	registerTestTypes(t)
	MustRegister[testTagged]()
	MustRegister[decimalProduct]()
	person := &testPerson{Name: "Alice"}
	person.SetIID("0x123")
	t.Run("slice", func(t *testing.T) {
		assertBatchFallback(t, []*testTagged{{Label: "A", Tags: []string{"first"}}, {Label: "B", Tags: []string{"second"}}}, true)
	})
	t.Run("decimal", func(t *testing.T) {
		assertBatchFallback(t, []*decimalProduct{{SKU: "A", Price: 1, Exact: "1.0"}, {SKU: "B", Price: 2, Exact: "2.0"}}, true)
	})
	t.Run("keyless relation", func(t *testing.T) {
		assertBatchFallback(t, []*testEmployment{{Employee: person}, {Employee: person}}, false)
	})
}

func assertBatchFallback[T any](t *testing.T, rows []*T, keyed bool) {
	t.Helper()
	for _, op := range []string{"put", "insert"} {
		t.Run(op, func(t *testing.T) {
			tx := &batchTestTx{mockTx: mockTx{responses: [][]map[string]any{{{"_iid": "0x01"}}, {{"_iid": "0x02"}}}}}
			mgr := MustNewManager[T](NewDatabase(&batchTestConn{tx: tx}, "test_db"))
			write := mgr.PutMany
			if op == "insert" {
				write = mgr.InsertMany
			}
			for _, row := range rows {
				setIIDOnInfo(row, mgr.info, "")
			}
			if err := write(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			if len(tx.rows) != 0 || len(tx.queries) != len(rows) || !tx.committed {
				t.Fatalf("batches=%d queries=%d committed=%v", len(tx.rows), len(tx.queries), tx.committed)
			}
			want := "0x02"
			if op == "put" && !keyed {
				want = ""
			}
			if got := getIIDOfInfo(rows[1], mgr.info); got != want {
				t.Fatalf("IID=%q, want %q", got, want)
			}
		})
	}
}
