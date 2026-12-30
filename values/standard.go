package values

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/AndreiCocan/aip/aipstatus"
)

// DisplayNameParser validates and normalizes human-readable display names.
//
// The zero value enforces [DefaultMaxDisplayNameLength] (63 Unicode code points),
// normalizes non-NFC text to NFC before measuring length, and permits empty
// strings. Negative MaxLength, combining positive MaxLength with DisableMaxLength,
// or combining StrictNFC with DisableNFC fails with [ErrInvalidOption].
type DisplayNameParser struct {
	// MaxLength overrides the maximum Unicode code-point count (0 uses [DefaultMaxDisplayNameLength]).
	MaxLength int
	// DisableMaxLength disables the maximum Unicode code-point length check.
	DisableMaxLength bool
	// StrictNFC rejects inputs that are not already in Unicode Normalization Form C with [ErrDisplayNameNotNFC].
	StrictNFC bool
	// DisableNFC disables Unicode NFC normalization and NFC checks.
	DisableNFC bool
	// NonEmpty rejects empty or whitespace-only display names with [ErrInvalidDisplayName].
	NonEmpty bool
}

// DisplayName is an immutable, validated human-readable display name string.
//
// DisplayName values are comparable and safe for concurrent read access.
// The zero value represents an empty display name ([DisplayName.IsZero] returns true).
type DisplayName struct {
	value string
}

func (p DisplayNameParser) effectiveMaxLen() (int, error) {
	if p.MaxLength < 0 {
		return 0, fmt.Errorf("%w: maximum display name length must not be negative", ErrInvalidOption)
	}
	if p.MaxLength > 0 && p.DisableMaxLength {
		return 0, fmt.Errorf("%w: MaxLength and DisableMaxLength cannot be combined", ErrInvalidOption)
	}
	if p.StrictNFC && p.DisableNFC {
		return 0, fmt.Errorf("%w: StrictNFC and DisableNFC cannot be combined", ErrInvalidOption)
	}
	if p.MaxLength > 0 {
		return p.MaxLength, nil
	}
	return DefaultMaxDisplayNameLength, nil
}

// Parse validates and normalizes a display name string.
//
// It returns a plain error wrapping [ErrInvalidOption] for invalid or conflicting
// parser configuration, or an [*aipstatus.Error] wrapping [ErrInvalidUTF8],
// [ErrDisplayNameNotNFC], [ErrInvalidDisplayName], or [ErrDisplayNameTooLong] on
// validation failure.
func (p DisplayNameParser) Parse(s string) (DisplayName, error) {
	maxLen, err := p.effectiveMaxLen()
	if err != nil {
		return DisplayName{}, err
	}

	i := firstNonASCIIByte(s)
	normalized := s
	var codePoints int

	if i == len(s) {
		codePoints = len(s)
	} else {
		if !utf8.ValidString(s[i:]) {
			return DisplayName{}, invalidUTF8Error()
		}
		switch {
		case p.StrictNFC:
			if !isNormalizedNFC(s[max(0, i-1):]) {
				return DisplayName{}, newError(ReasonDisplayNameNotNFC, ErrDisplayNameNotNFC, "Display name must be in Unicode Normalization Form C.", nil)
			}
		case !p.DisableNFC:
			if !isNormalizedNFC(s[max(0, i-1):]) {
				normalized = norm.NFC.String(s)
			}
		}
		codePoints = utf8.RuneCountInString(normalized)
	}

	if p.NonEmpty && strings.TrimSpace(normalized) == "" {
		return DisplayName{}, newError(ReasonInvalidDisplayName, ErrInvalidDisplayName, "Display name must not be empty.", nil)
	}
	if !p.DisableMaxLength && codePoints > maxLen {
		return DisplayName{}, newError(
			ReasonDisplayNameTooLong,
			ErrDisplayNameTooLong,
			fmt.Sprintf("Display name length %d exceeds maximum %d Unicode code points.", codePoints, maxLen),
			nil,
		)
	}

	return DisplayName{value: normalized}, nil
}

// MustParse calls [DisplayNameParser.Parse] and panics if validation fails.
func (p DisplayNameParser) MustParse(s string) DisplayName {
	dn, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return dn
}

// Validate validates s according to p and discards the parsed value.
func (p DisplayNameParser) Validate(s string) error {
	_, err := p.Parse(s)
	return err
}

// ParseDisplayName validates and normalizes a display name string using the
// default [DisplayNameParser].
func ParseDisplayName(s string) (DisplayName, error) {
	return (DisplayNameParser{}).Parse(s)
}

// MustParseDisplayName calls [ParseDisplayName] and panics if validation fails.
func MustParseDisplayName(s string) DisplayName {
	return (DisplayNameParser{}).MustParse(s)
}

// ValidateDisplayName validates s using the default [DisplayNameParser] and
// discards the parsed value.
func ValidateDisplayName(s string) error {
	return (DisplayNameParser{}).Validate(s)
}

// IsZero reports whether d is empty.
func (d DisplayName) IsZero() bool {
	return d.value == ""
}

// String returns the validated display name string.
func (d DisplayName) String() string {
	return d.value
}

// CodePointLen returns the number of Unicode code points in d.
func (d DisplayName) CodePointLen() int {
	return utf8.RuneCountInString(d.value)
}

// MarshalText implements [encoding.TextMarshaler], encoding d as UTF-8 bytes
// or empty bytes for the zero value.
func (d DisplayName) MarshalText() ([]byte, error) {
	if d.IsZero() {
		return []byte(""), nil
	}
	return []byte(d.value), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a display name with
// default [ParseDisplayName] rules or empty text into the zero value.
func (d *DisplayName) UnmarshalText(text []byte) error {
	if d == nil {
		return newError(ReasonInvalidDisplayName, ErrInvalidDisplayName, "Cannot unmarshal into nil DisplayName.", nil)
	}
	if len(text) == 0 {
		*d = DisplayName{}
		return nil
	}
	parsed, err := ParseDisplayName(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

func firstNonASCIIByte(s string) int {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return i
		}
	}
	return len(s)
}

func isNormalizedNFC(s string) bool {
	n := norm.NFC.QuickSpanString(s)
	if n == len(s) {
		return true
	}
	return norm.NFC.IsNormalString(s[n:])
}

// AnnotationValidator validates Kubernetes-compatible annotation keys and maps.
//
// The zero value enforces [MaxAnnotationBytes] (256 KiB total UTF-8 byte budget
// across keys and values) and requires dot-namespaced DNS-1123 prefixes.
// Negative MaxBytes fails with [ErrInvalidOption].
type AnnotationValidator struct {
	// MaxBytes overrides the maximum combined UTF-8 byte length of all keys and values (0 uses [MaxAnnotationBytes]).
	MaxBytes int
	// DisableDotNamespacedKeys permits bare keys and single-label prefixes while still enforcing key syntax and length limits.
	DisableDotNamespacedKeys bool
}

func (v AnnotationValidator) effectiveMaxBytes() (int, error) {
	if v.MaxBytes < 0 {
		return 0, fmt.Errorf("%w: maximum annotation bytes must not be negative", ErrInvalidOption)
	}
	if v.MaxBytes > 0 {
		return v.MaxBytes, nil
	}
	return MaxAnnotationBytes, nil
}

type annotationKeyFailure uint8

const (
	annotationKeyOK annotationKeyFailure = iota
	annotationKeyInvalidUTF8
	annotationKeyInvalidSyntax
	annotationKeyMissingDotNamespace
)

// ValidateKey validates a single Kubernetes-compatible annotation key.
//
// By default, keys must use the form "<prefix>/<name>" where <prefix> is a valid
// lowercase DNS-1123 subdomain of at most [MaxAnnotationPrefixLength] (253) bytes
// containing at least one "." and <name> is 1 to [MaxAnnotationNameLength] (63)
// ASCII characters matching [A-Za-z0-9] at both ends with [A-Za-z0-9._-] allowed
// internally.
func (v AnnotationValidator) ValidateKey(key string) error {
	if _, err := v.effectiveMaxBytes(); err != nil {
		return err
	}
	switch checkAnnotationKey(key, v.DisableDotNamespacedKeys) {
	case annotationKeyOK:
		return nil
	case annotationKeyInvalidUTF8:
		return invalidUTF8Error()
	case annotationKeyMissingDotNamespace:
		return newError(
			ReasonInvalidAnnotationKey,
			ErrInvalidAnnotationKey,
			fmt.Sprintf("Annotation key %q must include a dot-namespaced prefix.", key),
			map[string]string{"annotation_key": key},
		)
	default:
		return newError(
			ReasonInvalidAnnotationKey,
			ErrInvalidAnnotationKey,
			fmt.Sprintf("Invalid annotation key %q.", key),
			map[string]string{"annotation_key": key},
		)
	}
}

// Validate validates all keys, UTF-8 values, and the total UTF-8 byte budget of
// an annotations map.
//
// Valid maps allocate zero heap memory. When multiple entries fail key or value
// validation, Validate deterministically reports the lexicographically smallest
// failing key.
func (v AnnotationValidator) Validate(annotations map[string]string) error {
	maxBytes, err := v.effectiveMaxBytes()
	if err != nil {
		return err
	}

	var totalBytes int
	var exceeded bool
	hasBad := false
	var badKey string
	var badKeyStatus annotationKeyFailure
	var badValueUTF8 bool

	for k, val := range annotations {
		keyStatus := checkAnnotationKey(k, v.DisableDotNamespacedKeys)
		valInvalidUTF8 := !utf8.ValidString(val)
		if keyStatus != annotationKeyOK || valInvalidUTF8 {
			if !hasBad || k < badKey {
				hasBad = true
				badKey = k
				badKeyStatus = keyStatus
				badValueUTF8 = valInvalidUTF8
			}
		}
		if !exceeded {
			var ok bool
			totalBytes, ok = addAnnotationBytes(totalBytes, maxBytes, len(k), len(val))
			exceeded = !ok
		}
	}

	if hasBad {
		if badKeyStatus == annotationKeyInvalidUTF8 {
			return invalidUTF8Error()
		}
		if badKeyStatus == annotationKeyMissingDotNamespace {
			return newError(
				ReasonInvalidAnnotationKey,
				ErrInvalidAnnotationKey,
				fmt.Sprintf("Annotation key %q must include a dot-namespaced prefix.", badKey),
				map[string]string{"annotation_key": badKey},
			)
		}
		if badKeyStatus != annotationKeyOK {
			return newError(
				ReasonInvalidAnnotationKey,
				ErrInvalidAnnotationKey,
				fmt.Sprintf("Invalid annotation key %q.", badKey),
				map[string]string{"annotation_key": badKey},
			)
		}
		if badValueUTF8 {
			return newError(
				ReasonInvalidUTF8,
				ErrInvalidUTF8,
				fmt.Sprintf("Annotation value for key %q must be valid UTF-8.", badKey),
				map[string]string{"annotation_key": badKey},
			)
		}
	}

	if exceeded {
		return newError(
			ReasonAnnotationsTooLarge,
			ErrAnnotationsTooLarge,
			fmt.Sprintf("Total annotations size exceeds maximum %d bytes.", maxBytes),
			nil,
		)
	}

	return nil
}

// ValidateAnnotationKey validates a single Kubernetes-compatible annotation key
// using the default [AnnotationValidator].
func ValidateAnnotationKey(key string) error {
	return (AnnotationValidator{}).ValidateKey(key)
}

// ValidateAnnotations validates an annotations map using the default
// [AnnotationValidator].
func ValidateAnnotations(annotations map[string]string) error {
	return (AnnotationValidator{}).Validate(annotations)
}

func addAnnotationBytes(total, maxBytes, keyLen, valLen int) (int, bool) {
	rem := maxBytes - total
	if keyLen > rem || valLen > rem-keyLen {
		return total, false
	}
	return total + keyLen + valLen, true
}

func checkAnnotationKey(key string, disableDotNamespace bool) annotationKeyFailure {
	if !utf8.ValidString(key) {
		return annotationKeyInvalidUTF8
	}
	if key == "" {
		return annotationKeyInvalidSyntax
	}

	prefix, name, hasSlash := strings.Cut(key, "/")
	if !hasSlash {
		if !isValidAnnotationName(key) {
			return annotationKeyInvalidSyntax
		}
		if !disableDotNamespace {
			return annotationKeyMissingDotNamespace
		}
		return annotationKeyOK
	}

	if strings.IndexByte(name, '/') >= 0 {
		return annotationKeyInvalidSyntax
	}
	if !isValidDNS1123Subdomain(prefix) || !isValidAnnotationName(name) {
		return annotationKeyInvalidSyntax
	}
	if !disableDotNamespace && strings.IndexByte(prefix, '.') < 0 {
		return annotationKeyMissingDotNamespace
	}
	return annotationKeyOK
}

func isValidAnnotationName(name string) bool {
	n := len(name)
	if n == 0 || n > MaxAnnotationNameLength {
		return false
	}
	if !isASCIIAlnum(name[0]) || !isASCIIAlnum(name[n-1]) {
		return false
	}
	for i := 1; i < n-1; i++ {
		b := name[i]
		if !isASCIIAlnum(b) && b != '-' && b != '_' && b != '.' {
			return false
		}
	}
	return true
}

func isValidDNS1123Subdomain(prefix string) bool {
	n := len(prefix)
	if n == 0 || n > MaxAnnotationPrefixLength {
		return false
	}
	rem := prefix
	for {
		label, after, hasDot := strings.Cut(rem, ".")
		if !isValidDNS1123Label(label) {
			return false
		}
		if !hasDot {
			return true
		}
		rem = after
	}
}

func isValidDNS1123Label(label string) bool {
	n := len(label)
	if n == 0 || n > MaxAnnotationNameLength {
		return false
	}
	if !isLowerASCIIAlnum(label[0]) || !isLowerASCIIAlnum(label[n-1]) {
		return false
	}
	for i := 1; i < n-1; i++ {
		b := label[i]
		if !isLowerASCIIAlnum(b) && b != '-' {
			return false
		}
	}
	return true
}

func isASCIIAlnum(b byte) bool {
	return isASCIILetter(b) || isASCIIDigit(b)
}

func isLowerASCIIAlnum(b byte) bool {
	return isASCIILower(b) || isASCIIDigit(b)
}

// Quantity constrains numeric quantity types to signed integers and floating-point numbers.
type Quantity interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~float32 | ~float64
}

// QuantityValidator validates numeric quantities against finiteness, sign, and
// optional inclusive bounds.
//
// The zero value rejects negative and non-finite quantities and applies no
// explicit Min or Max bounds. Non-finite Min or Max, negative bounds without
// AllowNegative, or Min > Max fails with [ErrInvalidOption].
type QuantityValidator[T Quantity] struct {
	// AllowNegative permits negative quantities and negative Min or Max bounds.
	AllowNegative bool
	// Min sets an inclusive lower bound when non-zero.
	Min T
	// Max sets an inclusive upper bound when non-zero.
	Max T
}

func isNonFinite[T Quantity](v T) bool {
	f := float64(v)
	return math.IsNaN(f) || math.IsInf(f, 0)
}

// Validate checks that val is finite, non-negative (unless AllowNegative is true),
// and within any configured Min and Max bounds.
func (v QuantityValidator[T]) Validate(val T) error {
	if isNonFinite(v.Min) {
		return fmt.Errorf("%w: minimum quantity must be finite", ErrInvalidOption)
	}
	if isNonFinite(v.Max) {
		return fmt.Errorf("%w: maximum quantity must be finite", ErrInvalidOption)
	}
	hasMin := v.Min != 0
	hasMax := v.Max != 0
	if !v.AllowNegative && ((hasMin && v.Min < 0) || (hasMax && v.Max < 0)) {
		return fmt.Errorf("%w: negative quantity bound requires AllowNegative", ErrInvalidOption)
	}
	if hasMin && hasMax && v.Min > v.Max {
		return fmt.Errorf("%w: minimum quantity must not exceed maximum quantity", ErrInvalidOption)
	}

	if isNonFinite(val) {
		return newError(ReasonInvalidQuantity, ErrInvalidQuantity, "Quantity must be a finite number.", nil)
	}
	if !v.AllowNegative && val < 0 {
		return newError(ReasonInvalidQuantity, ErrInvalidQuantity, "Quantity must not be negative.", nil)
	}
	if hasMin && val < v.Min {
		return newError(ReasonInvalidQuantity, ErrInvalidQuantity, "Quantity is less than the configured minimum.", nil)
	}
	if hasMax && val > v.Max {
		return newError(ReasonInvalidQuantity, ErrInvalidQuantity, "Quantity exceeds the configured maximum.", nil)
	}
	return nil
}

// ValidateQuantity checks that v is finite and non-negative using the default
// [QuantityValidator].
func ValidateQuantity[T Quantity](v T) error {
	return (QuantityValidator[T]{}).Validate(v)
}

// RepeatedValidator validates item count bounds and performs non-mutating element
// additions and removals on repeated fields.
//
// The zero value permits empty slices and enforces [DefaultMaxRepeatedItems] (100).
// Negative MinItems or MaxItems, combining positive MaxItems with DisableMaxItems,
// or MinItems exceeding MaxItems (when enabled) fails with [ErrInvalidOption].
type RepeatedValidator[T comparable] struct {
	// MinItems sets the minimum required element count (0 permits empty slices unless NonEmpty is true).
	MinItems int
	// MaxItems overrides the maximum element count (0 uses [DefaultMaxRepeatedItems]).
	MaxItems int
	// DisableMaxItems disables the upper bound on element count.
	DisableMaxItems bool
	// NonEmpty requires at least 1 element.
	NonEmpty bool
}

func (v RepeatedValidator[T]) bounds() (minItems, maxItems int, err error) {
	if v.MinItems < 0 {
		return 0, 0, fmt.Errorf("%w: minimum items must not be negative", ErrInvalidOption)
	}
	if v.MaxItems < 0 {
		return 0, 0, fmt.Errorf("%w: maximum items must not be negative", ErrInvalidOption)
	}
	if v.MaxItems > 0 && v.DisableMaxItems {
		return 0, 0, fmt.Errorf("%w: MaxItems and DisableMaxItems cannot be combined", ErrInvalidOption)
	}
	minItems = v.MinItems
	if v.NonEmpty && minItems < 1 {
		minItems = 1
	}
	maxItems = DefaultMaxRepeatedItems
	if v.MaxItems > 0 {
		maxItems = v.MaxItems
	}
	if !v.DisableMaxItems && minItems > maxItems {
		return 0, 0, fmt.Errorf("%w: minimum items must not exceed maximum items", ErrInvalidOption)
	}
	return minItems, maxItems, nil
}

// ValidateLen checks that a repeated field length n satisfies the configured
// minimum and maximum item bounds.
func (v RepeatedValidator[T]) ValidateLen(n int) error {
	minItems, maxItems, err := v.bounds()
	if err != nil {
		return err
	}
	if n < minItems {
		return newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Repeated field has %d items, fewer than minimum %d.", n, minItems),
			nil,
		)
	}
	if !v.DisableMaxItems && n > maxItems {
		return newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Repeated field has %d items, exceeding maximum %d.", n, maxItems),
			nil,
		)
	}
	return nil
}

// Validate checks that len(items) satisfies the configured minimum and maximum
// item bounds.
func (v RepeatedValidator[T]) Validate(items []T) error {
	return v.ValidateLen(len(items))
}

// Add returns a freshly allocated slice containing all elements of items followed
// by elem, never mutating the caller's backing slice in place.
//
// If elem is already present in items, Add returns an [*aipstatus.Error] with code
// [aipstatus.CodeAlreadyExists], reason [ReasonElementAlreadyExists], and cause
// [ErrElementAlreadyExists]. If the resulting slice length violates configured
// item bounds, it returns [ErrInvalidRepeatedField].
func (v RepeatedValidator[T]) Add(items []T, elem T) ([]T, error) {
	minItems, maxItems, err := v.bounds()
	if err != nil {
		return nil, err
	}
	if slices.Contains(items, elem) {
		return nil, newCodeError(
			aipstatus.CodeAlreadyExists,
			ReasonElementAlreadyExists,
			ErrElementAlreadyExists,
			"Element already exists in repeated field.",
			nil,
		)
	}
	nextLen := len(items) + 1
	if !v.DisableMaxItems && nextLen > maxItems {
		return nil, newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Adding element would produce %d items, exceeding maximum %d.", nextLen, maxItems),
			nil,
		)
	}
	if nextLen < minItems {
		return nil, newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Adding element would produce %d items, fewer than minimum %d.", nextLen, minItems),
			nil,
		)
	}
	out := make([]T, nextLen)
	copy(out, items)
	out[len(items)] = elem
	return out, nil
}

// Remove returns a freshly allocated slice with the first occurrence of elem
// removed from items, never mutating the caller's backing slice in place.
//
// If elem is absent from items, Remove returns an [*aipstatus.Error] with code
// [aipstatus.CodeNotFound], reason [ReasonElementNotFound], and cause
// [ErrElementNotFound]. If the resulting slice length violates configured item
// bounds, it returns [ErrInvalidRepeatedField].
func (v RepeatedValidator[T]) Remove(items []T, elem T) ([]T, error) {
	minItems, maxItems, err := v.bounds()
	if err != nil {
		return nil, err
	}
	idx := slices.Index(items, elem)
	if idx < 0 {
		return nil, newCodeError(
			aipstatus.CodeNotFound,
			ReasonElementNotFound,
			ErrElementNotFound,
			"Element not found in repeated field.",
			nil,
		)
	}
	nextLen := len(items) - 1
	if nextLen < minItems {
		return nil, newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Removing element would leave %d items, fewer than minimum %d.", nextLen, minItems),
			nil,
		)
	}
	if !v.DisableMaxItems && nextLen > maxItems {
		return nil, newError(
			ReasonInvalidRepeatedField,
			ErrInvalidRepeatedField,
			fmt.Sprintf("Removing element would leave %d items, exceeding maximum %d.", nextLen, maxItems),
			nil,
		)
	}
	out := make([]T, nextLen)
	copy(out[:idx], items[:idx])
	copy(out[idx:], items[idx+1:])
	return out, nil
}

// ValidateRepeated checks that len(items) does not exceed [DefaultMaxRepeatedItems].
func ValidateRepeated[S ~[]E, E any](items S) error {
	return (RepeatedValidator[struct{}]{}).ValidateLen(len(items))
}

// AddElement returns a freshly allocated slice containing all elements of items
// followed by elem using default [RepeatedValidator] bounds.
func AddElement[T comparable](items []T, elem T) ([]T, error) {
	return (RepeatedValidator[T]{}).Add(items, elem)
}

// RemoveElement returns a freshly allocated slice with the first occurrence of
// elem removed from items using default [RepeatedValidator] bounds.
func RemoveElement[T comparable](items []T, elem T) ([]T, error) {
	return (RepeatedValidator[T]{}).Remove(items, elem)
}
