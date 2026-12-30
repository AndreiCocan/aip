package postgres

import (
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/ordering"
)

// OrderFunc builds a custom PostgreSQL ORDER BY item for a column and direction.
type OrderFunc func(col *Column, dir ordering.Direction) (Clause, error)

// OrderTerm describes one compiled item in an [OrderClause].
type OrderTerm struct {
	fieldPath    string
	column       *Column
	expr         Clause
	collation    Ident
	dir          ordering.Direction
	nullsOrder   ordering.NullsOrder
	nullable     bool
	isTieBreaker bool
	isCustom     bool
}

// FieldPath returns the API field path for this term.
func (t OrderTerm) FieldPath() string {
	return t.fieldPath
}

// Column returns the underlying table column, or nil for custom expressions.
func (t OrderTerm) Column() *Column {
	return t.column
}

// Expr returns a copy of the SQL expression clause for this term.
func (t OrderTerm) Expr() Clause {
	return t.expr.Clone()
}

// Collation returns the optional PostgreSQL collation identifier applied to this term.
func (t OrderTerm) Collation() Ident {
	return t.collation
}

// Direction returns the sort direction (ascending or descending).
func (t OrderTerm) Direction() ordering.Direction {
	return t.dir
}

// IsDesc reports whether the term sorts in descending order.
func (t OrderTerm) IsDesc() bool {
	return t.dir == ordering.Desc
}

// NullsOrder returns the explicit NULLS ordering setting for this term.
func (t OrderTerm) NullsOrder() ordering.NullsOrder {
	return t.nullsOrder
}

// EffectiveNulls returns the resolved PostgreSQL NULLS placement for this term's
// direction (NULLS LAST for ASC, NULLS FIRST for DESC by default).
func (t OrderTerm) EffectiveNulls() ordering.NullsOrder {
	return t.nullsOrder.Effective(t.dir)
}

// Nullable reports whether the underlying expression can evaluate to NULL.
func (t OrderTerm) Nullable() bool {
	return t.nullable
}

// IsTieBreaker reports whether this term was appended as a deterministic tie-breaker.
func (t OrderTerm) IsTieBreaker() bool {
	return t.isTieBreaker
}

// IsCustom reports whether this term was compiled by an [OrderFunc].
func (t OrderTerm) IsCustom() bool {
	return t.isCustom
}

// HasArgs reports whether this term binds any SQL parameters.
func (t OrderTerm) HasArgs() bool {
	return len(t.expr.Args) > 0
}

// OrderClause is an immutable compiled PostgreSQL ORDER BY clause with
// structured term metadata consumed by [Table.Paginate] and [CursorWhere].
// Its embedded [Clause] holds the full "ORDER BY ..." SQL and 1-based arguments.
type OrderClause struct {
	Clause
	terms         []OrderTerm
	items         Clause
	hasTieBreaker bool
	hasCustom     bool
}

// IsEmpty reports whether c is nil or contains no ordering terms.
func (c *OrderClause) IsEmpty() bool {
	return c == nil || len(c.terms) == 0
}

// Len returns the number of ordering terms in c.
func (c *OrderClause) Len() int {
	if c == nil {
		return 0
	}
	return len(c.terms)
}

// Term returns the ordering term at index, or false if index is out of range.
func (c *OrderClause) Term(index int) (OrderTerm, bool) {
	if c == nil || index < 0 || index >= len(c.terms) {
		return OrderTerm{}, false
	}
	return c.terms[index], true
}

// Terms returns an iterator over all ordering terms in order.
func (c *OrderClause) Terms() iter.Seq[OrderTerm] {
	return func(yield func(OrderTerm) bool) {
		if c == nil {
			return
		}
		for _, t := range c.terms {
			if !yield(t) {
				return
			}
		}
	}
}

// Items returns the comma-separated ORDER BY item list without the "ORDER BY " prefix.
func (c *OrderClause) Items() Clause {
	if c == nil || len(c.terms) == 0 {
		return Clause{}
	}
	return c.items.Clone()
}

// HasTieBreaker reports whether c includes at least one tie-breaker term.
func (c *OrderClause) HasTieBreaker() bool {
	return c != nil && c.hasTieBreaker
}

// HasCustom reports whether c includes any term produced by an [OrderFunc].
func (c *OrderClause) HasCustom() bool {
	return c != nil && c.hasCustom
}

// UniformDirection returns the shared direction and true when every term in c
// is non-custom and sorts in the same direction.
func (c *OrderClause) UniformDirection() (ordering.Direction, bool) {
	if c == nil || len(c.terms) == 0 || c.hasCustom {
		return ordering.Asc, false
	}
	dir := c.terms[0].dir
	for i := 1; i < len(c.terms); i++ {
		if c.terms[i].dir != dir {
			return ordering.Asc, false
		}
	}
	return dir, true
}

// AllNonNull reports whether c is non-empty, has no custom terms, and every
// term references a non-nullable column.
func (c *OrderClause) AllNonNull() bool {
	if c == nil || len(c.terms) == 0 || c.hasCustom {
		return false
	}
	for _, t := range c.terms {
		if t.nullable {
			return false
		}
	}
	return true
}

// CanUseTupleSeek reports whether keyset pagination over c can emit a single
// PostgreSQL row-value comparison such as (a, b) > ($1, $2).
func (c *OrderClause) CanUseTupleSeek() bool {
	if !c.AllNonNull() {
		return false
	}
	_, uniform := c.UniformDirection()
	return uniform
}

func newOrderError(reason string, cause error, message string, metadata map[string]string) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	return aipstatus.MustNew(aipstatus.CodeInvalidArgument, message, info).
		WithCause(cause).
		WithDetails(aipstatus.BadRequest{
			FieldViolations: []aipstatus.FieldViolation{
				{Field: "order_by", Description: message, Reason: reason},
			},
		})
}

type orderConfig struct {
	defaultOrder       ordering.Order
	disableTieBreaker  bool
	matchTieBreakerDir bool
	explicitNulls      bool
	qualifiedColumns   bool
	custom             map[string]OrderFunc
}

func validateTableOrderConfig(t *Table, cfg TableConfig) (orderConfig, error) {
	for _, fp := range slices.Sorted(maps.Keys(cfg.OrderColumns)) {
		fn := cfg.OrderColumns[fp]
		if strings.TrimSpace(fp) == "" {
			return orderConfig{}, fmt.Errorf("%w: custom order field path must not be empty", ErrInvalidOption)
		}
		if fn == nil {
			return orderConfig{}, fmt.Errorf("%w: custom order function for %q must not be nil", ErrInvalidOption, fp)
		}
		if _, ok := t.Lookup(fp); !ok {
			if _, okRN := t.lookupResourceName(fp); !okRN {
				return orderConfig{}, fmt.Errorf("%w: custom order references unknown field %q", ErrInvalidTable, fp)
			}
		}
	}
	if !cfg.DefaultOrder.IsEmpty() {
		if err := validateTableOrder(t, cfg.OrderColumns, "default order", cfg.DefaultOrder); err != nil {
			return orderConfig{}, err
		}
	}
	return orderConfig{
		defaultOrder:       cfg.DefaultOrder,
		disableTieBreaker:  cfg.DisableTieBreaker,
		matchTieBreakerDir: !cfg.PreserveTieBreakerDirection,
		explicitNulls:      cfg.ExplicitNulls,
		qualifiedColumns:   cfg.QualifiedColumns,
		custom:             maps.Clone(cfg.OrderColumns),
	}, nil
}

func validateTableOrder(t *Table, custom map[string]OrderFunc, label string, ord ordering.Order) error {
	for term := range ord.Terms() {
		path := term.Path()
		if _, ok := custom[path]; ok {
			continue
		}
		if rn, ok := t.lookupResourceName(path); ok {
			if !rn.sortable {
				return fmt.Errorf("%w: %s references unsortable resource name %q", ErrInvalidTable, label, path)
			}
			continue
		}
		col, rem, ok := t.ResolveField(path)
		if !ok {
			return fmt.Errorf("%w: %s references unknown field %q", ErrInvalidTable, label, path)
		}
		if !col.isSortablePath(rem) {
			return fmt.Errorf("%w: %s references unsortable field %q", ErrInvalidTable, label, path)
		}
	}
	return nil
}

// Order compiles a validated [ordering.Plan] into a 1-based PostgreSQL
// [OrderClause]. When plan is nil or empty, it falls back to
// [TableConfig.DefaultOrder] and the table's configured tie-breaker.
// Returns [ErrInvalidTable], [ErrUnknownOrderField], [ErrUnsortableField], or
// [ErrInvalidCustomOrder] on invalid input.
func (t *Table) Order(plan *ordering.Plan) (*OrderClause, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: table must not be nil", ErrInvalidTable)
	}
	cfg := t.orderCfg
	if plan == nil || plan.IsEmpty() {
		return t.compileOrderRaw(ordering.Order{}, cfg)
	}
	terms := make([]OrderTerm, 0, plan.Len()+t.tieBreakerCount(cfg))
	for cl := range plan.Clauses() {
		compiled, err := t.compileOrderTerms(cfg, cl.Path(), cl.Direction(), cl.Nulls(), cl.IsTieBreaker())
		if err != nil {
			return nil, err
		}
		terms = append(terms, compiled...)
	}
	var err error
	terms, err = t.appendOrderTieBreakers(cfg, terms)
	if err != nil {
		return nil, err
	}
	return finalizeOrder(terms, cfg)
}

// OrderRaw compiles a parsed [ordering.Order] directly into a 1-based
// PostgreSQL [OrderClause] without requiring an [ordering.Plan].
// Returns [ErrInvalidTable], [ErrUnknownOrderField], [ErrUnsortableField], or
// [ErrInvalidCustomOrder] on invalid input.
func (t *Table) OrderRaw(ord ordering.Order) (*OrderClause, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: table must not be nil", ErrInvalidTable)
	}
	return t.compileOrderRaw(ord, t.orderCfg)
}

func (t *Table) compileOrderRaw(ord ordering.Order, cfg orderConfig) (*OrderClause, error) {
	active := ord
	if active.IsEmpty() && !cfg.defaultOrder.IsEmpty() {
		active = cfg.defaultOrder
	}
	terms := make([]OrderTerm, 0, active.Len()+t.tieBreakerCount(cfg))
	for term := range active.Terms() {
		compiled, err := t.compileOrderTerms(cfg, term.Path(), term.Direction(), ordering.NullsDefault, false)
		if err != nil {
			return nil, err
		}
		terms = append(terms, compiled...)
	}
	var err error
	terms, err = t.appendOrderTieBreakers(cfg, terms)
	if err != nil {
		return nil, err
	}
	return finalizeOrder(terms, cfg)
}

func (t *Table) tieBreakerCount(cfg orderConfig) int {
	if cfg.disableTieBreaker {
		return 0
	}
	return t.TieBreakerLen()
}

func (t *Table) compileOrderTerms(
	cfg orderConfig,
	fieldPath string,
	dir ordering.Direction,
	overrideNulls ordering.NullsOrder,
	isTieBreaker bool,
) ([]OrderTerm, error) {
	if !dir.Valid() {
		return nil, fmt.Errorf("%w: invalid direction %v", ErrInvalidOption, dir)
	}
	if !overrideNulls.Valid() {
		return nil, fmt.Errorf("%w: invalid nulls order %v", ErrInvalidOption, overrideNulls)
	}
	if fn, ok := cfg.custom[fieldPath]; ok {
		col, _ := t.Lookup(fieldPath)
		ct, err := buildCustomOrderTerm(fieldPath, col, dir, isTieBreaker, fn)
		if err != nil {
			return nil, err
		}
		return []OrderTerm{ct}, nil
	}
	if rn, ok := t.lookupResourceName(fieldPath); ok {
		if !rn.sortable {
			return nil, newOrderError(
				ReasonUnsortableField,
				ErrUnsortableField,
				fmt.Sprintf("Field %q is not sortable.", fieldPath),
				map[string]string{"field": fieldPath},
			)
		}
		out := make([]OrderTerm, len(rn.vars))
		for i, v := range rn.vars {
			out[i] = buildColumnOrderTerm(v.col.FieldPath(), v.col, "", dir, overrideNulls, isTieBreaker, cfg.qualifiedColumns)
		}
		return out, nil
	}

	col, rem, ok := t.ResolveField(fieldPath)
	if !ok {
		return nil, newOrderError(
			ReasonUnknownOrderField,
			ErrUnknownOrderField,
			fmt.Sprintf("Unknown ordering field %q.", fieldPath),
			map[string]string{"field": fieldPath},
		)
	}
	if !col.isSortablePath(rem) {
		return nil, newOrderError(
			ReasonUnsortableField,
			ErrUnsortableField,
			fmt.Sprintf("Field %q is not sortable.", fieldPath),
			map[string]string{"field": fieldPath},
		)
	}
	return []OrderTerm{buildColumnOrderTerm(fieldPath, col, rem, dir, overrideNulls, isTieBreaker, cfg.qualifiedColumns)}, nil
}

func buildColumnOrderTerm(
	fieldPath string,
	col *Column,
	rem string,
	dir ordering.Direction,
	overrideNulls ordering.NullsOrder,
	isTieBreaker bool,
	qualifiedColumns bool,
) OrderTerm {
	nulls := col.NullsOrder()
	if overrideNulls != ordering.NullsDefault {
		nulls = overrideNulls
	}
	baseSQL := col.SQL()
	if qualifiedColumns {
		baseSQL = col.QualifiedSQL()
	}
	var expr Clause
	nullable := col.Nullable()
	if rem != "" {
		expr = buildJSONBSubpathExpr(baseSQL, rem)
		nullable = true
	} else {
		expr = Clause{SQL: baseSQL}
	}
	return OrderTerm{
		fieldPath:    fieldPath,
		column:       col,
		expr:         expr,
		collation:    col.Collation(),
		dir:          dir,
		nullsOrder:   nulls,
		nullable:     nullable,
		isTieBreaker: isTieBreaker,
	}
}

func buildCustomOrderTerm(
	fieldPath string,
	col *Column,
	dir ordering.Direction,
	isTieBreaker bool,
	fn OrderFunc,
) (OrderTerm, error) {
	c, err := fn(col, dir)
	if err != nil {
		return OrderTerm{}, fmt.Errorf("%w: field %q: %w", ErrInvalidCustomOrder, fieldPath, err)
	}
	if strings.TrimSpace(c.SQL) == "" {
		return OrderTerm{}, fmt.Errorf("%w: field %q: custom order SQL must not be empty", ErrInvalidCustomOrder, fieldPath)
	}
	validated, err := c.Rebind(1)
	if err != nil {
		return OrderTerm{}, fmt.Errorf("%w: field %q: %w", ErrInvalidCustomOrder, fieldPath, err)
	}
	return OrderTerm{
		fieldPath:    fieldPath,
		column:       col,
		expr:         validated,
		dir:          dir,
		nullsOrder:   col.NullsOrder(),
		nullable:     col.Nullable(),
		isTieBreaker: isTieBreaker,
		isCustom:     true,
	}, nil
}

func buildJSONBSubpathExpr(baseSQL, rem string) Clause {
	var b sqlBuilder
	b.writeSQL(baseSQL)
	var prev string
	hasPrev := false
	for seg := range strings.SplitSeq(rem, ".") {
		if hasPrev {
			b.writeSQL("->")
			b.writeArg(prev)
		}
		prev = seg
		hasPrev = true
	}
	b.writeSQL("->>")
	b.writeArg(prev)
	c, _ := b.build()
	return c
}

func (t *Table) appendOrderTieBreakers(cfg orderConfig, terms []OrderTerm) ([]OrderTerm, error) {
	if cfg.disableTieBreaker {
		return terms, nil
	}
	matchDir := ordering.Asc
	hasMatchDir := cfg.matchTieBreakerDir && len(terms) > 0
	if hasMatchDir {
		matchDir = terms[len(terms)-1].dir
	}
	return t.appendDefaultTieBreakers(cfg, terms, hasMatchDir, matchDir)
}

func (t *Table) appendDefaultTieBreakers(
	cfg orderConfig,
	terms []OrderTerm,
	hasMatchDir bool,
	matchDir ordering.Direction,
) ([]OrderTerm, error) {
	for col := range t.TieBreaker() {
		path := col.FieldPath()
		if containsOrderTermPath(terms, path) {
			continue
		}
		dir := ordering.Asc
		if hasMatchDir {
			dir = matchDir
		}
		compiled, err := t.compileOrderTerms(cfg, path, dir, ordering.NullsDefault, true)
		if err != nil {
			return nil, err
		}
		terms = append(terms, compiled...)
	}
	return terms, nil
}

func containsOrderTermPath(terms []OrderTerm, path string) bool {
	for _, t := range terms {
		if t.fieldPath == path {
			return true
		}
	}
	return false
}

func finalizeOrder(terms []OrderTerm, cfg orderConfig) (*OrderClause, error) {
	if len(terms) == 0 {
		return &OrderClause{}, nil
	}
	b, err := newSQLBuilder(1)
	if err != nil {
		return nil, err
	}
	hasTieBreaker := false
	hasCustom := false
	for i, term := range terms {
		if i > 0 {
			b.writeSQL(", ")
		}
		if term.isTieBreaker {
			hasTieBreaker = true
		}
		if term.isCustom {
			hasCustom = true
			b.appendClause(term.expr)
			continue
		}
		writeOrderTermSQL(b, term, cfg.explicitNulls)
	}
	items, err := b.build()
	if err != nil {
		return nil, err
	}
	return &OrderClause{
		Clause: Clause{
			SQL:  "ORDER BY " + items.SQL,
			Args: slices.Clone(items.Args),
		},
		terms:         terms,
		items:         items,
		hasTieBreaker: hasTieBreaker,
		hasCustom:     hasCustom,
	}, nil
}

func writeOrderTermSQL(b *sqlBuilder, t OrderTerm, explicitNulls bool) {
	hasCollation := !t.collation.IsZero()
	wrapForCollation := hasCollation && (t.HasArgs() || (t.column != nil && t.column.IsExpression()))
	if wrapForCollation {
		b.writeByte('(')
	}
	b.appendClause(t.expr)
	if wrapForCollation {
		b.writeByte(')')
	}
	if hasCollation {
		b.writeSQL(" COLLATE ")
		b.writeIdent(t.collation)
	}
	if t.dir == ordering.Desc {
		b.writeSQL(" DESC")
	} else {
		b.writeSQL(" ASC")
	}
	if explicitNulls || t.nullsOrder != ordering.NullsDefault {
		if t.EffectiveNulls() == ordering.NullsFirst {
			b.writeSQL(" NULLS FIRST")
		} else {
			b.writeSQL(" NULLS LAST")
		}
	}
}
