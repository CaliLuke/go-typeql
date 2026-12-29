# Code review for v3.2.2

## Data integrity

- **Batch writes escaped the caller's transaction.** `InsertMany` and `PutMany` opened and committed a second transaction. The caller saw zero of four writes before rollback. All manager writes now use the same ownership rule. The [rollback test](gotype/integ_put_test.go) expects four rows inside the transaction and zero after rollback.
- **Failed commits left stale IIDs.** [Single and batch writes](gotype/crud.go) now wait for a successful automatic commit before they assign IIDs. For a caller-owned transaction, IIDs remain available inside the transaction. After a rollback, discard those IIDs.
- **A missing player left a partial batch.** The [relation test](gotype/integ_relation_test.go) writes one valid relation and one with a missing player. Both insert and put now fail and roll back the automatic transaction.
- **Strict deletes used separate reads and writes.** The manager now checks every requested IID in the write transaction before the first delete. It rejects malformed IIDs before it builds a query.
- **Two tools put existing files at risk.** [benchdb](cmd/benchdb/main.go) now resets history inside the same SQLite transaction as the import. [tqlgen](tqlgen/cmd/tqlgen/main.go) rejects a schema file as the output and replaces generated files only after a successful write.

## Driver and pool

- The [Rust driver](driver/rust/src/lib.rs) registered concept handles before it finished a result buffer. An error in a later row leaked earlier handles. The driver now keeps handles private until the caller accepts the decoded result. Cancellation discards them without a scan of user data.
- A cancelled query still had access to caller-owned options and rows. The [Go driver](driver/transaction.go) copies the options and encodes the rows before it starts the background call. The driver keeps the transaction active until it delivers the result or abandons the call.
- The [connection pool](gotype/pool.go) rejects invalid configuration and nil connections. If the caller cancels during checkout, the pool takes the connection back. The pool preserves typed batches and supplies a completion callback to custom transactions.

## Query and model generation

- [Aggregate queries](gotype/aggregate.go) share a reducer list and the AST compiler. The ORM squares the TypeDB standard deviation to compute sample variance. [Live tests](gotype/integ_aggregation_test.go) cover the results.
- The [AST compiler](ast/compiler.go) now rejects empty clauses and preserves relation variables and typed function arguments. The [fluent builder](ast/fluent.go) isolates changes to nested patterns in query snapshots.
- The [generator](tqlgen/render.go) shares the model template and role lookup logic. It respects inherited roles, detects member collisions, and uses the configured module path and schema version.
- The [registry](gotype/registry.go) rejects inheritance cycles and mismatched entity and relation parents in either registration order. The registry remains process-wide. Tests that change its contents must run serially.

## Verification

The old [check script](check.sh) discarded parser errors from two tools built with Go 1.26. It reported zero complex functions because the parser stopped at a generic method. The script now fails on diagnostic output or a failed command. It uses `go mod tidy -diff` without rewriting module files.

Run `./check.sh` for unit tests, the race detector, syntax checks, and lint. For database tests, use the [integration instructions](docs/TESTING.md). The shared ORM fixture creates a unique database and reports registration and cleanup errors. It waits for pending transactions to close before it deletes the database.
