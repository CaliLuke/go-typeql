---
name: go-typeql
description: Use the go-typeql Go ORM for TypeDB 3.x. Covers defining entities, relations, and attributes via struct tags, CRUD operations with Manager[T], query builder with filters, schema generation, migration, and code generation with tqlgen. Use when working with TypeDB in Go projects.
---

# go-typeql: Go ORM for TypeDB 3.x

go-typeql is a struct-tag driven ORM for TypeDB that provides type-safe abstractions over TypeQL. It wraps the Rust TypeDB driver via CGo FFI, but the ORM packages (`gotype/`, `ast/`, `tqlgen/`) compile and test without CGo.

The driver targets TypeDB server 3.14.2 (`typedb-driver` 3.14.0, `typeql` 3.14.0).

Version 3 uses `github.com/CaliLuke/go-typeql/v3`. See [the v3 migration guide](UPGRADING_V3.md) for the import, filter, and `Computed` changes.

## Quick Start

```go
import "github.com/CaliLuke/go-typeql/v3/gotype"

// 1. Define models with struct tags
type Person struct {
    gotype.BaseEntity
    Name  string `typedb:"name,key"`
    Email string `typedb:"email,unique"`
    Age   *int   `typedb:"age"`
}

type Company struct {
    gotype.BaseEntity
    Name string `typedb:"name,key"`
}

type Employment struct {
    gotype.BaseRelation
    Employee *Person  `typedb:"role:employee"`
    Employer *Company `typedb:"role:employer"`
    StartDate *string `typedb:"start-date"`
}

// 2. Register models
gotype.MustRegister[Person]()
gotype.MustRegister[Company]()
gotype.MustRegister[Employment]()

// 3. Connect and set up database
db := gotype.NewDatabase(conn, "mydb")
defer db.Close()

// 4. Apply schema
ctx := context.Background()
schema := gotype.GenerateSchema()
db.ExecuteSchema(ctx, schema)

// 5. CRUD operations
persons := gotype.MustNewManager[Person](db)
persons.Insert(ctx, &Person{Name: "Alice", Email: "alice@example.com"})

results, _ := persons.Query().Filter(gotype.Eq("name", "Alice")).Execute(ctx)
```

---

## Defining Models

### Entities

Embed `gotype.BaseEntity` and use `typedb` struct tags to map fields to TypeDB attributes.

```go
type Person struct {
    gotype.BaseEntity
    // Key attribute (required, unique identifier)
    Name string `typedb:"name,key"`

    // Unique attribute
    Email string `typedb:"email,unique"`

    // Optional attribute (pointer = nullable)
    Age *int `typedb:"age"`

    // Multi-valued attribute with cardinality
    Tags []string `typedb:"tag,card=0.."`

    // Cardinality with bounds
    Phones []string `typedb:"phone,card=1..3"`
}

// Abstract entity (use type: override for TypeDB name)
type Artifact struct {
    gotype.BaseEntity
    _ byte `typedb:"type:artifact,abstract"`
    Name string `typedb:"name,key"`
}

// Inherited entity (Go embedding = TypeDB subtyping)
type Document struct {
    Artifact
    Content string `typedb:"content"`
}
```

### Relations

Embed `gotype.BaseRelation` and use `role:` tags for role players.

```go
type Employment struct {
    gotype.BaseRelation
    Employee *Person  `typedb:"role:employee"`
    Employer *Company `typedb:"role:employer"`

    // Relations can own attributes
    StartDate *string `typedb:"start-date"`
    EndDate   *string `typedb:"end-date"`
}

// Relation with multi-player roles
type IsSimilarTo struct {
    gotype.BaseRelation
    Memory1 *Memory `typedb:"role:similar-memory"`
    Memory2 *Memory `typedb:"role:similar-memory"`
}
```

### Struct Tags Reference

| Tag                      | TypeQL                 | Meaning                            |
| ------------------------ | ---------------------- | ---------------------------------- |
| `typedb:"name"`          | `has name`             | Attribute named "name"             |
| `typedb:"name,key"`      | `owns name @key`       | Key attribute (unique identifier)  |
| `typedb:"email,unique"`  | `owns email @unique`   | Unique constraint                  |
| `typedb:"age,card=0..1"` | `owns age @card(0..1)` | Optional with explicit cardinality |
| `typedb:"tag,card=0.."`  | `owns tag @card(0..)`  | Zero or more                       |
| `typedb:"role:employee"` | `relates employee`     | Role player in a relation          |
| `typedb:"type:my-type"`  | N/A                    | Override the TypeDB type name      |
| `typedb:"sub:parent"`    | `sub parent`           | Explicit supertype declaration     |
| `typedb:"abstract"`      | `@abstract`            | Abstract type                      |
| `typedb:"price,value:decimal"` | `value decimal`  | Fixed-point decimal attribute      |
| `typedb:"-"`             | N/A                    | Skip field                         |

**Decimal attributes:** `value:decimal` registers the attribute as TypeDB `decimal`
instead of the Go-type default. Allowed Go carriers: `float64`/`float32` (idiomatic,
lossy for non-representable fractions) and `string` (exact — hydrated digits verbatim,
e.g. `"0.1"`). Writes emit `dec`-suffixed literals (`99.99dec`); reads strip the
server's `dec` suffix automatically. Filters compare with double literals, so exact
equality on non-representable fractions can miss — prefer range comparisons there.

Type-level options (`abstract`, `type:`, `sub:`) may sit on the embedded base field
(``gotype.BaseEntity `typedb:"abstract"` ``) or a blank `_ byte` field. Registration
validates tags strictly: options without an attribute name, unsupported field types,
duplicate/conflicting attribute value types, bad role names, and inverted `card=`
ranges all return an error from `Register` instead of emitting broken TypeQL later.

### Naming Convention

Go struct names are automatically converted to kebab-case for TypeDB type names:

- `UserAccount` becomes `user-account`
- `MigratedPerson` becomes `migrated-person`
- Acronyms stay together: `IAMUser` becomes `iam-user`, `HTTPServer` becomes `http-server`

Any hand-written TypeQL must use the kebab-case form, not the Go name.
Go type names that differ only by case (`ABTest` vs `AbTest`) conflict and fail registration.

---

## Registry

All model types must be registered before use. The registry is global and thread-safe.

```go
// Register with error handling
err := gotype.Register[Person]()

// Register with panic on error (for init)
gotype.MustRegister[Person]()

// Lookup by TypeDB name
info, ok := gotype.Lookup("person")

// Lookup by Go type
info, ok := gotype.LookupType(reflect.TypeOf(Person{}))

// Get all registered types
allTypes := gotype.RegisteredTypes()

// Get subtypes of a parent type
subtypes := gotype.SubtypesOf("artifact")
```

**Important for tests**: The registry is global and shared across tests. Always call `gotype.ClearRegistry()` and re-register needed types at the start of each test.

```go
func TestSomething(t *testing.T) {
    gotype.ClearRegistry()
    gotype.MustRegister[Person]()
    // ... test code
}
```

---

## CRUD Operations

### Manager[T]

`Manager[T]` is the generic CRUD entry point. Create one per model type.

```go
db := gotype.NewDatabase(conn, "mydb")
persons := gotype.MustNewManager[Person](db)
```

### Insert

```go
ctx := context.Background()

// Insert single instance (IID is populated on success)
alice := &Person{Name: "Alice", Email: "alice@example.com"}
err := persons.Insert(ctx, alice)
// alice.GetIID() is now set

// Insert multiple in a single transaction
err = persons.InsertMany(ctx, []*Person{
    {Name: "Bob", Email: "bob@example.com"},
    {Name: "Carol", Email: "carol@example.com"},
})
```

### Get / All

```go
// Get all instances
all, err := persons.All(ctx)

// Get with attribute filters
results, err := persons.Get(ctx, map[string]any{"name": "Alice"})

// Get exactly one match (*NotFoundError / *NotUniqueError otherwise)
person, err := persons.GetOne(ctx, map[string]any{"name": "Alice"})

// Get by internal ID
person, err := persons.GetByIID(ctx, "0x1e00000000000000000123")

// Get with role players populated (for relations)
emps := gotype.MustNewManager[Employment](db)
results, err := emps.GetWithRoles(ctx, nil)
```

### Update

```go
// Update a fetched instance (must have IID)
alice.Age = intPtr(31)
err := persons.Update(ctx, alice)

// Update multiple instances
err = persons.UpdateMany(ctx, []*Person{alice, bob})
```

### Delete

```go
// Delete by IID
err := persons.Delete(ctx, alice)

// Strict delete (errors if instance doesn't exist)
err = persons.Delete(ctx, alice, gotype.WithStrict())

// Delete multiple
err = persons.DeleteMany(ctx, []*Person{alice, bob})
```

### Put (Upsert)

```go
// Insert or update by key
err := persons.Put(ctx, &Person{Name: "Alice", Email: "newalice@example.com"})

// Put multiple
err := persons.PutMany(ctx, []*Person{...})
```

---

## Query Builder

The query builder provides a chainable API for constructing TypeDB queries.

```go
persons := gotype.MustNewManager[Person](db)
q := persons.Query()
```

### Filters

```go
// Equality
q.Filter(gotype.Eq("name", "Alice"))

// Comparison
q.Filter(gotype.Gt("age", 18))
q.Filter(gotype.Gte("age", 18))
q.Filter(gotype.Lt("age", 65))
q.Filter(gotype.Lte("age", 65))
q.Filter(gotype.Neq("status", "inactive"))

// String operations
q.Filter(gotype.Contains("name", "Ali"))       // literal substring
q.Filter(gotype.Like("name", "^A.*"))          // regex
q.Filter(gotype.Startswith("name", "Al"))      // literal prefix (regex metacharacters escaped)
q.Filter(gotype.Regex("email", ".*@example\\.com"))

// Set membership (empty In matches nothing; empty NotIn matches everything)
q.Filter(gotype.In("status", []any{"active", "pending"}))
q.Filter(gotype.NotIn("role", []any{"admin", "superuser"}))

// Range (inclusive)
q.Filter(gotype.Range("age", 18, 65))

// Existence
q.Filter(gotype.HasAttr("email"))
q.Filter(gotype.NotHasAttr("deleted-at"))

// By internal ID
q.Filter(gotype.ByIID("0x1e00000000000000000123"))
```

### Boolean Combinators

```go
// AND (multiple Filter calls are implicitly ANDed)
q.Filter(gotype.Gte("age", 18)).Filter(gotype.Lt("age", 65))

// Explicit AND
q.Filter(gotype.And(gotype.Eq("name", "Alice"), gotype.Gt("age", 25)))

// OR
q.Filter(gotype.Or(
    gotype.Eq("name", "Alice"),
    gotype.Eq("name", "Bob"),
))

// NOT
q.Filter(gotype.Not(gotype.Eq("status", "inactive")))
```

Each `or {}` branch and `not {}` body is a child scope: it binds its own variables, and
only the queried instance (or an enclosing role player) crosses into it. The compiler
allocates every variable, so filters never collide, and the same filter tree always gives
the same TypeQL text. The `Filter` interface is sealed; compose the built-in filters.

Computed filters take typed expressions:

```go
q.Filter(gotype.Computed(gotype.Mul(gotype.Attr("price"), gotype.Attr("quantity")), ">", 100))
```

The expression constructors are `Attr`, `Literal`, `Add`, `Sub`, `Mul`, `Div`, `Mod`, `Pow`, and the built-in functions `Abs`, `Ceil`, `Floor`, `Round`, `Log10`, `Length`, `Max`, and `Min`. The built-ins emit fully qualified names (`std::math::abs`, `std::string::len`). They need TypeDB server 3.13.6 or later.

### Role Player Filters

Filter relations by properties of their role players:

```go
emps := gotype.MustNewManager[Employment](db)
q := emps.Query()
q.Filter(gotype.RolePlayer("employee", gotype.Eq("name", "Alice")))
```

### Sorting, Pagination

```go
q.OrderAsc("name")
q.OrderDesc("age")
q.Limit(10)
q.Offset(20)
```

### Executing Queries

```go
// Get all results
results, err := q.Execute(ctx)  // or q.All(ctx)

// Get first result (does not mutate the builder)
first, err := q.First(ctx)

// Count distinct matching entities (multi-valued attributes don't inflate the count)
count, err := q.Count(ctx)

// Check existence
exists, err := q.Exists(ctx)

// Delete matching instances
deleted, err := q.Delete(ctx)
```

### Bulk Updates

```go
// Update all matching instances with a function
updated, err := q.UpdateWith(ctx, func(p *Person) {
    age := *p.Age + 1
    p.Age = &age
})

// Bulk attribute update (set values on all matches)
count, err := q.Update(ctx, map[string]any{"status": "archived"})
```

### Aggregations

```go
q := persons.Query()

// Single aggregation
avg, err := q.Avg("age").Execute(ctx)
sum, err := q.Sum("score").Execute(ctx)
minAge, err := q.Min("age").Execute(ctx)
maxAge, err := q.Max("age").Execute(ctx)
med, err := q.Median("age").Execute(ctx)
std, err := q.Std("score").Execute(ctx)
v, err := q.Variance("score").Execute(ctx)

// Multiple aggregations in one query
results, err := q.Aggregate(ctx,
    gotype.AggregateSpec{Attr: "age", Fn: "mean"},
    gotype.AggregateSpec{Attr: "score", Fn: "sum"},
)
// results["mean_age"], results["sum_score"]

// Group by
grouped, err := q.GroupBy("department").Aggregate(ctx,
    gotype.AggregateSpec{Attr: "salary", Fn: "mean"},
)
// grouped["Engineering"]["mean_salary"]
```

**Note**: TypeDB uses `mean` not `avg` for average aggregation. The `q.Avg()` method maps to `mean` internally.

---

## Transactions

### Automatic Transactions

By default, each Manager operation opens and commits its own transaction:

```go
persons.Insert(ctx, alice)  // opens write tx, inserts, commits
persons.All(ctx)            // opens read tx, fetches, closes
```

### Explicit Transaction Context

For multiple operations in a single transaction:

```go
tc, err := db.Begin(gotype.WriteTransaction)
if err != nil {
    return err
}
defer tc.Close()

personMgr := gotype.MustNewManagerWithTx[Person](tc)
companyMgr := gotype.MustNewManagerWithTx[Company](tc)

personMgr.Insert(ctx, &Person{Name: "Alice"})
companyMgr.Insert(ctx, &Company{Name: "Acme"})

err = tc.Commit() // or tc.Rollback()
```

### Raw Queries

```go
// Read query
results, err := db.ExecuteRead(ctx, `
    match $p isa person, has name $n;
    fetch { "name": $n };
`)

// Write query
results, err := db.ExecuteWrite(ctx, `
    insert $p isa person, has name "Alice";
`)

// Schema query
err := db.ExecuteSchema(ctx, `
    define
    attribute nickname, value string;
    entity person, owns nickname;
`)
```

### Function Queries

```go
rows, err := gotype.NewFunctionQuery(db, "get_user_score").Arg("Alice").Arg(42).Execute(ctx)
// Query: match let $result = get_user_score("Alice", 42); select $result;
// rows[0]["result"] holds the value.
```

`FunctionQuery` calls a schema function or a fully qualified built-in function (`"std::math::log10"`). It supports only functions that return a single value. `ArgRaw` takes a constant TypeQL expression such as `"2 + 3"`. A variable such as `$x` is not bound, and the server rejects the query. For a function that returns a stream or a tuple, write the query and use `db.ExecuteRead`.

---

## Concurrency

- Share one `*driver.Driver` across goroutines. One driver runs separate transactions concurrently.
- Do not share one transaction across goroutines for parallel work. The native handle is single-threaded, so the calls run one at a time. A call during an active stream returns `driver.ErrTransactionBusy`.
- Unbound `Manager` operations open their own transaction, so concurrent callers do not share a handle.

Two `driver.DriverOptions` fields control the parallelism of one driver:

| Field | Default | Effect |
| --- | --- | --- |
| `MaxNativeTransactions` | 16 | Limit for transactions that are open or wait for native cleanup. A new transaction waits for a free slot. Negative disables the limit. |
| `CloseWorkers` | 8 | Goroutines that run the native closes after `Close`. `MaxNativeTransactions` caps the value. |
| `DropReadClose` | false | Drop read transactions on `Close` instead of a checked close. The slot returns at once, but the server can then have more live transactions. |

```go
drv, err := driver.OpenWithOptions(addr, user, password, driver.DriverOptions{
    MaxNativeTransactions: 32, // more concurrent callers than 16
    CloseWorkers:          16,
})
```

- `Close` returns immediately, but the slot stays taken until the native close completes. Each close waits for one server round trip.
- If callers wait in transaction open, the driver is at its limit. `drv.CleanupStats()` shows `NativeInUse`, `NativeCapacity`, and `Queued`.
- If the wait for a slot must be cancellable, open with `drv.TransactionWithContextAndOptions(ctx, db, kind, nil)`.
- `CloseChecked` waits for the native close and returns its error. It does not use a close worker.
- Before the process exits, call `driver.WaitForPendingCloses(ctx)` to drain the queued closes.
- A `gotype.ConnPool` (`NewDatabaseWithPool`) limits concurrency. It does not add throughput: a pool of one runs one transaction at a time. Use it for an intentional cap or for connection isolation.
- Do not raise `MaxNativeTransactions` or set `DropReadClose` without a measurement. Both can make a loaded server slower: 64 slots gave about half the throughput of 16.
- Measure before you change the defaults. See `docs/PERFORMANCE_TRACING.md` in the repository for the traced concurrent workload.

## Database Management

```go
// Create a database
err := conn.DatabaseCreate("mydb")

// Check existence
exists, err := conn.DatabaseContains("mydb")

// Delete a database
err := conn.DatabaseDelete("mydb")

// List all databases
names, err := conn.DatabaseAll()

// Convenience: ensure database exists (create if not)
created, err := gotype.EnsureDatabase(ctx, conn, "mydb")
```

---

## Schema Generation

Generate TypeQL schema from registered Go models:

```go
gotype.MustRegister[Person]()
gotype.MustRegister[Company]()
gotype.MustRegister[Employment]()

schema := gotype.GenerateSchema()
// Returns a complete "define ..." TypeQL string

// Apply to database
err := db.ExecuteSchema(ctx, schema)

// Generate for a single model
info, _ := gotype.LookupType(reflect.TypeOf(Person{}))
schema := gotype.GenerateSchemaFor(info)
```

---

## Schema Migration

Diff Go models against a live database and apply changes:

```go
// Migrate diffs registered models against the live DB and applies changes.
// Returns the diff describing what was changed.
diff, err := gotype.Migrate(ctx, db)

// Inspect what changed
fmt.Println(diff.Summary())
// "add 2 attribute(s): nickname, phone; add 1 entity type(s)"

// For new databases with no existing schema:
err = gotype.MigrateFromEmpty(ctx, db)
```

The `SchemaDiff` struct contains:

- `AddAttributes` / `AddEntities` / `AddRelations` -- new types
- `AddOwns` / `AddRelates` / `AddPlays` -- new capabilities on existing types
- `ModifyOwns` -- in-place `redefine`s (explicit `@card` changes)
- `RemoveOwns` / `RemoveTypes` / `RemoveAttributes` -- destructive (need `WithForce`)
- `Unsupported` -- detected but not automatable (value-type changes, `@key`/`@unique`
  toggles, supertype/abstractness changes); check `HasBreakingChanges()`

Only additive changes are applied automatically; destructive changes need
`SyncSchema(ctx, db, WithForce())`. All migration paths execute in a single schema
transaction (atomic — no partial schema states), and the internal migration-tracking
types are protected from removal. TypeDB refuses to undefine types that still have
instances — delete data first.

Preview before applying:

```go
plan, err := gotype.PlanSchema(ctx, db, gotype.WithForce())
// plan.Statements (review), plan.Queries (what would execute atomically)
```

`WithSkipIfExists()` is a bootstrap guard: it skips the sync entirely when the
database already contains user-defined types.

### Native type and role renames

Use an explicit tracked migration for a type or role rename:

```go
migration, err := gotype.RenameMigration(
    "20260812_native_schema_renames",
    gotype.RenameAttributeType("old-email", "email"),
    gotype.RenameEntity("old-person", "person"),
    gotype.RenameRole("old-employment", "old-worker", "worker"),
    gotype.RenameRelation("old-employment", "employment"),
)
if err != nil {
    return err
}

_, err = gotype.RunSequentialMigrations(ctx, db, []gotype.SequentialMigration{migration})
```

Run the role rename before the relation rename.
Rollback uses the reverse order automatically.

Run the explicit rename before you run a schema diff with new-label models.
Do not run old-label models after the rename.
`DiffSchema` does not infer rename pairs.

The old create-only `RenameAttribute` operation was removed.
Use `RenameAttributeType` for a native attribute rename.

---

## Serialization

Convert between Go structs and maps/TypeQL:

```go
// Convert to map
data, err := gotype.ToDict[Person](alice)
// {"name": "Alice", "email": "alice@example.com", "age": 30}

// Create from map
person, err := gotype.FromDict[Person](data)

// Generate insert TypeQL
query, err := gotype.ToInsertQuery[Person](alice)
// "insert $e isa person, has name \"Alice\", has email \"alice@example.com\";"

// Generate match TypeQL
query, err := gotype.ToMatchQuery[Person](alice)
// "match $e isa person, has name \"Alice\";"
```

---

## Polymorphic Queries

Query abstract types to get all subtypes:

```go
type Animal struct {
    gotype.BaseEntity
    _ byte `typedb:"type:animal,abstract"`
    Name string `typedb:"name,key"`
}

type Dog struct {
    Animal
    Breed string `typedb:"breed"`
}

type Cat struct {
    Animal
    Indoor *bool `typedb:"indoor"`
}

gotype.MustRegister[Animal]()
gotype.MustRegister[Dog]()
gotype.MustRegister[Cat]()

animals := gotype.MustNewManager[Animal](db)

// Polymorphic get by IID - returns *Animal and the concrete type label
animal, typeLabel, err := animals.GetByIIDPolymorphic(ctx, someIID)
// typeLabel is "dog" or "cat"

// Get as concrete type (returns any)
instance, typeLabel, err := animals.GetByIIDPolymorphicAny(ctx, someIID)
if dog, ok := instance.(*Dog); ok {
    fmt.Println(dog.Breed)
}
```

---

## Code Generator (tqlgen)

Generate Go structs or a schema registry from existing TypeQL schema files.

### CLI Usage

```bash
# Generate Go structs from TypeQL schema
tqlgen -schema schema.tql -out models_gen.go -pkg models

# Generate schema registry (type constants, parent maps, relation schemas, enum constants)
tqlgen -schema schema.tql -registry -out registry_gen.go -pkg graph

# Generate DTO structs (Out/Create/Patch) for HTTP APIs
tqlgen -schema schema.tql -dto -out dto_gen.go -pkg dto

# All flags
tqlgen -schema <file>     # Required: path to .tql file
       -out <file>        # Output file (default: stdout)
       -pkg <name>        # Package name (default: models)
       -registry          # Generate registry instead of structs
       -dto               # Generate DTO structs (Out/Create/Patch)
       -acronyms          # Go acronym conventions (default: true)
       -skip-abstract     # Skip abstract types (default: true)
       -enums             # Generate @values constants (default: true)
       -inherit           # Accumulate inherited owns (default: true)
       -schema-version <v> # Version string in header
       -id-field <name>   # ID field name in Out DTOs (default: ID)
       -strict-out        # Required fields non-pointer in Out structs
       -skip-relation-out # Skip generating relation Out structs
```

### Programmatic API

```go
import "github.com/CaliLuke/go-typeql/v3/tqlgen"

// Parse a TypeQL schema file
schema, err := tqlgen.ParseSchemaFile("schema.tql")

// Propagate parent owns/plays to children. Returns an error on cyclic
// `sub` declarations (e.g. "inheritance cycle: a -> b -> a").
if err := schema.AccumulateInheritance(); err != nil {
    return err
}

// --- Option A: Generate Go structs ---
cfg := tqlgen.RenderConfig{PackageName: "models", UseAcronyms: true, Enums: true}
err = tqlgen.Render(os.Stdout, schema, cfg)

// --- Option B: Generate schema registry ---
regCfg := tqlgen.RegistryConfig{
    PackageName:  "graph",
    UseAcronyms:  true,
    SkipAbstract: true,
    Enums:        true,
    TypePrefix:   "Type", // entity const prefix (default)
    RelPrefix:    "Rel",  // relation const prefix (default)
    SchemaText:   schemaStr, // optional: enables SchemaHash in output
}
data := tqlgen.BuildRegistryData(schema, regCfg)
err = tqlgen.RenderRegistry(os.Stdout, data)

// --- Annotation extraction ---
// Parses # @key value, # @key(value), # @key from schema comments
raw, _ := os.ReadFile("schema.tql")
annotations := tqlgen.ExtractAnnotations(string(raw))
// annotations["persona"]["prefix"] == "PER"
```

### Registry Output

`BuildRegistryData` produces a `RegistryData` struct containing:

| Field             | Type           | Description                                    |
| ----------------- | -------------- | ---------------------------------------------- |
| EntityConstants   | []TypeConstCtx | `const TypePersona = "persona"`                |
| RelationConstants | []TypeConstCtx | `const RelActs = "acts"`                       |
| Enums             | []EnumCtx      | `const StatusProposed = "proposed"`            |
| EntityParents     | []KVCtx        | `"persona": "artifact"`                        |
| EntityAttributes  | []KVSliceCtx   | `"persona": {"name", "status", ...}` (sorted)  |
| AttrValueTypes    | []KVCtx        | `"name": "string"`                             |
| AttrEnumValues    | []KVSliceCtx   | `"status": {"proposed", "accepted", ...}`      |
| RelationSchema    | []RelSchemaCtx | Roles (N roles) with player types per relation |
| RelationAttrs     | []KVSliceCtx   | Owned attributes per relation                  |
| AllEntityTypes    | []string       | Sorted list of all entity types                |
| AllRelationTypes  | []string       | Sorted list of all relation types              |
| EntityKeys        | []KVSliceCtx   | `"person": {"name"}` — @key attributes         |
| EntityAbstract    | []string       | Abstract entity names                          |
| RelationAbstract  | []string       | Abstract relation names                        |
| RelationParents   | []KVCtx        | `"acts-in": "participation"`                   |
| SchemaHash        | string         | SHA256 prefix of schema source text            |
| AttributeTypes    | []string       | Sorted list of all attribute type names        |

Domain-specific items (display ID prefixes, business-logic defaults, helper functions) should be added by the consumer on top of `RegistryData`.

The registry also generates convenience functions: `GetEntityKeys()`, `IsAbstractEntity()`, `IsAbstractRelation()`, `GetRolePlayers()`, `GetEntityAttributes()`, `GetRelationAttributes()`.

### Features

- Generates Go structs with `BaseEntity`/`BaseRelation` embedding and `typedb:"..."` tags
- Multi-valued attributes (list syntax `owns tag[]` or `@card` allowing >1) become slice
  fields (`[]string`), not scalars
- Full 3.x value-type mapping (`date`/`datetime-tz` → `time.Time`, `duration` →
  `time.Duration`, `decimal` → `float64` with a `value:decimal` tag so gotype registers,
  writes, and hydrates it as TypeDB decimal); unknown value types warn (stderr /
  `RenderConfig.WarnWriter`) before defaulting to string
- `Render` errors when two schema labels map to the same Go name; roles nobody plays are
  emitted as `// TODO` comments instead of undefined Go types
- All output is gofmt-formatted; invalid generated Go is a hard error. `PackageName` is
  required for DTO/registry/leaf-constant rendering
- TypeQL `struct` definitions become plain Go value structs in models AND DTO output
  (`DTOData.Structs`); struct-valued attributes reference the generated struct type, and
  registry JSON-schema mode maps them to `"object"` with per-struct property maps in
  `StructTypeJSONSchema`. `@values` enum names are sanitized (`"n/a"` → `GradeNA`);
  `@regex`/`@range` surface as field comments and as registry
  `AttributeRegex`/`AttributeRange` maps
- Generates string constants from `@values` constraints (`-enums`, on by default)
- Decodes escaped TypeQL string literals in schema annotations, including `\uXXXX` and `\u{...}` forms in `@regex` and `@values`
- Registry mode (`-registry`) outputs type constants, entity/relation maps, role schemas, abstract tracking, key attributes, schema hash
- DTO mode (`-dto`) outputs Out/Create/Patch struct variants for HTTP APIs
- N-role relation support (not limited to binary relations)
- Comment annotations: `# @key value`, `# @key(value)`, `# @key` above type definitions
  (blank lines and plain comments between annotation and definition are allowed)
- Subtypes inherit `owns` and `relates` clauses. Explicit players take priority over
  inherited roles from abstract types. The generator rejects cyclic `sub` declarations.
- Attribute subtyping: `attribute email sub name;` and abstract attributes parse; subtypes
  inherit the parent's value type when they omit a `value` clause
- List syntax: `owns nicknames[]` / `relates members[]` parse and surface as
  `OwnsSpec.IsList` / `RelatesSpec.IsList`; both are consumed by render — list (or
  many-cardinality) ownerships become slice fields and list roles become `[]*Player`
  role fields
- `@range` accepts all operand forms (integer, decimal, string, date/datetime, half-open
  like `@range(0..)`), captured verbatim in `AttributeSpec.RangeOp`
- TypeQL functions (`fun ...`) are parsed by the grammar; definitions after a function
  block are retained (bodies are captured as token lists for signature extraction)
- Configurable constant prefixes (`TypePrefix`, `RelPrefix`)

---

## DTO Generation (tqlgen -dto)

Generate Out/Create/Patch struct variants for HTTP API layers from a TypeQL schema.

### What It Generates

For each non-abstract entity `Foo`:

- `FooOut` — response struct: `ID string`, `Type string`, all attribute fields
- `FooCreate` — create request: required fields non-pointer (`@key`, `@unique`, `@card(1+)`), optional as `*T`
- `FooPatch` — partial update: all fields as `*T` (nil = don't update)

Multi-valued attributes (list syntax or `@card` max > 1) are slices (`[]T`, never
`*[]T` or `**T`) in all DTO variants, including base-struct Patch fields.

For each non-abstract relation `Bar`:

- `BarOut` — response: `ID string`, `Type string`, role player IIDs, owned attributes
- `BarCreate` — request: role player IDs (required), owned attributes

List roles (`relates members[]` or `@card` max > 1) emit `[]string` role IID/ID fields
in relation Out/Create DTOs instead of `*string`/`string`. TypeQL structs are emitted
as plain value structs alongside the DTOs, and struct-valued attribute fields reference
them.

Plus interfaces: `EntityOut`, `EntityCreate`, `EntityPatch`, `RelationOut`, `RelationCreate` with `TypeName() string` method.

### DTO Programmatic API

```go
dtoCfg := tqlgen.DTOConfig{
    PackageName:  "dto",
    UseAcronyms:  true,
    SkipAbstract: true,
    StrictOut:    false, // true = required fields non-pointer in Out
    IDFieldName:  "ID",
    // Optional: exclude specific types
    ExcludeEntities:  []string{"internal-counter"},
    ExcludeRelations: []string{"debug-link"},
    // Optional: skip relation Out structs
    SkipRelationOut: false,
    // Optional: shared base structs for inheritance hierarchies
    BaseStructs: []tqlgen.BaseStructConfig{{
        SourceEntity:   "artifact",
        BaseName:       "BaseArtifact",
        InheritedAttrs: []string{"name", "status"},
    }},
    // Optional: per-field overrides
    EntityFieldOverrides: []tqlgen.EntityFieldOverride{{
        Entity: "person", Field: "email", Variant: "create",
        Required: boolPtr(false), // make email optional in Create
    }},
}
data := tqlgen.BuildDTOData(schema, dtoCfg)
err := tqlgen.RenderDTO(os.Stdout, data)
```

### Base Struct Embedding

When entities inherit from a common parent, use `BaseStructs` to generate shared embedded structs:

```go
// Generates: BaseArtifactOut, BaseArtifactCreate, BaseArtifactPatch
// TaskOut embeds BaseArtifactOut and only declares its own fields
```

---

## Connection Interface

The `Conn` and `Tx` interfaces decouple the ORM from the driver:

```go
// Conn is the interface for a TypeDB connection.
type Conn interface {
    Transaction(dbName string, txType int) (Tx, error)
    Schema(dbName string) (string, error)
    DatabaseCreate(name string) error
    DatabaseDelete(name string) error
    DatabaseContains(name string) (bool, error)
    DatabaseAll() ([]string, error)
    Close()
    IsOpen() bool
}

// Tx is the interface for a TypeDB transaction.
type Tx interface {
    Query(query string) ([]map[string]any, error)
    QueryWithContext(ctx context.Context, query string) ([]map[string]any, error)
    QueryWithRows(query string, rows given.Rows) ([]map[string]any, error)
    QueryWithContextAndRows(ctx context.Context, query string, rows given.Rows) ([]map[string]any, error)
    Commit() error
    Rollback() error
    Close()
    IsOpen() bool
}
```

The `driver/` package provides the real implementation via Rust FFI. For unit tests, use mock implementations.

Cancellation semantics: if the context expires, `Tx.QueryWithContext` and
`Tx.QueryWithContextAndRows` return `ctx.Err()` immediately. The driver then
abandons the transaction, and `Close` does not block. `*driver.GivenRows`
implements `given.Rows`. Driver-specific query options still require a
`*driver.Transaction` and `QueryWithContextAndOptions`.

---

## Testing Patterns

### Mock Tx and Conn

Unit tests use `mockTx` with preset responses consumed in query order, and `mockConn` with a list of `mockTx` instances:

```go
func TestSomething(t *testing.T) {
    gotype.ClearRegistry()
    gotype.MustRegister[Person]()

    // mockTx has responses consumed in order per Query() call
    tx := &mockTx{
        responses: [][]map[string]any{
            // Response for first Query() call
            {{"name": map[string]any{"value": "Alice"}, "_iid": map[string]any{"value": "0x123"}}},
        },
    }
    conn := &mockConn{txs: []*mockTx{tx}}
    db := gotype.NewDatabase(conn, "testdb")

    mgr := gotype.MustNewManager[Person](db)
    // ... test CRUD operations
}
```

### Important Testing Notes

1. **Always clear the registry** at the start of each test with `gotype.ClearRegistry()` then re-register needed types. The registry is global and other tests may have cleared it.

2. **Mock responses are consumed in order** -- each `tx.Query()` call pops the next response from `responses`.

3. **`mockConn` provides one tx per `Transaction()` call** from its `txs` slice.

4. **No CGo needed for unit tests** -- `gotype/`, `ast/`, and `tqlgen/` packages are pure Go.

---

## Important Notes

1. **Kebab-case naming**: Go struct names are auto-converted to kebab-case (`UserAccount` becomes `user-account`). TypeQL queries must use the kebab-case form.

2. **Pointer fields are optional**: Use `*int`, `*string`, etc. for nullable TypeDB attributes. Non-pointer fields are required.

3. **IID required for Update/Delete**: Instances must have their IID set (from Insert, Get, or GetByIID) before calling Update or Delete.

4. **Key attributes must be non-zero on Insert/Put**: a zero-value key (`""`, `0`, nil pointer) returns `*KeyAttributeError`. Relation inserts error when no role players resolve (no more silent `links ()` output).

5. **Role player matching**: When inserting relations, role player entities are identified by:
   - **IID (preferred)**: If the entity was fetched from DB and has IID set.
   - **Key attributes (fallback)**: Uses `key` tagged fields to match.

6. **Transaction types**:
   - `gotype.ReadTransaction` (0): For queries
   - `gotype.WriteTransaction` (1): For insert/update/delete
   - `gotype.SchemaTransaction` (2): For schema changes

7. **TypeDB uses `mean` not `avg`**: The ORM handles this mapping internally.

8. **Result unwrapping**: TypeDB wraps values as `{"value": X}`. The ORM unwraps these automatically via `unwrapResult`/`unwrapValue`.

9. **Reserved words**: TypeQL reserves 42 lowercase keywords, for example `match`, `entity`, `has`, and `in`. The registry checks type names, attribute names, and role names against `TypeQLReservedWords` and returns `ReservedWordError` for a reserved word. The check matches case, like the server, so `Match` is valid. Other TypeQL words, such as `label`, `count`, and `string`, are valid names.
