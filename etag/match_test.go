package etag

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/aipstatus"
)

func TestMatch(t *testing.T) {
	var zero ETag
	strongA := MustNewStrong("a")
	strongB := MustNewStrong("b")
	weakA := MustNewWeak("a")

	tests := []struct {
		name       string
		provided   ETag
		current    ETag
		matcher    Matcher
		wantCode   aipstatus.Code
		wantReason string
		wantCause  error
	}{
		{
			name:     "empty_provided_optional_ok",
			provided: zero,
			current:  strongA,
		},
		{
			name:     "empty_provided_and_empty_current_optional_ok",
			provided: zero,
			current:  zero,
		},
		{
			name:       "empty_provided_required_fails",
			provided:   zero,
			current:    strongA,
			matcher:    Matcher{Required: true},
			wantCode:   aipstatus.CodeInvalidArgument,
			wantReason: ReasonMissingETag,
			wantCause:  ErrMissingETag,
		},
		{
			name:     "strong_match_ok",
			provided: strongA,
			current:  strongA,
		},
		{
			name:       "strong_mismatch_aborted",
			provided:   strongB,
			current:    strongA,
			wantCode:   aipstatus.CodeAborted,
			wantReason: ReasonETagMismatch,
			wantCause:  ErrETagMismatch,
		},
		{
			name:       "provided_against_zero_current_aborted",
			provided:   strongA,
			current:    zero,
			wantCode:   aipstatus.CodeAborted,
			wantReason: ReasonETagMismatch,
			wantCause:  ErrETagMismatch,
		},
		{
			name:       "weak_rejected_under_default_strong_comparison",
			provided:   weakA,
			current:    strongA,
			wantCode:   aipstatus.CodeAborted,
			wantReason: ReasonETagMismatch,
			wantCause:  ErrETagMismatch,
		},
		{
			name:     "weak_accepted_under_weak_comparison",
			provided: weakA,
			current:  strongA,
			matcher:  Matcher{Weak: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.matcher == (Matcher{}) {
				err = Match(tc.provided, tc.current)
			} else {
				err = tc.matcher.Match(tc.provided, tc.current)
			}
			if tc.wantCause == nil {
				if err != nil {
					t.Fatalf("Match unexpected error: %v", err)
				}
				return
			}
			assertStatusError(t, err, tc.wantCode, tc.wantReason, tc.wantCause)
		})
	}

	if err := (Matcher{MaxLength: -1}).Match(strongA, strongA); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("negative max length err = %v, want ErrInvalidOption", err)
	}
}

func TestMatchString(t *testing.T) {
	var zero ETag
	strongA := MustNewStrong("a")
	strongStar := MustNewStrong("*")
	weakA := MustNewWeak("a")

	tests := []struct {
		name       string
		provided   string
		current    ETag
		matcher    Matcher
		wantCode   aipstatus.Code
		wantReason string
		wantCause  error
	}{
		{
			name:     "empty_optional_ok",
			provided: "",
			current:  strongA,
		},
		{
			name:       "empty_required_fails",
			provided:   "",
			current:    strongA,
			matcher:    Matcher{Required: true},
			wantCode:   aipstatus.CodeInvalidArgument,
			wantReason: ReasonMissingETag,
			wantCause:  ErrMissingETag,
		},
		{
			name:     "quoted_strong_match",
			provided: `"a"`,
			current:  strongA,
		},
		{
			name:     "unquoted_match_with_allow_unquoted",
			provided: "a",
			current:  strongA,
			matcher:  Matcher{AllowUnquoted: true},
		},
		{
			name:       "unquoted_rejected_by_default",
			provided:   "a",
			current:    strongA,
			wantCode:   aipstatus.CodeInvalidArgument,
			wantReason: ReasonInvalidETag,
			wantCause:  ErrInvalidETag,
		},
		{
			name:     "wildcard_matches_non_zero_current",
			provided: "*",
			current:  strongA,
			matcher:  Matcher{AllowWildcard: true},
		},
		{
			name:     "wildcard_checked_before_allow_unquoted",
			provided: "*",
			current:  strongA,
			matcher:  Matcher{AllowUnquoted: true, AllowWildcard: true},
		},
		{
			name:     "allow_unquoted_without_wildcard_matches_literal_star",
			provided: "*",
			current:  strongStar,
			matcher:  Matcher{AllowUnquoted: true},
		},
		{
			name:       "quoted_star_is_literal_even_with_wildcard",
			provided:   `"*"`,
			current:    strongA,
			matcher:    Matcher{AllowWildcard: true},
			wantCode:   aipstatus.CodeAborted,
			wantReason: ReasonETagMismatch,
			wantCause:  ErrETagMismatch,
		},
		{
			name:       "wildcard_does_not_match_zero_current",
			provided:   "*",
			current:    zero,
			matcher:    Matcher{AllowWildcard: true},
			wantCode:   aipstatus.CodeAborted,
			wantReason: ReasonETagMismatch,
			wantCause:  ErrETagMismatch,
		},
		{
			name:     "weak_comparison_match",
			provided: `W/"a"`,
			current:  strongA,
			matcher:  Matcher{Weak: true},
		},
		{
			name:     "weak_current_weak_comparison_match",
			provided: `"a"`,
			current:  weakA,
			matcher:  Matcher{Weak: true},
		},
		{
			name:       "too_long_rejected",
			provided:   `"abcdef"`,
			current:    strongA,
			matcher:    Matcher{MaxLength: 4},
			wantCode:   aipstatus.CodeInvalidArgument,
			wantReason: ReasonTooLong,
			wantCause:  ErrTooLong,
		},
		{
			name:       "invalid_utf8_rejected",
			provided:   "\"\xff\"",
			current:    strongA,
			wantCode:   aipstatus.CodeInvalidArgument,
			wantReason: ReasonInvalidUTF8,
			wantCause:  ErrInvalidUTF8,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.matcher == (Matcher{}) {
				err = MatchString(tc.provided, tc.current)
			} else {
				err = tc.matcher.MatchString(tc.provided, tc.current)
			}
			if tc.wantCause == nil {
				if err != nil {
					t.Fatalf("MatchString unexpected error: %v", err)
				}
				return
			}
			assertStatusError(t, err, tc.wantCode, tc.wantReason, tc.wantCause)
		})
	}

	if err := (Matcher{MaxLength: -1}).MatchString(`"a"`, strongA); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("invalid max length err = %v, want ErrInvalidOption", err)
	}
}

func TestParseEntityTagList(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		parser       Parser
		wantWildcard bool
		wantTags     []ETag
		wantString   string
		wantCause    error
		wantReason   string
	}{
		{
			name:         "wildcard",
			raw:          "*",
			wantWildcard: true,
			wantString:   "*",
		},
		{
			name:         "wildcard_with_ows",
			raw:          " \t*\t ",
			wantWildcard: true,
			wantString:   "*",
		},
		{
			name:       "single_strong",
			raw:        `"a"`,
			wantTags:   []ETag{MustNewStrong("a")},
			wantString: `"a"`,
		},
		{
			name:       "commas_inside_quotes",
			raw:        `"a,b", W/"c,d"`,
			wantTags:   []ETag{MustNewStrong("a,b"), MustNewWeak("c,d")},
			wantString: `"a,b", W/"c,d"`,
		},
		{
			name:       "empty_elements_ignored",
			raw:        `, , "a" , , W/"b" , `,
			wantTags:   []ETag{MustNewStrong("a"), MustNewWeak("b")},
			wantString: `"a", W/"b"`,
		},
		{
			name:       "empty_opaque_tags",
			raw:        `"", W/""`,
			wantTags:   []ETag{MustNewStrong(""), MustNewWeak("")},
			wantString: `"", W/""`,
		},
		{
			name:       "quoted_star_is_literal_tag",
			raw:        `"*"`,
			wantTags:   []ETag{MustNewStrong("*")},
			wantString: `"*"`,
		},
		{
			name:       "allow_unquoted_list",
			raw:        `a, b, W/"c"`,
			parser:     Parser{AllowUnquoted: true},
			wantTags:   []ETag{MustNewStrong("a"), MustNewStrong("b"), MustNewWeak("c")},
			wantString: `"a", "b", W/"c"`,
		},
		{
			name:       "empty_rejected",
			raw:        "",
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "ows_only_rejected",
			raw:        "  \t  ",
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "comma_only_rejected",
			raw:        ", , ,",
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "wildcard_mixed_with_tag_first",
			raw:        `*, "a"`,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "wildcard_mixed_with_tag_second",
			raw:        `"a", *`,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "wildcard_mixed_with_allow_unquoted",
			raw:        `a, *`,
			parser:     Parser{AllowUnquoted: true},
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "wildcard_with_comma_rejected",
			raw:        `*, `,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "unterminated_quote",
			raw:        `"a,b`,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "missing_comma_between_tags",
			raw:        `"a" "b"`,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "trailing_garbage_after_tag",
			raw:        `"a"x`,
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "newline_between_tags_rejected",
			raw:        "\"a\"\n,\"b\"",
			wantCause:  ErrInvalidETag,
			wantReason: ReasonInvalidETag,
		},
		{
			name:       "too_many_tags",
			raw:        `"a", "b", "c"`,
			parser:     Parser{MaxTags: 2},
			wantCause:  ErrTooManyTags,
			wantReason: ReasonTooManyTags,
		},
		{
			name:       "list_too_long",
			raw:        `"abcdef"`,
			parser:     Parser{MaxLength: 5},
			wantCause:  ErrTooLong,
			wantReason: ReasonTooLong,
		},
		{
			name:       "single_tag_exceeds_default_tag_limit",
			raw:        `"` + strings.Repeat("x", DefaultMaxLength) + `"`,
			wantCause:  ErrTooLong,
			wantReason: ReasonTooLong,
		},
		{
			name:       "invalid_utf8",
			raw:        "\"\xff\"",
			wantCause:  ErrInvalidUTF8,
			wantReason: ReasonInvalidUTF8,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got EntityTagList
				err error
			)
			if tc.parser == (Parser{}) {
				got, err = ParseEntityTagList(tc.raw)
			} else {
				got, err = tc.parser.ParseList(tc.raw)
			}
			if tc.wantCause != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, tc.wantReason, tc.wantCause)
				return
			}
			if err != nil {
				t.Fatalf("ParseEntityTagList(%q) unexpected error: %v", tc.raw, err)
			}
			if got.IsZero() {
				t.Errorf("IsZero() = true, want false")
			}
			if got.IsWildcard() != tc.wantWildcard {
				t.Errorf("IsWildcard() = %v, want %v", got.IsWildcard(), tc.wantWildcard)
			}
			if got.Len() != len(tc.wantTags) {
				t.Errorf("Len() = %d, want %d", got.Len(), len(tc.wantTags))
			}
			if got.String() != tc.wantString {
				t.Errorf("String() = %q, want %q", got.String(), tc.wantString)
			}
			gotTags := slices.Collect(got.Tags())
			if diff := cmp.Diff(tc.wantTags, gotTags, cmp.AllowUnexported(ETag{})); diff != "" {
				t.Errorf("Tags() mismatch (-want +got):\n%s", diff)
			}
			for i, wantTag := range tc.wantTags {
				tag, ok := got.Tag(i)
				if !ok || tag != wantTag {
					t.Errorf("Tag(%d) = (%q, %v), want (%q, true)", i, tag, ok, wantTag)
				}
			}
			if _, ok := got.Tag(-1); ok {
				t.Errorf("Tag(-1) returned ok=true")
			}
			if _, ok := got.Tag(len(tc.wantTags)); ok {
				t.Errorf("Tag(Len) returned ok=true")
			}
		})
	}
}

func TestEntityTagListMatchingAndZero(t *testing.T) {
	var zeroList EntityTagList
	var zeroTag ETag
	strongA := MustNewStrong("a")
	strongB := MustNewStrong("b")
	weakA := MustNewWeak("a")
	wildcard := MustParseEntityTagList("*")
	list := MustParseEntityTagList(`"a", W/"b"`)

	if !zeroList.IsZero() || zeroList.IsWildcard() || zeroList.Len() != 0 || zeroList.String() != "" {
		t.Fatalf("unexpected zero EntityTagList: %+v", zeroList)
	}
	if zeroList.MatchesStrong(strongA) || zeroList.MatchesWeak(strongA) {
		t.Errorf("zero list must never match")
	}

	if wildcard.MatchesStrong(zeroTag) || wildcard.MatchesWeak(zeroTag) {
		t.Errorf("wildcard list must not match zero ETag")
	}
	if !wildcard.MatchesStrong(strongA) || !wildcard.MatchesWeak(weakA) {
		t.Errorf("wildcard list should match any non-zero ETag")
	}

	if !list.MatchesStrong(strongA) {
		t.Errorf("list should strong-match strongA")
	}
	if list.MatchesStrong(strongB) {
		t.Errorf("list must not strong-match strongB against W/\"b\"")
	}
	if !list.MatchesWeak(strongB) {
		t.Errorf("list should weak-match strongB against W/\"b\"")
	}
	if !list.MatchesWeak(weakA) {
		t.Errorf("list should weak-match weakA")
	}
	if list.MatchesStrong(zeroTag) || list.MatchesWeak(zeroTag) {
		t.Errorf("list must not match zero ETag")
	}

	if !list.Equal(MustParseEntityTagList(`"a", W/"b"`)) {
		t.Errorf("Equal() = false, want true")
	}
	if list.Equal(wildcard) || list.Equal(zeroList) {
		t.Errorf("Equal() = true, want false")
	}

	var stopped []ETag
	for tag := range list.Tags() {
		stopped = append(stopped, tag)
		break
	}
	if len(stopped) != 1 || stopped[0] != strongA {
		t.Errorf("early stop Tags() = %v, want [%q]", stopped, strongA)
	}
}

func TestEntityTagListOptionsAndMust(t *testing.T) {
	if _, err := (Parser{MaxLength: -1}).ParseList(`"a"`); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("negative MaxLength err = %v, want ErrInvalidOption", err)
	}
	if _, err := (Parser{MaxTags: -1}).ParseList(`"a"`); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("negative MaxTags err = %v, want ErrInvalidOption", err)
	}

	for _, fn := range []func(){
		func() { MustParseEntityTagList("") },
		func() { (Parser{MaxTags: -1}).MustParseList(`"a"`) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("expected panic")
				}
			}()
			fn()
		}()
	}
}

func BenchmarkMatch(b *testing.B) {
	current := MustNewStrong("etag-v1234567890")
	b.ReportAllocs()
	for b.Loop() {
		if err := Match(current, current); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMatchString(b *testing.B) {
	current := MustNewStrong("etag-v1234567890")
	raw := current.String()
	b.ReportAllocs()
	for b.Loop() {
		if err := MatchString(raw, current); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseEntityTagList(b *testing.B) {
	raw := `"etag-1", W/"etag-2,part", "etag-3", "etag-4"`
	b.ReportAllocs()
	for b.Loop() {
		_, err := ParseEntityTagList(raw)
		if err != nil {
			b.Fatal(err)
		}
	}
}
