package etag_test

import (
	"errors"
	"fmt"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
)

func Example() {
	// Compute a deterministic strong ETag from resource fields and verify a client's tag.
	current := etag.ComputeStrong([]byte("publishers/acme/books/les-miserables"), []byte("rev-3"))
	err := etag.MatchString(current.String(), current)
	fmt.Println("strong:", current.IsStrong(), "err:", err)
	// Output:
	// strong: true err: <nil>
}

func ExampleParse() {
	// Parse RFC 7232 strong and weak tags and compare them with strong vs weak equivalence.
	strong, err := etag.Parse(`"v1"`)
	if err != nil {
		panic(err)
	}
	weak, err := etag.Parse(`W/"v1"`)
	if err != nil {
		panic(err)
	}
	fmt.Println(strong.IsStrong(), weak.IsWeak(), strong.WeakEqual(weak), strong.StrongEqual(weak))
	// Output:
	// true true true false
}

func ExampleParseOptional() {
	// Treat an empty string as an absent (zero) ETag while still validating non-empty tags.
	absent, err := etag.ParseOptional("")
	if err != nil {
		panic(err)
	}
	present, err := etag.ParseOptional(`"v2"`)
	if err != nil {
		panic(err)
	}
	fmt.Println("absent zero:", absent.IsZero(), "present:", present.String())
	// Output:
	// absent zero: true present: "v2"
}

func ExampleNewStrong() {
	// Wrap a raw opaque tag value in quoted strong ETag syntax.
	tag, err := etag.NewStrong("v1")
	if err != nil {
		panic(err)
	}
	fmt.Println(tag.String(), tag.Value())
	// Output:
	// "v1" v1
}

func ExampleMatch() {
	// Strong comparison rejects weak tags by default; use Matcher for weak comparison.
	current := etag.MustNewStrong("v1")
	weak := etag.MustNewWeak("v1")
	fmt.Println("strong:", errors.Is(etag.Match(weak, current), etag.ErrETagMismatch))
	fmt.Println("weak:", etag.Matcher{Weak: true}.Match(weak, current))
	// Output:
	// strong: true
	// weak: <nil>
}

func ExampleMatcher_MatchString() {
	// Enforce required ETags (INVALID_ARGUMENT when absent) and return ABORTED on stale tags.
	current := etag.MustNewStrong("v3")
	missing := etag.Matcher{Required: true}.MatchString("", current)
	mismatch := etag.MatchString(`"stale"`, current)
	fmt.Println("missing:", errors.Is(missing, etag.ErrMissingETag), aipstatus.CodeOf(missing))
	fmt.Println("mismatch:", errors.Is(mismatch, etag.ErrETagMismatch), aipstatus.CodeOf(mismatch))
	// Output:
	// missing: true INVALID_ARGUMENT
	// mismatch: true ABORTED
}

func ExampleParseEntityTagList() {
	// Parse comma-separated If-Match or If-None-Match header lists with quoted commas intact.
	list := etag.MustParseEntityTagList(`"a,b", W/"c"`)
	fmt.Println("len:", list.Len(), "strong a,b:", list.MatchesStrong(etag.MustNewStrong("a,b")), "weak c:", list.MatchesWeak(etag.MustNewStrong("c")))
	// Output:
	// len: 2 strong a,b: true weak c: true
}

func Example_workflow() {
	// End-to-end optimistic concurrency check for UpdateBook with field-scoped error metadata.
	current := etag.ComputeStrong([]byte("publishers/acme/books/les-miserables"), []byte("rev-7"))

	clientTag, err := etag.ParseOptional(`"stale"`)
	if err != nil {
		panic(err)
	}

	err = etag.Matcher{Required: true}.Match(clientTag, current)
	err = aipstatus.WithField(aipstatus.WithDomain(err, "library.example.com"), "book.etag")
	fmt.Println("code:", aipstatus.CodeOf(err), "mismatch:", errors.Is(err, etag.ErrETagMismatch))
	if br, ok := aipstatus.DetailAs[aipstatus.BadRequest](err); ok {
		fmt.Println("field:", br.FieldViolations[0].Field)
	}
	// Output:
	// code: ABORTED mismatch: true
	// field: book.etag
}
