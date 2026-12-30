package values_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func TestDisplayName(t *testing.T) {
	nfd63 := strings.Repeat("e\u0301", 63)
	nfc63 := strings.Repeat("\u00e9", 63)
	nfd64 := strings.Repeat("e\u0301", 64)

	tests := []struct {
		name       string
		input      string
		parser     *values.DisplayNameParser
		want       string
		wantLen    int
		wantErr    error
		wantReason string
		wantOptErr bool
	}{
		{name: "simple ASCII", input: "My Book", want: "My Book", wantLen: 7},
		{name: "empty allowed by default", input: "", want: "", wantLen: 0},
		{name: "empty rejected with NonEmpty", input: "", parser: &values.DisplayNameParser{NonEmpty: true}, wantErr: values.ErrInvalidDisplayName, wantReason: values.ReasonInvalidDisplayName},
		{name: "whitespace-only rejected with NonEmpty", input: "   ", parser: &values.DisplayNameParser{NonEmpty: true}, wantErr: values.ErrInvalidDisplayName, wantReason: values.ReasonInvalidDisplayName},
		{name: "NFD normalized to NFC before 63 code-point count", input: nfd63, want: nfc63, wantLen: 63},
		{name: "NFD 64 composed exceeds 63", input: nfd64, wantErr: values.ErrDisplayNameTooLong, wantReason: values.ReasonDisplayNameTooLong},
		{name: "strict NFC rejects NFD", input: "estare\u0301", parser: &values.DisplayNameParser{StrictNFC: true}, wantErr: values.ErrDisplayNameNotNFC, wantReason: values.ReasonDisplayNameNotNFC},
		{name: "strict NFC accepts NFC", input: "estar\u00e9", parser: &values.DisplayNameParser{StrictNFC: true}, want: "estar\u00e9", wantLen: 6},
		{name: "DisableNFC preserves NFD", input: "estare\u0301", parser: &values.DisplayNameParser{DisableNFC: true}, want: "estare\u0301", wantLen: 7},
		{name: "custom max length", input: "abcdef", parser: &values.DisplayNameParser{MaxLength: 5}, wantErr: values.ErrDisplayNameTooLong, wantReason: values.ReasonDisplayNameTooLong},
		{name: "DisableMaxLength permits >63", input: strings.Repeat("a", 200), parser: &values.DisplayNameParser{DisableMaxLength: true}, want: strings.Repeat("a", 200), wantLen: 200},
		{name: "invalid UTF-8 rejected", input: "abc\xff", wantErr: values.ErrInvalidUTF8, wantReason: values.ReasonInvalidUTF8},
		{name: "negative max length invalid", input: "a", parser: &values.DisplayNameParser{MaxLength: -1}, wantOptErr: true},
		{name: "conflicting max length options", input: "a", parser: &values.DisplayNameParser{MaxLength: 10, DisableMaxLength: true}, wantOptErr: true},
		{name: "conflicting NFC options", input: "a", parser: &values.DisplayNameParser{StrictNFC: true, DisableNFC: true}, wantOptErr: true},
		{name: "zero parser struct", input: "Hello", parser: &values.DisplayNameParser{}, want: "Hello", wantLen: 5},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got    values.DisplayName
				err    error
				valErr error
			)
			if tc.parser == nil {
				got, err = values.ParseDisplayName(tc.input)
				valErr = values.ValidateDisplayName(tc.input)
			} else {
				got, err = tc.parser.Parse(tc.input)
				valErr = tc.parser.Validate(tc.input)
			}
			if tc.wantOptErr {
				assertInvalidOption(t, err)
				assertInvalidOption(t, valErr)
				return
			}
			if tc.wantErr != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, tc.wantReason, tc.wantErr)
				assertStatusError(t, valErr, aipstatus.CodeInvalidArgument, tc.wantReason, tc.wantErr)
				return
			}
			if err != nil || valErr != nil {
				t.Fatalf("unexpected errors: parse=%v validate=%v", err, valErr)
			}
			if got.String() != tc.want {
				t.Errorf("String() = %q, want %q", got.String(), tc.want)
			}
			if got.CodePointLen() != tc.wantLen {
				t.Errorf("CodePointLen() = %d, want %d", got.CodePointLen(), tc.wantLen)
			}
			if got.IsZero() != (tc.want == "") {
				t.Errorf("IsZero() = %v, want %v", got.IsZero(), tc.want == "")
			}
		})
	}
}

func TestDisplayNameZeroAndMarshaling(t *testing.T) {
	var zero values.DisplayName
	if !zero.IsZero() || zero.String() != "" || zero.CodePointLen() != 0 {
		t.Fatalf("unexpected zero DisplayName: %+v", zero)
	}
	b, err := zero.MarshalText()
	if err != nil || len(b) != 0 {
		t.Fatalf("zero.MarshalText() = (%q, %v), want empty nil", b, err)
	}

	dn := values.MustParseDisplayName("estare\u0301")
	b, err = dn.MarshalText()
	if err != nil || string(b) != "estar\u00e9" {
		t.Fatalf("MarshalText() = (%q, %v)", b, err)
	}
	var decoded values.DisplayName
	if err := decoded.UnmarshalText(b); err != nil || decoded != dn {
		t.Fatalf("UnmarshalText(%q) = (%v, %v), want %v", b, decoded, err, dn)
	}
	if err := decoded.UnmarshalText(nil); err != nil || !decoded.IsZero() {
		t.Fatalf("UnmarshalText(nil) = (%v, %v), want zero", decoded, err)
	}
	if err := decoded.UnmarshalText([]byte(strings.Repeat("a", 64))); !errors.Is(err, values.ErrDisplayNameTooLong) {
		t.Errorf("UnmarshalText(too long) = %v, want ErrDisplayNameTooLong", err)
	}

	var nilDN *values.DisplayName
	if err := nilDN.UnmarshalText([]byte("abc")); !errors.Is(err, values.ErrInvalidDisplayName) {
		t.Errorf("nil.UnmarshalText() = %v, want ErrInvalidDisplayName", err)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("MustParseDisplayName(too long) did not panic")
		}
	}()
	values.MustParseDisplayName(strings.Repeat("a", 64))
}

func TestValidateAnnotationKey(t *testing.T) {
	maxName := strings.Repeat("a", values.MaxAnnotationNameLength)
	tooLongName := strings.Repeat("a", values.MaxAnnotationNameLength+1)
	maxPrefix := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(maxPrefix) != values.MaxAnnotationPrefixLength {
		t.Fatalf("test setup bug: len(maxPrefix) = %d, want %d", len(maxPrefix), values.MaxAnnotationPrefixLength)
	}
	tooLongPrefix := maxPrefix + "x"

	tests := []struct {
		name       string
		key        string
		validator  *values.AnnotationValidator
		wantErr    error
		wantReason string
	}{
		{name: "valid dot-namespaced key", key: "example.com/build-id"},
		{name: "valid multi-label prefix and special name chars", key: "app.kubernetes.io/part-of_v1.2"},
		{name: "valid max name and max prefix", key: maxPrefix + "/" + maxName},
		{name: "single char name", key: "a.b/x"},
		{name: "bare key rejected by default", key: "build-id", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "single-label prefix rejected by default", key: "localhost/build-id", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "bare key allowed with DisableDotNamespacedKeys", key: "build-id", validator: &values.AnnotationValidator{DisableDotNamespacedKeys: true}},
		{name: "single-label prefix allowed with DisableDotNamespacedKeys", key: "localhost/build-id", validator: &values.AnnotationValidator{DisableDotNamespacedKeys: true}},
		{name: "zero validator struct", key: "example.com/build-id", validator: &values.AnnotationValidator{}},
		{name: "empty rejected", key: "", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "multiple slashes rejected", key: "example.com/a/b", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "uppercase prefix rejected", key: "Example.com/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "underscore in prefix rejected", key: "ex_ample.com/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "prefix label starts with hyphen", key: "-example.com/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "prefix label ends with hyphen", key: "example-.com/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "prefix empty label", key: "example..com/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "prefix > 253 bytes", key: tooLongPrefix + "/key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "name > 63 bytes", key: "example.com/" + tooLongName, wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "name starts with hyphen", key: "example.com/-key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "name ends with dot", key: "example.com/key.", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "name contains space", key: "example.com/my key", wantErr: values.ErrInvalidAnnotationKey, wantReason: values.ReasonInvalidAnnotationKey},
		{name: "invalid UTF-8 key", key: "example.com/\xff", wantErr: values.ErrInvalidUTF8, wantReason: values.ReasonInvalidUTF8},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.validator == nil {
				err = values.ValidateAnnotationKey(tc.key)
			} else {
				err = tc.validator.ValidateKey(tc.key)
			}
			if tc.wantErr != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, tc.wantReason, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatalf("ValidateAnnotationKey(%q) unexpected error: %v", tc.key, err)
			}
		})
	}

	assertInvalidOption(t, (values.AnnotationValidator{MaxBytes: -1}).ValidateKey("example.com/k"))
}

func TestValidateAnnotations(t *testing.T) {
	if err := values.ValidateAnnotations(nil); err != nil {
		t.Fatalf("ValidateAnnotations(nil) = %v, want nil", err)
	}
	if err := values.ValidateAnnotations(map[string]string{}); err != nil {
		t.Fatalf("ValidateAnnotations(empty) = %v, want nil", err)
	}

	validMap := map[string]string{
		"example.com/a": "1",
		"example.com/b": "2",
	}
	if err := values.ValidateAnnotations(validMap); err != nil {
		t.Fatalf("ValidateAnnotations(valid) = %v, want nil", err)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		if err := values.ValidateAnnotations(validMap); err != nil {
			t.Fatal(err)
		}
	}); allocs != 0 {
		t.Errorf("ValidateAnnotations(valid) allocs = %v, want 0", allocs)
	}

	custom := values.AnnotationValidator{MaxBytes: 1024}
	if allocs := testing.AllocsPerRun(100, func() {
		if err := custom.Validate(validMap); err != nil {
			t.Fatal(err)
		}
	}); allocs != 0 {
		t.Errorf("AnnotationValidator.Validate(valid) allocs = %v, want 0", allocs)
	}

	multiBad := map[string]string{
		"z-bad":         "v",
		"a-bad":         "v",
		"m-bad":         "v",
		"example.com/x": "ok",
	}
	for range 25 {
		err := values.ValidateAnnotations(multiBad)
		assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidAnnotationKey, values.ErrInvalidAnnotationKey)
		info, _ := aipstatus.DetailAs[aipstatus.ErrorInfo](err)
		if info.Metadata["annotation_key"] != "a-bad" {
			t.Fatalf("deterministic failing key = %q, want a-bad", info.Metadata["annotation_key"])
		}
	}

	badVal := map[string]string{"example.com/a": "bad\xff"}
	assertStatusError(t, values.ValidateAnnotations(badVal), aipstatus.CodeInvalidArgument, values.ReasonInvalidUTF8, values.ErrInvalidUTF8)

	badUTF8Key := map[string]string{"\xff": "v"}
	assertStatusError(t, values.ValidateAnnotations(badUTF8Key), aipstatus.CodeInvalidArgument, values.ReasonInvalidUTF8, values.ErrInvalidUTF8)

	exactBudget := map[string]string{"a.b/k": strings.Repeat("x", 15)}
	if err := (values.AnnotationValidator{MaxBytes: 20}).Validate(exactBudget); err != nil {
		t.Fatalf("exact byte budget failed: %v", err)
	}
	assertStatusError(
		t,
		(values.AnnotationValidator{MaxBytes: 19}).Validate(exactBudget),
		aipstatus.CodeInvalidArgument,
		values.ReasonAnnotationsTooLarge,
		values.ErrAnnotationsTooLarge,
	)

	multiEntryBudget := map[string]string{
		"a.b/k1": "1234",
		"a.b/k2": "5678",
	}
	if err := (values.AnnotationValidator{MaxBytes: 20}).Validate(multiEntryBudget); err != nil {
		t.Fatalf("multi-entry exact byte budget failed: %v", err)
	}
	assertStatusError(
		t,
		(values.AnnotationValidator{MaxBytes: 19}).Validate(multiEntryBudget),
		aipstatus.CodeInvalidArgument,
		values.ReasonAnnotationsTooLarge,
		values.ErrAnnotationsTooLarge,
	)
	assertStatusError(
		t,
		(values.AnnotationValidator{MaxBytes: 3}).Validate(multiEntryBudget),
		aipstatus.CodeInvalidArgument,
		values.ReasonAnnotationsTooLarge,
		values.ErrAnnotationsTooLarge,
	)
	if err := (values.AnnotationValidator{MaxBytes: math.MaxInt}).Validate(multiEntryBudget); err != nil {
		t.Fatalf("MaxInt byte budget failed: %v", err)
	}
	if err := (values.AnnotationValidator{DisableDotNamespacedKeys: true}).Validate(map[string]string{"bare": "v"}); err != nil {
		t.Fatalf("ValidateAnnotations with DisableDotNamespacedKeys failed: %v", err)
	}
	badAndLarge := map[string]string{
		"a.b/k1": strings.Repeat("x", 20),
		"z-bad":  "v",
	}
	assertStatusError(
		t,
		(values.AnnotationValidator{MaxBytes: 10}).Validate(badAndLarge),
		aipstatus.CodeInvalidArgument,
		values.ReasonInvalidAnnotationKey,
		values.ErrInvalidAnnotationKey,
	)

	assertInvalidOption(t, (values.AnnotationValidator{MaxBytes: -1}).Validate(validMap))
}

func TestValidateQuantity(t *testing.T) {
	type celsius float64

	if err := values.ValidateQuantity(0); err != nil {
		t.Fatalf("ValidateQuantity(0) = %v", err)
	}
	if err := (values.QuantityValidator[int32]{Min: 1, Max: 100}).Validate(int32(42)); err != nil {
		t.Fatalf("QuantityValidator.Validate(42) = %v", err)
	}
	assertStatusError(t, values.ValidateQuantity(-1), aipstatus.CodeInvalidArgument, values.ReasonInvalidQuantity, values.ErrInvalidQuantity)
	if err := (values.QuantityValidator[int]{AllowNegative: true, Min: -10, Max: -1}).Validate(-5); err != nil {
		t.Fatalf("QuantityValidator.Validate(-5) with AllowNegative = %v", err)
	}
	assertStatusError(t, (values.QuantityValidator[int]{AllowNegative: true, Min: -10}).Validate(-11), aipstatus.CodeInvalidArgument, values.ReasonInvalidQuantity, values.ErrInvalidQuantity)
	assertStatusError(t, (values.QuantityValidator[int]{Max: 100}).Validate(101), aipstatus.CodeInvalidArgument, values.ReasonInvalidQuantity, values.ErrInvalidQuantity)

	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		assertStatusError(t, (values.QuantityValidator[float64]{AllowNegative: true}).Validate(bad), aipstatus.CodeInvalidArgument, values.ReasonInvalidQuantity, values.ErrInvalidQuantity)
	}
	for _, bad := range []celsius{celsius(math.NaN()), celsius(math.Inf(1)), celsius(math.Inf(-1))} {
		assertStatusError(t, (values.QuantityValidator[celsius]{AllowNegative: true}).Validate(bad), aipstatus.CodeInvalidArgument, values.ReasonInvalidQuantity, values.ErrInvalidQuantity)
	}
	if err := (values.QuantityValidator[celsius]{AllowNegative: true, Min: -273.15}).Validate(celsius(-40.5)); err != nil {
		t.Fatalf("QuantityValidator.Validate(celsius) = %v", err)
	}

	assertInvalidOption(t, (values.QuantityValidator[float64]{Min: math.NaN()}).Validate(1.0))
	assertInvalidOption(t, (values.QuantityValidator[float64]{Max: math.Inf(1)}).Validate(1.0))
	assertInvalidOption(t, (values.QuantityValidator[int]{Min: -1}).Validate(5))
	assertInvalidOption(t, (values.QuantityValidator[int]{Max: -1}).Validate(5))
	assertInvalidOption(t, (values.QuantityValidator[int]{Min: 10, Max: 5}).Validate(5))
}

func TestRepeatedFields(t *testing.T) {
	if err := values.ValidateRepeated([]string{"a", "b"}); err != nil {
		t.Fatalf("ValidateRepeated = %v", err)
	}
	if err := values.ValidateRepeated([]int(nil)); err != nil {
		t.Fatalf("ValidateRepeated(nil) = %v", err)
	}
	assertStatusError(t, (values.RepeatedValidator[string]{NonEmpty: true}).Validate([]string{}), aipstatus.CodeInvalidArgument, values.ReasonInvalidRepeatedField, values.ErrInvalidRepeatedField)
	assertStatusError(t, values.ValidateRepeated(make([]int, 101)), aipstatus.CodeInvalidArgument, values.ReasonInvalidRepeatedField, values.ErrInvalidRepeatedField)
	if err := (values.RepeatedValidator[int]{DisableMaxItems: true}).Validate(make([]int, 150)); err != nil {
		t.Fatalf("RepeatedValidator(DisableMaxItems) = %v", err)
	}
	assertStatusError(t, (values.RepeatedValidator[string]{MinItems: 2}).Validate([]string{"a"}), aipstatus.CodeInvalidArgument, values.ReasonInvalidRepeatedField, values.ErrInvalidRepeatedField)

	assertInvalidOption(t, (values.RepeatedValidator[int]{MinItems: -1}).Validate([]int{}))
	assertInvalidOption(t, (values.RepeatedValidator[int]{MaxItems: -1}).Validate([]int{}))
	assertInvalidOption(t, (values.RepeatedValidator[int]{MaxItems: 5, DisableMaxItems: true}).Validate([]int{}))
	assertInvalidOption(t, (values.RepeatedValidator[int]{MinItems: 5, MaxItems: 3}).Validate([]int{}))

	backing := []string{"a", "b", "sentinel"}
	caller := backing[:2]
	added, err := values.AddElement(caller, "c")
	if err != nil {
		t.Fatalf("AddElement failed: %v", err)
	}
	if diff := cmp.Diff([]string{"a", "b", "c"}, added); diff != "" {
		t.Errorf("AddElement mismatch (-want +got):\n%s", diff)
	}
	if backing[2] != "sentinel" {
		t.Errorf("AddElement mutated caller backing array: got %q, want sentinel", backing[2])
	}

	_, err = values.AddElement(caller, "b")
	assertStatusError(t, err, aipstatus.CodeAlreadyExists, values.ReasonElementAlreadyExists, values.ErrElementAlreadyExists)

	_, err = (values.RepeatedValidator[string]{MaxItems: 2}).Add(caller, "c")
	assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidRepeatedField, values.ErrInvalidRepeatedField)

	orig := []string{"a", "b", "c"}
	origSnapshot := append([]string(nil), orig...)
	removed, err := values.RemoveElement(orig, "b")
	if err != nil {
		t.Fatalf("RemoveElement failed: %v", err)
	}
	if diff := cmp.Diff([]string{"a", "c"}, removed); diff != "" {
		t.Errorf("RemoveElement mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(origSnapshot, orig); diff != "" {
		t.Errorf("RemoveElement mutated caller backing slice (-want +got):\n%s", diff)
	}

	_, err = values.RemoveElement(orig, "missing")
	assertStatusError(t, err, aipstatus.CodeNotFound, values.ReasonElementNotFound, values.ErrElementNotFound)

	_, err = (values.RepeatedValidator[string]{NonEmpty: true}).Remove([]string{"only"}, "only")
	assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidRepeatedField, values.ErrInvalidRepeatedField)
}

func BenchmarkValidateDisplayNameASCII(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if err := values.ValidateDisplayName("Production Cluster Primary"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateAnnotations(b *testing.B) {
	ann := map[string]string{
		"example.com/build-id":  "abc123",
		"example.com/commit":    "deadbeef",
		"app.kubernetes.io/env": "prod",
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := values.ValidateAnnotations(ann); err != nil {
			b.Fatal(err)
		}
	}
}
