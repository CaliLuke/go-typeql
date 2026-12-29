# Code Generator (tqlgen)

`import "github.com/CaliLuke/go-typeql/v3/tqlgen"` -- [pkg.go.dev](https://pkg.go.dev/github.com/CaliLuke/go-typeql/v3/tqlgen)

`tqlgen` generates Go struct definitions from TypeQL schema files. It produces structs with `gotype.BaseEntity`/`BaseRelation` embeds and `typedb:"..."` tags, ready for use with the ORM.

When parsing schema annotations, `tqlgen` decodes escaped string literals used in TypeQL string values, including unicode escapes such as `\u0041` and `\u{1F600}` in `@regex(...)`, `@values(...)`, `@doc(...)`, and `@meta(...)`.

## CLI Usage

```bash
go run github.com/CaliLuke/go-typeql/v3/tqlgen/cmd/tqlgen \
    -schema schema.tql \
    -out models_gen.go \
    -pkg models
```

### Flags

| Flag                 | Default    | Description                                                   |
| -------------------- | ---------- | ------------------------------------------------------------- |
| `-schema`            | (required) | Path to TypeQL `.tql` schema file                             |
| `-out`               | stdout     | Output file path                                              |
| `-pkg`               | `models`   | Go package name                                               |
| `-acronyms`          | `true`     | Apply Go naming conventions for acronyms (ID, URL, API, etc.) |
| `-skip-abstract`     | `true`     | Skip abstract types in output                                 |
| `-inherit`           | `true`     | Propagate parent `owns` to children                           |
| `-enums`             | `true`     | Generate string constants from `@values` constraints          |
| `-registry`          | `false`    | Generate a schema registry instead of Go structs              |
| `-dto`               | `false`    | Generate DTO structs (Out/Create/Patch) for HTTP APIs         |
| `-id-field`          | `ID`       | ID field name in Out DTOs                                     |
| `-strict-out`        | `false`    | Make required fields non-pointer in Out structs               |
| `-skip-relation-out` | `false`    | Skip generating relation Out structs                          |
| `-schema-version`    | (none)     | Embed a schema version string in the generated header         |
| `-version`           | --         | Print tqlgen version and exit                                 |

## What It Generates

Given a TypeQL schema, tqlgen produces:

- Go structs embedding `gotype.BaseEntity` or `gotype.BaseRelation`
- `typedb:"..."` tags with attribute names, `key`, `unique`, and `card=` options
- Role player fields with `role:name` tags, resolved through the relation's ancestor
  chain and `as` role overrides; a role no entity or relation plays is emitted as a
  `// TODO` comment (with a warning on `RenderConfig.WarnWriter`, default stderr)
  instead of inventing an undefined Go type. List roles (`relates member[]`) and
  roles whose cardinality allows more than one player (`@card(0..)`) become slice
  fields (`[]*Player`) — the ORM inserts one links entry per element
- Pointer types for optional fields (non-key attributes without explicit cardinality)
- Slice fields (`[]T`) for multi-valued attributes — list syntax (`owns tag[]`) or a
  cardinality allowing more than one value (`@card(0..5)`, `@card(1..)`)
- Full TypeDB 3.x value-type mapping: `date`/`datetime`/`datetime-tz` → `time.Time`,
  `duration` → `time.Duration`, `long`/`integer` → `int64`; unknown value types and
  `owns` of undefined attributes warn before defaulting to string
- `decimal` attributes as `float64` fields carrying `value:decimal` in the tag
  (after `key`/`unique`, before `card=`), e.g. `typedb:"price,key,value:decimal"` —
  gotype registers the attribute as TypeDB `decimal`, writes `<number>dec` literals,
  and hydrates the driver's decimal strings, so precision is preserved on the wire
  even though the Go field is float64 (a field comment notes this)
- An error from `Render` when two schema labels map to the same Go name
  (e.g. `user-name` and `user_name` both becoming `UserName`)
- `time` imports when emitted field types require them; the `gotype` import only
  when entities or relations exist
- Plain Go value structs from TypeQL `struct` definitions (optional fields →
  pointers, struct-typed fields reference the generated structs); functions have
  no codegen and are skipped with a warning
- `// @regex(...)` / `// @range(...)` comments on owning fields; in registry mode,
  `AttributeRegex` and `AttributeRange` maps
- Enum constant names sanitized to valid Go (`"n/a"` → `GradeNA`), values emitted
  as quoted string literals

All output is gofmt-formatted; generation that would produce invalid Go fails with
an error instead of writing a broken file. `PackageName` is required — `RenderDTO`,
`RenderRegistry`, and `RenderLeafConstants` error when it is empty.
- String constants from `@values` constraints (when `-enums=true`)
- Go comments, `typedb_doc` tags, and `SchemaDoc()` methods from TypeDB `@doc`
  annotations
- Go comments and `SchemaMeta()` methods from type-level TypeDB `@meta`
  annotations; comments for capability-level `@meta` annotations
- A `// Code generated by tqlgen. DO NOT EDIT.` header

## Example

### Input (schema.tql)

```typeql
define
attribute name, value string;
attribute email, value string;
attribute age, value long;
attribute start_date, value datetime;

entity person,
    owns name @key @doc("Primary display name."),
    owns email @unique,
    owns age,
    plays employment:employee;

entity company,
    owns name @key,
    plays employment:employer;

relation employment,
    relates employee,
    relates employer,
    owns start_date;
```

### Output

```go
// Code generated by tqlgen. DO NOT EDIT.

package models

import (
    "github.com/CaliLuke/go-typeql/v3/gotype"
    "time"
)

type Person struct {
    gotype.BaseEntity
    // Name — Primary display name.
    Name  string  `typedb:"name,key" typedb_doc:"Primary display name."`
    Email *string `typedb:"email,unique"`
    Age   *int64  `typedb:"age"`
}

type Company struct {
    gotype.BaseEntity
    Name string `typedb:"name,key"`
}

type Employment struct {
    gotype.BaseRelation
    Employee  *Person    `typedb:"role:employee"`
    Employer  *Company   `typedb:"role:employer"`
    StartDate *time.Time `typedb:"start_date"`
}
```

## Enum Constants

When an attribute has `@values` constraints, tqlgen generates typed string constants (enabled by default, disable with `-enums=false`):

```typeql
attribute status, value string @values("proposed", "accepted", "rejected");
```

Generates:

```go
// Status values for the "status" attribute.
const (
 StatusProposed = "proposed"
 StatusAccepted = "accepted"
 StatusRejected = "rejected"
)
```

## TypeDB 3.12 Documentation Annotations

`tqlgen` preserves `@doc` and `@meta` in the public `ParsedSchema` model. For
generated ORM structs, `@doc` is emitted as Go documentation and as reflectable
metadata so `gotype.GenerateSchema` can recreate the annotation:

```typeql
entity customer @doc("A customer account."),
    owns email @key @doc("Primary contact email.");
```

Generates:

```go
// Customer — A customer account.
type Customer struct {
    gotype.BaseEntity
    // Email — Primary contact email.
    Email string `typedb:"email,key" typedb_doc:"Primary contact email."`
}

func (Customer) SchemaDoc() string { return "A customer account." }
```

`@meta` annotations are parsed, preserved in `ParsedSchema`, and rendered as
comments. Type-level `@meta` also generates `SchemaMeta()` so metadata can
round-trip through `gotype.GenerateSchema`:

```go
// Customer — A customer account.
// @meta owner=crm
type Customer struct {
    gotype.BaseEntity
    // Email — Primary contact email.
    // @meta pii=true
    Email string `typedb:"email,key" typedb_doc:"Primary contact email."`
}

func (Customer) SchemaMeta() map[string]string {
    return map[string]string{
        "owner": "crm",
    }
}
```

Generated ORM structs do not emit a general `typedb_meta` tag. Field metadata
remains parse/render-comment only.

## Registry Mode

The `-registry` flag generates a schema registry file instead of Go structs. This is useful for applications that need runtime access to schema metadata (type constants, parent maps, attribute lookups, relation schemas) without reflection.

```bash
tqlgen -schema schema.tql -registry -out registry_gen.go -pkg graph
```

The registry file contains:

- **Type constants** — `const TypePerson = "person"`, `const RelEmployment = "employment"`
- **Entity parents** — `EntityParents` map for inheritance lookups
- **Entity attributes** — `EntityAttributes` map of type → sorted owned attributes
- **Entity keys** — `EntityKeys` map of type → `@key` attribute names
- **Abstract tracking** — `EntityAbstract` and `RelationAbstract` maps
- **Attribute value types** — `AttributeValueTypes` map of attribute → TypeDB value type
- **Attribute enum values** — `AttributeEnumValues` map for `@values`-constrained attributes
- **All attribute types** — `AllAttributeTypes` sorted slice
- **Relation schemas** — `RelationSchema` map with N roles (not limited to binary) and player types
- **Relation attributes** — `RelationAttributes` map of relation → owned attributes
- **Relation parents** — `RelationParents` map for relation inheritance
- **Sorted type lists** — `AllEntityTypes` and `AllRelationTypes` slices
- **Schema hash** — `SchemaHash` constant (SHA256 prefix) when schema text is provided
- **JSON schema fragments** (with `RegistryConfig.JSONSchema`) — `EntityTypeJSONSchema`
  property maps per entity, plus `StructTypeJSONSchema` per TypeQL `struct` definition;
  struct-valued attributes and struct fields map to the JSON type `"object"`
- **Convenience functions** — `GetEntityKeys()`, `IsAbstractEntity()`, `IsAbstractRelation()`, `GetRolePlayers()`, `GetEntityAttributes()`, `GetRelationAttributes()`

Programmatic usage:

```go
data := tqlgen.BuildRegistryData(schema, tqlgen.RegistryConfig{
    PackageName:  "graph",
    UseAcronyms:  true,
    SkipAbstract: true,
    Enums:        true,
    SchemaText:   schemaStr, // optional: enables SchemaHash in output
})
err := tqlgen.RenderRegistry(os.Stdout, data)
```

## DTO Mode

The `-dto` flag generates Out/Create/Patch struct variants for HTTP API layers:

```bash
tqlgen -schema schema.tql -dto -out dto_gen.go -pkg dto
```

For each non-abstract entity `Foo`:

- `FooOut` — response struct with `ID`, `Type`, and all attribute fields
- `FooCreate` — create request with required fields non-pointer (`@key`, `@unique`, `@card(1+)`) and optional fields as `*T`
- `FooPatch` — partial update with all fields as `*T` (nil = don't update)

For each non-abstract relation `Bar`:

- `BarOut` — response with role player IIDs and owned attributes
- `BarCreate` — request with role player IDs and owned attributes

Plus Go interfaces (`EntityOut`, `EntityCreate`, `EntityPatch`, `RelationOut`, `RelationCreate`) with `TypeName() string` methods.

Multi-valued attributes (list syntax `owns x[]` or `@card` allowing more than one)
are slice fields (`[]T`) in every DTO variant; base-struct Patch fields carry a
single pointer level, never `**T`. List roles (`relates member[]`) and roles whose
cardinality allows more than one player carry `[]string` IID/ID fields in the
relation Out/Create DTOs instead of the scalar `*string`/`string`.

TypeQL `struct` definitions are emitted as plain Go value structs (one per struct,
sorted by name — no Out/Create/Patch triple, since they are value types): optional
fields (`value string?`) become pointers, struct-typed fields reference the
generated structs, and attributes whose value type is a struct reference the
generated struct type instead of defaulting to string.

### DTO Configuration

```go
dtoCfg := tqlgen.DTOConfig{
    PackageName:     "dto",
    UseAcronyms:     true,
    SkipAbstract:    true,
    StrictOut:       false,       // true = required fields non-pointer in Out
    IDFieldName:     "ID",
    ExcludeEntities: []string{"internal-counter"},
    SkipRelationOut: false,
    // Shared base structs for entity hierarchies
    BaseStructs: []tqlgen.BaseStructConfig{{
        SourceEntity:   "artifact",
        BaseName:       "BaseArtifact",
        InheritedAttrs: []string{"name", "status"},
    }},
    // Per-field overrides
    EntityFieldOverrides: []tqlgen.EntityFieldOverride{{
        Entity: "person", Field: "email", Variant: "create",
        Required: boolPtr(false),
    }},
}
data := tqlgen.BuildDTOData(schema, dtoCfg)
err := tqlgen.RenderDTO(os.Stdout, data)
```

## Programmatic API

For use in tooling or migration workflows, you can parse schemas and render programmatically:

```go
schema, err := tqlgen.ParseSchemaFile("schema.tql")
// or from a string:
schema, err := tqlgen.ParseSchema(schemaStr)

// Propagate parent owns to children
schema.AccumulateInheritance()

// Render to Go source
err = tqlgen.Render(os.Stdout, schema, tqlgen.DefaultConfig())
```

The `ParsedSchema` struct contains `Attributes`, `Entities`, `Relations`, `Functions`, and `Structs` slices. It is also used by the migration system (see [Schema](schema.md)) for diffing against the live database schema.

## Inheritance Propagation

By default, the CLI calls `AccumulateInheritance()` (`-inherit=true`). This method copies `owns` and `relates` clauses to subtypes. A child definition overrides the parent definition for the same attribute.

The generator first looks for explicit `plays` declarations in schema order.
If it skips an abstract player, it can use a concrete subtype as a fallback.
The generator preserves the original `plays` clauses.

## Comment Annotations

`ExtractAnnotations` parses comment annotations above type definitions. Three syntaxes are supported:

- `# @key value` — space-separated
- `# @key(value)` — parenthesized
- `# @key` — bare flag (empty string value)

```go
annots := tqlgen.ExtractAnnotations(schemaText)
// annots["person"]["description"] = "A person entity"
// annots["project"]["prefix"] = "PROJ"
// annots["secret"]["internal"] = ""
```

## Naming Conventions

tqlgen converts kebab-case and snake_case TypeDB names to PascalCase Go names. With `-acronyms=true` (the default), common Go acronyms are uppercased: `user-id` becomes `UserID`, `api-url` becomes `APIURL`.

The recognized acronyms are: ID, URL, UUID, API, HTTP, IID, NF.

gotype gets the TypeDB type name of a model from its Go name (`UserAccount` becomes `user-account`). This conversion cannot find every original label. For example, `user_account` and `user-account` both become `UserAccount`. When the conversion does not give the schema label, tqlgen adds a `type:` tag to the embedded base:

```go
// entity user_account, owns name @key;
type UserAccount struct {
    gotype.BaseEntity `typedb:"type:user_account"`
    Name              string `typedb:"name,key"`
}
```

Labels that need the tag include snake_case labels (`user_account`), segments that start with a digit (`tag-2fa`), one-letter segments (`a-b`), and adjacent acronyms (`api-url` becomes `APIURL`). Relations use the tag of each role player, so role player types also match the schema.

## Supported TypeQL Features

- `attribute` definitions with value types (string, long, double, boolean, datetime)
- `entity` and `relation` definitions with `sub` (inheritance)
- `@abstract`, `@key`, `@unique`, `@card(...)` annotations
- `relates` with optional `as` (role override) and `@card(...)`
- `plays` clauses (used for role player type resolution)
- `@regex`, `@range` annotations (parsed but not emitted as Go constraints)
- `@values` annotations (parsed; emitted as string constants when `-enums=true`)
- `@doc`, `@meta` annotations (`@doc` is emitted for ORM structs; `@meta` is
  rendered as comments)
- Escaped TypeQL string literals in annotations, including unicode escape forms `\uXXXX` and `\u{...}`
- `fun` definitions (parsed for signature extraction, not emitted as Go code)
- `struct` definitions (emitted as plain Go value structs in models and DTO modes,
  and as `StructTypeJSONSchema` property maps in registry JSON-schema mode)
- Comment annotations (`# @key value`, `# @key(value)`, `# @key` above type definitions)

The parser uses [participle/v2](https://github.com/alecthomas/participle). TypeQL functions are parsed by the grammar: each `fun` body is captured as a flat token list for signature extraction and ends at the next top-level definition keyword (`entity`, `relation`, `attribute`, `struct`, `fun`), so definitions after a function are parsed normally.
