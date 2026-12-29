//go:build integration && cgo && typedb

package ast_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CaliLuke/go-typeql/v3/ast"
	"github.com/CaliLuke/go-typeql/v3/driver"
	"github.com/CaliLuke/go-typeql/v3/gotype"
)

// Test models
type Person struct {
	gotype.BaseEntity
	Name  string `typedb:"name,key"`
	Email string `typedb:"email,unique"`
}

type Company struct {
	gotype.BaseEntity
	Name string `typedb:"name,key"`
}

type Employment struct {
	gotype.BaseRelation
	Employee *Person  `typedb:"role:employee"`
	Employer *Company `typedb:"role:employer"`
}

func dbAddress() string {
	if addr := os.Getenv("TEST_DB_ADDRESS"); addr != "" {
		return addr
	}
	return "localhost:1729"
}

func setupTestDB(t *testing.T) *driver.Transaction {
	t.Helper()

	addr := dbAddress()
	drv, err := driver.Open(addr, "admin", "password")
	if err != nil {
		t.Skipf("TypeDB not available at %s: %v", addr, err)
	}

	t.Cleanup(drv.Close)

	dbName := fmt.Sprintf("go_ast_integ_%d", time.Now().UnixNano())
	dbm := drv.Databases()
	if err := dbm.Create(dbName); err != nil {
		t.Fatalf("creating test database: %v", err)
	}

	t.Cleanup(func() {
		if err := dbm.Delete(dbName); err != nil {
			t.Errorf("delete database: %v", err)
		}
	})
	gotype.ClearRegistry()
	t.Cleanup(gotype.ClearRegistry)
	for _, register := range []func() error{gotype.Register[Person], gotype.Register[Company], gotype.Register[Employment]} {
		if err := register(); err != nil {
			t.Fatal(err)
		}
	}

	commit := func(kind driver.TransactionType, query string) {
		t.Helper()
		tx, err := drv.Transaction(dbName, kind)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		if _, err := tx.Query(query); err != nil {
			t.Fatalf("query failed: %v\n%s", err, query)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	commit(driver.Schema, gotype.GenerateSchema())
	commit(driver.Write, `
		insert
		$alice isa person, has name "Alice", has email "alice@test.com";
		$bob isa person, has name "Bob", has email "bob@test.com";
		$acme isa company, has name "Acme Corp";
		(employee: $alice, employer: $acme) isa employment;
	`)

	tx, err := drv.Transaction(dbName, driver.Read)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func TestTypelessRelation(t *testing.T) {
	tx := setupTestDB(t)
	roles := []ast.RolePlayer{ast.Role("employee", "$alice"), ast.Role("employer", "$other")}
	links := []ast.RolePlayer{ast.Role("links", "$alice"), ast.Role("links", "$other")}
	tests := []struct {
		name        string
		pattern     ast.Pattern
		wantCompile string
	}{
		{"typeless relation", ast.Relation("$r", "", roles), "$r (employee: $alice, employer: $other)"},
		{"typed relation", ast.Relation("$r", "employment", roles), "$r isa employment (employee: $alice, employer: $other)"},
		{"typeless links", ast.Relation("$r", "", links), "$r, links ($alice), links ($other)"},
		{"anonymous links", ast.Relation("", "employment", links), "$_ isa employment, links ($alice), links ($other)"},
		{"unlabeled roles", ast.Relation("$r", "employment", []ast.RolePlayer{ast.Role("", "$alice"), ast.Role("", "$other")}), "$r isa employment ($alice, $other)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := (&ast.Compiler{}).Compile(ast.Match(
				ast.Entity("$alice", "person", ast.Has("name", "$n")),
				ast.AttributePattern{Variable: "$n", TypeName: "name", Value: ast.Str("Alice")},
				ast.Entity("$other", "company"),
				tt.pattern,
			))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(query, tt.wantCompile) {
				t.Errorf("expected %q in query:\n%s", tt.wantCompile, query)
			}
			rows, err := tx.Query(query)
			if err != nil {
				t.Fatalf("query failed: %v\n%s", err, query)
			}
			if len(rows) != 1 {
				t.Fatalf("expected one employment, got %v", rows)
			}
		})
	}
}

func TestTypelessRelationDiscovery(t *testing.T) {
	tx := setupTestDB(t)
	query, err := (&ast.Compiler{}).CompileBatch([]ast.QueryNode{
		ast.Match(
			ast.Entity("$alice", "person", ast.Has("name", ast.Str("Alice"))),
			ast.Relation("$r", "", []ast.RolePlayer{ast.Role("employee", "$alice")}),
		),
		ast.ReduceClause{Assignments: []ast.ReduceAssignment{{Variable: "$count", Expression: "count($r)"}}},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	results, err := tx.Query(query)
	if err != nil {
		t.Fatalf("query failed: %v\n%s", err, query)
	}
	if len(results) != 1 {
		t.Fatalf("expected one count, got %v", results)
	}
	switch count := results[0]["count"]; count {
	case 1, int64(1), float64(1):
	default:
		t.Fatalf("expected one relation, got %v (%T)", count, count)
	}
}
