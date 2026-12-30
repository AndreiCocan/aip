package etag

import (
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
)

// Matcher configures optimistic-concurrency entity tag comparisons.
// The zero value performs optional RFC 7232 strong comparison with [DefaultMaxLength].
type Matcher struct {
	// Required causes absent client ETags (zero [ETag] or empty string) to fail with [ErrMissingETag].
	Required bool
	// Weak switches comparison from RFC 7232 strong comparison to weak comparison.
	Weak bool
	// AllowWildcard permits the literal string "*" in [Matcher.MatchString] to match any non-zero current [ETag].
	// Wildcard handling runs before AllowUnquoted.
	AllowWildcard bool
	// MaxLength overrides [DefaultMaxLength] in [Matcher.MatchString] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxLength int
	// AllowUnquoted permits unquoted opaque tag values in [Matcher.MatchString].
	AllowUnquoted bool
}

func (m Matcher) effectiveMaxLength() (int, error) {
	if m.MaxLength < 0 {
		return 0, fmt.Errorf("%w: max length must not be negative", ErrInvalidOption)
	}
	if m.MaxLength > 0 {
		return m.MaxLength, nil
	}
	return DefaultMaxLength, nil
}

// Match validates that provided matches current under m's rules.
//
// When provided is the zero [ETag], Match returns nil unless m.Required is true,
// in which case it returns an [*aipstatus.Error] with [aipstatus.CodeInvalidArgument]
// wrapping [ErrMissingETag]. When provided is non-zero and does not match current
// (including when current is zero), Match returns an [*aipstatus.Error] with
// [aipstatus.CodeAborted] wrapping [ErrETagMismatch].
func (m Matcher) Match(provided, current ETag) error {
	if _, err := m.effectiveMaxLength(); err != nil {
		return err
	}
	return checkETagMatch(provided, current, m.Required, m.Weak)
}

// MatchString parses provided and validates it against current under m's rules.
func (m Matcher) MatchString(provided string, current ETag) error {
	maxLen, err := m.effectiveMaxLength()
	if err != nil {
		return err
	}

	if provided == "" {
		if m.Required {
			return newError(ReasonMissingETag, ErrMissingETag, "ETag is required.", nil)
		}
		return nil
	}

	if m.AllowWildcard && provided == "*" {
		if current.IsZero() {
			return newCodeError(aipstatus.CodeAborted, ReasonETagMismatch, ErrETagMismatch, "ETag does not match current resource state.", nil)
		}
		return nil
	}

	parsed, err := parseETag(provided, maxLen, m.AllowUnquoted)
	if err != nil {
		return err
	}
	return checkETagMatch(parsed, current, m.Required, m.Weak)
}

// Match validates that provided matches current under optional RFC 7232 strong comparison.
// Use [Matcher] for required checks or weak comparison.
func Match(provided, current ETag) error {
	return checkETagMatch(provided, current, false, false)
}

// MatchString parses provided and validates it against current under optional RFC 7232
// strong comparison. Use [Matcher] for required checks, weak comparison, or wildcards.
func MatchString(provided string, current ETag) error {
	return Matcher{}.MatchString(provided, current)
}

func checkETagMatch(provided, current ETag, required, weakComparison bool) error {
	if provided.IsZero() {
		if required {
			return newError(ReasonMissingETag, ErrMissingETag, "ETag is required.", nil)
		}
		return nil
	}

	matched := provided.StrongEqual(current)
	if weakComparison {
		matched = provided.WeakEqual(current)
	}
	if !matched {
		return newCodeError(aipstatus.CodeAborted, ReasonETagMismatch, ErrETagMismatch, "ETag does not match current resource state.", nil)
	}
	return nil
}

// EntityTagList is an immutable, validated RFC 7232 entity-tag list or wildcard ("*")
// as used in conditional request headers such as If-Match and If-None-Match.
//
// EntityTagList values are safe for concurrent read access. The zero value matches nothing.
type EntityTagList struct {
	wildcard bool
	tags     []ETag
}

// ParseList parses a wildcard ("*") or comma-separated list of RFC 7232 entity tags
// using p's rules while preserving commas inside quoted opaque tags and ignoring
// empty comma elements.
func (p Parser) ParseList(raw string) (EntityTagList, error) {
	if p.MaxLength < 0 {
		return EntityTagList{}, fmt.Errorf("%w: max length must not be negative", ErrInvalidOption)
	}
	if p.MaxTags < 0 {
		return EntityTagList{}, fmt.Errorf("%w: max list tags must not be negative", ErrInvalidOption)
	}
	maxListLen := DefaultMaxListLength
	tagMaxLen := DefaultMaxLength
	if p.MaxLength > 0 {
		maxListLen = p.MaxLength
		tagMaxLen = p.MaxLength
	}
	maxTags := DefaultMaxListTags
	if p.MaxTags > 0 {
		maxTags = p.MaxTags
	}

	if len(raw) > maxListLen {
		return EntityTagList{}, tooLongError(maxListLen)
	}
	if !utf8.ValidString(raw) {
		return EntityTagList{}, invalidUTF8Error()
	}

	if trimOWS(raw) == "*" {
		return EntityTagList{wildcard: true}, nil
	}

	tags, err := scanEntityTagList(raw, tagMaxLen, maxTags, p.AllowUnquoted)
	if err != nil {
		return EntityTagList{}, err
	}
	if len(tags) == 0 {
		return EntityTagList{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag list must contain at least one entity tag.", nil)
	}
	return EntityTagList{tags: tags}, nil
}

// MustParseList calls [Parser.ParseList] and panics with the returned error on failure.
func (p Parser) MustParseList(raw string) EntityTagList {
	list, err := p.ParseList(raw)
	if err != nil {
		panic(err)
	}
	return list
}

// ParseEntityTagList parses a wildcard ("*") or comma-separated list of quoted RFC 7232
// entity tags using default limits. Use [Parser] for custom limits or unquoted tags.
func ParseEntityTagList(raw string) (EntityTagList, error) {
	return Parser{}.ParseList(raw)
}

// MustParseEntityTagList calls [ParseEntityTagList] and panics with the returned error on failure.
func MustParseEntityTagList(raw string) EntityTagList {
	list, err := ParseEntityTagList(raw)
	if err != nil {
		panic(err)
	}
	return list
}

func scanEntityTagList(raw string, tagMaxLen, maxTags int, allowUnquoted bool) ([]ETag, error) {
	var tags []ETag
	i := 0
	for i < len(raw) {
		i = skipOWS(raw, i)
		if i >= len(raw) {
			break
		}
		if raw[i] == ',' {
			i++
			continue
		}

		elem, nextIdx, err := nextListElement(raw, i)
		if err != nil {
			return nil, err
		}
		i = nextIdx

		if elem == "*" {
			return nil, newError(ReasonInvalidETag, ErrInvalidETag, "Wildcard cannot be combined with entity tags.", nil)
		}
		if len(tags) >= maxTags {
			return nil, newError(
				ReasonTooManyTags,
				ErrTooManyTags,
				fmt.Sprintf("ETag list exceeds maximum of %d tags.", maxTags),
				map[string]string{"max_tags": strconv.Itoa(maxTags)},
			)
		}

		tag, err := parseETag(elem, tagMaxLen, allowUnquoted)
		if err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

func nextListElement(raw string, start int) (string, int, error) {
	quoteIdx := -1
	if raw[start] == '"' {
		quoteIdx = start
	} else if start+2 < len(raw) && raw[start] == 'W' && raw[start+1] == '/' && raw[start+2] == '"' {
		quoteIdx = start + 2
	}

	if quoteIdx >= 0 {
		closeOffset := strings.IndexByte(raw[quoteIdx+1:], '"')
		if closeOffset < 0 {
			return "", 0, newError(ReasonInvalidETag, ErrInvalidETag, "ETag is missing closing quote.", nil)
		}
		end := quoteIdx + 1 + closeOffset + 1
		next := skipOWS(raw, end)
		if next < len(raw) {
			if raw[next] != ',' {
				return "", 0, newError(ReasonInvalidETag, ErrInvalidETag, "Unexpected character after entity tag.", nil)
			}
			next++
		}
		return raw[start:end], next, nil
	}

	end := start
	for end < len(raw) && raw[end] != ',' {
		end++
	}
	next := end
	if next < len(raw) {
		next++
	}
	return trimTrailingOWS(raw[start:end]), next, nil
}

func skipOWS(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func trimTrailingOWS(s string) string {
	end := len(s)
	for end > 0 && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[:end]
}

func trimOWS(s string) string {
	return trimTrailingOWS(s[skipOWS(s, 0):])
}

// IsZero reports whether l is the zero (empty, non-wildcard) [EntityTagList].
func (l EntityTagList) IsZero() bool {
	return !l.wildcard && len(l.tags) == 0
}

// IsWildcard reports whether l represents the "*" wildcard.
func (l EntityTagList) IsWildcard() bool {
	return l.wildcard
}

// Len returns the number of explicit [ETag] entries in l (0 for a zero or wildcard list).
func (l EntityTagList) Len() int {
	return len(l.tags)
}

// Tag returns the [ETag] at index and true, or the zero [ETag] and false if index is out of range.
func (l EntityTagList) Tag(index int) (ETag, bool) {
	if index < 0 || index >= len(l.tags) {
		return ETag{}, false
	}
	return l.tags[index], true
}

// Tags returns an iterator yielding each explicit [ETag] in l in order.
func (l EntityTagList) Tags() iter.Seq[ETag] {
	return func(yield func(ETag) bool) {
		for _, tag := range l.tags {
			if !yield(tag) {
				return
			}
		}
	}
}

// MatchesStrong reports whether l matches current under RFC 7232 strong comparison.
// A zero current [ETag] never matches, even when l is a wildcard.
func (l EntityTagList) MatchesStrong(current ETag) bool {
	if current.IsZero() {
		return false
	}
	if l.wildcard {
		return true
	}
	for _, tag := range l.tags {
		if tag.StrongEqual(current) {
			return true
		}
	}
	return false
}

// MatchesWeak reports whether l matches current under RFC 7232 weak comparison.
// A zero current [ETag] never matches, even when l is a wildcard.
func (l EntityTagList) MatchesWeak(current ETag) bool {
	if current.IsZero() {
		return false
	}
	if l.wildcard {
		return true
	}
	for _, tag := range l.tags {
		if tag.WeakEqual(current) {
			return true
		}
	}
	return false
}

// String returns the canonical wire representation of l ("*" for wildcard, comma-separated
// canonical entity tags for non-empty lists, or "" for the zero value).
func (l EntityTagList) String() string {
	if l.wildcard {
		return "*"
	}
	if len(l.tags) == 0 {
		return ""
	}
	if len(l.tags) == 1 {
		return l.tags[0].String()
	}
	var b strings.Builder
	for i, tag := range l.tags {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(tag.String())
	}
	return b.String()
}

// Equal reports whether l and other have the same wildcard state and identical [ETag] elements.
func (l EntityTagList) Equal(other EntityTagList) bool {
	return l.wildcard == other.wildcard && slices.Equal(l.tags, other.tags)
}
