package ast

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/CaliLuke/go-typeql/v3/internal/naming"
)

// IdentifierMatcher determines whether an identifier should be treated as an IID.
type IdentifierMatcher interface {
	IsIID(identifier string) bool
}

// PrefixIdentifierMatcher considers values with the configured prefix as IIDs.
type PrefixIdentifierMatcher struct {
	Prefix string
}

// IsIID reports whether identifier matches the configured IID prefix.
func (m PrefixIdentifierMatcher) IsIID(identifier string) bool {
	if m.Prefix == "" {
		return false
	}
	return strings.HasPrefix(identifier, m.Prefix)
}

// DefaultIdentifierMatcher treats values prefixed with "0x" as TypeDB IIDs.
var DefaultIdentifierMatcher IdentifierMatcher = PrefixIdentifierMatcher{Prefix: "0x"}

// DeleteArtifactOptions configures DeleteArtifact matching behavior.
type DeleteArtifactOptions struct {
	VarName string
	IDAttr  string
	Matcher IdentifierMatcher
}

// PaginatedSearchOptions configures PaginatedSearch output and pagination behavior.
type PaginatedSearchOptions struct {
	VarName        string
	Limit          int
	Offset         int
	Sort           string // "name" for asc, "-name" for desc
	FetchIIDKey    string
	FetchEntityKey string
}

type fluentState struct {
	compiler         Compiler
	mainVar          string
	matchPatterns    []Pattern
	matchLet         []LetAssignment
	deleteStatements []Statement
	insertStatements []Statement
	fetchItems       []FetchItem
	selectVars       []string
	sortClause       *SortClause
	offsetClause     *OffsetClause
	limitClause      *LimitClause
	// Build returns deferred errors from earlier stages.
	err error
}

// Builders copy only the slices they change. Copy the clause slices before
// external callers can edit them through Nodes or BuildNodes.
func (s fluentState) snapshot() []QueryNode {
	s.matchPatterns = clonePatterns(s.matchPatterns)
	s.matchLet = slices.Clone(s.matchLet)
	for i := range s.matchLet {
		a := &s.matchLet[i]
		a.Variables = slices.Clone(a.Variables)
		a.Expression = cloneExpression(a.Expression)
	}
	s.deleteStatements = slices.Clone(s.deleteStatements)
	s.insertStatements = slices.Clone(s.insertStatements)
	for i, stmt := range s.insertStatements {
		if has, ok := stmt.(HasStatement); ok {
			has.Value = cloneValue(has.Value)
			s.insertStatements[i] = has
		}
	}
	s.selectVars = slices.Clone(s.selectVars)
	return s.nodes()
}

func clonePatterns(patterns []Pattern) []Pattern {
	out := slices.Clone(patterns)
	for i, pattern := range out {
		switch p := pattern.(type) {
		case EntityPattern:
			p.Constraints = cloneConstraints(p.Constraints)
			out[i] = p
		case RelationPattern:
			p.RolePlayers = slices.Clone(p.RolePlayers)
			p.Constraints = cloneConstraints(p.Constraints)
			out[i] = p
		case NotPattern:
			p.Patterns = clonePatterns(p.Patterns)
			out[i] = p
		case OrPattern:
			p.Alternatives = slices.Clone(p.Alternatives)
			for j, alt := range p.Alternatives {
				p.Alternatives[j] = clonePatterns(alt)
			}
			out[i] = p
		case AttributePattern:
			p.Value = cloneValue(p.Value)
			out[i] = p
		case ValueComparisonPattern:
			p.Value = cloneExpression(p.Value)
			out[i] = p
		}
	}
	return out
}

func cloneConstraints(constraints []Constraint) []Constraint {
	out := slices.Clone(constraints)
	for i, constraint := range out {
		if has, ok := constraint.(HasConstraint); ok {
			has.Value = cloneExpression(has.Value)
			out[i] = has
		}
	}
	return out
}

func cloneExpression(expr any) any {
	if value, ok := expr.(Value); ok {
		return cloneValue(value)
	}
	// Freeze mutable Go arguments with the same conversion as the compiler.
	// Keep bare strings unchanged because they can refer to variables.
	switch reflect.ValueOf(expr).Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Struct, reflect.Array:
		return ValueFromGo(expr)
	}
	return expr
}

func cloneValue(value Value) Value {
	switch v := value.(type) {
	case FunctionCallValue:
		v.Args = slices.Clone(v.Args)
		for i, arg := range v.Args {
			v.Args[i] = cloneExpression(arg)
		}
		return v
	case ArithmeticValue:
		v.Left = cloneExpression(v.Left)
		v.Right = cloneExpression(v.Right)
		return v
	default:
		return value
	}
}

func (s *fluentState) selectVariables(vars []string) {
	s.selectVars = slices.Grow(slices.Clip(s.selectVars), len(vars))
	for _, v := range vars {
		s.selectVars = append(s.selectVars, ensureVar(v))
	}
}

func (s fluentState) nodes() []QueryNode {
	nodes := make([]QueryNode, 0, 8)
	if len(s.matchLet) > 0 {
		nodes = append(nodes, MatchLetClause{Patterns: s.matchPatterns, Assignments: s.matchLet})
	} else if len(s.matchPatterns) > 0 {
		nodes = append(nodes, Match(s.matchPatterns...))
	}
	if len(s.deleteStatements) > 0 {
		nodes = append(nodes, Delete(s.deleteStatements...))
	}
	if len(s.insertStatements) > 0 {
		nodes = append(nodes, Insert(s.insertStatements...))
	}
	if len(s.selectVars) > 0 {
		nodes = append(nodes, Select(s.selectVars...))
	}
	if s.sortClause != nil {
		nodes = append(nodes, *s.sortClause)
	}
	if s.offsetClause != nil {
		nodes = append(nodes, *s.offsetClause)
	}
	if s.limitClause != nil {
		nodes = append(nodes, *s.limitClause)
	}
	// Fetch must be the terminal pipeline stage in TypeQL 3.x.
	if len(s.fetchItems) > 0 {
		nodes = append(nodes, Fetch(s.fetchItems...))
	}
	return nodes
}

func (s fluentState) build() (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.compiler.CompileBatch(s.nodes(), "")
}

// MatchStage is the pre-output stage for match queries.
// It supports matching/mutation operations and can transition to MatchResultStage.
type MatchStage interface {
	Has(attrName string, value any) MatchStage
	Iid(iid string) MatchStage
	MatchByIdentifier(identifier, attrName string, matcher IdentifierMatcher) MatchStage
	Where(patterns ...Pattern) MatchStage
	Or(alternatives ...[]Pattern) MatchStage
	Let(assignments ...LetAssignment) MatchStage
	Set(attrName string, value any) MatchStage
	DeleteHas(attrVar, ownerVar string) MatchStage
	InsertHas(ownerVar, attrName string, value any) MatchStage
	DeleteThing() MatchStage
	Fetch(varName string, attrNames ...string) MatchResultStage
	Select(vars ...string) MatchResultStage
	Build() (string, error)
	Nodes() []QueryNode
	BuildNodes() []QueryNode
}

// MatchResultStage is the output stage for match queries.
// It supports fetch/select output shaping and pagination/sorting.
type MatchResultStage interface {
	Fetch(varName string, attrNames ...string) MatchResultStage
	Select(vars ...string) MatchResultStage
	Sort(variable, direction string) MatchResultStage
	Limit(count int) MatchResultStage
	Offset(count int) MatchResultStage
	Build() (string, error)
	Nodes() []QueryNode
	BuildNodes() []QueryNode
}

// FunctionStage is the pre-output stage for function-based match-let queries.
type FunctionStage interface {
	Select(vars ...string) FunctionResultStage
}

// FunctionResultStage is the output stage for function queries.
type FunctionResultStage interface {
	Select(vars ...string) FunctionResultStage
	Sort(variable, direction string) FunctionResultStage
	Limit(count int) FunctionResultStage
	Offset(count int) FunctionResultStage
	Build() (string, error)
	Nodes() []QueryNode
	BuildNodes() []QueryNode
}

// MatchBuilder is the concrete immutable builder for entity-first match queries.
type MatchBuilder struct {
	state fluentState
}

// MatchOutputBuilder is the concrete immutable output-stage builder for match queries.
type MatchOutputBuilder struct {
	state fluentState
}

// FunctionBuilder is the concrete immutable pre-output builder for function queries.
type FunctionBuilder struct {
	state fluentState
}

// FunctionOutputBuilder is the concrete immutable output-stage builder for function queries.
type FunctionOutputBuilder struct {
	state fluentState
}

// FluentMatch starts a fluent query with a primary matched variable/type.
func FluentMatch(varName, typeName string) MatchStage {
	v := ensureVar(varName)
	return MatchBuilder{state: fluentState{
		mainVar:       v,
		matchPatterns: []Pattern{Entity(v, typeName)},
	}}
}

// FluentPatterns starts a fluent query from arbitrary match patterns.
func FluentPatterns(patterns ...Pattern) MatchStage {
	return MatchBuilder{state: fluentState{
		mainVar:       inferMainVar(patterns),
		matchPatterns: slices.Clone(patterns),
	}}
}

// MatchFunction starts a fluent function query compiled as match-let.
func MatchFunction(funcName string, args ...any) FunctionStage {
	// Keep the historical float32 spelling for function arguments. Stored
	// attribute values use the widened double representation in ValueFromGo.
	var compiler Compiler
	call, err := joinCompiled(funcName+"(", ", ", ")", args, func(arg any) (string, error) {
		v := reflect.ValueOf(arg)
		for v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() == reflect.Float32 {
			return formatFloat(float32(v.Float())), nil
		}
		return compiler.compileValueOrVar(arg)
	})
	return FunctionBuilder{state: fluentState{
		mainVar: "$result",
		err:     err,
		matchLet: []LetAssignment{{
			Variables:  []string{"$result"},
			Expression: call,
		}},
	}}
}

// Has adds a has constraint to the primary matched variable.
// It requires the first match pattern to be an EntityPattern (as produced by
// FluentMatch or an entity-first FluentPatterns); otherwise a deferred error
// is recorded and returned by Build.
func (b MatchBuilder) Has(attrName string, value any) MatchStage {
	b.state.addPatternConstraint(Has(attrName, ValueFromGo(value)))
	return b
}

// Iid adds an iid constraint to the primary matched variable.
// Like Has, it requires an entity-first builder; otherwise a deferred error
// is recorded and returned by Build.
func (b MatchBuilder) Iid(iid string) MatchStage {
	b.state.addPatternConstraint(Iid(iid))
	return b
}

// MatchByIdentifier matches by IID (as determined by matcher) or falls back to attribute matching.
// Like Has and Iid, it requires an entity-first builder; otherwise a deferred
// error is recorded and returned by Build.
func (b MatchBuilder) MatchByIdentifier(identifier, attrName string, matcher IdentifierMatcher) MatchStage {
	if matcher == nil {
		matcher = DefaultIdentifierMatcher
	}
	if matcher.IsIID(identifier) {
		return b.Iid(identifier)
	}
	return b.Has(attrName, identifier)
}

// Where appends arbitrary patterns to the match clause.
func (b MatchBuilder) Where(patterns ...Pattern) MatchStage {
	b.state.matchPatterns = append(slices.Clip(b.state.matchPatterns), patterns...)
	return b
}

// Or appends an or-pattern with alternatives to the match clause.
func (b MatchBuilder) Or(alternatives ...[]Pattern) MatchStage {
	return b.Where(Or(alternatives...))
}

// Let appends let assignments to the match clause.
func (b MatchBuilder) Let(assignments ...LetAssignment) MatchStage {
	b.state.matchLet = append(slices.Clip(b.state.matchLet), assignments...)
	return b
}

// Set emits a standard Match-Delete-Insert sequence for updating one attribute.
func (b MatchBuilder) Set(attrName string, value any) MatchStage {
	// Keep first-name and first_name distinct in chained updates.
	oldVar := "$old_" + naming.VarLabel(attrName)
	b.state.matchPatterns = append(slices.Clip(b.state.matchPatterns), HasPattern{ThingVar: b.state.mainVar, AttrType: attrName, AttrVar: oldVar})
	b.state.deleteStatements = append(slices.Clip(b.state.deleteStatements), DeleteHas(oldVar, b.state.mainVar))
	b.state.insertStatements = append(slices.Clip(b.state.insertStatements), HasStmt(b.state.mainVar, attrName, ValueFromGo(value)))
	return b
}

// DeleteHas emits an explicit delete-has statement.
func (b MatchBuilder) DeleteHas(attrVar, ownerVar string) MatchStage {
	attr := ensureVar(attrVar)
	if attrVar == "" {
		attr = "$old"
	}
	owner := ensureVar(ownerVar)
	if ownerVar == "" {
		owner = b.state.mainVar
	}
	b.state.deleteStatements = append(slices.Clip(b.state.deleteStatements), DeleteHas(attr, owner))
	return b
}

// InsertHas emits an explicit has insert statement.
func (b MatchBuilder) InsertHas(ownerVar, attrName string, value any) MatchStage {
	owner := ensureVar(ownerVar)
	if ownerVar == "" {
		owner = b.state.mainVar
	}
	b.state.insertStatements = append(slices.Clip(b.state.insertStatements), HasStmt(owner, attrName, ValueFromGo(value)))
	return b
}

// DeleteThing deletes the primary matched variable.
func (b MatchBuilder) DeleteThing() MatchStage {
	b.state.deleteStatements = append(slices.Clip(b.state.deleteStatements), DeleteThingStatement{Variable: b.state.mainVar})
	return b
}

// Fetch fetches one or more attributes from a variable.
func (b MatchBuilder) Fetch(varName string, attrNames ...string) MatchResultStage {
	return MatchOutputBuilder(b).Fetch(varName, attrNames...)
}

// Select adds a select clause with projected variables.
func (b MatchBuilder) Select(vars ...string) MatchResultStage {
	return MatchOutputBuilder(b).Select(vars...)
}

// Nodes returns the compiled AST node sequence before string compilation.
func (b MatchBuilder) Nodes() []QueryNode {
	return b.state.snapshot()
}

// BuildNodes returns the compiled AST node sequence before string compilation.
func (b MatchBuilder) BuildNodes() []QueryNode {
	return b.Nodes()
}

// Build compiles the fluent query into TypeQL. It returns any deferred
// builder error (e.g. a constraint that could not be attached) instead of
// silently dropping the offending clause.
func (b MatchBuilder) Build() (string, error) {
	return b.state.build()
}

// Fetch adds fetch attributes in output stage.
func (b MatchOutputBuilder) Fetch(varName string, attrNames ...string) MatchResultStage {
	v := ensureVar(varName)
	items := slices.Grow(slices.Clip(b.state.fetchItems), len(attrNames))
	for _, attr := range attrNames {
		items = append(items, FetchAttr(attr, v, attr))
	}
	b.state.fetchItems = items
	return b
}

// Select adds a select clause with projected variables in output stage.
func (b MatchOutputBuilder) Select(vars ...string) MatchResultStage {
	b.state.selectVariables(vars)
	return b
}

// Sort configures a sort clause in output stage.
func (b MatchOutputBuilder) Sort(variable, direction string) MatchResultStage {
	b.state.sortClause = new(Sort(ensureVar(variable), direction))
	return b
}

// Limit configures a limit clause in output stage.
func (b MatchOutputBuilder) Limit(count int) MatchResultStage {
	b.state.limitClause = new(Limit(count))
	return b
}

// Offset configures an offset clause in output stage.
func (b MatchOutputBuilder) Offset(count int) MatchResultStage {
	b.state.offsetClause = new(Offset(count))
	return b
}

// Nodes returns the compiled AST node sequence before string compilation.
func (b MatchOutputBuilder) Nodes() []QueryNode {
	return b.state.snapshot()
}

// BuildNodes returns the compiled AST node sequence before string compilation.
func (b MatchOutputBuilder) BuildNodes() []QueryNode {
	return b.Nodes()
}

// Build compiles the fluent query into TypeQL. It returns any deferred
// builder error carried over from earlier stages.
func (b MatchOutputBuilder) Build() (string, error) {
	return b.state.build()
}

// Select transitions function query to output stage.
func (b FunctionBuilder) Select(vars ...string) FunctionResultStage {
	return FunctionOutputBuilder(b).Select(vars...)
}

// Select adds additional selected variables in output stage.
func (b FunctionOutputBuilder) Select(vars ...string) FunctionResultStage {
	b.state.selectVariables(vars)
	return b
}

// Sort configures a sort clause.
func (b FunctionOutputBuilder) Sort(variable, direction string) FunctionResultStage {
	b.state.sortClause = new(Sort(ensureVar(variable), direction))
	return b
}

// Limit configures a limit clause.
func (b FunctionOutputBuilder) Limit(count int) FunctionResultStage {
	b.state.limitClause = new(Limit(count))
	return b
}

// Offset configures an offset clause.
func (b FunctionOutputBuilder) Offset(count int) FunctionResultStage {
	b.state.offsetClause = new(Offset(count))
	return b
}

// Nodes returns the compiled AST node sequence before string compilation.
func (b FunctionOutputBuilder) Nodes() []QueryNode {
	return b.state.snapshot()
}

// BuildNodes returns the compiled AST node sequence before string compilation.
func (b FunctionOutputBuilder) BuildNodes() []QueryNode {
	return b.Nodes()
}

// Build compiles the fluent query into TypeQL.
func (b FunctionOutputBuilder) Build() (string, error) {
	return b.state.build()
}

// UpdateAttribute builds the standard Match-Delete-Insert sequence for one attribute update.
func UpdateAttribute(varName, typeName, attrName string, value any) (string, error) {
	return FluentMatch(varName, typeName).
		Set(attrName, value).
		Build()
}

// DeleteArtifact builds a delete query that matches by IID or fallback attribute.
func DeleteArtifact(identifier, typeName string) (string, error) {
	return DeleteArtifactWithOptions(identifier, typeName, DeleteArtifactOptions{})
}

// DeleteArtifactWithOptions builds a delete query with custom identifier matching options.
func DeleteArtifactWithOptions(identifier, typeName string, opts DeleteArtifactOptions) (string, error) {
	varName := opts.VarName
	if varName == "" {
		varName = "n"
	}
	idAttr := opts.IDAttr
	if idAttr == "" {
		idAttr = "display_id"
	}
	return FluentMatch(varName, typeName).
		MatchByIdentifier(identifier, idAttr, opts.Matcher).
		DeleteThing().
		Build()
}

// PaginatedSearch builds a standard typed search with sorting and pagination/fetch options.
func PaginatedSearch(types []string, opts PaginatedSearchOptions) (string, error) {
	varName := opts.VarName
	if varName == "" {
		varName = "n"
	}
	v := ensureVar(varName)

	state := fluentState{mainVar: v}
	if len(types) == 1 {
		state.matchPatterns = []Pattern{Entity(v, types[0])}
	}
	if len(types) > 1 {
		alternatives := make([][]Pattern, 0, len(types))
		for _, typeName := range types {
			alternatives = append(alternatives, []Pattern{Entity(v, typeName)})
		}
		state.matchPatterns = []Pattern{Or(alternatives...)}
	}

	if opts.Sort != "" {
		direction := "asc"
		sortAttr := opts.Sort
		if strings.HasPrefix(sortAttr, "-") {
			direction = "desc"
			sortAttr = strings.TrimPrefix(sortAttr, "-")
		}
		// Sort operands must be plain variables, so bind the attribute first
		// ($n has <attr> $sort_<attr>) and sort on the bound variable.
		sortVar := "$sort_" + strings.ReplaceAll(sortAttr, "-", "_")
		state.matchPatterns = append(state.matchPatterns,
			HasPattern{ThingVar: v, AttrType: sortAttr, AttrVar: sortVar})
		state.sortClause = new(Sort(sortVar, direction))
	}
	if opts.Offset > 0 {
		state.offsetClause = new(Offset(opts.Offset))
	}
	if opts.Limit > 0 {
		state.limitClause = new(Limit(opts.Limit))
	}

	iidKey := opts.FetchIIDKey
	if iidKey == "" {
		iidKey = "_iid"
	}
	entityKey := opts.FetchEntityKey
	if entityKey == "" {
		entityKey = "entity"
	}
	state.fetchItems = []FetchItem{
		FetchFunc(iidKey, "iid", v),
		FetchWildcard{Key: entityKey, Var: v},
	}

	return state.build()
}

// addPatternConstraint attaches a constraint to the first match pattern.
// The first pattern must be an EntityPattern; otherwise a deferred error is
// recorded and returned by Build, so misuse never silently drops a filter.
// The constraint slice is copied before appending so builders forked from a
// common ancestor never share (and corrupt) a constraint backing array.
func (s *fluentState) addPatternConstraint(constraint Constraint) {
	if s.err != nil {
		return
	}
	if len(s.matchPatterns) == 0 {
		s.err = fmt.Errorf("fluent: cannot attach %T constraint: builder has no match patterns", constraint)
		return
	}
	first, ok := s.matchPatterns[0].(EntityPattern)
	if !ok {
		s.err = fmt.Errorf("fluent: cannot attach %T constraint: first match pattern is %T, not EntityPattern (Has/Iid/MatchByIdentifier require an entity-first builder; use Where for other patterns)", constraint, s.matchPatterns[0])
		return
	}
	first.Constraints = append(slices.Clip(first.Constraints), constraint)
	s.matchPatterns = slices.Clone(s.matchPatterns)
	s.matchPatterns[0] = first
}

func inferMainVar(patterns []Pattern) string {
	for _, pattern := range patterns {
		switch p := pattern.(type) {
		case EntityPattern:
			if p.Variable != "" {
				return p.Variable
			}
		case RelationPattern:
			if p.Variable != "" {
				return p.Variable
			}
		case HasPattern:
			if p.ThingVar != "" {
				return p.ThingVar
			}
		case ValueComparisonPattern:
			if p.Var != "" {
				return p.Var
			}
		}
	}
	return "$n"
}

func ensureVar(v string) string {
	if strings.HasPrefix(v, "$") {
		return v
	}
	return "$" + v
}
