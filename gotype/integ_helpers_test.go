//go:build integration && cgo && typedb

package gotype_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CaliLuke/go-typeql/v3/driver"
	"github.com/CaliLuke/go-typeql/v3/gotype"
	"github.com/CaliLuke/go-typeql/v3/internal/perftrace/otelperf"
)

// ---------------------------------------------------------------------------
// Test models (additional beyond Person/Company/Employment in integration_test.go)
// ---------------------------------------------------------------------------

// Profile has all optional fields (pointers) except the key.
type Profile struct {
	gotype.BaseEntity
	Username string   `typedb:"username,key"`
	Bio      *string  `typedb:"bio,card=0..1"`
	Score    *float64 `typedb:"score,card=0..1"`
	Active   *bool    `typedb:"active,card=0..1"`
	Level    *int     `typedb:"level,card=0..1"`
}

// TypeTest exercises every supported value type.
type TypeTest struct {
	gotype.BaseEntity
	TagName  string  `typedb:"tag-name,key"`
	IntVal   int     `typedb:"int-val"`
	FloatVal float64 `typedb:"float-val"`
	BoolVal  bool    `typedb:"bool-val"`
	StrVal   string  `typedb:"str-val"`
}

// Friendship is a self-referencing relation (person <-> person).
type Friendship struct {
	gotype.BaseRelation
	Friend1 *Person `typedb:"role:friend1"`
	Friend2 *Person `typedb:"role:friend2"`
	Since   string  `typedb:"since"`
}

// Membership is a relation with multiple attributes.
type Membership struct {
	gotype.BaseRelation
	Member *Person  `typedb:"role:member"`
	Group  *Company `typedb:"role:group"`
	Title  string   `typedb:"title"`
	Active *bool    `typedb:"membership-active,card=0..1"`
}

// ---------------------------------------------------------------------------
// Driver adapter: bridges driver.Driver -> gotype.Conn
// ---------------------------------------------------------------------------

// driverAdapter wraps a *driver.Driver to satisfy gotype.Conn.
type driverAdapter struct {
	drv *driver.Driver
}

func (a *driverAdapter) Transaction(dbName string, txType int) (gotype.Tx, error) {
	tx, err := a.drv.Transaction(dbName, driver.TransactionType(txType))
	if err != nil {
		return nil, err
	}
	return tx, nil
}

// TransactionContext passes ctx to the driver, so the transaction's spans
// have the calling operation as their parent when tracing is on.
func (a *driverAdapter) TransactionContext(ctx context.Context, dbName string, txType int) (gotype.Tx, error) {
	tx, err := a.drv.TransactionWithContextAndOptions(ctx, dbName, driver.TransactionType(txType), nil)
	if err != nil {
		return nil, err
	}
	return tx, nil
}

func (a *driverAdapter) Schema(dbName string) (string, error) {
	return a.drv.Databases().Schema(dbName)
}

func (a *driverAdapter) DatabaseCreate(name string) error {
	return a.drv.Databases().Create(name)
}

func (a *driverAdapter) DatabaseDelete(name string) error {
	return a.drv.Databases().Delete(name)
}

func (a *driverAdapter) DatabaseContains(name string) (bool, error) {
	return a.drv.Databases().Contains(name)
}

func (a *driverAdapter) DatabaseAll() ([]string, error) {
	return a.drv.Databases().All()
}

func (a *driverAdapter) Close() {
	a.drv.Close()
}

func (a *driverAdapter) IsOpen() bool {
	return a.drv.IsOpen()
}

// ---------------------------------------------------------------------------
// Shared constants and helpers
// ---------------------------------------------------------------------------

func dbAddress() string {
	if addr := os.Getenv("TEST_DB_ADDRESS"); addr != "" {
		return addr
	}
	return "localhost:1729"
}

// ---------------------------------------------------------------------------
// Flexible DB setup helper
// ---------------------------------------------------------------------------

// setupTestDBWith creates a fresh TypeDB database scoped to the test name,
// registers the models, applies the generated schema, and
// returns a *gotype.Database. Cleanup (DB deletion + driver close) is
// handled via t.Cleanup.
func setupTestDBWith(t *testing.T, registrations ...func() error) *gotype.Database {
	t.Helper()
	endTrace := otelperf.StartTest(t.Name())
	t.Cleanup(func() { endTrace(t.Failed()) })

	gotype.ClearRegistry()
	for _, register := range registrations {
		if err := register(); err != nil {
			t.Fatal(err)
		}
	}
	addr := dbAddress()
	drv, err := driver.Open(addr, "admin", "password")
	if err != nil {
		if os.Getenv("TEST_DB_ADDRESS") != "" {
			t.Fatalf("cannot open configured TypeDB at %s: %v", addr, err)
		}
		t.Skipf("TypeDB not available at %s: %v", addr, err)
	}
	t.Cleanup(drv.Close)
	conn := &driverAdapter{drv: drv}
	sanitized := strings.NewReplacer("/", "_", " ", "_", ".", "_").Replace(t.Name())
	dbName := fmt.Sprintf("go_integ_%.36s_%016x", strings.ToLower(sanitized), rand.Uint64())
	if err := conn.DatabaseCreate(dbName); err != nil {
		t.Fatalf("creating test database: %v", err)
	}
	t.Cleanup(func() {
		// The last read can still own a native handle after Close returns.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := driver.WaitForPendingCloses(ctx); err != nil {
			t.Errorf("drain transactions for %s: %v", dbName, err)
		}
		if err := conn.DatabaseDelete(dbName); err != nil {
			t.Errorf("delete test database %s: %v", dbName, err)
		}
	})
	db := gotype.NewDatabase(conn, dbName)
	schema := gotype.GenerateSchema()
	if err := db.ExecuteSchema(t.Context(), schema); err != nil {
		t.Fatalf("defining schema: %v\nschema:\n%s", err, schema)
	}
	return db
}

// setupTestDBDefault sets up Person + Company + Employment (the default model set).
func setupTestDBDefault(t *testing.T) *gotype.Database {
	return setupTestDBWith(t, gotype.Register[Person], gotype.Register[Company], gotype.Register[Employment])
}

func seedPersons(t *testing.T, ctx context.Context, mgr *gotype.Manager[Person]) []*Person {
	t.Helper()
	persons := []*Person{
		{Name: "Alice", Email: "alice@example.com", Age: new(30)},
		{Name: "Bob", Email: "bob@example.com", Age: new(25)},
		{Name: "Charlie", Email: "charlie@example.com", Age: new(35)},
		{Name: "Diana", Email: "diana@example.com", Age: new(28)},
		{Name: "Eve", Email: "eve@example.com", Age: nil},
	}
	if err := mgr.InsertMany(ctx, persons); err != nil {
		t.Fatalf("seedPersons InsertMany failed: %v", err)
	}
	return persons
}

// getSchemaString retrieves the current schema from the database via the driver.
func getSchemaString(t *testing.T, addr, dbName string) string {
	t.Helper()
	drv, err := driver.Open(addr, "admin", "password")
	if err != nil {
		t.Skipf("TypeDB not available: %v", err)
	}
	defer drv.Close()

	conn := &driverAdapter{drv: drv}
	schema, err := conn.Schema(dbName)
	if err != nil {
		t.Fatalf("getting schema: %v", err)
	}
	return schema
}
