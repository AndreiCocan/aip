package filtering

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestValueTypeMethods(t *testing.T) {
	tests := []struct {
		vt        ValueType
		valid     bool
		scalar    bool
		numeric   bool
		ordered   bool
		wantLabel string
	}{
		{TypeUnspecified, false, false, false, false, "UNSPECIFIED"},
		{TypeString, true, true, false, true, "STRING"},
		{TypeInt64, true, true, true, true, "INT64"},
		{TypeUint64, true, true, true, true, "UINT64"},
		{TypeFloat64, true, true, true, true, "FLOAT64"},
		{TypeBool, true, true, false, false, "BOOL"},
		{TypeTimestamp, true, true, false, true, "TIMESTAMP"},
		{TypeDuration, true, true, false, true, "DURATION"},
		{TypeEnum, true, true, false, false, "ENUM"},
		{TypeMessage, true, false, false, false, "MESSAGE"},
		{TypeRepeated, true, false, false, false, "REPEATED"},
		{TypeMap, true, false, false, false, "MAP"},
		{TypeStruct, true, false, false, false, "STRUCT"},
		{TypeAny, true, false, false, false, "ANY"},
		{ValueType(99), false, false, false, false, "VALUE_TYPE(99)"},
	}
	for _, tc := range tests {
		if tc.vt.Valid() != tc.valid {
			t.Errorf("%v.Valid() = %v, want %v", tc.vt, tc.vt.Valid(), tc.valid)
		}
		if tc.vt.IsScalar() != tc.scalar {
			t.Errorf("%v.IsScalar() = %v, want %v", tc.vt, tc.vt.IsScalar(), tc.scalar)
		}
		if tc.vt.IsNumeric() != tc.numeric {
			t.Errorf("%v.IsNumeric() = %v, want %v", tc.vt, tc.vt.IsNumeric(), tc.numeric)
		}
		if tc.vt.IsOrdered() != tc.ordered {
			t.Errorf("%v.IsOrdered() = %v, want %v", tc.vt, tc.vt.IsOrdered(), tc.ordered)
		}
		if tc.vt.String() != tc.wantLabel {
			t.Errorf("%v.String() = %q, want %q", tc.vt, tc.vt.String(), tc.wantLabel)
		}
	}
}

func TestParamKindAndWildcardKind(t *testing.T) {
	if !ParamAny.Valid() || !ParamField.Valid() || !ParamLiteral.Valid() || ParamKind(9).Valid() {
		t.Errorf("unexpected ParamKind.Valid results")
	}
	if ParamAny.String() != "ANY" || ParamField.String() != "FIELD" || ParamLiteral.String() != "LITERAL" || ParamKind(9).String() != "PARAM_KIND(9)" {
		t.Errorf("unexpected ParamKind.String results")
	}
	if !WildcardNone.Valid() || !WildcardContains.Valid() || WildcardKind(9).Valid() {
		t.Errorf("unexpected WildcardKind.Valid results")
	}
	if WildcardNone.String() != "NONE" || WildcardAny.String() != "ANY" || WildcardPrefix.String() != "PREFIX" || WildcardSuffix.String() != "SUFFIX" || WildcardContains.String() != "CONTAINS" || WildcardKind(9).String() != "WILDCARD_KIND(9)" {
		t.Errorf("unexpected WildcardKind.String results")
	}
}

func TestNewSchemaValidation(t *testing.T) {
	validFields := []FieldSpec{
		{Name: "title", Type: String},
		{Name: "count", Type: Int64},
		{Name: "total", Type: Uint64},
		{Name: "score", Type: Float64},
		{Name: "active", Type: Bool},
		{Name: "create_time", Type: Timestamp},
		{Name: "ttl", Type: Duration},
		{Name: "state", Type: Enum("ACTIVE", "INACTIVE")},
		{Name: "empty_msg", Type: Message()},
		{Name: "author", Type: Message(
			FieldSpec{Name: "given_name", Type: String},
		)},
		{Name: "tags", Type: Repeated(String)},
		{Name: "items", Type: Repeated(Message(
			FieldSpec{Name: "id", Type: Int64},
		))},
		{Name: "labels", Type: Map(TypeString, String)},
		{Name: "ports", Type: MapWithKeys(TypeInt64, String, "80", "443")},
		{Name: "flags", Type: Map(TypeBool, Any)},
		{Name: "counts", Type: Map(TypeUint64, Message(FieldSpec{Name: "n", Type: Int64}))},
		{Name: "meta", Type: Struct},
		{Name: "payload", Type: Any},
	}

	s, err := NewSchema(SchemaConfig{
		Fields:            validFields,
		CamelCaseAliases:  true,
		UndefinedMapKeys:  true,
		GlobalFields:      []string{"title", "author.given_name", "tags", "title"},
		AllowBoolOrdering: true,
		AllowEnumOrdering: true,
		Functions: []FunctionSpec{
			{
				Name: "regex",
				Params: []ParamSpec{
					{Kind: ParamField, Type: TypeString},
					{Kind: ParamLiteral, Type: TypeString},
				},
				ReturnType: TypeBool,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewSchema unexpected error: %v", err)
	}
	if !s.CamelCaseAliases() || !s.UndefinedMapKeys() || !s.GlobalRestrictionsEnabled() || !s.WildcardsEnabled() || !s.NegationEnabled() || !s.TraversalEnabled() || !s.BoolOrderingEnabled() || !s.EnumOrderingEnabled() {
		t.Errorf("unexpected schema flags")
	}
	f, ok := s.Lookup("author.givenName")
	if !ok || f.Path() != "author.given_name" || f.Name() != "given_name" {
		t.Errorf("Lookup(author.givenName) = (%v, %v), want author.given_name", f, ok)
	}
	if f, ok := s.Lookup("createTime"); !ok || f.Name() != "create_time" {
		t.Errorf("Lookup(createTime) = (%v, %v), want create_time", f, ok)
	}
	if ports, ok := s.Lookup("ports"); !ok || !ports.HasDeclaredMapKeys() || !ports.HasMapKey("80") || ports.HasMapKey("8080") {
		t.Errorf("unexpected ports map field metadata")
	}
	if got := slices.Collect(s.GlobalFields()); len(got) != 3 {
		t.Errorf("GlobalFields len = %d, want 3 (deduplicated)", len(got))
	}
	if fn, ok := s.Function("regex"); !ok || fn.ParamLen() != 2 || fn.ReturnType() != TypeBool || fn.Variadic() {
		t.Errorf("unexpected Function(regex): %v %v", fn, ok)
	}

	errTests := []struct {
		name    string
		cfg     SchemaConfig
		wantErr error
	}{
		{name: "empty fields", cfg: SchemaConfig{}, wantErr: ErrInvalidSchema},
		{name: "empty field name", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "", Type: String}}}, wantErr: ErrInvalidSchema},
		{name: "invalid field name", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "1bad", Type: String}}}, wantErr: ErrInvalidSchema},
		{name: "duplicate sibling", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}, {Name: "a", Type: Int64}}}, wantErr: ErrInvalidSchema},
		{name: "invalid field type", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: FieldType{}}}}, wantErr: ErrInvalidSchema},
		{name: "empty enum", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "e", Type: Enum()}}}, wantErr: ErrInvalidSchema},
		{name: "empty enum value", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "e", Type: Enum("")}}}, wantErr: ErrInvalidSchema},
		{name: "duplicate enum value", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "e", Type: Enum("A", "A")}}}, wantErr: ErrInvalidSchema},
		{name: "invalid UTF8 enum", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "e", Type: Enum("\xff")}}}, wantErr: ErrInvalidSchema},
		{name: "nested repeated", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "r", Type: Repeated(Repeated(String))}}}, wantErr: ErrInvalidSchema},
		{name: "repeated map", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "r", Type: Repeated(Map(TypeString, String))}}}, wantErr: ErrInvalidSchema},
		{name: "map float key", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: Map(TypeFloat64, String)}}}, wantErr: ErrInvalidSchema},
		{name: "map repeated val", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: Map(TypeString, Repeated(String))}}}, wantErr: ErrInvalidSchema},
		{name: "map nested map val", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: Map(TypeString, Map(TypeString, String))}}}, wantErr: ErrInvalidSchema},
		{name: "map with empty keys", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: MapWithKeys(TypeString, String)}}}, wantErr: ErrInvalidSchema},
		{name: "map with duplicate key", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: MapWithKeys(TypeString, String, "a", "a")}}}, wantErr: ErrInvalidSchema},
		{name: "map with invalid int64 key", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: MapWithKeys(TypeInt64, String, "abc")}}}, wantErr: ErrInvalidSchema},
		{name: "map with invalid uint64 key", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: MapWithKeys(TypeUint64, String, "-1")}}}, wantErr: ErrInvalidSchema},
		{name: "map with invalid bool key", cfg: SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: MapWithKeys(TypeBool, String, "yes")}}}, wantErr: ErrInvalidSchema},
		{
			name:    "negative max length",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, MaxLength: -1},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "negative max clauses",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, MaxClauses: -1},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "camelCase alias collides with sibling",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "display_name", Type: String}, {Name: "displayName", Type: String}}, CamelCaseAliases: true},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "camelCase alias collides with another alias",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a_b", Type: String}, {Name: "a__b", Type: String}}, CamelCaseAliases: true},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "blank GlobalFields path",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, GlobalFields: []string{"  "}},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "conflicting GlobalFields and DisableGlobalRestrictions",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, GlobalFields: []string{"a"}, DisableGlobalRestrictions: true},
			wantErr: ErrInvalidOption,
		},
		{
			name:    "unknown global field",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, GlobalFields: []string{"missing"}},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "non-searchable global message field",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "m", Type: Message(FieldSpec{Name: "x", Type: String})}}, GlobalFields: []string{"m"}},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "invalid function name",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, Functions: []FunctionSpec{{Name: "bad..fn", ReturnType: TypeBool}}},
			wantErr: ErrInvalidSchema,
		},
		{
			name: "duplicate function",
			cfg: SchemaConfig{
				Fields: []FieldSpec{{Name: "a", Type: String}},
				Functions: []FunctionSpec{
					{Name: "f", ReturnType: TypeBool},
					{Name: "f", ReturnType: TypeBool},
				},
			},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "invalid function return type",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, Functions: []FunctionSpec{{Name: "f"}}},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "variadic function with zero params",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, Functions: []FunctionSpec{{Name: "f", ReturnType: TypeBool, Variadic: true}}},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "invalid function param kind",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, Functions: []FunctionSpec{{Name: "f", ReturnType: TypeBool, Params: []ParamSpec{{Kind: ParamKind(9), Type: TypeString}}}}},
			wantErr: ErrInvalidSchema,
		},
		{
			name:    "invalid function param type",
			cfg:     SchemaConfig{Fields: []FieldSpec{{Name: "a", Type: String}}, Functions: []FunctionSpec{{Name: "f", ReturnType: TypeBool, Params: []ParamSpec{{Kind: ParamAny, Type: TypeUnspecified}}}}},
			wantErr: ErrInvalidSchema,
		},
	}

	for _, tc := range errTests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSchema(tc.cfg)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("NewSchema error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSchemaNilSafety(t *testing.T) {
	var s *Schema
	if _, ok := s.Lookup("a"); ok {
		t.Errorf("nil Schema.Lookup returned ok")
	}
	if _, ok := s.Function("f"); ok {
		t.Errorf("nil Schema.Function returned ok")
	}
	if len(slices.Collect(s.Fields())) != 0 || len(slices.Collect(s.Functions())) != 0 || len(slices.Collect(s.GlobalFields())) != 0 {
		t.Errorf("nil Schema iterators should be empty")
	}

	var f *Field
	if f.Name() != "" || f.Path() != "" || f.Type() != TypeUnspecified || f.Elem() != nil || f.ValueField() != nil || f.KeyType() != TypeUnspecified || f.HasChildren() || f.HasDeclaredMapKeys() || f.HasMapKey("k") || f.HasEnumValue("A") {
		t.Errorf("nil Field returned unexpected non-zero value")
	}
	if _, ok := f.Child("a"); ok {
		t.Errorf("nil Field.Child returned ok")
	}
	if len(slices.Collect(f.Children())) != 0 || len(slices.Collect(f.EnumValues())) != 0 || len(slices.Collect(f.MapKeys())) != 0 {
		t.Errorf("nil Field iterators should be empty")
	}

	var fn *Function
	if fn.Name() != "" || fn.ParamLen() != 0 || fn.ReturnType() != TypeUnspecified || fn.Variadic() || fn.Param(0) != (ParamSpec{}) {
		t.Errorf("nil Function returned unexpected non-zero value")
	}
	if len(slices.Collect(fn.Params())) != 0 {
		t.Errorf("nil Function.Params should be empty")
	}

	t.Run("MustNewSchema panics", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Errorf("MustNewSchema did not panic")
			}
		}()
		_ = MustNewSchema(SchemaConfig{})
	})
}

func TestValueConstructorsAndGetters(t *testing.T) {
	loc := time.FixedZone("EDT", -4*3600)
	ts := time.Date(2025, 3, 15, 10, 30, 0, 123000000, loc)
	tv := TimestampValue(ts)
	gotTS, ok := tv.AsTimestamp()
	if !ok || gotTS.Location() != time.UTC || !gotTS.Equal(ts) {
		t.Errorf("TimestampValue = (%v, %v), want normalized UTC", gotTS, ok)
	}
	zeroTV := TimestampValue(time.Time{})
	if z, ok := zeroTV.AsTimestamp(); !ok || !z.IsZero() {
		t.Errorf("zero TimestampValue = (%v, %v), want zero", z, ok)
	}

	vals := []struct {
		v       Value
		wantTyp ValueType
		wantStr string
	}{
		{StringValue("hi"), TypeString, `"hi"`},
		{Int64Value(-42), TypeInt64, "-42"},
		{Uint64Value(42), TypeUint64, "42"},
		{Float64Value(2.5), TypeFloat64, "2.5"},
		{BoolValue(true), TypeBool, "true"},
		{EnumValue("ACTIVE"), TypeEnum, "ACTIVE"},
		{tv, TypeTimestamp, "2025-03-15T14:30:00.123Z"},
		{DurationValue(1500 * time.Millisecond), TypeDuration, "1.5s"},
		{DurationValue(-2 * time.Second), TypeDuration, "-2s"},
		{DurationValue(time.Duration(math.MinInt64)), TypeDuration, "-9223372036.854775808s"},
		{NullValue(), TypeUnspecified, "null"},
	}
	for _, tc := range vals {
		if tc.v.Type() != tc.wantTyp {
			t.Errorf("%v.Type() = %v, want %v", tc.v, tc.v.Type(), tc.wantTyp)
		}
		if tc.v.String() != tc.wantStr {
			t.Errorf("%v.String() = %q, want %q", tc.v, tc.v.String(), tc.wantStr)
		}
		same := tc.v
		if !tc.v.Equal(same) {
			t.Errorf("%v not equal to itself", tc.v)
		}
	}
	if !NullValue().IsNull() || NullValue().Any() != nil {
		t.Errorf("NullValue invariants violated")
	}
	if s, ok := StringValue("x").AsString(); !ok || s != "x" {
		t.Errorf("AsString failed")
	}
	if _, ok := Int64Value(1).AsString(); ok {
		t.Errorf("AsString on int64 should fail")
	}
	if n, ok := Int64Value(-7).AsInt64(); !ok || n != -7 || Int64Value(-7).Any() != int64(-7) {
		t.Errorf("AsInt64 failed")
	}
	if n, ok := Uint64Value(7).AsUint64(); !ok || n != 7 || Uint64Value(7).Any() != uint64(7) {
		t.Errorf("AsUint64 failed")
	}
	if f, ok := Float64Value(1.25).AsFloat64(); !ok || f != 1.25 || Float64Value(1.25).Any() != 1.25 {
		t.Errorf("AsFloat64 failed")
	}
	if b, ok := BoolValue(true).AsBool(); !ok || !b || BoolValue(true).Any() != true {
		t.Errorf("AsBool failed")
	}
	if e, ok := EnumValue("A").AsEnum(); !ok || e != "A" || EnumValue("A").Any() != "A" {
		t.Errorf("AsEnum failed")
	}
	if d, ok := DurationValue(time.Second).AsDuration(); !ok || d != time.Second || DurationValue(time.Second).Any() != time.Second {
		t.Errorf("AsDuration failed")
	}
}

func TestWildcardPattern(t *testing.T) {
	tests := []struct {
		raw      string
		wantKind WildcardKind
		wantVal  string
		matches  []string
		misses   []string
	}{
		{raw: "", wantKind: WildcardNone, wantVal: "", matches: []string{""}, misses: []string{"a"}},
		{raw: "foo", wantKind: WildcardNone, wantVal: "foo", matches: []string{"foo"}, misses: []string{"foobar", "barfoo"}},
		{raw: "a*b", wantKind: WildcardNone, wantVal: "a*b", matches: []string{"a*b"}, misses: []string{"axb"}},
		{raw: "*", wantKind: WildcardAny, wantVal: "", matches: []string{"", "anything"}, misses: nil},
		{raw: "**", wantKind: WildcardAny, wantVal: "", matches: []string{"", "anything"}, misses: nil},
		{raw: "foo*", wantKind: WildcardPrefix, wantVal: "foo", matches: []string{"foo", "foobar"}, misses: []string{"xfoo"}},
		{raw: "*.foo", wantKind: WildcardSuffix, wantVal: ".foo", matches: []string{".foo", "bar.foo"}, misses: []string{"foo", ".foobar"}},
		{raw: "*foo*", wantKind: WildcardContains, wantVal: "foo", matches: []string{"foo", "xfooy"}, misses: []string{"bar"}},
	}
	for _, tc := range tests {
		p := ParseWildcard(tc.raw)
		if p.Kind() != tc.wantKind || p.Value() != tc.wantVal || p.Raw() != tc.raw || p.String() != tc.raw {
			t.Errorf("ParseWildcard(%q) = (%v, %q, %q), want (%v, %q)", tc.raw, p.Kind(), p.Value(), p.Raw(), tc.wantKind, tc.wantVal)
		}
		if p.IsWildcard() != (tc.wantKind != WildcardNone) {
			t.Errorf("ParseWildcard(%q).IsWildcard() = %v", tc.raw, p.IsWildcard())
		}
		for _, m := range tc.matches {
			if !p.Match(m) {
				t.Errorf("ParseWildcard(%q).Match(%q) = false, want true", tc.raw, m)
			}
		}
		for _, m := range tc.misses {
			if p.Match(m) {
				t.Errorf("ParseWildcard(%q).Match(%q) = true, want false", tc.raw, m)
			}
		}
	}
}

func BenchmarkNewSchema(b *testing.B) {
	cfg := SchemaConfig{
		Fields: []FieldSpec{
			{Name: "id", Type: String},
			{Name: "status", Type: Enum("ACTIVE", "PAUSED", "ARCHIVED")},
			{Name: "priority", Type: Int64},
			{Name: "score", Type: Float64},
			{Name: "archived", Type: Bool},
			{Name: "create_time", Type: Timestamp},
			{Name: "ttl", Type: Duration},
			{Name: "tags", Type: Repeated(String)},
			{Name: "labels", Type: MapWithKeys(TypeString, String, "env", "region")},
			{Name: "author", Type: Message(
				FieldSpec{Name: "given_name", Type: String},
				FieldSpec{Name: "family_name", Type: String},
			)},
		},
		CamelCaseAliases: true,
	}
	b.ReportAllocs()
	for b.Loop() {
		s, err := NewSchema(cfg)
		if err != nil || s == nil {
			b.Fatal(err)
		}
	}
}

var _ = cmp.Diff
