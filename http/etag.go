package aiphttp

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
)

// IfMatchOptions configures [CheckIfMatch].
// A nil pointer or zero value treats absent headers as matching, uses RFC 7232
// strong comparison, and uses the default [etag.Parser].
type IfMatchOptions struct {
	// Parser configures ETag list parsing rules.
	Parser etag.Parser
	// Required causes an absent If-Match header to fail with [etag.ErrMissingETag].
	Required bool
	// WeakComparison switches comparison from RFC 7232 strong comparison to weak comparison.
	WeakComparison bool
}

// IfNoneMatchOptions configures [CheckIfNoneMatch].
// A nil pointer or zero value uses RFC 7232 weak comparison and the default
// [etag.Parser].
type IfNoneMatchOptions struct {
	// Parser configures ETag list parsing rules.
	Parser etag.Parser
	// StrongComparison switches comparison from RFC 7232 weak comparison to strong comparison.
	StrongComparison bool
}

func validateETagParser(p etag.Parser) error {
	if p == (etag.Parser{}) {
		return nil
	}
	if _, err := p.ParseList("*"); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOption, err)
	}
	return nil
}

// WriteETag sets the HTTP ETag header on w to tag's canonical wire representation.
// It is a no-op if w is nil or tag is the zero [etag.ETag].
func WriteETag(w http.ResponseWriter, tag etag.ETag) {
	if w == nil || tag.IsZero() {
		return
	}
	w.Header().Set(HeaderETag, tag.String())
}

// WriteNotModified sets the HTTP ETag header on w (when tag is non-zero) and writes
// HTTP 304 Not Modified without a response body. It is a no-op if w is nil.
func WriteNotModified(w http.ResponseWriter, tag etag.ETag) {
	if w == nil {
		return
	}
	if !tag.IsZero() {
		w.Header().Set(HeaderETag, tag.String())
	}
	w.WriteHeader(http.StatusNotModified)
}

// ParseETagHeader parses the single HTTP ETag header from h into a validated [etag.ETag].
// Passing nil parser uses the default [etag.Parser]. It returns the zero [etag.ETag]
// and nil when h is nil or contains no ETag header.
//
// Invalid parser settings fail eagerly with [ErrInvalidOption]. Multiple ETag
// header lines return an [*aipstatus.Error] wrapping [ErrMultipleETagHeaders],
// and malformed tags return the validation error from [etag.Parser.Parse].
func ParseETagHeader(h http.Header, parser *etag.Parser) (etag.ETag, error) {
	var p etag.Parser
	if parser != nil {
		p = *parser
	}
	if err := validateETagParser(p); err != nil {
		return etag.ETag{}, err
	}
	if h == nil {
		return etag.ETag{}, nil
	}
	vals := h.Values(HeaderETag)
	if len(vals) == 0 {
		return etag.ETag{}, nil
	}
	if len(vals) > 1 {
		return etag.ETag{}, newFieldError(
			HeaderETag,
			ReasonMultipleETagHeaders,
			ErrMultipleETagHeaders,
			"Multiple ETag headers are not allowed.",
			nil,
		)
	}
	tag, err := p.Parse(trimOWS(vals[0]))
	if err != nil {
		return etag.ETag{}, aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), HeaderETag)
	}
	return tag, nil
}

// ParseIfMatch parses the HTTP If-Match header(s) from r into an [etag.EntityTagList].
// Passing nil parser uses the default [etag.Parser]. Multiple If-Match header
// fields are joined with commas per RFC 9110. It returns the zero
// [etag.EntityTagList] and nil when no If-Match header is present, or
// [ErrInvalidOption] if r is nil or parser is invalid.
func ParseIfMatch(r *http.Request, parser *etag.Parser) (etag.EntityTagList, error) {
	if r == nil {
		return etag.EntityTagList{}, fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	var p etag.Parser
	if parser != nil {
		p = *parser
	}
	if err := validateETagParser(p); err != nil {
		return etag.EntityTagList{}, err
	}
	return parseConditionalHeader(r, HeaderIfMatch, p)
}

// ParseIfNoneMatch parses the HTTP If-None-Match header(s) from r into an [etag.EntityTagList].
// Passing nil parser uses the default [etag.Parser]. Multiple If-None-Match
// header fields are joined with commas per RFC 9110. It returns the zero
// [etag.EntityTagList] and nil when no If-None-Match header is present, or
// [ErrInvalidOption] if r is nil or parser is invalid.
func ParseIfNoneMatch(r *http.Request, parser *etag.Parser) (etag.EntityTagList, error) {
	if r == nil {
		return etag.EntityTagList{}, fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	var p etag.Parser
	if parser != nil {
		p = *parser
	}
	if err := validateETagParser(p); err != nil {
		return etag.EntityTagList{}, err
	}
	return parseConditionalHeader(r, HeaderIfNoneMatch, p)
}

func parseConditionalHeader(r *http.Request, headerName string, p etag.Parser) (etag.EntityTagList, error) {
	vals := r.Header.Values(headerName)
	if len(vals) == 0 {
		return etag.EntityTagList{}, nil
	}
	raw := strings.Join(vals, ", ")
	list, err := p.ParseList(raw)
	if err != nil {
		return etag.EntityTagList{}, aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), headerName)
	}
	return list, nil
}

// CheckIfMatch evaluates the HTTP If-Match header on r against current using RFC 7232
// strong comparison (or weak comparison when [IfMatchOptions.WeakComparison] is true).
//
// When If-Match is absent, CheckIfMatch succeeds unless [IfMatchOptions.Required] is true,
// in which case it returns an [*aipstatus.Error] with [aipstatus.CodeInvalidArgument]
// wrapping [etag.ErrMissingETag]. When If-Match is present and does not match current,
// it returns an [*aipstatus.Error] with [aipstatus.CodeAborted] wrapping
// [etag.ErrETagMismatch]. Passing a nil r or invalid options returns [ErrInvalidOption].
func CheckIfMatch(r *http.Request, current etag.ETag, opts *IfMatchOptions) error {
	if r == nil {
		return fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	var opt IfMatchOptions
	if opts != nil {
		opt = *opts
	}
	if err := validateETagParser(opt.Parser); err != nil {
		return err
	}
	list, err := parseConditionalHeader(r, HeaderIfMatch, opt.Parser)
	if err != nil {
		return err
	}
	if list.IsZero() {
		if opt.Required {
			return newFieldError(
				HeaderIfMatch,
				etag.ReasonMissingETag,
				etag.ErrMissingETag,
				"If-Match header is required.",
				nil,
			)
		}
		return nil
	}

	matched := list.MatchesStrong(current)
	if opt.WeakComparison {
		matched = list.MatchesWeak(current)
	}
	if !matched {
		return aipstatus.MustNew(
			aipstatus.CodeAborted,
			"If-Match header does not match current resource ETag.",
			aipstatus.ErrorInfo{
				Reason: etag.ReasonETagMismatch,
				Domain: DefaultErrorDomain,
			},
		).WithCause(etag.ErrETagMismatch).WithDetails(aipstatus.BadRequest{
			FieldViolations: []aipstatus.FieldViolation{
				{
					Field:       HeaderIfMatch,
					Description: "If-Match header does not match current resource ETag.",
					Reason:      etag.ReasonETagMismatch,
				},
			},
		})
	}
	return nil
}

// CheckIfNoneMatch evaluates the HTTP If-None-Match header on r against current using
// RFC 7232 weak comparison (or strong comparison when [IfNoneMatchOptions.StrongComparison]
// is true).
//
// It returns (true, nil) when the header matches current (for example, signaling HTTP 304
// Not Modified on GET/HEAD or an existing-resource conflict on mutations), (false, nil)
// when the header is absent or does not match, [ErrInvalidOption] if r is nil or any
// option is invalid, or a structured error if the header syntax is malformed.
func CheckIfNoneMatch(r *http.Request, current etag.ETag, opts *IfNoneMatchOptions) (bool, error) {
	if r == nil {
		return false, fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	var opt IfNoneMatchOptions
	if opts != nil {
		opt = *opts
	}
	if err := validateETagParser(opt.Parser); err != nil {
		return false, err
	}
	list, err := parseConditionalHeader(r, HeaderIfNoneMatch, opt.Parser)
	if err != nil {
		return false, err
	}
	if list.IsZero() {
		return false, nil
	}
	if opt.StrongComparison {
		return list.MatchesStrong(current), nil
	}
	return list.MatchesWeak(current), nil
}

func trimOWS(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}
