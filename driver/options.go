//go:build cgo && typedb

package driver

// #include "typedb_ffi.h"
import "C"
import "unsafe"

// TransactionOptions provides configuration for tuning transaction behavior,
// such as timeouts and schema locking.
type TransactionOptions struct {
	ptr unsafe.Pointer
}

// NewTransactionOptions creates a new set of transaction options with default values.
func NewTransactionOptions() *TransactionOptions {
	return &TransactionOptions{ptr: C.typedb_transaction_options_new()}
}

// SetTimeout sets the overall transaction timeout in milliseconds.
// If the transaction exceeds this duration, it will be automatically rolled back.
func (o *TransactionOptions) SetTimeout(millis int64) *TransactionOptions {
	C.typedb_transaction_options_set_timeout(o.ptr, C.longlong(millis))
	return o
}

// SetSchemaLockTimeout sets the timeout for acquiring a schema lock in milliseconds.
// This is relevant for Schema transactions.
func (o *TransactionOptions) SetSchemaLockTimeout(millis int64) *TransactionOptions {
	C.typedb_transaction_options_set_schema_lock_timeout(o.ptr, C.longlong(millis))
	return o
}

// Close releases the resources associated with the TransactionOptions object.
func (o *TransactionOptions) Close() {
	if o.ptr != nil {
		C.typedb_transaction_options_drop(o.ptr)
		o.ptr = nil
	}
}

// QueryOptions provides configuration for fine-tuning query execution behavior.
type QueryOptions struct {
	includeInstanceTypes *bool
	prefetchSize         *int64
	conceptHandles       bool
}

// NewQueryOptions creates a new set of query options with default values.
func NewQueryOptions() *QueryOptions {
	return &QueryOptions{}
}

// SetIncludeInstanceTypes specifies whether the server should include type information
// for each concept returned in the query results.
func (o *QueryOptions) SetIncludeInstanceTypes(include bool) *QueryOptions {
	o.includeInstanceTypes = &include
	return o
}

// SetPrefetchSize specifies the number of additional result rows to prefetch from the server.
// Increasing this can improve performance for large result sets.
func (o *QueryOptions) SetPrefetchSize(size int64) *QueryOptions {
	o.prefetchSize = &size
	return o
}

// SetConceptHandles controls whether entity and relation concepts in row
// results carry opaque concept handles (retrievable with AsConcept) that can
// be passed back to the server via ConceptGiven.
//
// Handles are registered in a process-global registry and stay valid across
// transactions until released, so every handle obtained this way must be
// freed with Concept.Release (or ReleaseAllConcepts) once it is no longer
// needed; otherwise the registry grows for the life of the process. Queries
// executed without this option never register handles.
func (o *QueryOptions) SetConceptHandles(enable bool) *QueryOptions {
	o.conceptHandles = enable
	return o
}

// native creates options owned by one query. Each setter replaces its field,
// so a copy of QueryOptions keeps its values after the caller changes them.
func (o *QueryOptions) native() unsafe.Pointer {
	if o == nil || (o.includeInstanceTypes == nil && o.prefetchSize == nil) {
		return nil
	}
	ptr := C.typedb_query_options_new()
	if o.includeInstanceTypes != nil {
		C.typedb_query_options_set_include_instance_types(ptr, C.bool(*o.includeInstanceTypes))
	}
	if o.prefetchSize != nil {
		C.typedb_query_options_set_prefetch_size(ptr, C.longlong(*o.prefetchSize))
	}
	return ptr
}

// Close resets query options. Each query releases its own native resources.
func (o *QueryOptions) Close() {
	*o = QueryOptions{}
}
