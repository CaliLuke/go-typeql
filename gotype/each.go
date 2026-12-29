package gotype

import (
	"context"
	"errors"
	"fmt"
)

// ErrStopIteration stops ForEach without returning an error. A callback may
// return this value directly or wrap it with fmt.Errorf and %w.
var ErrStopIteration = errors.New("gotype: stop iteration")

// ForEach reads matching models and calls fn once per answer row. The callback
// may retain its *T: each row is hydrated into a separate model. Returning
// ErrStopIteration ends the read successfully; other errors stop and return.
// When the transaction supports row streaming, no result slice is retained.
// Otherwise the transaction first materializes all raw rows, but the ORM
// still hydrates and delivers one model at a time.
func (m *Manager[T]) ForEach(ctx context.Context, filters map[string]any, fn func(*T) error) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.ForEach")
	defer span.End(nil)
	return m.forEachFiltered(ctx, filters, false, fn)
}

// ForEachWithRoles streams models with their role players, like GetWithRoles.
// Nested role-player models are separately hydrated and safe to retain.
func (m *Manager[T]) ForEachWithRoles(ctx context.Context, filters map[string]any, fn func(*T) error) error {
	ctx, span := m.startOp(ctx, "gotype.Manager.ForEachWithRoles")
	defer span.End(nil)
	return m.forEachFiltered(ctx, filters, true, fn)
}

func (m *Manager[T]) forEachFiltered(ctx context.Context, filters map[string]any, withRoles bool, fn func(*T) error) error {
	op := "for_each"
	if withRoles {
		op = "for_each_with_roles"
	}
	if fn == nil {
		return fmt.Errorf("%s %s: callback must not be nil", op, m.info.TypeName)
	}
	query, err := m.filteredQuery(filters, withRoles)
	if err != nil {
		return fmt.Errorf("%s %s: %w", op, m.info.TypeName, err)
	}
	return m.readEach(ctx, query, fn)
}

// ForEach runs the fluent query and delivers one owned model per answer row.
// Filters, sorting, offset, and limit match Execute. Returning
// ErrStopIteration from fn ends the read without an error.
func (q *Query[T]) ForEach(ctx context.Context, fn func(*T) error) error {
	ctx, span := q.mgr.startOp(ctx, "gotype.Query.ForEach")
	defer span.End(nil)
	if fn == nil {
		return fmt.Errorf("query %s: callback must not be nil", q.mgr.info.TypeName)
	}
	query, err := q.buildQuery()
	if err != nil {
		return fmt.Errorf("query %s: build: %w", q.mgr.info.TypeName, err)
	}
	if err := q.mgr.readEach(ctx, query, fn); err != nil {
		return fmt.Errorf("query %s: %w", q.mgr.info.TypeName, err)
	}
	return nil
}

func (m *Manager[T]) readEach(ctx context.Context, query string, fn func(*T) error) error {
	stopped := false
	err := m.readModels(ctx, query, func(_ int, instance *T) error {
		err := fn(instance)
		stopped = errors.Is(err, ErrStopIteration)
		return err
	})
	if stopped && errors.Is(err, ErrStopIteration) {
		return nil
	}
	return err
}

func (m *Manager[T]) readHydrated(ctx context.Context, query string) ([]*T, error) {
	var instances []*T
	err := m.readModels(ctx, query, func(count int, instance *T) error {
		if instances == nil {
			instances = make([]*T, 0, count)
		}
		instances = append(instances, instance)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return instances, nil
}

func (m *Manager[T]) readModels(ctx context.Context, query string, fn func(int, *T) error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("read: context cancelled: %w", err)
	}
	tx := m.tx
	if tx == nil {
		var err error
		tx, err = m.db.TransactionContext(ctx, ReadTransaction)
		if err != nil {
			return fmt.Errorf("open read transaction: %w", err)
		}
		defer tx.Close()
	}
	err := queryEachRow(ctx, tx, query, func(count int, row map[string]any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		instance, err := hydrateNewWithInfo[T](m.info, row)
		if err != nil {
			return fmt.Errorf("hydrate %s: %w", m.info.TypeName, err)
		}
		return fn(count, instance)
	})
	if err != nil {
		return err
	}
	return ctx.Err()
}

func queryEachRow(ctx context.Context, tx Tx, query string, fn func(int, map[string]any) error) error {
	if stream, ok := tx.(rowQueryTx); ok {
		return stream.QueryEachWithContext(ctx, query, fn)
	}
	rows, err := tx.QueryWithContext(ctx, query)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := fn(len(rows), row); err != nil {
			return err
		}
	}
	return nil
}
