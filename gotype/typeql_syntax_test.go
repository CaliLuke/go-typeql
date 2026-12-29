package gotype

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CaliLuke/go-typeql/v3/internal/typeqlcheck"
	"github.com/CaliLuke/go-typeql/v3/tqlgen"
)

type syntaxKeyedRelation struct {
	BaseRelation
	Employee *testPerson `typedb:"role:employee"`
	Key      string      `typedb:"syntax-key,key"`
}

// assertTypeQL validates generated TypeQL with the official typeql-check CLI
// (soft dependency — see internal/typeqlcheck). knownIssue marks output that
// is currently invalid because of an open bug: the case is skipped while the
// bug exists and fails loudly once the output becomes valid, so the marker
// must be removed when the issue is fixed.
func assertTypeQL(t *testing.T, label, query, knownIssue string) {
	t.Helper()
	if knownIssue == "" {
		typeqlcheck.AssertValid(t, label, query)
		return
	}
	if !typeqlcheck.Available() {
		return
	}
	if err := typeqlcheck.Validate(query); err != nil {
		t.Skipf("%s: known invalid output (%s): %v", label, knownIssue, err)
	}
	t.Errorf("%s: output is now valid TypeQL — %s appears fixed, remove the knownIssue marker", label, knownIssue)
}

// TestTypeQLSyntax_CRUDQueries drives the Manager through the mock connection
// and pipes every query it generated through typeql-check.
func TestTypeQLSyntax_CRUDQueries(t *testing.T) {
	registerTestTypes(t)
	t.Run("selected entity and role projections", func(t *testing.T) {
		person := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{{}}}, "test_db"))
		if _, err := person.GetProjected(context.Background(), nil, Projection{Fields: []string{"name", "age"}}); err != nil {
			t.Fatal(err)
		}
		// The mock transaction is checked through the bound form below.
		personPlan, err := planProjection(person.info, Projection{Fields: []string{"name", "age"}})
		if err != nil {
			t.Fatal(err)
		}
		additions, fetch := personPlan.clauses()
		assertTypeQL(t, "selected entity projection", "match $e isa test-person;\n"+additions+"\n"+fetch, "")
		relationInfo, _ := LookupType(typeOf[testEmployment]())
		relationPlan, err := planProjection(relationInfo, Projection{Fields: []string{"start-date"}, Roles: map[string][]string{"employee": {"name"}}})
		if err != nil {
			t.Fatal(err)
		}
		additions, fetch = relationPlan.clauses()
		assertTypeQL(t, "selected relation and role projection", "match $e isa test-employment;\n"+additions+"\n"+fetch, "")
	})
	t.Run("cold and cached fetch projection", func(t *testing.T) {
		first := &mockTx{}
		second := &mockTx{}
		mgr := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{first, second}}, "test_db"))
		for _, tx := range []*mockTx{first, second} {
			if _, err := mgr.Get(context.Background(), map[string]any{"name": "Alice"}); err != nil {
				t.Fatal(err)
			}
			assertTypeQL(t, "cached fetch projection", tx.queries[0], "")
		}
		if first.queries[0] != second.queries[0] {
			t.Fatal("cached query text differs from cold query")
		}
	})
	t.Run("cold and cached polymorphic projection", func(t *testing.T) {
		defer registerTestTypes(t)
		ClearRegistry()
		MustRegister[zzzParentModel]()
		MustRegister[aaaChildModel]()
		base, _ := LookupType(typeOf[zzzParentModel]())
		for range 2 {
			fetch, err := buildPolymorphicFetch(base, "e")
			if err != nil {
				t.Fatal(err)
			}
			assertTypeQL(t, "polymorphic fetch", "match $e isa! $t; $t sub zzz-parent-model;\n"+fetch, "")
		}
	})
	t.Run("keyed entity put and fetch", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		mgr := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{writeTx}}, "test_db"))
		if err := mgr.Put(context.Background(), &testPerson{Name: "Alice", Email: "a@example.com"}); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, "keyed entity put/fetch", writeTx.queries[0], "")
	})
	t.Run("keyless relation put", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		mgr := MustNewManager[testEmployment](NewDatabase(&mockConn{txs: []*mockTx{writeTx}}, "test_db"))
		p := &testPerson{Name: "Alice"}
		p.SetIID("0xABC123")
		if err := mgr.Put(context.Background(), &testEmployment{Employee: p}); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, "keyless relation put", writeTx.queries[0], "")
	})
	t.Run("keyed relation put and fetch", func(t *testing.T) {
		MustRegister[syntaxKeyedRelation]()
		defer registerTestTypes(t)
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		mgr := MustNewManager[syntaxKeyedRelation](NewDatabase(&mockConn{txs: []*mockTx{writeTx}}, "test_db"))
		p := &testPerson{Name: "Alice"}
		p.SetIID("0xABC123")
		if err := mgr.Put(context.Background(), &syntaxKeyedRelation{Employee: p, Key: "ref-1"}); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, "keyed relation put/fetch", writeTx.queries[0], "")
	})

	t.Run("insert", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		age := 30
		if err := mgr.Insert(context.Background(), &testPerson{Name: "Alice", Email: "a@example.com", Age: &age}); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "insert query", q, "")
		}
	})

	t.Run("grouped delete and strict existence", func(t *testing.T) {
		registerTestTypes(t)
		tx := &mockTx{responses: [][]map[string]any{{{"_iid": "0x01"}, {"_iid": "0x02"}}}}

		mgr := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{tx}}, "test_db"))
		first := &testPerson{Name: "Alice"}
		first.SetIID("0x01")
		second := &testPerson{Name: "Bob"}
		second.SetIID("0x02")
		if err := mgr.DeleteMany(context.Background(), []*testPerson{first, second}, WithStrict()); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, "grouped strict existence", tx.queries[0], "")
		assertTypeQL(t, "grouped delete", tx.queries[1], "")
	})

	t.Run("batch insert with typed rows", func(t *testing.T) {
		defer registerTestTypes(t)
		batchTx := &batchTestTx{}
		mgr := batchTestManager(t, batchTx)
		instances := []*testCompany{{Name: "Acme", Industry: "Tools"}, {Name: "Beta", Industry: "Tools"}}
		if err := mgr.InsertMany(context.Background(), instances); err != nil {
			t.Fatalf("InsertMany failed: %v", err)
		}
		assertTypeQL(t, "batch insert", batchTx.queriesWithRows[0], "")
	})

	t.Run("batch insert with optional fields", func(t *testing.T) {
		defer registerTestTypes(t)
		batchTx := &batchTestTx{}
		ClearRegistry()
		MustRegister[testPerson]()
		mgr := MustNewManager[testPerson](NewDatabase(&batchTestConn{tx: batchTx}, "test_db"))
		instances := []*testPerson{{Name: "Alice", Email: "a@example.com"}, {Name: "Bob", Email: "b@example.com"}}
		if err := mgr.InsertMany(context.Background(), instances); err != nil {
			t.Fatalf("InsertMany failed: %v", err)
		}
		assertTypeQL(t, "batch insert with optional fields", batchTx.queriesWithRows[0], "")
	})

	t.Run("batch heterogeneous update with typed rows", func(t *testing.T) {
		defer registerTestTypes(t)
		batchTx := &batchTestTx{}
		mgr := batchTestManager(t, batchTx)
		first := &testCompany{Name: "A", Industry: "New A"}
		first.SetIID("0x01")
		second := &testCompany{Name: "B", Industry: "New B"}
		second.SetIID("0x02")
		if err := mgr.UpdateMany(context.Background(), []*testCompany{first, second}); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, "batch heterogeneous update", batchTx.queriesWithRows[0], "")
	})

	t.Run("batch put with typed rows", func(t *testing.T) {
		defer registerTestTypes(t)
		batchTx := &batchTestTx{}
		mgr := batchTestManager(t, batchTx)
		instances := []*testCompany{{Name: "Acme", Industry: "Tools"}, {Name: "Beta", Industry: "Tools"}}
		if err := mgr.PutMany(context.Background(), instances); err != nil {
			t.Fatalf("PutMany failed: %v", err)
		}
		assertTypeQL(t, "batch put", batchTx.queriesWithRows[0], "")
	})

	t.Run("update scalar attributes", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{nil}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		age := 31
		p := &testPerson{Name: "Alice", Email: "new@example.com", Age: &age}
		p.SetIID("0xABC123")
		if err := mgr.Update(context.Background(), p); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "update query", q, "")
		}
	})

	t.Run("delete", func(t *testing.T) {
		writeTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		p := &testPerson{Name: "Alice"}
		p.SetIID("0xABC123")
		if err := mgr.Delete(context.Background(), p); err != nil {
			t.Fatalf("Delete failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "delete query", q, "")
		}
	})

	t.Run("filtered query with sort and limit", func(t *testing.T) {
		readTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{readTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		_, err := mgr.Query().
			Filter(Gt("age", 20)).
			Filter(Contains("email", "example")).
			OrderAsc("name").
			Limit(10).
			All(context.Background())
		if err != nil {
			t.Fatalf("query failed: %v", err)
		}
		for _, q := range readTx.queries {
			assertTypeQL(t, "filtered query", q, "")
		}
	})

	t.Run("count", func(t *testing.T) {
		readTx := &mockTx{responses: [][]map[string]any{{{"result0": int64(2)}}}}
		conn := &mockConn{txs: []*mockTx{readTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		if _, err := mgr.Query().Filter(Eq("name", "Alice")).Count(context.Background()); err != nil {
			t.Fatalf("count failed: %v", err)
		}
		for _, q := range readTx.queries {
			assertTypeQL(t, "count query", q, "")
		}
	})

	t.Run("typed membership input", func(t *testing.T) {
		assertTypeQL(t, "typed membership", membershipGivenQuery, "")
		values, _ := membershipInputs(8)
		assertTypeQL(t, "expanded membership", membershipExpandedQuery(values), "")
		assertTypeQL(t, "iid membership", "match $e isa live-bench-person;\n"+strings.Join(compilePatterns(IIDIn("0x1", "0x2")), "\n")+"\nfetch { \"iid\": iid($e) };", "")
	})

	t.Run("exists with bounded distinct matches", func(t *testing.T) {
		readTx := &mockTx{responses: [][]map[string]any{{{"result0": int64(1)}}}}
		mgr := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{readTx}}, "test_db"))
		if _, err := mgr.Query().Filter(Or(Eq("name", "Alice"), Eq("name", "Bob"))).Exists(context.Background()); err != nil {
			t.Fatalf("exists failed: %v", err)
		}
		assertTypeQL(t, "exists query", readTx.queries[0], "")
	})

	t.Run("filtered delete with distinct pipeline", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{{{"result0": int64(1)}}, nil}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		if _, err := mgr.Query().Filter(Gt("age", 20)).Delete(context.Background()); err != nil {
			t.Fatalf("query delete failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "query delete", q, "")
		}
	})

	t.Run("bulk update", func(t *testing.T) {
		writeTx := &mockTx{responses: [][]map[string]any{{{"result0": int64(1)}}, nil}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))

		if _, err := mgr.Query().Filter(Eq("name", "Alice")).Update(context.Background(), map[string]any{
			"email": "bulk@example.com",
			"age":   40,
		}); err != nil {
			t.Fatalf("bulk update failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "bulk update query", q, "")
		}
	})

	t.Run("count-free bulk update and delete", func(t *testing.T) {
		writeTx := &mockTx{}
		mgr := MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{writeTx}}, "test_db"))
		if err := mgr.Query().Filter(Eq("name", "Alice")).UpdateNoCount(context.Background(), map[string]any{
			"email": "updated@example.com",
			"age":   40,
		}); err != nil {
			t.Fatal(err)
		}
		if len(writeTx.queries) != 1 {
			t.Fatalf("expected one mutation query, got %d", len(writeTx.queries))
		}
		assertTypeQL(t, "count-free bulk update", writeTx.queries[0], "")

		deleteTx := &mockTx{}
		mgr = MustNewManager[testPerson](NewDatabase(&mockConn{txs: []*mockTx{deleteTx}}, "test_db"))
		if err := mgr.Query().Filter(Gt("age", 20)).DeleteNoCount(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(deleteTx.queries) != 1 {
			t.Fatalf("expected one delete query, got %d", len(deleteTx.queries))
		}
		assertTypeQL(t, "count-free delete", deleteTx.queries[0], "")
	})

	t.Run("update multi-valued attribute", func(t *testing.T) {
		ClearRegistry()
		MustRegister[testTagged]()
		writeTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testTagged](NewDatabase(conn, "test_db"))

		e := &testTagged{Label: "doc1", Tags: []string{"alpha", "beta"}}
		e.SetIID("0xABC123")
		if err := mgr.Update(context.Background(), e); err != nil {
			t.Fatalf("update failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "multi-valued update query", q, "")
		}
	})

	t.Run("relation insert with slice role players", func(t *testing.T) {
		ClearRegistry()
		MustRegister[testPerson]()
		MustRegister[testTeam]()
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xREL1"}}}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[testTeam](NewDatabase(conn, "test_db"))

		team := &testTeam{
			Members: []*testPerson{
				{Name: "Alice", Email: "a@example.com"},
				{Name: "Bob", Email: "b@example.com"},
			},
			Squad: "alpha",
		}
		if err := mgr.Insert(context.Background(), team); err != nil {
			t.Fatalf("relation insert failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "multi-player relation insert", q, "")
		}
	})
}

// TestTypeQLSyntax_FilterEmissions validates the query text produced by the
// filter combinators changed in the filters & validation cluster (issues
// #46, #48, #85): scoped Or/Not branches over role players and computed
// variables, escaped Startswith prefixes, and the empty-In contradiction.
func TestTypeQLSyntax_FilterEmissions(t *testing.T) {
	runFiltered := func(t *testing.T, label string, filters ...Filter) {
		t.Helper()
		registerMultiValueTypes(t)
		readTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{readTx}}
		mgr := MustNewManager[testPerson](NewDatabase(conn, "test_db"))
		if _, err := mgr.Query().Filter(filters...).All(context.Background()); err != nil {
			t.Fatalf("%s query failed: %v", label, err)
		}
		for _, q := range readTx.queries {
			assertTypeQL(t, label, q, "")
		}
	}

	t.Run("empty In contradiction", func(t *testing.T) {
		runFiltered(t, "empty In query", In("name", nil))
	})

	t.Run("empty IIDIn contradiction", func(t *testing.T) {
		runFiltered(t, "empty IIDIn query", IIDIn())
	})

	t.Run("startswith with regex metacharacters", func(t *testing.T) {
		runFiltered(t, "startswith query", Startswith("email", "j.smith@corp.com"))
	})

	t.Run("or of computed filters", func(t *testing.T) {
		runFiltered(t, "or-computed query",
			Or(
				And(Gt("age", 0), Computed(Mul(Attr("age"), Attr("age")), ">", 100)),
				And(Gt("age", 0), Computed(Mul(Attr("age"), Attr("age")), "<", 10)),
			))
	})

	t.Run("not of empty In", func(t *testing.T) {
		runFiltered(t, "not-empty-in query", Not(In("name", nil)))
	})

	t.Run("sibling or filters over the same attribute", func(t *testing.T) {
		// Sibling or blocks share one per-query scope, so the branches of
		// both blocks bind distinct deterministic variables (_o1.._o4).
		runFiltered(t, "sibling-or query",
			Or(Eq("name", "Alice"), Eq("name", "Bob")),
			Or(Eq("name", "Carol"), Eq("name", "Dave")),
		)
	})

	t.Run("filters on hyphen and underscore labels", func(t *testing.T) {
		runFiltered(t, "hyphen/underscore labels query",
			Eq("first-name", "Ann"), Eq("first_name", "Bob"), Gt("a_b-c", 1))
	})

	t.Run("existence inside or and not", func(t *testing.T) {
		runFiltered(t, "exists-in-or query",
			Or(HasAttr("name"), NotHasAttr("email")), Not(Or(HasAttr("age"), HasAttr("name"))))
	})

	t.Run("or nested inside not", func(t *testing.T) {
		runFiltered(t, "or-inside-not query",
			Not(Or(Eq("name", "Alice"), Eq("name", "Bob"))))
	})

	t.Run("or of role players", func(t *testing.T) {
		registerMultiValueTypes(t)
		readTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{readTx}}
		mgr := MustNewManager[testTeam](NewDatabase(conn, "test_db"))
		f := Or(
			RolePlayer("member", Eq("name", "Alice")),
			RolePlayer("member", Eq("name", "Bob")),
		)
		if _, err := mgr.Query().Filter(f).All(context.Background()); err != nil {
			t.Fatalf("or-roleplayer query failed: %v", err)
		}
		for _, q := range readTx.queries {
			assertTypeQL(t, "or-roleplayer query", q, "")
		}
	})
}

// TestTypeQLSyntax_DatetimeInsert validates the datetime literal shape the
// Manager emits for time.Time fields (issues #53/#66): naive UTC datetime
// literals, including midnight and non-UTC sub-second values.
func TestTypeQLSyntax_DatetimeInsert(t *testing.T) {
	ClearRegistry()
	MustRegister[entityWithDatetime]()

	values := []time.Time{
		time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC),
		time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), // midnight must stay a datetime literal
		time.Date(2024, 1, 15, 12, 30, 0, 123456789, time.FixedZone("UTC+2", 2*60*60)),
	}
	for _, v := range values {
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[entityWithDatetime](NewDatabase(conn, "test_db"))

		if err := mgr.Insert(context.Background(), &entityWithDatetime{Name: "e", CreatedAt: v}); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "datetime insert query", q, "")
		}

		// Update path (delete-old/insert-new) formats datetimes via
		// FormatGoValue; both halves must agree on the literal shape.
		updateTx := &mockTx{responses: [][]map[string]any{nil}}
		conn = &mockConn{txs: []*mockTx{updateTx}}
		mgr = MustNewManager[entityWithDatetime](NewDatabase(conn, "test_db"))
		e := &entityWithDatetime{Name: "e", CreatedAt: v}
		e.SetIID("0xABC123")
		if err := mgr.Update(context.Background(), e); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		for _, q := range updateTx.queries {
			assertTypeQL(t, "datetime update query", q, "")
		}
	}
}

// TestTypeQLSyntax_DecimalQueries validates the decimal literal shapes emitted
// for fields declared with the value:decimal tag option: the schema define
// (`value decimal`), insert/update/put has-clauses (`has price 12.5dec`,
// integral values keep a fraction: `3.0dec`), key-match clauses, and filtered
// Get matches.
func TestTypeQLSyntax_DecimalQueries(t *testing.T) {
	registerDecimal := func() {
		ClearRegistry()
		MustRegister[decimalProduct]()
	}

	t.Run("schema define with value decimal", func(t *testing.T) {
		registerDecimal()
		MustRegister[decimalKeyed]()
		assertTypeQL(t, "decimal schema", GenerateSchema(), "")
	})

	t.Run("insert with decimal literals", func(t *testing.T) {
		registerDecimal()
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[decimalProduct](NewDatabase(conn, "test_db"))

		tier := 3.0 // integral value must still emit a fraction (3.0dec)
		p := &decimalProduct{SKU: "widget-1", Price: 12.5, Exact: "10.99", Tier: &tier, History: []float64{1.25}}
		if err := mgr.Insert(context.Background(), p); err != nil {
			t.Fatalf("Insert failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "decimal insert query", q, "")
		}
	})

	t.Run("update with decimal literals", func(t *testing.T) {
		registerDecimal()
		writeTx := &mockTx{responses: [][]map[string]any{nil}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[decimalProduct](NewDatabase(conn, "test_db"))

		p := &decimalProduct{SKU: "widget-1", Price: 42.0, Exact: "0.1"}
		p.SetIID("0xABC123")
		if err := mgr.Update(context.Background(), p); err != nil {
			t.Fatalf("Update failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "decimal update query", q, "")
		}
	})

	t.Run("put with decimal key match", func(t *testing.T) {
		ClearRegistry()
		MustRegister[decimalKeyed]()
		writeTx := &mockTx{responses: [][]map[string]any{{{"_iid": "0xABC123"}}}}
		conn := &mockConn{txs: []*mockTx{writeTx}}
		mgr := MustNewManager[decimalKeyed](NewDatabase(conn, "test_db"))

		if err := mgr.Put(context.Background(), &decimalKeyed{Rate: 9.75}); err != nil {
			t.Fatalf("Put failed: %v", err)
		}
		for _, q := range writeTx.queries {
			assertTypeQL(t, "decimal put query", q, "")
		}
	})

	t.Run("filtered get with decimal literal", func(t *testing.T) {
		registerDecimal()
		readTx := &mockTx{}
		conn := &mockConn{txs: []*mockTx{readTx}}
		mgr := MustNewManager[decimalProduct](NewDatabase(conn, "test_db"))

		if _, err := mgr.Get(context.Background(), map[string]any{"price": 12.5}); err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		for _, q := range readTx.queries {
			assertTypeQL(t, "decimal filtered get query", q, "")
		}
	})
}

// TestTypeQLSyntax_GeneratedSchema validates the full registry-derived schema.
func TestTypeQLSyntax_GeneratedSchema(t *testing.T) {
	registerTestTypes(t)
	schema := GenerateSchema()
	if !strings.Contains(schema, "define") {
		t.Fatalf("unexpected schema output:\n%s", schema)
	}
	assertTypeQL(t, "GenerateSchema", schema, "")
}

// TestTypeQLSyntax_SupertypeSchema validates the `entity child sub parent`
// shape emitted for models declaring a sub: tag (issue #91).
func TestTypeQLSyntax_SupertypeSchema(t *testing.T) {
	ClearRegistry()
	MustRegister[zzzParentModel]()
	MustRegister[aaaChildModel]()
	assertTypeQL(t, "GenerateSchema with sub clause", GenerateSchema(), "")
}

// TestTypeQLSyntax_MigrationStatements validates the statements the diff-based
// migration path would execute against a live server.
func TestTypeQLSyntax_MigrationStatements(t *testing.T) {
	registerTestTypes(t)

	t.Run("additive plan from empty schema", func(t *testing.T) {
		diff := DiffSchemaFromRegistry(&tqlgen.ParsedSchema{})
		stmts := diff.GenerateMigration()
		if len(stmts) == 0 {
			t.Fatal("expected additive statements from an empty current schema")
		}
		for _, s := range stmts {
			assertTypeQL(t, "additive migration statement", s, "")
		}
	})

	t.Run("destructive statements", func(t *testing.T) {
		diff := &SchemaDiff{RemoveTypes: []string{"obsolete"}}
		stmts := diff.GenerateMigrationWithOpts(WithDestructive())
		if len(stmts) == 0 {
			t.Fatal("expected destructive statements")
		}
		for _, s := range stmts {
			assertTypeQL(t, "destructive migration statement", s, "")
		}
	})

	t.Run("operation forward and rollback statements", func(t *testing.T) {
		ops := []Operation{
			AddAttribute{Name: "email", ValueType: "string"},
			AddEntity{Name: "person"},
			AddEntity{Name: "manager", Parent: "person", Abstract: true},
			AddRelation{Name: "employment"},
			AddRelation{Name: "management", Parent: "employment", Abstract: true},
			AddOwnership{Owner: "person", Attribute: "email"},
			AddRole{Relation: "employment", Role: "employee"},
			AddRolePlayer{Entity: "person", Relation: "employment", Role: "employee"},
			ModifyOwnership{Owner: "person", Attribute: "email", OldAnnots: "@card(0..1)", NewAnnots: "@card(1..3)"},
			RemoveAttribute{Name: "email"},
			RemoveEntity{Name: "person"},
			RemoveRelation{Name: "employment"},
			RemoveOwnership{Owner: "person", Attribute: "email"},
			RemoveRole{Relation: "employment", Role: "employee"},
			RemoveRolePlayer{Entity: "person", Relation: "employment", Role: "employee"},
		}
		for _, op := range ops {
			assertTypeQL(t, "forward op", op.ToTypeQL(), "")
			if op.IsReversible() {
				assertTypeQL(t, "rollback op", op.RollbackTypeQL(), "")
			}
		}
	})

	t.Run("batched additive plan queries", func(t *testing.T) {
		// The plan batches the whole additive statement stream — including
		// inline plays clauses — into a single define block (issues #55, #34).
		diff := DiffSchemaFromRegistry(&tqlgen.ParsedSchema{})
		plan := diff.Plan()
		if plan.IsEmpty() {
			t.Fatal("expected a non-empty plan from an empty current schema")
		}
		for _, q := range plan.Queries {
			assertTypeQL(t, "batched plan query", q, "")
		}
	})

	t.Run("batched destructive plan queries", func(t *testing.T) {
		diff := &SchemaDiff{
			AddAttributes: []AttrChange{{Name: "fresh-attr", ValueType: "string"}},
			ModifyOwns: []OwnsModify{
				{TypeName: "person", Attribute: "email", OldAnnots: "@card(0..1)", NewAnnots: "@card(1..3)"},
			},
			RemoveOwns:       []OwnsChange{{TypeName: "person", Attribute: "old-attr"}},
			RemoveTypes:      []string{"obsolete-entity", "obsolete-relation"},
			RemoveAttributes: []string{"old-attr"},
		}
		plan := diff.Plan(WithDestructive())
		if len(plan.Queries) != 3 {
			t.Fatalf("expected define + redefine + undefine queries, got %d: %v", len(plan.Queries), plan.Queries)
		}
		for _, q := range plan.Queries {
			assertTypeQL(t, "batched destructive plan query", q, "")
		}
	})

	t.Run("plays generation for existing player types", func(t *testing.T) {
		// An existing entity gaining a role in a new relation emits a
		// standalone plays statement (issue #34).
		diff := &SchemaDiff{
			AddPlays: []PlaysChange{{TypeName: "person", Relation: "employment", Role: "employee"}},
		}
		for _, s := range diff.GenerateMigration() {
			assertTypeQL(t, "plays migration statement", s, "")
		}
		for _, q := range diff.Plan().Queries {
			assertTypeQL(t, "plays plan query", q, "")
		}
	})

	t.Run("subtype define with annotations", func(t *testing.T) {
		// Annotations must attach to the type name, with `sub <parent>` as a
		// separate constraint — TypeDB 3.x rejects annotations placed after
		// sub (issue #32).
		diff := DiffSchema(&tqlgen.ParsedSchema{
			Entities: []tqlgen.EntitySpec{
				{Name: "base", Abstract: true},
				{
					Name:     "manager",
					Parent:   "base",
					Abstract: true,
					Doc:      "A manager.",
					Meta:     []tqlgen.MetaSpec{{Key: "owner", Value: "hr"}},
					Plays:    []tqlgen.PlaysSpec{{Relation: "employment", Role: "employee"}},
					Owns:     []tqlgen.OwnsSpec{{Attribute: "name", Key: true}},
				},
			},
			Relations: []tqlgen.RelationSpec{
				{Name: "base-rel", Abstract: true},
				{
					Name:    "employment",
					Parent:  "base-rel",
					Doc:     "An employment.",
					Relates: []tqlgen.RelatesSpec{{Role: "employee", Card: "0..2"}},
					Owns:    []tqlgen.OwnsSpec{{Attribute: "name"}},
				},
			},
		}, &tqlgen.ParsedSchema{})
		for _, q := range diff.Plan().Queries {
			assertTypeQL(t, "subtype define query", q, "")
		}
	})
}

// TestTypeQLSyntax_MigrationStateQueries validates the queries the diff-based
// migration state tracker emits, including the record insert that executes
// inside the same schema transaction as the plan (issue #55).
func TestTypeQLSyntax_MigrationStateQueries(t *testing.T) {
	tx := &mockTx{responses: [][]map[string]any{{{"count": 0}}}}
	state := NewMigrationState(NewDatabase(&mockConn{txs: []*mockTx{tx}}, "test"))
	if _, err := state.IsApplied(t.Context(), `a"b\c`); err != nil {
		t.Fatal(err)
	}
	assertTypeQL(t, "migration lookup", tx.queries[0], "")
	assertTypeQL(t, "migration tracking schema", migrationSchemaSQL, "")
	assertTypeQL(t, "migration record insert", recordQuery("abc123", `add 1 attribute(s): "quoted"`), "")
}

func TestTypeQLSyntax_NativeRenameStatements(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "entity forward", query: RenameEntity("old-person", "person").ToTypeQL()},
		{name: "entity rollback", query: RenameEntity("old-person", "person").RollbackTypeQL()},
		{name: "relation forward", query: RenameRelation("old-employment", "employment").ToTypeQL()},
		{name: "relation rollback", query: RenameRelation("old-employment", "employment").RollbackTypeQL()},
		{name: "attribute forward", query: RenameAttributeType("old-email", "email").ToTypeQL()},
		{name: "attribute rollback", query: RenameAttributeType("old-email", "email").RollbackTypeQL()},
		{name: "role forward", query: RenameRole("employment", "old-employee", "employee").ToTypeQL()},
		{name: "role rollback", query: RenameRole("employment", "old-employee", "employee").RollbackTypeQL()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertTypeQL(t, tt.name, tt.query, "")
		})
	}
}

func TestTypeQLSyntax_AggregatesAndFunctions(t *testing.T) {
	registerTestTypes(t)
	q, tx, _ := boundTxFixture(t, nil)
	var specs []AggregateSpec
	for _, fn := range []string{"sum", "avg", "min", "max", "median", "std", "variance", "count"} {
		specs = append(specs, AggregateSpec{Fn: fn, Attr: "age"})
	}
	if _, err := q.Query().Filter(Gt("age", 10)).Aggregate(t.Context(), specs...); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Query().GroupBy("name").Aggregate(t.Context(), specs...); err != nil {
		t.Fatal(err)
	}
	for _, query := range tx.queries {
		assertTypeQL(t, "aggregate", query, "")
	}
	assertTypeQL(t, "function", NewFunctionQuery(q.db, "get_user_score").Arg("Alice").Arg(42).Build(), "")
}

func TestTypeQLSyntax_FunctionIdentifiers(t *testing.T) {
	for _, name := range []string{"café", "平均", "_name", "std::math::log10", "std :: math :: abs"} {
		tx := &mockTx{}
		db := NewDatabase(&mockConn{txs: []*mockTx{tx}}, "test")
		if _, err := NewFunctionQuery(db, name).Arg(1).Execute(t.Context()); err != nil {
			t.Fatal(err)
		}
		assertTypeQL(t, name, tx.queries[0], "")
	}
}

func TestTypeQLSyntax_PolymorphicSiblingCardinality(t *testing.T) {
	type scoreRoot struct {
		BaseEntity `typedb:"abstract"`
	}
	type oneScore struct {
		BaseEntity `typedb:"sub:score-root"`
		Score      int `typedb:"score"`
	}
	type scoreGroup struct {
		BaseEntity `typedb:"abstract,sub:score-root"`
	}
	type severalScores struct {
		BaseEntity `typedb:"sub:score-group"`
		Scores     []int `typedb:"score"`
	}
	ClearRegistry()
	defer ClearRegistry()
	MustRegister[scoreRoot]()
	MustRegister[oneScore]()
	MustRegister[scoreGroup]()
	MustRegister[severalScores]()
	tx := &mockTx{responses: [][]map[string]any{
		{{"_type": "one-score", "score": []any{map[string]any{"value": 7}}}},
		{{"_type": "several-scores", "score": []any{3, 4}}},
		{{"_type": "one-score", "score": []any{}}},
		{{"_type": "one-score", "score": []any{3, 4}}},
	}}
	mgr := MustNewManager[scoreRoot](NewDatabase(&mockConn{txs: []*mockTx{tx, tx, tx, tx}}, "test"))
	get := func() (any, error) {
		item, _, err := mgr.GetByIIDPolymorphicAny(t.Context(), "0x01")
		return item, err
	}
	if item, err := get(); err != nil || item.(*oneScore).Score != 7 {
		t.Fatalf("scalar: %#v %v", item, err)
	}
	assertTypeQL(t, "mixed cardinality", tx.queries[0], "")
	assertContains(t, tx.queries[0], `"score": [$e.score]`)
	if item, err := get(); err != nil || len(item.(*severalScores).Scores) != 2 {
		t.Fatalf("list: %#v %v", item, err)
	}
	if item, err := get(); err != nil || item.(*oneScore).Score != 0 {
		t.Fatalf("absent: %#v %v", item, err)
	}
	if _, err := get(); err == nil {
		t.Fatal("multiple values silently assigned to a scalar")
	}
}
