package lifecycle

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/resourcename"
)

var defaultRevisionIDValidator = resourcename.MustNewIDValidator(&resourcename.IDConfig{
	AllowLeadingDigit: true,
	AllowUppercase:    true,
	ExtraChars:        "._",
})

// RevisionRef is an immutable, validated reference to a resource revision parsed by
// [ParseRevisionName], [ValidateAlias], [ValidateRollback], or [RevisionPolicy].
// The zero value represents an absent reference; RevisionRef values are safe for concurrent use.
type RevisionRef struct {
	raw           string
	parent        string
	revisionID    string
	isLatest      bool
	isServerAlias bool
}

// IsZero reports whether r is the zero [RevisionRef].
func (r RevisionRef) IsZero() bool {
	return r.revisionID == ""
}

// Parent returns the parent resource name preceding "/revisions/{id}", or "" for top-level revisions or the zero value.
func (r RevisionRef) Parent() string {
	return r.parent
}

// RevisionID returns the revision identifier or alias segment after "revisions/".
func (r RevisionRef) RevisionID() string {
	return r.revisionID
}

// IsLatest reports whether r refers to the server-reserved [LatestAlias] ("latest") alias.
func (r RevisionRef) IsLatest() bool {
	return r.isLatest
}

// IsServerAlias reports whether r refers to any server-reserved alias (including "latest" unless disabled).
func (r RevisionRef) IsServerAlias() bool {
	return r.isServerAlias
}

// String returns the original revision resource name string as parsed, or "" for the zero value.
func (r RevisionRef) String() string {
	return r.raw
}

// Revision represents an immutable point-in-time snapshot of a resource of type T.
type Revision[T any] struct {
	// Name is the canonical revision resource name.
	Name string
	// Snapshot is the output-only resource state captured when the revision was created.
	Snapshot T
	// CreateTime is the timestamp when the revision was created.
	CreateTime time.Time
	// AlternateIDs lists additional revision IDs or aliases pointing to the same snapshot.
	AlternateIDs []string
}

// RevisionPolicy validates, parses, formats, and checks revision resource names,
// revision IDs, user aliases, rollbacks, and deletes.
// The zero value expects a parented "{parent}/revisions/{id}" name, reserves
// [LatestAlias], rejects nested revisions collections, and is safe for concurrent use.
type RevisionPolicy struct {
	// Validator overrides the default revision ID validator when non-nil.
	Validator *resourcename.IDValidator
	// TopLevel expects top-level "revisions/{id}" names without a parent resource.
	// Mutually exclusive with a non-nil ParentPattern.
	TopLevel bool
	// ParentPattern requires the parent segment of a revision name to match this pattern when non-nil.
	ParentPattern *resourcename.Pattern
	// ServerAliases registers additional server-reserved revision alias IDs alongside [LatestAlias].
	ServerAliases []string
	// DisableLatestAlias removes [LatestAlias] ("latest") from the set of server-reserved aliases.
	// Conflicts with including "latest" in ServerAliases.
	DisableLatestAlias bool
	// AllowNestedRevisions permits parent resource names containing a "revisions" collection segment.
	AllowNestedRevisions bool
}

func (p RevisionPolicy) effectiveValidator() *resourcename.IDValidator {
	if p.Validator != nil {
		return p.Validator
	}
	return defaultRevisionIDValidator
}

func (p RevisionPolicy) validate() error {
	if p.TopLevel && p.ParentPattern != nil {
		return fmt.Errorf("%w: TopLevel and ParentPattern are mutually exclusive", ErrInvalidOption)
	}
	for _, alias := range p.ServerAliases {
		if !isValidServerAliasOption(alias) {
			return fmt.Errorf("%w: server alias %q is invalid", ErrInvalidOption, alias)
		}
		if p.DisableLatestAlias && alias == LatestAlias {
			return fmt.Errorf("%w: DisableLatestAlias conflicts with explicit 'latest' server alias", ErrInvalidOption)
		}
	}
	return nil
}

func (p RevisionPolicy) isServerAlias(id string) bool {
	if !p.DisableLatestAlias && id == LatestAlias {
		return true
	}
	return slices.Contains(p.ServerAliases, id)
}

func isValidServerAliasOption(alias string) bool {
	if alias == "" || !utf8.ValidString(alias) || alias == "." || alias == ".." {
		return false
	}
	for i := range len(alias) {
		b := alias[i]
		if b <= 0x20 || b == 0x7f || b == '/' || b == '@' {
			return false
		}
	}
	return true
}

// ValidateRevisionID validates a single revision or alias ID segment using the
// default [RevisionPolicy].
func ValidateRevisionID(id string) error {
	return (RevisionPolicy{}).ValidateID(id)
}

// ValidateID validates a single revision or alias ID segment against p.Validator
// (or the default revision ID validator when nil).
//
// Empty strings, invalid UTF-8, strings containing '/' or '@', and format violations return
// an [*aipstatus.Error] with [aipstatus.CodeInvalidArgument] wrapping [ErrInvalidRevisionID].
func (p RevisionPolicy) ValidateID(id string) error {
	if id == "" || !utf8.ValidString(id) {
		return invalidArgError(ReasonInvalidRevisionID, ErrInvalidRevisionID, "Revision ID must be non-empty valid UTF-8.", nil)
	}
	if strings.ContainsAny(id, "/@") {
		return invalidArgError(ReasonInvalidRevisionID, ErrInvalidRevisionID, "Revision ID must not contain '/' or '@'.", nil)
	}
	if err := p.effectiveValidator().Validate(id); err != nil {
		return invalidArgError(ReasonInvalidRevisionID, ErrInvalidRevisionID, "Revision ID has invalid format.", nil)
	}
	return nil
}

// ParseRevisionName parses and validates a revision resource name using the
// default [RevisionPolicy].
func ParseRevisionName(raw string) (RevisionRef, error) {
	return (RevisionPolicy{}).Parse(raw)
}

// Parse parses and validates a revision resource name of the form
// "{parent}/revisions/{revision_id}" (or "revisions/{revision_id}" when
// [RevisionPolicy.TopLevel] is true, with optional "//{service}/" full-name prefix).
//
// Legacy "@" revision syntax and nested "revisions" collections are rejected by default
// with [aipstatus.CodeInvalidArgument] wrapping [ErrInvalidRevisionName] or [ErrNestedRevisions].
// Invalid revision IDs fail with [ErrInvalidRevisionID]; invalid policy fields fail with
// [ErrInvalidOption].
func (p RevisionPolicy) Parse(raw string) (RevisionRef, error) {
	if err := p.validate(); err != nil {
		return RevisionRef{}, err
	}
	return p.parseValidated(raw)
}

func splitRevisionPath(raw string) (segments []string, isFull bool, err error) {
	if raw == "" || !utf8.ValidString(raw) {
		return nil, false, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name must be non-empty valid UTF-8.", nil)
	}
	if strings.ContainsRune(raw, '@') {
		return nil, false, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision names must use the '/revisions/{revision_id}' subcollection syntax rather than '@'.", nil)
	}

	rel := raw
	if strings.HasPrefix(raw, "//") {
		var ok bool
		_, rel, ok = resourcename.SplitFullName(raw)
		if !ok {
			return nil, false, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name has invalid full resource name prefix.", nil)
		}
		isFull = true
	}

	if rel == "" || rel[0] == '/' || rel[len(rel)-1] == '/' {
		return nil, false, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name has invalid slash structure.", nil)
	}

	segments = strings.Split(rel, "/")
	if slices.Contains(segments, "") {
		return nil, false, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name must not contain empty path segments.", nil)
	}
	return segments, isFull, nil
}

func (p RevisionPolicy) parseValidated(raw string) (RevisionRef, error) {
	segments, isFull, err := splitRevisionPath(raw)
	if err != nil {
		return RevisionRef{}, err
	}

	if len(segments) < 2 || segments[len(segments)-2] != RevisionsCollection {
		return RevisionRef{}, invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name must end with 'revisions/{revision_id}'.", nil)
	}

	revID := segments[len(segments)-1]
	parentSegments := segments[:len(segments)-2]

	if !p.AllowNestedRevisions && hasNestedRevisionsCollection(parentSegments) {
		return RevisionRef{}, invalidArgError(ReasonNestedRevisions, ErrNestedRevisions, "Nested revisions collections are not allowed.", nil)
	}

	parent, err := p.resolveParsedParent(raw, revID, parentSegments, isFull)
	if err != nil {
		return RevisionRef{}, err
	}

	isAlias := p.isServerAlias(revID)
	if !isAlias {
		if err := p.ValidateID(revID); err != nil {
			return RevisionRef{}, err
		}
	}

	return RevisionRef{
		raw:           raw,
		parent:        parent,
		revisionID:    revID,
		isLatest:      isAlias && revID == LatestAlias,
		isServerAlias: isAlias,
	}, nil
}

func (p RevisionPolicy) resolveParsedParent(raw, revID string, parentSegments []string, isFull bool) (string, error) {
	if len(parentSegments) == 0 {
		if !p.TopLevel {
			return "", invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision name must include a parent resource.", nil)
		}
		return "", nil
	}
	if p.TopLevel {
		return "", invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Top-level revision name must not include a parent resource.", nil)
	}
	parent := raw[:len(raw)-len(RevisionsCollection)-len(revID)-2]
	if err := p.validateParent(parent, parentSegments, isFull); err != nil {
		return "", err
	}
	return parent, nil
}

func hasNestedRevisionsCollection(parentSegments []string) bool {
	for i := 0; i < len(parentSegments); i += 2 {
		if parentSegments[i] == RevisionsCollection {
			return true
		}
	}
	return false
}

func (p RevisionPolicy) validateParent(parent string, parentSegments []string, isFull bool) error {
	if len(parentSegments) < 2 {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent must be a resource name.", nil)
	}
	np := resourcename.NameParser{
		AllowFullName: isFull,
	}
	if p.ParentPattern != nil {
		if _, err := np.Parse(p.ParentPattern, parent); err != nil {
			return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent does not match the configured pattern.", nil)
		}
		return nil
	}
	if err := np.Validate(parent); err != nil {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent is not a valid resource name.", nil)
	}
	return nil
}

// FormatRevisionName validates parent and revisionID using the default
// [RevisionPolicy] and formats "{parent}/revisions/{revisionID}".
func FormatRevisionName(parent, revisionID string) (string, error) {
	return (RevisionPolicy{}).Format(parent, revisionID)
}

// Format validates parent and revisionID under p and formats the canonical
// revision resource name "{parent}/revisions/{revisionID}" (or
// "revisions/{revisionID}" when [RevisionPolicy.TopLevel] is true).
//
// Validation failures return an [*aipstatus.Error] with [aipstatus.CodeInvalidArgument]
// wrapping [ErrInvalidRevisionName], [ErrInvalidRevisionID], or [ErrNestedRevisions].
// Invalid policy fields return [ErrInvalidOption].
func (p RevisionPolicy) Format(parent, revisionID string) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}

	if !p.isServerAlias(revisionID) {
		if err := p.ValidateID(revisionID); err != nil {
			return "", err
		}
	}

	if p.TopLevel {
		if parent != "" {
			return "", invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Top-level revision name must not include a parent resource.", nil)
		}
		return RevisionsCollection + "/" + revisionID, nil
	}

	if err := p.validateFormattedParent(parent); err != nil {
		return "", err
	}

	return parent + "/" + RevisionsCollection + "/" + revisionID, nil
}

func (p RevisionPolicy) validateFormattedParent(parent string) error {
	if parent == "" || !utf8.ValidString(parent) {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent must be non-empty valid UTF-8.", nil)
	}
	if strings.ContainsRune(parent, '@') {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent must not contain '@'.", nil)
	}

	relParent := parent
	isFull := false
	if strings.HasPrefix(parent, "//") {
		var ok bool
		_, relParent, ok = resourcename.SplitFullName(parent)
		if !ok {
			return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent has invalid full resource name prefix.", nil)
		}
		isFull = true
	}

	if relParent == "" || relParent[0] == '/' || relParent[len(relParent)-1] == '/' {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent has invalid slash structure.", nil)
	}
	parentSegments := strings.Split(relParent, "/")
	if slices.Contains(parentSegments, "") {
		return invalidArgError(ReasonInvalidRevisionName, ErrInvalidRevisionName, "Revision parent must not contain empty path segments.", nil)
	}
	if !p.AllowNestedRevisions && hasNestedRevisionsCollection(parentSegments) {
		return invalidArgError(ReasonNestedRevisions, ErrNestedRevisions, "Nested revisions collections are not allowed.", nil)
	}
	return p.validateParent(parent, parentSegments, isFull)
}

// GenerateRevisionID generates a cryptographically random 8-character lowercase hexadecimal
// revision identifier that satisfies the default revision ID validator.
func GenerateRevisionID() string {
	var b [DefaultRevisionIDLength / 2]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// SortRevisions sorts revisions in-place in reverse chronological order by CreateTime,
// breaking ties deterministically in ascending lexicographical order by Name.
func SortRevisions[T any](revisions []Revision[T]) {
	slices.SortFunc(revisions, func(a, b Revision[T]) int {
		if c := b.CreateTime.Compare(a.CreateTime); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// AliasRequest captures the target revision resource name and desired user-specified alias ID.
type AliasRequest struct {
	// Name is the revision resource name to assign the alias to.
	Name string
	// AliasID is the user-specified alias identifier (for example, "CURRENT" or "1.0.2").
	AliasID string
}

// ValidateAlias validates an alias assignment request using the default [RevisionPolicy]
// and returns the parsed target [RevisionRef].
func ValidateAlias(req AliasRequest) (RevisionRef, error) {
	return (RevisionPolicy{}).ValidateAlias(req)
}

// ValidateAlias validates an alias assignment request under p and returns the
// parsed target [RevisionRef].
//
// Assigning a server-reserved alias (such as "latest") fails with [aipstatus.CodeInvalidArgument]
// wrapping [ErrReservedRevisionAlias]. Malformed revision names or alias IDs fail with
// [ErrInvalidRevisionName], [ErrNestedRevisions], or [ErrInvalidRevisionID].
// Invalid policy fields return [ErrInvalidOption].
func (p RevisionPolicy) ValidateAlias(req AliasRequest) (RevisionRef, error) {
	if err := p.validate(); err != nil {
		return RevisionRef{}, err
	}

	ref, err := p.parseValidated(req.Name)
	if err != nil {
		return RevisionRef{}, err
	}

	if p.isServerAlias(req.AliasID) {
		return RevisionRef{}, invalidArgError(
			ReasonReservedRevisionAlias,
			ErrReservedRevisionAlias,
			fmt.Sprintf("Revision alias %q is reserved by the server.", req.AliasID),
			map[string]string{"alias_id": req.AliasID},
		)
	}

	if err := p.ValidateID(req.AliasID); err != nil {
		return RevisionRef{}, err
	}

	return ref, nil
}

// RevisionDeleteAction describes the outcome decided by [CheckRevisionDelete]
// or [RevisionPolicy.CheckDelete].
type RevisionDeleteAction uint8

const (
	// RevisionDeleteUnspecified indicates an uninitialized or rejected revision delete decision.
	RevisionDeleteUnspecified RevisionDeleteAction = iota
	// RevisionDeleteSnapshot indicates the underlying revision snapshot should be deleted.
	RevisionDeleteSnapshot
	// RevisionDeleteAlias indicates only the user-specified alias should be removed, preserving the snapshot.
	RevisionDeleteAlias
	// RevisionDeleteNoOp indicates the revision or alias does not exist and AllowMissing is true.
	RevisionDeleteNoOp
)

// Valid reports whether a is a concrete revision delete decision ([RevisionDeleteSnapshot],
// [RevisionDeleteAlias], or [RevisionDeleteNoOp]).
func (a RevisionDeleteAction) Valid() bool {
	return a >= RevisionDeleteSnapshot && a <= RevisionDeleteNoOp
}

// String returns the canonical uppercase name of a, or "REVISION_DELETE_ACTION(n)" for undefined values.
func (a RevisionDeleteAction) String() string {
	switch a {
	case RevisionDeleteUnspecified:
		return "UNSPECIFIED"
	case RevisionDeleteSnapshot:
		return "SNAPSHOT"
	case RevisionDeleteAlias:
		return "ALIAS"
	case RevisionDeleteNoOp:
		return "NO_OP"
	default:
		return "REVISION_DELETE_ACTION(" + strconv.FormatUint(uint64(a), 10) + ")"
	}
}

// RevisionDeleteRequest captures the revision name and AllowMissing flag for deleting a revision or alias.
type RevisionDeleteRequest struct {
	// Name is the revision or alias resource name to delete.
	Name string
	// AllowMissing causes deletion of an absent revision or alias to succeed as [RevisionDeleteNoOp].
	AllowMissing bool
}

// RevisionDeleteTarget describes the server-side state of a revision resource evaluated by [CheckRevisionDelete].
type RevisionDeleteTarget struct {
	// Exists reports whether the revision or alias currently exists.
	Exists bool
	// IsAlias reports whether the target name refers to a user-specified alias rather than a snapshot ID.
	IsAlias bool
}

// CheckRevisionDelete decides whether deleting req removes a snapshot, removes a
// user alias, or succeeds as a no-op using the default [RevisionPolicy].
func CheckRevisionDelete(req RevisionDeleteRequest, target RevisionDeleteTarget) (RevisionDeleteAction, error) {
	return (RevisionPolicy{}).CheckDelete(req, target)
}

// CheckDelete decides whether deleting req removes a snapshot, removes a user alias,
// or succeeds as a no-op under p.
//
// Deleting a server-reserved alias (such as "latest") always fails with
// [aipstatus.CodeFailedPrecondition] wrapping [ErrReservedRevisionAlias], even when AllowMissing
// is true. Absent targets return [RevisionDeleteNoOp] when AllowMissing is true or
// [aipstatus.CodeNotFound] otherwise. Existing aliases return [RevisionDeleteAlias] so the
// underlying snapshot is preserved; existing snapshots return [RevisionDeleteSnapshot].
// Invalid policy fields return [ErrInvalidOption].
func (p RevisionPolicy) CheckDelete(req RevisionDeleteRequest, target RevisionDeleteTarget) (RevisionDeleteAction, error) {
	if err := p.validate(); err != nil {
		return RevisionDeleteUnspecified, err
	}

	ref, err := p.parseValidated(req.Name)
	if err != nil {
		return RevisionDeleteUnspecified, err
	}

	if ref.IsServerAlias() {
		return RevisionDeleteUnspecified, preconditionError(
			ReasonReservedRevisionAlias,
			ErrReservedRevisionAlias,
			req.Name,
			fmt.Sprintf("Server-reserved revision alias %q cannot be deleted.", ref.RevisionID()),
			map[string]string{"alias_id": ref.RevisionID()},
		)
	}

	if !target.Exists {
		if req.AllowMissing {
			return RevisionDeleteNoOp, nil
		}
		return RevisionDeleteUnspecified, notFoundError(req.Name)
	}

	if target.IsAlias {
		return RevisionDeleteAlias, nil
	}
	return RevisionDeleteSnapshot, nil
}

// RollbackRequest captures the target revision resource name for a rollback operation.
type RollbackRequest struct {
	// Name is the revision resource name to roll the parent resource back to.
	Name string
}

// RollbackTarget describes the server-side existence of the rollback target revision.
type RollbackTarget struct {
	// Exists reports whether the referenced revision (or alias) currently exists.
	Exists bool
}

// ValidateRollback parses req.Name and verifies that target exists using the
// default [RevisionPolicy], returning the parsed [RevisionRef].
func ValidateRollback(req RollbackRequest, target RollbackTarget) (RevisionRef, error) {
	return (RevisionPolicy{}).ValidateRollback(req, target)
}

// ValidateRollback parses req.Name under p and verifies that target exists,
// returning the parsed [RevisionRef].
//
// Absent targets fail with [aipstatus.CodeNotFound] wrapping [ErrResourceNotFound].
// Malformed revision names fail with [aipstatus.CodeInvalidArgument]; invalid policy
// fields return [ErrInvalidOption].
func (p RevisionPolicy) ValidateRollback(req RollbackRequest, target RollbackTarget) (RevisionRef, error) {
	if err := p.validate(); err != nil {
		return RevisionRef{}, err
	}

	ref, err := p.parseValidated(req.Name)
	if err != nil {
		return RevisionRef{}, err
	}

	if !target.Exists {
		return RevisionRef{}, notFoundError(req.Name)
	}

	return ref, nil
}
