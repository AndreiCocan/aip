package postgres

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/ordering"
	"github.com/AndreiCocan/aip/pagination"
)

// LimitOptions configures [LimitClause].
type LimitOptions struct {
	AllowSkip        bool
	DisableLookahead bool
}

func newPaginateError(field, reason string, cause error, message string, metadata map[string]string) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	err := aipstatus.MustNew(aipstatus.CodeInvalidArgument, message, info).WithCause(cause)
	if field == "" {
		return err
	}
	return err.WithDetails(aipstatus.BadRequest{
		FieldViolations: []aipstatus.FieldViolation{
			{Field: field, Description: message, Reason: reason},
		},
	})
}

// PageQuery holds the compiled 1-based SQL clauses for a paginated list query.
// Seek, OrderBy, Limit, and Tail are independently 1-based so each can be
// composed directly with [And], [Join], [Clause.Append], or [Clause.Rebind].
type PageQuery struct {
	Seek          Clause
	OrderBy       Clause
	Limit         Clause
	Tail          Clause
	PageSize      int32
	FetchLimit    int64
	Offset        int64
	UsesOffset    bool
	UsesTupleSeek bool
	Lookahead     bool

	ord      *OrderClause
	resolved pagination.Resolved
}

// HasSeek reports whether p contains a keyset seek WHERE predicate.
func (p *PageQuery) HasSeek() bool {
	return p != nil && !p.Seek.IsEmpty()
}

// Paginate compiles a keyset or offset [PageQuery] for ord and res.
// Seek, OrderBy, Limit, and Tail are each independently 1-based ($1..$N) for
// direct composition with [And], [Join], [Clause.Append], and [Clause.Rebind].
// Returns [ErrInvalidTable], [ErrEmptyOrder], [ErrInvalidPageSize],
// [ErrInvalidSkip], [ErrSkipNotAllowed], [ErrInvalidCursor],
// [ErrKeyCountMismatch], [ErrInvalidKeyValue], or [ErrOffsetOverflow] on error.
func (t *Table) Paginate(ord *OrderClause, res pagination.Resolved) (*PageQuery, error) {
	if t == nil {
		return nil, fmt.Errorf("%w: table must not be nil", ErrInvalidTable)
	}
	if err := validatePaginateInput(ord, res, t.allowSkip); err != nil {
		return nil, err
	}

	var (
		seekClause    Clause
		usesTupleSeek bool
		err           error
	)
	if len(res.Cursor.Keys) > 0 {
		seekClause, err = compileSeek(ord, res.Cursor.Keys)
		if err != nil {
			return nil, err
		}
		usesTupleSeek = ord.CanUseTupleSeek()
	}

	effectiveOffset, ok := addOffsets(res.Cursor.Offset, res.Cursor.RemainingSkip, res.Skip)
	if !ok {
		return nil, newPaginateError(
			"skip",
			ReasonOffsetOverflow,
			ErrOffsetOverflow,
			"Pagination offset exceeds maximum supported value.",
			nil,
		)
	}

	orderByClause := ord.Clone()
	fetchLimit := computeFetchLimit(res.PageSize, t.lookahead)
	limitClause, err := buildLimitClause(fetchLimit, effectiveOffset, 1)
	if err != nil {
		return nil, err
	}
	var tailClause Clause
	if len(orderByClause.Args) == 0 {
		tailClause = Clause{
			SQL:  orderByClause.SQL + " " + limitClause.SQL,
			Args: limitClause.Clone().Args,
		}
	} else {
		tailLimit, err := buildLimitClause(fetchLimit, effectiveOffset, 1+len(orderByClause.Args))
		if err != nil {
			return nil, err
		}
		tailArgs := make([]any, 0, len(orderByClause.Args)+len(tailLimit.Args))
		tailArgs = append(tailArgs, orderByClause.Args...)
		tailArgs = append(tailArgs, tailLimit.Args...)
		tailClause = Clause{
			SQL:  orderByClause.SQL + " " + tailLimit.SQL,
			Args: tailArgs,
		}
	}

	return &PageQuery{
		Seek:          seekClause,
		OrderBy:       orderByClause,
		Limit:         limitClause,
		Tail:          tailClause,
		PageSize:      res.PageSize,
		FetchLimit:    fetchLimit,
		Offset:        effectiveOffset,
		UsesOffset:    effectiveOffset > 0,
		UsesTupleSeek: usesTupleSeek,
		Lookahead:     t.lookahead,
		ord:           ord,
		resolved:      res,
	}, nil
}

func validatePaginateInput(ord *OrderClause, res pagination.Resolved, allowSkip bool) error {
	if ord == nil || ord.IsEmpty() {
		return fmt.Errorf("%w: compiled order must not be empty", ErrEmptyOrder)
	}
	if res.PageSize <= 0 {
		return newPaginateError(
			"page_size",
			ReasonInvalidPageSize,
			ErrInvalidPageSize,
			"Page size must be positive.",
			nil,
		)
	}
	if res.Skip < 0 {
		return newPaginateError(
			"skip",
			ReasonInvalidSkip,
			ErrInvalidSkip,
			"Skip must not be negative.",
			nil,
		)
	}
	if res.Cursor.Offset < 0 || res.Cursor.RemainingSkip < 0 {
		return newPaginateError("page_token", ReasonInvalidCursor, ErrInvalidCursor, "Pagination cursor is invalid.", nil)
	}
	if len(res.Cursor.Keys) > 0 && res.Cursor.Offset > 0 {
		return newPaginateError(
			"page_token",
			ReasonInvalidCursor,
			ErrInvalidCursor,
			"Pagination cursor must not combine keyset keys and offset.",
			nil,
		)
	}
	if (res.Skip > 0 || res.Cursor.RemainingSkip > 0) && !allowSkip {
		return newPaginateError(
			"skip",
			ReasonSkipNotAllowed,
			ErrSkipNotAllowed,
			"Skip is not supported.",
			nil,
		)
	}
	return nil
}

// CursorWhere compiles a 1-based keyset seek WHERE predicate for ord and cursor.
// It emits a tuple comparison when [OrderClause.CanUseTupleSeek] is true and a
// factored disjunction with unique placeholders otherwise.
// Returns an empty [Clause] when cursor has no keys.
func CursorWhere(ord *OrderClause, cursor pagination.Cursor) (Clause, error) {
	if ord == nil || ord.IsEmpty() {
		return Clause{}, fmt.Errorf("%w: compiled order must not be empty", ErrEmptyOrder)
	}
	if cursor.Offset < 0 || cursor.RemainingSkip < 0 {
		return Clause{}, newPaginateError("page_token", ReasonInvalidCursor, ErrInvalidCursor, "Pagination cursor is invalid.", nil)
	}
	if len(cursor.Keys) == 0 {
		return Clause{}, nil
	}
	if cursor.Offset > 0 {
		return Clause{}, newPaginateError("page_token", ReasonInvalidCursor, ErrInvalidCursor, "Pagination cursor must not combine keyset keys and offset.", nil)
	}
	return compileSeek(ord, cursor.Keys)
}

// LimitClause compiles a 1-based parameterized LIMIT (and optional OFFSET) clause.
// Lookahead adds 1 to pageSize unless opts.DisableLookahead is set.
// Passing nil opts uses defaults (lookahead enabled, skip disallowed).
func LimitClause(pageSize int32, offset int64, opts *LimitOptions) (Clause, error) {
	var opt LimitOptions
	if opts != nil {
		opt = *opts
	}
	if pageSize <= 0 {
		return Clause{}, newPaginateError(
			"page_size",
			ReasonInvalidPageSize,
			ErrInvalidPageSize,
			"Page size must be positive.",
			nil,
		)
	}
	if offset < 0 {
		return Clause{}, newPaginateError(
			"skip",
			ReasonInvalidSkip,
			ErrInvalidSkip,
			"Offset must not be negative.",
			nil,
		)
	}
	if offset > 0 && !opt.AllowSkip {
		return Clause{}, newPaginateError(
			"skip",
			ReasonSkipNotAllowed,
			ErrSkipNotAllowed,
			"Skip is not supported.",
			nil,
		)
	}
	fetchLimit := computeFetchLimit(pageSize, !opt.DisableLookahead)
	return buildLimitClause(fetchLimit, offset, 1)
}

// CountQuery compiles a 1-based SELECT COUNT(*) query against t with an
// optional WHERE predicate clause.
func (t *Table) CountQuery(where Clause) (Clause, error) {
	if t == nil {
		return Clause{}, fmt.Errorf("%w: table must not be nil", ErrInvalidTable)
	}
	b, err := newSQLBuilder(1)
	if err != nil {
		return Clause{}, err
	}
	b.writeSQL("SELECT COUNT(*) FROM ")
	b.writeTable(t.Ref())
	if !where.IsEmpty() {
		if strings.TrimSpace(where.SQL) == "" && len(where.Args) == 0 {
			return b.build()
		}
		b.writeSQL(" WHERE ")
		b.appendClause(where)
	}
	return b.build()
}

// EstimateCountQuery compiles a 1-based pg_class.reltuples row-count estimate
// query for t.
func (t *Table) EstimateCountQuery() (Clause, error) {
	if t == nil {
		return Clause{}, fmt.Errorf("%w: table must not be nil", ErrInvalidTable)
	}
	b, err := newSQLBuilder(1)
	if err != nil {
		return Clause{}, err
	}
	ref := t.Ref()
	if !ref.PGSchema().IsZero() {
		b.writeSQL("SELECT GREATEST(c.reltuples, 0)::bigint FROM pg_catalog.pg_class AS c JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace WHERE n.nspname = ")
		b.writeArg(ref.PGSchema().Raw())
		b.writeSQL(" AND c.relname = ")
		b.writeArg(ref.Name().Raw())
		return b.build()
	}
	b.writeSQL("SELECT GREATEST(c.reltuples, 0)::bigint FROM pg_catalog.pg_class AS c WHERE c.relname = ")
	b.writeArg(ref.Name().Raw())
	b.writeSQL(" AND pg_catalog.pg_table_is_visible(c.oid)")
	return b.build()
}

// CursorFromItem builds a keyset [pagination.Cursor] for item by extracting
// the value for every term in ord using extract and converting it via
// [pagination.KeyFrom].
func CursorFromItem[T any](
	ord *OrderClause,
	item T,
	extract func(T, string) (any, error),
) (pagination.Cursor, error) {
	if ord == nil || ord.IsEmpty() {
		return pagination.Cursor{}, fmt.Errorf("%w: compiled order must not be empty", ErrEmptyOrder)
	}
	if ord.HasCustom() {
		return pagination.Cursor{}, fmt.Errorf("%w: keyset cursor is not supported for custom order terms", ErrInvalidOption)
	}
	if extract == nil {
		return pagination.Cursor{}, fmt.Errorf("%w: key extractor must not be nil", ErrInvalidOption)
	}

	n := ord.Len()
	keys := make([]pagination.KeyValue, n)
	for i := range n {
		term, _ := ord.Term(i)
		raw, err := extract(item, term.FieldPath())
		if err != nil {
			return pagination.Cursor{}, err
		}
		kv, err := pagination.KeyFrom(raw)
		if err != nil {
			return pagination.Cursor{}, fmt.Errorf("%w: key at index %d (%q): %w", ErrInvalidKeyValue, i, term.FieldPath(), err)
		}
		if kv.IsNull() {
			if !term.Nullable() {
				return pagination.Cursor{}, fmt.Errorf("%w: key at index %d (%q) is null for non-nullable term", ErrInvalidKeyValue, i, term.FieldPath())
			}
		} else if _, ok := extractNonNullKeyValue(kv); !ok {
			return pagination.Cursor{}, fmt.Errorf("%w: key at index %d (%q) has invalid value", ErrInvalidKeyValue, i, term.FieldPath())
		}
		if kv.Kind() == pagination.KindBytes {
			b, _ := kv.AsBytes()
			kv = pagination.BytesKey(b)
		}
		keys[i] = kv
	}
	return pagination.Cursor{Keys: keys}, nil
}

// BuildPage trims lookahead rows, derives the next cursor using extract
// (converting each field value via [pagination.KeyFrom]), and encodes the next
// page token through pager while preserving the request fingerprint from pq.
func BuildPage[T any](
	pager *pagination.Pager,
	pq *PageQuery,
	rows []T,
	extract func(T, string) (any, error),
) (pagination.Page[T], error) {
	if pager == nil {
		return pagination.Page[T]{}, fmt.Errorf("%w: nil pager", ErrInvalidOption)
	}
	if pq == nil || pq.ord == nil || pq.PageSize <= 0 {
		return pagination.Page[T]{}, fmt.Errorf("%w: nil or uninitialized page query", ErrInvalidOption)
	}
	if pq.HasSeek() && extract == nil {
		return pagination.Page[T]{}, fmt.Errorf("%w: key extractor is required for keyset pagination", ErrInvalidOption)
	}
	if extract != nil && pq.ord.HasCustom() {
		return pagination.Page[T]{}, fmt.Errorf("%w: keyset cursor is not supported for custom order terms", ErrInvalidOption)
	}

	var items []T
	var hasMore bool
	if pq.Lookahead {
		items, hasMore = pagination.TrimLookahead(rows, pq.PageSize)
	} else {
		limit := int(pq.PageSize)
		if len(rows) > limit {
			items = rows[:limit:limit]
			hasMore = true
		} else {
			items = rows
			hasMore = len(rows) == limit
		}
	}

	if !hasMore || len(items) == 0 {
		return pagination.Page[T]{Items: items}, nil
	}

	var nextCursor pagination.Cursor
	if extract != nil {
		var err error
		nextCursor, err = CursorFromItem(pq.ord, items[len(items)-1], extract)
		if err != nil {
			return pagination.Page[T]{}, err
		}
	} else {
		count := int64(len(items))
		if pq.Offset > math.MaxInt64-count {
			return pagination.Page[T]{}, fmt.Errorf("%w: next page offset exceeds int64", ErrOffsetOverflow)
		}
		nextCursor = pagination.Cursor{Offset: pq.Offset + count}
	}

	token, err := pager.EncodeNext(pq.resolved, nextCursor)
	if err != nil {
		return pagination.Page[T]{}, err
	}
	return pagination.Page[T]{
		Items:         items,
		NextPageToken: token,
	}, nil
}

type outerBoolOp uint8

const (
	outerNone outerBoolOp = iota
	outerAnd
	outerOr
)

func compileSeek(ord *OrderClause, keys []pagination.KeyValue) (Clause, error) {
	if ord.HasCustom() {
		return Clause{}, fmt.Errorf("%w: keyset seek is not supported for custom order terms", ErrInvalidOption)
	}
	n := ord.Len()
	if len(keys) != n {
		return Clause{}, newPaginateError(
			"page_token",
			ReasonKeyCountMismatch,
			ErrKeyCountMismatch,
			fmt.Sprintf("Pagination cursor has %d keys, expected %d.", len(keys), n),
			map[string]string{
				"key_count":          strconv.Itoa(len(keys)),
				"expected_key_count": strconv.Itoa(n),
			},
		)
	}

	const stackLimit = 4
	var termsBuf [stackLimit]OrderTerm
	var valsBuf [stackLimit]any
	var terms []OrderTerm
	var vals []any
	if n <= stackLimit {
		terms = termsBuf[:n]
		vals = valsBuf[:n]
	} else {
		terms = make([]OrderTerm, n)
		vals = make([]any, n)
	}
	if err := extractSeekKeys(ord, keys, terms, vals); err != nil {
		return Clause{}, err
	}

	if ord.CanUseTupleSeek() {
		return compileTupleSeek(terms, vals)
	}

	var satBuf [stackLimit + 1]bool
	var tailSat []bool
	if n <= stackLimit {
		tailSat = satBuf[:n+1]
	} else {
		tailSat = make([]bool, n+1)
	}
	fillTailSatisfiability(tailSat, terms, keys)
	if !tailSat[0] {
		return Clause{SQL: "FALSE"}, nil
	}

	tupleStart := computeTupleStart(terms)

	b, err := newSQLBuilder(1)
	if err != nil {
		return Clause{}, err
	}

	writeSeekAt(b, terms, keys, vals, 0, tupleStart, tailSat, outerNone)
	return b.build()
}

func extractSeekKeys(
	ord *OrderClause,
	keys []pagination.KeyValue,
	terms []OrderTerm,
	vals []any,
) error {
	for i := range terms {
		term, _ := ord.Term(i)
		terms[i] = term
		if keys[i].IsNull() {
			if !term.Nullable() {
				return invalidKeyValueError(i, term.FieldPath())
			}
			continue
		}
		val, ok := extractNonNullKeyValue(keys[i])
		if !ok {
			return invalidKeyValueError(i, term.FieldPath())
		}
		vals[i] = val
	}
	return nil
}

func compileTupleSeek(terms []OrderTerm, vals []any) (Clause, error) {
	b, err := newSQLBuilder(1)
	if err != nil {
		return Clause{}, err
	}
	if len(terms) >= 2 {
		writeTupleSeek(b, terms, vals)
	} else {
		op, _ := seekOps(terms[0].IsDesc())
		writeTermExpr(b, terms[0])
		b.writeSQL(op)
		b.writeArg(vals[0])
	}
	return b.build()
}

func extractNonNullKeyValue(kv pagination.KeyValue) (any, bool) {
	if !kv.Kind().Valid() {
		return nil, false
	}
	switch kv.Kind() {
	case pagination.KindBool:
		v, _ := kv.AsBool()
		return v, true
	case pagination.KindInt64:
		v, _ := kv.AsInt64()
		return v, true
	case pagination.KindUint64:
		v, _ := kv.AsUint64()
		return v, true
	case pagination.KindFloat64:
		v, _ := kv.AsFloat64()
		if math.IsNaN(v) {
			return nil, false
		}
		return v, true
	case pagination.KindString:
		v, _ := kv.AsString()
		if !utf8.ValidString(v) {
			return nil, false
		}
		return v, true
	case pagination.KindBytes:
		v, _ := kv.AsBytes()
		return v, true
	case pagination.KindTime:
		v, _ := kv.AsTime()
		return v, true
	default:
		return nil, false
	}
}

func invalidKeyValueError(index int, fieldPath string) error {
	return newPaginateError(
		"page_token",
		ReasonInvalidKeyValue,
		ErrInvalidKeyValue,
		fmt.Sprintf("Pagination cursor key at index %d is invalid.", index),
		map[string]string{
			"index": strconv.Itoa(index),
			"field": fieldPath,
		},
	)
}

func fillTailSatisfiability(sat []bool, terms []OrderTerm, keys []pagination.KeyValue) {
	n := len(terms)
	sat[n] = false
	for i := n - 1; i >= 0; i-- {
		if keys[i].IsNull() && terms[i].EffectiveNulls() == ordering.NullsLast {
			sat[i] = sat[i+1]
		} else {
			sat[i] = true
		}
	}
}

func computeTupleStart(terms []OrderTerm) int {
	n := len(terms)
	if n < 2 || terms[n-1].Nullable() {
		return n
	}
	dir := terms[n-1].Direction()
	k := n - 1
	for k > 0 && !terms[k-1].Nullable() && terms[k-1].Direction() == dir {
		k--
	}
	if n-k >= 2 {
		return k
	}
	return n
}

func writeSeekAt(
	b *sqlBuilder,
	terms []OrderTerm,
	keys []pagination.KeyValue,
	vals []any,
	i int,
	tupleStart int,
	tailSat []bool,
	outer outerBoolOp,
) {
	if i == tupleStart {
		writeTupleSeek(b, terms[i:], vals[i:])
		return
	}

	term := terms[i]
	hasTail := tailSat[i+1]
	isNull := keys[i].IsNull()
	effNulls := term.EffectiveNulls()

	if isNull {
		writeNullCursorSeek(b, terms, keys, vals, i, tupleStart, tailSat, effNulls, hasTail, outer)
		return
	}

	if term.Nullable() && effNulls == ordering.NullsLast {
		writeNullableLastSeek(b, terms, keys, vals, i, tupleStart, tailSat, hasTail)
		return
	}

	writeDirectOrFactoredSeek(b, terms, keys, vals, i, tupleStart, tailSat, hasTail, outer)
}

func writeTupleSeek(b *sqlBuilder, terms []OrderTerm, vals []any) {
	b.writeByte('(')
	for j, t := range terms {
		if j > 0 {
			b.writeSQL(", ")
		}
		writeTupleElemExpr(b, t)
	}
	if terms[0].IsDesc() {
		b.writeSQL(") < (")
	} else {
		b.writeSQL(") > (")
	}
	for j, v := range vals {
		if j > 0 {
			b.writeSQL(", ")
		}
		b.writeArg(v)
	}
	b.writeByte(')')
}

func writeDirectOrFactoredSeek(
	b *sqlBuilder,
	terms []OrderTerm,
	keys []pagination.KeyValue,
	vals []any,
	i int,
	tupleStart int,
	tailSat []bool,
	hasTail bool,
	outer outerBoolOp,
) {
	term := terms[i]
	op, opEq := seekOps(term.IsDesc())

	if !hasTail {
		writeTermExpr(b, term)
		b.writeSQL(op)
		b.writeArg(vals[i])
		return
	}

	needParens := outer == outerOr
	if needParens {
		b.writeByte('(')
	}
	writeTermExpr(b, term)
	b.writeSQL(opEq)
	b.writeArg(vals[i])
	b.writeSQL(" AND (")
	writeTermExpr(b, term)
	b.writeSQL(op)
	b.writeArg(vals[i])
	b.writeSQL(" OR ")
	writeSeekAt(b, terms, keys, vals, i+1, tupleStart, tailSat, outerOr)
	b.writeByte(')')
	if needParens {
		b.writeByte(')')
	}
}

func writeNullableLastSeek(
	b *sqlBuilder,
	terms []OrderTerm,
	keys []pagination.KeyValue,
	vals []any,
	i int,
	tupleStart int,
	tailSat []bool,
	hasTail bool,
) {
	term := terms[i]
	op, opEq := seekOps(term.IsDesc())

	b.writeByte('(')
	if !hasTail {
		writeTermExpr(b, term)
		b.writeSQL(op)
		b.writeArg(vals[i])
		b.writeSQL(" OR ")
		writeTermExpr(b, term)
		b.writeSQL(" IS NULL)")
		return
	}

	b.writeByte('(')
	writeTermExpr(b, term)
	b.writeSQL(opEq)
	b.writeArg(vals[i])
	b.writeSQL(" AND (")
	writeTermExpr(b, term)
	b.writeSQL(op)
	b.writeArg(vals[i])
	b.writeSQL(" OR ")
	writeSeekAt(b, terms, keys, vals, i+1, tupleStart, tailSat, outerOr)
	b.writeSQL(")) OR ")
	writeTermExpr(b, term)
	b.writeSQL(" IS NULL)")
}

func writeNullCursorSeek(
	b *sqlBuilder,
	terms []OrderTerm,
	keys []pagination.KeyValue,
	vals []any,
	i int,
	tupleStart int,
	tailSat []bool,
	effNulls ordering.NullsOrder,
	hasTail bool,
	outer outerBoolOp,
) {
	term := terms[i]

	if effNulls == ordering.NullsFirst {
		if !hasTail {
			writeTermExpr(b, term)
			b.writeSQL(" IS NOT NULL")
			return
		}
		b.writeByte('(')
		writeTermExpr(b, term)
		b.writeSQL(" IS NOT NULL OR (")
		writeTermExpr(b, term)
		b.writeSQL(" IS NULL AND ")
		writeSeekAt(b, terms, keys, vals, i+1, tupleStart, tailSat, outerAnd)
		b.writeSQL("))")
		return
	}

	needParens := outer == outerOr
	if needParens {
		b.writeByte('(')
	}
	writeTermExpr(b, term)
	b.writeSQL(" IS NULL AND ")
	writeSeekAt(b, terms, keys, vals, i+1, tupleStart, tailSat, outerAnd)
	if needParens {
		b.writeByte(')')
	}
}

func seekOps(isDesc bool) (string, string) {
	if isDesc {
		return " < ", " <= "
	}
	return " > ", " >= "
}

func writeTermExprParts(b *sqlBuilder, expr Clause, collation Ident, wrap bool) {
	if wrap {
		b.writeByte('(')
	}
	b.appendClause(expr)
	if wrap {
		b.writeByte(')')
	}
	if !collation.IsZero() {
		b.writeSQL(" COLLATE ")
		b.writeIdent(collation)
	}
}

func writeTupleElemExpr(b *sqlBuilder, t OrderTerm) {
	collation := t.Collation()
	hasCollation := !collation.IsZero()
	wrap := hasCollation && (t.HasArgs() || (t.Column() != nil && t.Column().IsExpression()))
	writeTermExprParts(b, t.Expr(), collation, wrap)
}

func writeTermExpr(b *sqlBuilder, t OrderTerm) {
	expr := t.Expr()
	isExprCol := t.Column() != nil && t.Column().IsExpression()
	collation := t.Collation()
	wrap := isExprCol || (!collation.IsZero() && len(expr.Args) > 0)
	writeTermExprParts(b, expr, collation, wrap)
}

func computeFetchLimit(pageSize int32, lookahead bool) int64 {
	n := int64(pageSize)
	if lookahead {
		return n + 1
	}
	return n
}

func buildLimitClause(fetchLimit, offset int64, paramOffset int) (Clause, error) {
	b, err := newSQLBuilder(paramOffset)
	if err != nil {
		return Clause{}, err
	}
	b.writeSQL("LIMIT ")
	b.writeArg(fetchLimit)
	if offset > 0 {
		b.writeSQL(" OFFSET ")
		b.writeArg(offset)
	}
	return b.build()
}

func addOffsets(a, b, c int64) (int64, bool) {
	if a > math.MaxInt64-b {
		return 0, false
	}
	ab := a + b
	if ab > math.MaxInt64-c {
		return 0, false
	}
	return ab + c, true
}
