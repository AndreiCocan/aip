package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/fields"
	"github.com/AndreiCocan/aip/filtering"
)

func newFilterTestTableConfig(customize func(*TableConfig)) TableConfig {
	cfg := TableConfig{
		Table: "books",
		Columns: []ColumnSpec{
			{FieldPath: "id", Column: "id", Type: TypeUUID},
			{FieldPath: "title", Column: "title", Kind: KindTrigram, Nullable: true},
			{FieldPath: "category", Column: "category", Type: TypeText},
			{FieldPath: "description", Column: "description", Type: TypeText, Nullable: true},
			{FieldPath: "price", Column: "price", Type: TypeNumeric},
			{FieldPath: "pages", Column: "pages", Type: TypeInt},
			{FieldPath: "big_counter", Column: "big_counter", Type: TypeNumeric},
			{FieldPath: "duration", Column: "duration", Type: TypeInterval},
			{FieldPath: "author.name", Column: "author_name", Type: TypeText, Nullable: true},
			{FieldPath: "tags", Column: "tags", Kind: KindArray, ElementType: TypeText},
			{FieldPath: "labels", Column: "labels", Kind: KindJSONB, Nullable: true},
			{FieldPath: "items", Column: "items", Kind: KindJSONB, Nullable: true},
			{FieldPath: "search", Column: "search_vec", Kind: KindTSVector, TSConfig: "english"},
			{FieldPath: "secret", Column: "secret", Type: TypeText, Behavior: fields.BehaviorInputOnly},
			{FieldPath: "embedding", Column: "embedding", Kind: KindCustom, Type: MustParsePGType("vector(4)")},
		},
		PrimaryKey: []string{"id"},
	}
	if customize != nil {
		customize(&cfg)
	}
	return cfg
}

func newFilterTestFixture() (*Table, *filtering.Schema) {
	tbl := MustNewTable(newFilterTestTableConfig(nil))
	fs := filtering.MustNewSchema(filtering.SchemaConfig{
		Fields: []filtering.FieldSpec{
			{Name: "id", Type: filtering.String},
			{Name: "title", Type: filtering.String},
			{Name: "category", Type: filtering.String},
			{Name: "description", Type: filtering.String},
			{Name: "price", Type: filtering.Float64},
			{Name: "pages", Type: filtering.Int64},
			{Name: "big_counter", Type: filtering.Uint64},
			{Name: "duration", Type: filtering.Duration},
			{Name: "author", Type: filtering.Message(
				filtering.FieldSpec{Name: "name", Type: filtering.String},
			)},
			{Name: "tags", Type: filtering.Repeated(filtering.String)},
			{Name: "labels", Type: filtering.Struct},
			{Name: "items", Type: filtering.Repeated(filtering.Message(
				filtering.FieldSpec{Name: "sku", Type: filtering.String},
				filtering.FieldSpec{Name: "qty", Type: filtering.Int64},
			))},
			{Name: "search", Type: filtering.String},
			{Name: "secret", Type: filtering.String},
			{Name: "embedding", Type: filtering.String},
		},
		UndefinedMapKeys: true,
		Functions: []filtering.FunctionSpec{
			{
				Name:       "lower_eq",
				Params:     []filtering.ParamSpec{{Kind: filtering.ParamField, Type: filtering.TypeString}, {Kind: filtering.ParamLiteral, Type: filtering.TypeString}},
				ReturnType: filtering.TypeBool,
			},
		},
	})
	return tbl, fs
}

func TestTableFilterCompilation(t *testing.T) {
	tbl, fs := newFilterTestFixture()

	cases := []struct {
		name      string
		expr      string
		customize func(*TableConfig)
		wantSQL   string
		wantArgs  []any
		wantErr   error
	}{
		{
			name:    "empty",
			expr:    "   ",
			wantSQL: "",
		},
		{
			name:     "scalar_and_uuid_cast",
			expr:     `id = "550e8400-e29b-41d4-a716-446655440000" AND pages >= 100`,
			wantSQL:  `"id" = $1::uuid AND "pages" >= $2`,
			wantArgs: []any{"550e8400-e29b-41d4-a716-446655440000", int64(100)},
		},
		{
			name:     "null_safe_not_equals_default",
			expr:     `description != "spam"`,
			wantSQL:  `"description" IS DISTINCT FROM $1`,
			wantArgs: []any{"spam"},
		},
		{
			name:      "null_safe_not_equals_opt_out",
			expr:      `description != "spam"`,
			customize: func(c *TableConfig) { c.DisableNullSafeNotEquals = true },
			wantSQL:   `"description" <> $1`,
			wantArgs:  []any{"spam"},
		},
		{
			name:     "unset_ancestor_skips_null_safe",
			expr:     `author.name != "Frank"`,
			wantSQL:  `"author_name" <> $1`,
			wantArgs: []any{"Frank"},
		},
		{
			name:     "null_safe_not_default",
			expr:     `NOT description = "spam"`,
			wantSQL:  `("description" = $1) IS NOT TRUE`,
			wantArgs: []any{"spam"},
		},
		{
			name:      "null_safe_not_opt_out",
			expr:      `NOT description = "spam"`,
			customize: func(c *TableConfig) { c.DisableNullSafeNot = true },
			wantSQL:   `NOT ("description" = $1)`,
			wantArgs:  []any{"spam"},
		},
		{
			name:     "or_collapse_scalar_in",
			expr:     `category = "scifi" OR category = "history"`,
			wantSQL:  `"category" IN ($1, $2)`,
			wantArgs: []any{"scifi", "history"},
		},
		{
			name:      "or_collapse_opt_out",
			expr:      `category = "scifi" OR category = "history"`,
			customize: func(c *TableConfig) { c.DisableOrCollapse = true },
			wantSQL:   `"category" = $1 OR "category" = $2`,
			wantArgs:  []any{"scifi", "history"},
		},
		{
			name:     "or_collapse_array_overlap",
			expr:     `tags:"go" OR tags:"sql"`,
			wantSQL:  `"tags" && ARRAY[$1, $2]::text[]`,
			wantArgs: []any{"go", "sql"},
		},
		{
			name:     "or_collapse_jsonb_key_exists_any",
			expr:     `labels:env OR labels:tier`,
			wantSQL:  `"labels" ?| ARRAY[$1, $2]::text[]`,
			wantArgs: []any{"env", "tier"},
		},
		{
			name:     "jsonb_containment_and_extraction",
			expr:     `labels.env = "prod" AND labels.score > 5`,
			wantSQL:  `"labels" @> $1::jsonb AND ("labels" ->> $2)::bigint > $3`,
			wantArgs: []any{`{"env":"prod"}`, "score", int64(5)},
		},
		{
			name:     "jsonb_repeated_wildcard_guarded_1to1_placeholders",
			expr:     `items.sku:"S*"`,
			wantSQL:  `EXISTS (SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof("items") = 'array' THEN "items" ELSE '[]'::jsonb END) AS _elem WHERE (_elem ->> $1) LIKE $2 ESCAPE '\')`,
			wantArgs: []any{"sku", "S%"},
		},
		{
			name:     "tsvector_and_trigram",
			expr:     `search:"dune messiah" AND title:"dune"`,
			wantSQL:  `"search_vec" @@ websearch_to_tsquery('english', $1) AND "title" ILIKE $2 ESCAPE '\'`,
			wantArgs: []any{"dune messiah", "%dune%"},
		},
		{
			name:      "trigram_case_sensitive",
			expr:      `title:"Dune"`,
			customize: func(c *TableConfig) { c.CaseSensitiveTrigram = true },
			wantSQL:   `"title" LIKE $1 ESCAPE '\'`,
			wantArgs:  []any{"%Dune%"},
		},
		{
			name:     "global_search_fanout",
			expr:     `"arrakis"`,
			wantSQL:  `("title" ILIKE $1 ESCAPE '\' OR "search_vec" @@ websearch_to_tsquery('english', $2))`,
			wantArgs: []any{"%arrakis%", "arrakis"},
		},
		{
			name:     "like_injection_and_metachar_escaping",
			expr:     `category = "100%_a\\b' OR 1=1--*"`,
			wantSQL:  `"category" LIKE $1 ESCAPE '\'`,
			wantArgs: []any{`100\%\_a\\b' OR 1=1--%`},
		},
		{
			name:     "uint64_and_interval",
			expr:     `big_counter > 9223372036854775808 AND duration >= 90s`,
			wantSQL:  `"big_counter" > $1::numeric AND "duration" >= $2::interval`,
			wantArgs: []any{"9223372036854775808", formatPGInterval(90 * time.Second)},
		},
		{
			name:    "non_filterable_field",
			expr:    `secret = "abc"`,
			wantErr: ErrFieldNotFilterable,
		},
		{
			name:      "max_predicates_exceeded",
			expr:      `pages = 1 AND pages = 2 AND pages = 3`,
			customize: func(c *TableConfig) { c.MaxFilterPredicates = 2 },
			wantErr:   ErrTooManyPredicates,
		},
		{
			name:    "unregistered_function",
			expr:    `lower_eq(category, "books")`,
			wantErr: ErrUnsupportedFunction,
		},
		{
			name:      "custom_function_hook",
			expr:      `lower_eq(category, "books")`,
			customize: func(c *TableConfig) { c.FilterFunctions = map[string]FilterFunc{"lower_eq": testLowerEqHook} },
			wantSQL:   `lower("category") = lower($1)`,
			wantArgs:  []any{"books"},
		},
		{
			name: "custom_column_hook_auto_enables_filterable",
			expr: `embedding = "[1,0,0,0]"`,
			customize: func(c *TableConfig) {
				c.FilterColumns = map[string]FilterColumnFunc{
					"embedding": func(_ *FilterContext, target FilterTarget) (Clause, error) {
						cmpExpr := target.Expr.(*filtering.CheckedCompare)
						v, _ := cmpExpr.Value().AsString()
						return Clause{SQL: target.Column.SQL() + " = $1::vector", Args: []any{v}}, nil
					},
				}
			},
			wantSQL:  `"embedding" = $1::vector`,
			wantArgs: []any{"[1,0,0,0]"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			curTbl := tbl
			if tc.customize != nil {
				curTbl = MustNewTable(newFilterTestTableConfig(tc.customize))
			}
			got, err := curTbl.FilterString(fs, tc.expr)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("FilterString(%q) err = %v, want %v", tc.expr, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("FilterString(%q) err = %v", tc.expr, err)
			}
			if got.SQL != tc.wantSQL {
				t.Errorf("SQL = %q, want %q", got.SQL, tc.wantSQL)
			}
			if diff := cmp.Diff(tc.wantArgs, got.Args); diff != "" {
				t.Errorf("Args diff (-want +got):\n%s", diff)
			}
			if _, err := got.QuestionSQL(); err != nil {
				t.Errorf("QuestionSQL() failed for %q: %v", got.SQL, err)
			}
		})
	}

	if _, err := (*Table)(nil).Filter(nil); !errors.Is(err, ErrInvalidTable) {
		t.Errorf("nil Table.Filter err = %v, want ErrInvalidTable", err)
	}
	if _, err := NewTable(newFilterTestTableConfig(func(c *TableConfig) { c.MaxFilterPredicates = -1 })); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("negative MaxFilterPredicates err = %v, want ErrInvalidOption", err)
	}
	if _, err := tbl.FilterString(fs, `category = "a\x00b"`); err == nil || (!errors.Is(err, ErrInvalidValue) && !strings.Contains(err.Error(), "NUL")) {
		t.Errorf("NUL byte literal err = %v", err)
	}
}

func testLowerEqHook(ctx *FilterContext, call *filtering.CheckedCall) (Clause, error) {
	a0, err := ctx.CompileArg(call.Arg(0))
	if err != nil {
		return Clause{}, err
	}
	a1, err := ctx.CompileArg(call.Arg(1))
	if err != nil {
		return Clause{}, err
	}
	a1, err = a1.Rebind(1 + len(a0.Args))
	if err != nil {
		return Clause{}, err
	}
	return Clause{
		SQL:  "lower(" + a0.SQL + ") = lower(" + a1.SQL + ")",
		Args: append(a0.Args, a1.Args...),
	}, nil
}

func BenchmarkTableFilter(b *testing.B) {
	tbl, fs := newFilterTestFixture()
	prog := fs.MustParse(`category = "scifi" AND (tags:"go" OR tags:"sql") AND price >= 10.5 AND labels.env = "prod"`)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := tbl.Filter(prog); err != nil {
			b.Fatal(err)
		}
	}
}
