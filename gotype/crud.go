package gotype

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/CaliLuke/go-typeql/v3/ast"
)

// Manager provides high-level, generic CRUD (Create, Read, Update, Delete) operations
// for a registered TypeDB model type T.
type Manager[T any] struct {
	db       *Database
	info     *ModelInfo
	strategy ModelStrategy
	tx       Tx // non-nil when bound to a specific transaction
}

// Manager creates a Manager for model type T bound to db.
// T must be a struct that has been registered via Register[T]().
func (db *Database) Manager[T any]() (*Manager[T], error) {
	return NewManager[T](db)
}

// MustManager creates a Manager for model type T bound to db and panics if
// the type has not been registered. Prefer Manager when the caller needs to
// handle registration failures explicitly.
func (db *Database) MustManager[T any]() *Manager[T] {
	return MustNewManager[T](db)
}

// Manager creates a Manager for model type T bound to tc's transaction.
// All operations performed by this manager use the existing transaction.
func (tc *TransactionContext) Manager[T any]() (*Manager[T], error) {
	return NewManagerWithTx[T](tc)
}

// MustManager creates a Manager for model type T bound to tc's transaction
// and panics if the type has not been registered.
func (tc *TransactionContext) MustManager[T any]() *Manager[T] {
	return MustNewManagerWithTx[T](tc)
}

// NewManager creates a new Manager for the model type T.
// T must be a struct that has been registered via Register[T]().
func NewManager[T any](db *Database) (*Manager[T], error) {
	info, err := lookupManagerInfo[T]()
	if err != nil {
		return nil, err
	}
	return &Manager[T]{
		db:       db,
		info:     info,
		strategy: strategyFor(info.Kind),
	}, nil
}

// MustNewManager creates a new Manager for the model type T and panics if the
// type has not been registered. Prefer NewManager when the caller needs to
// handle registration failures explicitly.
func MustNewManager[T any](db *Database) *Manager[T] {
	mgr, err := NewManager[T](db)
	if err != nil {
		panic(err)
	}
	return mgr
}

// NewManagerWithTx creates a Manager bound to an existing transaction context.
// All operations performed by this manager will use the provided transaction.
func NewManagerWithTx[T any](tc *TransactionContext) (*Manager[T], error) {
	mgr, err := NewManager[T](tc.db)
	if err != nil {
		return nil, err
	}
	mgr.tx = tc.Tx()
	return mgr, nil
}

// MustNewManagerWithTx creates a Manager bound to an existing transaction
// context and panics if the model type has not been registered.
func MustNewManagerWithTx[T any](tc *TransactionContext) *Manager[T] {
	mgr, err := NewManagerWithTx[T](tc)
	if err != nil {
		panic(err)
	}
	return mgr
}

func lookupManagerInfo[T any]() (*ModelInfo, error) {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	info, ok := LookupType(t)
	if !ok {
		return nil, fmt.Errorf("gotype: type %s is not registered; call Register[%s]() first", t.Name(), t.Name())
	}
	return info, nil
}

// Insert adds a new instance of T to the database.
// If T has key fields, the instance's internal IID will be populated upon success.
// Key attributes must be set to non-zero values; a missing key returns a
// *KeyAttributeError instead of silently inserting a zero-value key.
func (m *Manager[T]) Insert(ctx context.Context, instance *T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.Insert")
	defer span.End(nil)
	return m.writeOne(ctx, "insert", instance)
}

// Get retrieves instances of T that match the specified attribute filters.
// filters is a map where keys are TypeDB attribute names and values are the target values.
func (m *Manager[T]) Get(ctx context.Context, filters map[string]any) ([]*T, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.Get")
	defer span.End(nil)
	return m.getFiltered(ctx, filters, false, "get")
}

// GetOne retrieves exactly one instance of T matching the specified attribute
// filters. It returns a *NotFoundError when no instance matches and a
// *NotUniqueError when more than one instance matches, so callers can
// distinguish those cases with errors.As.
func (m *Manager[T]) GetOne(ctx context.Context, filters map[string]any) (*T, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.GetOne")
	defer span.End(nil)
	results, err := m.Get(ctx, filters)
	if err != nil {
		return nil, err
	}
	switch len(results) {
	case 0:
		return nil, &NotFoundError{TypeName: m.info.TypeName}
	case 1:
		return results[0], nil
	default:
		return nil, &NotUniqueError{TypeName: m.info.TypeName, Count: len(results)}
	}
}

// All retrieves all instances of the model type T from the database.
func (m *Manager[T]) All(ctx context.Context) ([]*T, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.All")
	defer span.End(nil)
	return m.Get(ctx, nil)
}

// GetWithRoles retrieves instances of T and populates their role players.
// This is primarily used for relation models.
func (m *Manager[T]) GetWithRoles(ctx context.Context, filters map[string]any) ([]*T, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.GetWithRoles")
	defer span.End(nil)
	return m.getFiltered(ctx, filters, true, "get_with_roles")
}

func (m *Manager[T]) getFiltered(ctx context.Context, filters map[string]any, withRoles bool, op string) ([]*T, error) {
	query, err := m.filteredQuery(filters, withRoles)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
	}
	instances, err := m.readHydrated(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
	}
	return instances, nil
}

func (m *Manager[T]) filteredQuery(filters map[string]any, withRoles bool) (string, error) {
	match, err := m.buildFilteredMatch("e", filters)
	if err != nil {
		return "", fmt.Errorf("build match: %w", err)
	}
	var additions, fetch string
	if withRoles {
		additions, fetch, err = m.strategy.BuildFetchWithRoles(m.info, "e")
	} else {
		fetch, err = m.strategy.BuildFetchAll(m.info, "e")
	}
	if err != nil {
		return "", fmt.Errorf("build fetch: %w", err)
	}
	if additions != "" {
		match += "\n" + additions
	}
	return match + "\n" + fetch, nil
}

// GetByIID retrieves a single instance of T by its internal instance ID (IID).
// It returns nil if no instance is found with the given IID. The IID must
// match 0x[0-9a-fA-F]+; anything else is rejected with an error before any
// query is sent.
func (m *Manager[T]) GetByIID(ctx context.Context, iid string) (*T, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.GetByIID")
	defer span.End(nil)
	if err := validateIID(iid); err != nil {
		return nil, fmt.Errorf("get_by_iid %s: %w", m.info.TypeName, err)
	}
	matchQuery := fmt.Sprintf("match\n$e isa %s, iid %s;", m.info.TypeName, iid)
	fetchQuery, err := m.strategy.BuildFetchAll(m.info, "e")
	if err != nil {
		return nil, fmt.Errorf("get_by_iid %s: build fetch: %w", m.info.TypeName, err)
	}
	query := matchQuery + "\n" + fetchQuery

	instances, err := m.readHydrated(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("get_by_iid %s: %w", m.info.TypeName, err)
	}
	if len(instances) == 0 {
		return nil, nil
	}
	return instances[0], nil
}

// Update modifies an existing instance of T in the database.
// The instance must have its IID populated (typically from a prior Get or Insert).
func (m *Manager[T]) Update(ctx context.Context, instance *T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.Update")
	defer span.End(nil)
	if _, err := m.instanceIID(instance); err != nil {
		return fmt.Errorf("update %s: %w", m.info.TypeName, err)
	}
	return m.withWriteTx(ctx, "update", func(tx Tx) error {
		return m.updateInstanceInTx(ctx, tx, instance)
	})
}

func (m *Manager[T]) instanceIID(instance *T) (string, error) {
	if instance == nil {
		return "", fmt.Errorf("instance must not be nil")
	}
	iid := getIIDOfInfo(instance, m.info)
	if iid == "" {
		return "", fmt.Errorf("instance has no IID")
	}
	return iid, validateIID(iid)
}

func (m *Manager[T]) updateInstanceInTx(ctx context.Context, tx Tx, instance *T) error {
	iid, err := m.instanceIID(instance)
	if err != nil {
		return fmt.Errorf("update %s: %w", m.info.TypeName, err)
	}
	v := reflectValue(instance)

	// Collect non-key attribute names for deletion, and new values for insertion.
	var delAttrs []string
	nonKeyFields := make([]FieldInfo, 0, len(m.info.Fields))
	for _, fi := range m.info.Fields {
		if fi.Tag.Key {
			continue
		}
		delAttrs = append(delAttrs, fi.Tag.Name)
		nonKeyFields = append(nonKeyFields, fi)
	}

	// buildHasClauseParts handles pointers (skip nil: delete only), slices
	// (one has-clause per element), and decimal literals exactly like the
	// insert path, so multi-valued attributes round-trip instead of being
	// stringified.
	insHas, err := buildHasClauseParts(v, nonKeyFields)
	if err != nil {
		return fmt.Errorf("update %s: %w", m.info.TypeName, err)
	}

	// Single query: match entity + try-match old attrs, delete old, insert new.
	// Uses TypeQL try { } blocks so missing optional attributes don't fail the match.
	if len(delAttrs) == 0 && len(insHas) == 0 {
		return nil
	}

	query := buildBatchUpdate(m.info.TypeName, iid, delAttrs, insHas)
	if _, err := tx.QueryWithContext(ctx, query); err != nil {
		return fmt.Errorf("update %s: %w", m.info.TypeName, err)
	}
	return nil
}

// buildBatchUpdate builds a single match-delete-insert query that updates
// all non-key attributes in one round-trip. Uses try { } blocks in both
// the match and delete clauses so missing optional attributes are skipped.
func buildBatchUpdate(typeName, iid string, delAttrs, insHas []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "match\n$e isa %s, iid %s;\n", typeName, iid)

	// Try-match each old attribute (try block needs inner ; and outer ;)
	for i, attr := range delAttrs {
		fmt.Fprintf(&b, "try { $e has %s $old%d; };\n", attr, i)
	}

	// Delete old values using try blocks
	if len(delAttrs) > 0 {
		b.WriteString("delete\n")
		for i := range delAttrs {
			fmt.Fprintf(&b, "try { $old%d of $e; };\n", i)
		}
	}

	// Insert new values
	if len(insHas) > 0 {
		fmt.Fprintf(&b, "insert $e %s;", strings.Join(insHas, ", "))
	}

	return b.String()
}

// DeleteOption configures delete behavior.
type DeleteOption func(*deleteConfig)

type deleteConfig struct {
	strict bool
}

// WithStrict enables strict mode: delete returns an error if the instance doesn't exist.
func WithStrict() DeleteOption {
	return func(c *deleteConfig) { c.strict = true }
}

// Delete deletes an instance by IID.
func (m *Manager[T]) Delete(ctx context.Context, instance *T, opts ...DeleteOption) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.Delete")
	defer span.End(nil)
	iid, err := m.instanceIID(instance)
	if err != nil {
		return fmt.Errorf("delete %s: %w", m.info.TypeName, err)
	}
	cfg := deleteConfig{}
	for _, o := range opts {
		o(&cfg)
	}

	return m.withWriteTx(ctx, "delete", func(tx Tx) error {
		if cfg.strict {
			count, err := m.countByIID(ctx, tx, iid)
			if err != nil {
				return fmt.Errorf("delete %s: strict check: %w", m.info.TypeName, err)
			}
			if count == 0 {
				return fmt.Errorf("delete %s: instance not found (strict mode)", m.info.TypeName)
			}
		}
		query := fmt.Sprintf("match\n$e isa %s, iid %s;\ndelete $e;", m.info.TypeName, iid)
		if _, err := tx.QueryWithContext(ctx, query); err != nil {
			return fmt.Errorf("delete %s: %w", m.info.TypeName, err)
		}
		return nil
	})
}

const deleteBatchSize = 32

// DeleteMany deletes distinct IIDs in bounded groups in a single transaction.
// WithStrict checks existence in groups before deleting and reports the first
// missing input. Duplicate IIDs are checked and deleted only once.
func (m *Manager[T]) DeleteMany(ctx context.Context, instances []*T, opts ...DeleteOption) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.DeleteMany")
	defer span.End(nil)
	if len(instances) == 0 {
		return nil
	}

	cfg := deleteConfig{}
	for _, o := range opts {
		o(&cfg)
	}

	// Validate and deduplicate IIDs; deleting an IID twice is equivalent to
	// deleting it once, including in strict mode.
	iids := make([]string, 0, len(instances))
	firstIndex := make(map[string]int, len(instances))
	for i, inst := range instances {
		iid, err := m.instanceIID(inst)
		if err != nil {
			return fmt.Errorf("delete_many %s[%d]: %w", m.info.TypeName, i, err)
		}
		key := strings.ToLower(iid)
		if _, exists := firstIndex[key]; !exists {
			firstIndex[key] = i
			iids = append(iids, iid)
		}
	}

	return m.withWriteTx(ctx, "delete_many", func(tx Tx) error {
		if cfg.strict {
			for start := 0; start < len(iids); start += deleteBatchSize {
				end := min(start+deleteBatchSize, len(iids))
				query := m.deleteManyMatch(iids[start:end]) + `fetch { "_iid": iid($e) };`
				results, err := tx.QueryWithContext(ctx, query)
				if err != nil {
					return fmt.Errorf("delete_many %s[%d]: strict check: %w", m.info.TypeName, firstIndex[strings.ToLower(iids[start])], err)
				}
				found := make(map[string]bool, len(results))
				for _, result := range results {
					found[strings.ToLower(extractIID(result))] = true
				}
				for _, iid := range iids[start:end] {
					key := strings.ToLower(iid)
					if !found[key] {
						return fmt.Errorf("delete_many %s[%d]: instance not found (strict mode)", m.info.TypeName, firstIndex[key])
					}
				}
			}
		}

		for start := 0; start < len(iids); start += deleteBatchSize {
			end := min(start+deleteBatchSize, len(iids))
			query := m.deleteManyMatch(iids[start:end]) + "delete $e;"
			_, err := tx.QueryWithContext(ctx, query)
			if err != nil {
				return fmt.Errorf("delete_many %s[%d:%d]: %w", m.info.TypeName, firstIndex[strings.ToLower(iids[start])], firstIndex[strings.ToLower(iids[end-1])]+1, err)
			}
		}
		return nil
	})
}

func (m *Manager[T]) deleteManyMatch(iids []string) string {
	return fmt.Sprintf("match\n$e isa %s;\n%s\n", m.info.TypeName, iidInText("e", iids))
}

// UpdateMany updates multiple instances in a single transaction. Compatible
// scalar entity updates with distinct IIDs use bounded typed-row batches;
// other shapes retain the per-instance update path.
func (m *Manager[T]) UpdateMany(ctx context.Context, instances []*T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.UpdateMany")
	defer span.End(nil)
	if len(instances) == 0 {
		return nil
	}

	for i, inst := range instances {
		if _, err := m.instanceIID(inst); err != nil {
			return fmt.Errorf("update_many %s[%d]: %w", m.info.TypeName, i, err)
		}
	}
	return m.withWriteTx(ctx, "update_many", func(tx Tx) error {
		return m.persistUpdatesInTx(ctx, tx, instances, "update_many")
	})
}

// Put upserts an instance (insert or update).
// After a successful put, the instance's IID is populated (if it has key fields).
// Key attributes must be set to non-zero values; a missing key returns a
// *KeyAttributeError since the upsert match is meaningless without it.
func (m *Manager[T]) Put(ctx context.Context, instance *T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.Put")
	defer span.End(nil)
	return m.writeOne(ctx, "put", instance)
}

func (m *Manager[T]) writeOne(ctx context.Context, op string, instance *T) error {
	if instance == nil {
		return fmt.Errorf("%s %s: instance must not be nil", op, m.info.TypeName)
	}
	if err := checkCtx(ctx, op, m.info.TypeName); err != nil {
		return err
	}
	if err := m.validateKeyAttributes(op, instance); err != nil {
		return err
	}
	query, err := m.buildWrite(op, instance, "e")
	if err != nil {
		return fmt.Errorf("%s %s: build query: %w", op, m.info.TypeName, err)
	}
	var iid string
	err = m.withWriteTx(ctx, op, func(tx Tx) error {
		var err error
		iid, err = m.writeReturningIID(ctx, tx, op, query)
		if err != nil {
			return fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
		}
		return nil
	})
	if err == nil && iid != "" {
		setIIDOnInfo(instance, m.info, iid)
	}
	return err
}

func (m *Manager[T]) writeReturningIID(ctx context.Context, tx Tx, op, query string) (string, error) {
	results, err := tx.QueryWithContext(ctx, query)
	if err != nil {
		return "", err
	}
	// A missing role player matches no rows. Require a result even for
	// keyless relations, but keep their Put contract of no assigned IID.
	keylessPut := op == "put" && len(m.info.KeyFields) == 0
	if keylessPut && m.info.Kind != ModelKindRelation {
		return "", nil
	}
	if len(results) != 1 {
		return "", fmt.Errorf("expected one IID result, got %d", len(results))
	}
	iid := extractIID(results[0])
	if iid == "" {
		return "", fmt.Errorf("write result has no IID")
	}
	if keylessPut {
		return "", nil
	}
	return iid, nil
}

// PutMany upserts multiple instances in a single transaction.
// For keyed models, each put returns its IID in the same query. IIDs are
// assigned after the transaction completes successfully.
func (m *Manager[T]) PutMany(ctx context.Context, instances []*T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.PutMany")
	defer span.End(nil)
	return m.writeMany(ctx, "put", instances)
}

// InsertMany inserts multiple instances in a single transaction. For scalar
// entity models it sends typed-row batches of up to 32 instances; a nil
// pointer field leaves that attribute out, as Insert does.
func (m *Manager[T]) InsertMany(ctx context.Context, instances []*T) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.InsertMany")
	defer span.End(nil)
	return m.writeMany(ctx, "insert", instances)
}

func (m *Manager[T]) writeMany(ctx context.Context, keyword string, instances []*T) error {
	if len(instances) == 0 {
		return nil
	}
	op := keyword + "_many"
	if err := checkCtx(ctx, op, m.info.TypeName); err != nil {
		return err
	}
	for i, inst := range instances {
		if inst == nil {
			return fmt.Errorf("%s %s[%d]: instance must not be nil", op, m.info.TypeName, i)
		}
		if err := m.validateKeyAttributes(keyword, inst); err != nil {
			return fmt.Errorf("%s %s[%d]: %w", op, m.info.TypeName, i, err)
		}
	}
	pending := make([]string, len(instances))
	err := m.withWriteTx(ctx, op, func(tx Tx) error {
		if used, err := m.writeBatched(ctx, tx, keyword, instances, pending); used {
			return err
		}
		for i, inst := range instances {
			query, err := m.buildWrite(keyword, inst, fmt.Sprintf("e%d", i))
			if err != nil {
				return fmt.Errorf("%s %s[%d]: build query: %w", op, m.info.TypeName, i, err)
			}
			pending[i], err = m.writeReturningIID(ctx, tx, keyword, query)
			if err != nil {
				return fmt.Errorf("%s %s[%d]: %w", op, m.info.TypeName, i, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i, iid := range pending {
		if iid != "" {
			setIIDOnInfo(instances[i], m.info, iid)
		}
	}
	return nil
}

func (m *Manager[T]) buildWrite(keyword string, instance *T, varName string) (string, error) {
	if keyword == "insert" {
		return m.strategy.BuildInsertQuery(m.info, instance, varName)
	}
	query, err := m.strategy.BuildPutQuery(m.info, instance, varName)
	if err != nil || (m.info.Kind != ModelKindRelation && len(m.info.KeyFields) == 0) {
		return query, err
	}
	return appendIIDFetch(query, varName)
}

// countByIID checks if an instance with the given IID exists.
func (m *Manager[T]) countByIID(ctx context.Context, tx Tx, iid string) (int64, error) {
	query := fmt.Sprintf("match\n$e isa %s, iid %s;\nreduce $count = count($e);", m.info.TypeName, iid)
	results, err := tx.QueryWithContext(ctx, query)
	if err != nil {
		return 0, err
	}
	if len(results) == 0 {
		return 0, nil
	}
	return countFromResult(results[0])
}

// GetByIIDPolymorphic fetches a single instance by IID with polymorphic type resolution.
// It resolves the actual stored type and fetches all of that type's attributes,
// so subtype-specific fields are preserved when the concrete type is registered.
// Returns the instance hydrated as *T (base type fields only), the type label,
// and an error if any. Use GetByIIDPolymorphicAny for full subtype hydration.
// Returns nil, "", nil if not found.
func (m *Manager[T]) GetByIIDPolymorphic(ctx context.Context, iid string) (*T, string, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.GetByIIDPolymorphic")
	defer span.End(nil)
	row, typeLabel, err := m.polymorphicRow(ctx, iid, "get_by_iid_polymorphic")
	if err != nil || row == nil {
		return nil, "", err
	}
	instance, err := hydrateNewWithInfo[T](m.info, row)
	if err != nil {
		return nil, "", fmt.Errorf("hydrate %s: %w", m.info.TypeName, err)
	}
	return instance, typeLabel, nil
}

// GetByIIDPolymorphicAny fetches a single instance by IID and hydrates it as
// the actual concrete subtype. Unlike GetByIIDPolymorphic which always returns *T,
// this returns any (the concrete type pointer) so subtype-specific fields are preserved.
// The concrete subtype must be registered via Register[ConcreteType]().
// Returns nil, "", nil if not found.
func (m *Manager[T]) GetByIIDPolymorphicAny(ctx context.Context, iid string) (any, string, error) {
	ctx, span := m.startOp(ctx, "gotype.Manager.GetByIIDPolymorphicAny")
	defer span.End(nil)
	row, typeLabel, err := m.polymorphicRow(ctx, iid, "get_by_iid_polymorphic_any")
	if err != nil || row == nil {
		return nil, "", err
	}
	instance, err := HydrateAny(row)
	if err != nil {
		return nil, "", fmt.Errorf("hydrate_any %s: %w", typeLabel, err)
	}
	return instance, typeLabel, nil
}

func (m *Manager[T]) polymorphicRow(ctx context.Context, iid, op string) (map[string]any, string, error) {
	if err := checkCtx(ctx, op, m.info.TypeName); err != nil {
		return nil, "", err
	}
	if err := validateIID(iid); err != nil {
		return nil, "", fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
	}

	// Single query fetches type label + union of all subtype fields
	matchQuery := fmt.Sprintf("match\n$e isa! $t, iid %s;\n$t sub %s;", iid, m.info.TypeName)
	fetchQuery, err := buildPolymorphicFetch(m.info, "e")
	if err != nil {
		return nil, "", fmt.Errorf("%s %s: build fetch: %w", op, m.info.TypeName, err)
	}
	query := matchQuery + "\n" + fetchQuery

	results, err := m.readQuery(ctx, query)
	if err != nil {
		return nil, "", fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
	}
	if len(results) == 0 {
		return nil, "", nil
	}

	label, _ := lookupResultValue(results[0], "_type")
	typeLabel, _ := label.(string)
	return results[0], typeLabel, nil
}

// --- Transaction helpers ---

// checkCtx returns an error if the context is already cancelled.
func checkCtx(ctx context.Context, op, typeName string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s %s: context cancelled: %w", op, typeName, err)
	}
	return nil
}

// Only the owner of a transaction can commit or close it.
func (m *Manager[T]) withWriteTx(ctx context.Context, op string, fn func(Tx) error) error {
	if err := checkCtx(ctx, op, m.info.TypeName); err != nil {
		return err
	}
	tx := m.tx
	if tx == nil {
		var err error
		tx, err = m.db.TransactionContext(ctx, WriteTransaction)
		if err != nil {
			return fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
		}
		defer tx.Close()
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := checkCtx(ctx, op, m.info.TypeName); err != nil {
		return err
	}
	if m.tx == nil {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("%s %s: commit: %w", op, m.info.TypeName, err)
		}
	}
	return nil
}

// readQuery executes a read query using the bound tx or a new read transaction.
func (m *Manager[T]) readQuery(ctx context.Context, query string) ([]map[string]any, error) {
	if m.tx != nil {
		rows, err := m.tx.QueryWithContext(ctx, query)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return rows, nil
	}
	return m.db.ExecuteRead(ctx, query)
}

// --- Internal helpers ---

func (m *Manager[T]) buildFilteredMatch(varName string, filters map[string]any) (string, error) {
	if len(filters) == 0 {
		return m.strategy.BuildMatchAll(m.info, varName)
	}

	var b strings.Builder
	b.WriteString("match\n$")
	b.WriteString(varName)
	b.WriteString(" isa ")
	b.WriteString(m.info.TypeName)
	// Sort attribute names so identical logical filters always produce
	// identical query text (map iteration order is randomized).
	for _, attr := range slices.Sorted(maps.Keys(filters)) {
		// Attribute names are interpolated raw into the query, so reject
		// anything that is not a plain TypeQL identifier (issue #45).
		if err := validateAttrName(attr); err != nil {
			return "", err
		}
		lit, err := m.formatAttrValue(attr, filters[attr])
		if err != nil {
			return "", err
		}
		b.WriteString(",\nhas ")
		b.WriteString(attr)
		b.WriteByte(' ')
		b.WriteString(lit)
	}
	b.WriteString(";")
	return b.String(), nil
}

// formatAttrValue formats a value supplied by attribute name (Get filters,
// bulk updates), using the model's field metadata when the attribute maps to
// a registered field so decimal attributes get `dec`-suffixed literals.
func (m *Manager[T]) formatAttrValue(attr string, val any) (string, error) {
	if fi, ok := m.info.FieldByAttrName(attr); ok {
		lit, err := formatFieldValue(&fi, val)
		if err != nil {
			return "", fmt.Errorf("attribute %s: %w", attr, err)
		}
		return lit, nil
	}
	return FormatValue(val), nil
}

// validateKeyAttributes ensures every key attribute carries a non-zero value
// before a write that must be able to identify the instance by key.
// Returns a *KeyAttributeError naming the first missing key attribute.
func (m *Manager[T]) validateKeyAttributes(op string, instance *T) error {
	if len(m.info.KeyFields) == 0 {
		return nil
	}
	v := reflectValue(instance)
	for _, kf := range m.info.KeyFields {
		val := extractSingleFieldValue(v, kf)
		if val == nil || reflect.ValueOf(val).IsZero() {
			return &KeyAttributeError{
				EntityType: m.info.TypeName,
				FieldName:  kf.Tag.Name,
				Operation:  op,
			}
		}
	}
	return nil
}

// getIIDOfInfo extracts the IID from any entity or relation pointer using
// the already-resolved model info when available.
func getIIDOfInfo[T any](instance *T, info *ModelInfo) string {
	v := reflect.ValueOf(instance)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	return getIIDFromValueInfo(v, info)
}

// setIIDOnInfo sets the IID on an entity or relation instance using the
// already-resolved model info when available.
func setIIDOnInfo[T any](instance *T, info *ModelInfo, iid string) {
	v := reflect.ValueOf(instance)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	setIIDWithInfo(v, info, iid)
}

// extractIID extracts the IID string from a fetch result.
// Handles both direct string and wrapped {"value": "0x..."} formats.
func extractIID(result map[string]any) string {
	v, ok := lookupResultValue(result, "_iid")
	if !ok {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// buildPolymorphicFetch builds a fetch clause that includes the type label
// plus the union of all attribute fields from the base type and all registered
// subtypes. This allows polymorphic retrieval in a single query.
func buildPolymorphicFetch(info *ModelInfo, varName string) (string, error) {
	// RegisteredTypes orders parents before children. Include every
	// descendant so a concrete grandchild does not lose its own fields.
	family := map[string]bool{info.TypeName: true}
	var subtypes []*ModelInfo
	for _, sub := range RegisteredTypes() {
		if family[sub.Supertype] {
			family[sub.TypeName] = true
			subtypes = append(subtypes, sub)
		}
	}
	signature := polymorphicProjectionSignature(info, subtypes)
	_, fetch, err := cachedProjection(info, "polymorphic", varName, signature, func() (string, string, error) {
		query, err := compilePolymorphicFetch(info, varName, subtypes)
		return "", query, err
	})
	return fetch, err
}

func compilePolymorphicFetch(info *ModelInfo, varName string, subtypes []*ModelInfo) (string, error) {
	var items []ast.FetchItem
	items = append(items, ast.FetchFunc("_iid", "iid", "$"+varName))
	items = append(items, ast.FetchFunc("_type", "label", "$t"))

	// A list projection works for both single-valued and multi-valued
	// owners. Keep the field order independent of the cardinality.
	positions := make(map[string]int, len(info.Fields))
	addFields := func(model *ModelInfo) {
		for _, fi := range model.Fields {
			name := fi.Tag.Name
			if i, ok := positions[name]; ok {
				if fi.IsSlice {
					items[i] = ast.FetchAttributeList{Key: name, Var: "$" + varName, AttrName: name}
				}
				continue
			}
			positions[name] = len(items)
			items = appendFetchField(items, fi, varName)
		}
	}
	addFields(info)
	for _, sub := range subtypes {
		addFields(sub)
	}
	fetch := ast.Fetch(items...)
	return compileNode(fetch)
}

func appendFetchField(items []ast.FetchItem, fi FieldInfo, varName string) []ast.FetchItem {
	if fi.IsSlice {
		return append(items, ast.FetchAttributeList{
			Key:      fi.Tag.Name,
			Var:      "$" + varName,
			AttrName: fi.Tag.Name,
		})
	}
	return append(items, ast.FetchAttr(fi.Tag.Name, "$"+varName, fi.Tag.Name))
}
