package gotype

import (
	"context"
	"fmt"

	"github.com/CaliLuke/go-typeql/v3/ast"
)

// AggregateQuery runs a reduce query and returns a single numeric result.
type AggregateQuery[T any] struct {
	mgr     *Manager[T]
	filters []Filter
	attr    string
	fn      string
}

// Sum creates an aggregate query for the sum of an attribute.
func (q *Query[T]) Sum(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "sum"}
}

// Avg creates an aggregate query for the mean of an attribute.
func (q *Query[T]) Avg(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "mean"}
}

// Min creates an aggregate query for the minimum of an attribute.
func (q *Query[T]) Min(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "min"}
}

// Max creates an aggregate query for the maximum of an attribute.
func (q *Query[T]) Max(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "max"}
}

// Median creates an aggregate query for the median of an attribute.
func (q *Query[T]) Median(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "median"}
}

// Std creates an aggregate query for the standard deviation of an attribute.
func (q *Query[T]) Std(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "std"}
}

// Variance creates an aggregate query for the sample variance of an attribute.
func (q *Query[T]) Variance(attr string) *AggregateQuery[T] {
	return &AggregateQuery[T]{mgr: q.mgr, filters: q.filters, attr: attr, fn: "variance"}
}

// Execute runs the aggregate query and returns the result as float64.
func (aq *AggregateQuery[T]) Execute(ctx context.Context) (float64, error) {
	q := Query[T]{mgr: aq.mgr, filters: aq.filters}
	spec := AggregateSpec{Fn: aq.fn, Attr: aq.attr}
	results, err := q.Aggregate(ctx, spec)
	if err != nil {
		return 0, fmt.Errorf("%s %s.%s: %w", aq.fn, aq.mgr.info.TypeName, aq.attr, err)
	}
	return results[spec.key()], nil
}

// AggregateSpec describes a single aggregation to compute.
type AggregateSpec struct {
	Attr string
	Fn   string // sum, mean, avg, min, max, std, median, variance, count
}

func (s AggregateSpec) key() string { return s.Fn + "_" + s.Attr }

func (s AggregateSpec) reducer() (string, error) {
	switch s.Fn {
	case "avg":
		return "mean", nil
	case "variance":
		return "std", nil
	case "sum", "mean", "min", "max", "std", "median", "count":
		return s.Fn, nil
	default:
		return "", fmt.Errorf("unknown aggregate function %q", s.Fn)
	}
}

// Aggregate runs multiple aggregations in one call and returns named results.
// Each spec produces a result keyed by "fn_attr" (for example, "sum_age").
func (q *Query[T]) Aggregate(ctx context.Context, specs ...AggregateSpec) (map[string]float64, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	result, err := q.reduce(ctx, "", specs)
	if err != nil {
		return nil, fmt.Errorf("aggregate %s: %w", q.mgr.info.TypeName, err)
	}
	if len(result.rows) == 0 {
		return nil, nil
	}
	return result.values(result.rows[0], specs)
}

// GroupByQuery groups results by an attribute and supports aggregate operations.
type GroupByQuery[T any] struct {
	query   Query[T]
	groupBy string
}

// GroupBy creates a grouped query for computing per-group aggregates.
func (q *Query[T]) GroupBy(attr string) *GroupByQuery[T] {
	return &GroupByQuery[T]{query: *q, groupBy: attr}
}

// Aggregate runs aggregations per group and returns results keyed by group value.
// Returns map[groupValue]map[aggKey]float64, where aggKey is "fn_attr".
func (gq *GroupByQuery[T]) Aggregate(ctx context.Context, specs ...AggregateSpec) (map[string]map[string]float64, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if err := validateAttrName(gq.groupBy); err != nil {
		return nil, err
	}
	result, err := gq.query.reduce(ctx, gq.groupBy, specs)
	if err != nil {
		return nil, fmt.Errorf("groupby %s: %w", gq.query.mgr.info.TypeName, err)
	}
	groupVar := result.group
	results := make(map[string]map[string]float64, len(result.rows))
	for _, row := range result.rows {
		group, ok := lookupResultValue(row, groupVar)
		if !ok || group == nil {
			return nil, fmt.Errorf("groupby: missing group variable %q", groupVar)
		}
		values, err := result.values(row, specs)
		if err != nil {
			return nil, err
		}
		results[fmt.Sprint(group)] = values
	}
	return results, nil
}

// The filter compiler allocates the names of the group and each result.
// Use those same names to read rows even if a filter reserves a name.
type reduction struct {
	group   string
	outputs []string
	rows    []map[string]any
}

func (q *Query[T]) reduce(ctx context.Context, group string, specs []AggregateSpec) (*reduction, error) {
	ctx, span := q.mgr.startOp(ctx, "gotype.Query.Aggregate")
	defer span.End(nil)
	m, err := q.newMatch()
	if err != nil {
		return nil, err
	}
	result := &reduction{outputs: make([]string, len(specs))}
	clause := ast.ReduceClause{Assignments: make([]ast.ReduceAssignment, len(specs))}
	if group != "" {
		result.group = m.attr(group)
		clause.GroupBy = "$" + result.group
	}
	for i, spec := range specs {
		if err := validateAttrName(spec.Attr); err != nil {
			return nil, err
		}
		fn, err := spec.reducer()
		if err != nil {
			return nil, err
		}
		attr := m.attr(spec.Attr)
		result.outputs[i] = m.output(famReduce, i)
		clause.Assignments[i] = ast.ReduceAssignment{
			Variable:   "$" + result.outputs[i],
			Expression: ast.AggregateExpr{FuncName: fn, Var: "$" + attr},
		}
	}
	match, err := m.match()
	if err != nil {
		return nil, err
	}
	reduce, err := compileNode(clause)
	if err != nil {
		return nil, err
	}
	result.rows, err = q.mgr.readQuery(ctx, match+"\n"+reduce)
	return result, err
}

func (r *reduction) values(row map[string]any, specs []AggregateSpec) (map[string]float64, error) {
	values := make(map[string]float64, len(specs))
	for i, spec := range specs {
		v, err := floatFromResult(row, r.outputs[i])
		if err != nil {
			return nil, fmt.Errorf("aggregate %s: %w", spec.key(), err)
		}
		// TypeDB exposes standard deviation as a reducer. Its square is the variance.
		if spec.Fn == "variance" {
			v *= v
		}
		values[spec.key()] = v
	}
	return values, nil
}
