package postgres

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/ordering"
)

func newOrderTestTableConfig(customize func(*TableConfig)) TableConfig {
	cfg := TableConfig{
		Table: "books",
		Columns: []ColumnSpec{
			{FieldPath: "id", Column: "id", Type: TypeText},
			{FieldPath: "title", Column: "title", Type: TypeText, Collation: "C"},
			{FieldPath: "priority", Column: "priority", Type: TypeInt},
			{FieldPath: "rank", Column: "rank", Type: TypeInt, Nullable: true, NullsOrder: ordering.NullsLast},
			{FieldPath: "created_at", Column: "created_at", Type: TypeTimestamptz},
			{FieldPath: "labels", Column: "labels", Kind: KindJSONB},
			{FieldPath: "tags", Column: "tags", Kind: KindArray, ElementType: TypeText},
		},
		PrimaryKey: []string{"id"},
	}
	if customize != nil {
		customize(&cfg)
	}
	return cfg
}

func newOrderTestTable() *Table {
	return MustNewTable(newOrderTestTableConfig(nil))
}

func TestTableOrderAndMatchTieBreakerDirection(t *testing.T) {
	tbl := newOrderTestTable()

	t.Run("default_matches_tiebreaker_direction", func(t *testing.T) {
		oc, err := tbl.OrderRaw(ordering.MustParse("created_at desc"))
		if err != nil {
			t.Fatalf("OrderRaw err = %v", err)
		}
		want := `ORDER BY "created_at" DESC, "id" DESC`
		if oc.SQL != want {
			t.Errorf("SQL = %q, want %q", oc.SQL, want)
		}
		if !oc.HasTieBreaker() || !oc.CanUseTupleSeek() || !oc.AllNonNull() {
			t.Errorf("flags = (tb=%v, tuple=%v, nonNull=%v)", oc.HasTieBreaker(), oc.CanUseTupleSeek(), oc.AllNonNull())
		}
		if dir, ok := oc.UniformDirection(); !ok || dir != ordering.Desc {
			t.Errorf("UniformDirection = (%v, %v), want (Desc, true)", dir, ok)
		}
	})

	t.Run("preserve_tiebreaker_direction_opt_out", func(t *testing.T) {
		preserveTbl := MustNewTable(newOrderTestTableConfig(func(c *TableConfig) {
			c.PreserveTieBreakerDirection = true
		}))
		oc, err := preserveTbl.OrderRaw(ordering.MustParse("created_at desc"))
		if err != nil {
			t.Fatalf("OrderRaw err = %v", err)
		}
		want := `ORDER BY "created_at" DESC, "id" ASC`
		if oc.SQL != want {
			t.Errorf("SQL = %q, want %q", oc.SQL, want)
		}
		if oc.CanUseTupleSeek() {
			t.Errorf("expected CanUseTupleSeek == false for mixed directions")
		}
	})

	t.Run("disable_tiebreaker_and_explicit_nulls_and_qualified", func(t *testing.T) {
		customTbl := MustNewTable(newOrderTestTableConfig(func(c *TableConfig) {
			c.DisableTieBreaker = true
			c.ExplicitNulls = true
			c.QualifiedColumns = true
		}))
		oc, err := customTbl.OrderRaw(ordering.MustParse("title, rank desc"))
		if err != nil {
			t.Fatalf("OrderRaw err = %v", err)
		}
		want := `ORDER BY "books"."title" COLLATE "C" ASC NULLS LAST, "books"."rank" DESC NULLS LAST`
		if oc.SQL != want {
			t.Errorf("SQL = %q, want %q", oc.SQL, want)
		}
		if oc.HasTieBreaker() || oc.CanUseTupleSeek() {
			t.Errorf("flags = (tb=%v, tuple=%v)", oc.HasTieBreaker(), oc.CanUseTupleSeek())
		}
	})

	t.Run("plan_with_jsonb_subpath", func(t *testing.T) {
		os := ordering.MustNewSchema(ordering.SchemaConfig{
			Fields: []ordering.FieldSpec{
				{Path: "labels.tier", Type: ordering.TypeString, Nulls: ordering.NullsFirst},
				{Path: "id", Type: ordering.TypeString},
			},
			TieBreaker: "id",
		})
		plan := os.MustParse("labels.tier desc")
		oc, err := tbl.Order(plan)
		if err != nil {
			t.Fatalf("Order(plan) err = %v", err)
		}
		wantSQL := `ORDER BY "labels"->>$1 DESC NULLS FIRST, "id" ASC`
		if oc.SQL != wantSQL {
			t.Errorf("SQL = %q, want %q", oc.SQL, wantSQL)
		}
		if diff := cmp.Diff([]any{"tier"}, oc.Args); diff != "" {
			t.Errorf("Args diff (-want +got):\n%s", diff)
		}
	})

	t.Run("custom_order_func_and_default_order", func(t *testing.T) {
		customTbl := MustNewTable(newOrderTestTableConfig(func(c *TableConfig) {
			c.DefaultOrder = ordering.MustParse("priority desc")
			c.OrderColumns = map[string]OrderFunc{
				"priority": func(col *Column, dir ordering.Direction) (Clause, error) {
					dirSQL := "ASC"
					if dir == ordering.Desc {
						dirSQL = "DESC"
					}
					return Clause{SQL: "ABS(" + col.SQL() + " - $1) " + dirSQL, Args: []any{10}}, nil
				},
			}
		}))
		oc, err := customTbl.Order(nil)
		if err != nil {
			t.Fatalf("Order(custom) err = %v", err)
		}
		if !oc.HasCustom() || oc.CanUseTupleSeek() {
			t.Errorf("HasCustom=%v CanUseTupleSeek=%v", oc.HasCustom(), oc.CanUseTupleSeek())
		}
		if oc.SQL != `ORDER BY ABS("priority" - $1) DESC, "id" DESC` {
			t.Errorf("SQL = %q", oc.SQL)
		}
	})

	t.Run("errors", func(t *testing.T) {
		if _, err := (*Table)(nil).Order(nil); !errors.Is(err, ErrInvalidTable) {
			t.Errorf("nil Table.Order err = %v, want ErrInvalidTable", err)
		}
		if _, err := tbl.OrderRaw(ordering.MustParse("missing")); !errors.Is(err, ErrUnknownOrderField) {
			t.Errorf("unknown field err = %v, want ErrUnknownOrderField", err)
		}
		if _, err := tbl.OrderRaw(ordering.MustParse("tags")); !errors.Is(err, ErrUnsortableField) {
			t.Errorf("unsortable field err = %v, want ErrUnsortableField", err)
		}
		if _, err := tbl.OrderRaw(ordering.MustParse("labels")); !errors.Is(err, ErrUnsortableField) {
			t.Errorf("top-level JSONB field err = %v, want ErrUnsortableField", err)
		}
		badCustomTbl := MustNewTable(newOrderTestTableConfig(func(c *TableConfig) {
			c.OrderColumns = map[string]OrderFunc{
				"priority": func(*Column, ordering.Direction) (Clause, error) {
					return Clause{SQL: "   "}, nil
				},
			}
		}))
		if _, err := badCustomTbl.OrderRaw(ordering.MustParse("priority")); !errors.Is(err, ErrInvalidCustomOrder) {
			t.Errorf("empty custom SQL err = %v, want ErrInvalidCustomOrder", err)
		}
	})

	var nilOC *OrderClause
	if !nilOC.IsEmpty() || nilOC.Len() != 0 {
		t.Errorf("nil OrderClause safety failed")
	}
}

func BenchmarkTableOrder(b *testing.B) {
	tbl := newOrderTestTable()
	ord := ordering.MustParse("created_at desc")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := tbl.OrderRaw(ord); err != nil {
			b.Fatal(err)
		}
	}
}
