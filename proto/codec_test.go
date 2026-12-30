package aipproto

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/AndreiCocan/aip/idempotency"
	"github.com/AndreiCocan/aip/lro"
)

func TestPayloadCodec(t *testing.T) {
	t.Parallel()

	codec := PayloadCodec{}

	t.Run("roundtrip_proto_message", func(t *testing.T) {
		t.Parallel()
		in := wrapperspb.String("hello")
		p, err := codec.Marshal(in)
		if err != nil {
			t.Fatalf("Marshal() error = %v", err)
		}
		if p.TypeURL != "type.googleapis.com/google.protobuf.StringValue" {
			t.Fatalf("TypeURL = %q", p.TypeURL)
		}

		var out wrapperspb.StringValue
		if err := codec.Unmarshal(p, &out); err != nil {
			t.Fatalf("Unmarshal() error = %v", err)
		}
		if out.GetValue() != "hello" {
			t.Fatalf("out.Value = %q, want hello", out.GetValue())
		}
	})

	t.Run("nil_encodes_empty_payload", func(t *testing.T) {
		t.Parallel()
		p, err := codec.Marshal(nil)
		if err != nil {
			t.Fatalf("Marshal(nil) error = %v", err)
		}
		if p.TypeURL != lro.EmptyTypeURL || len(p.Data) != 0 {
			t.Fatalf("got (%q, %v), want empty payload", p.TypeURL, p.Data)
		}
		var empty emptypb.Empty
		if err := codec.Unmarshal(p, &empty); err != nil {
			t.Fatalf("Unmarshal(empty) error = %v", err)
		}
	})

	t.Run("existing_payload_is_cloned", func(t *testing.T) {
		t.Parallel()
		orig := &lro.Payload{
			TypeURL: "type.googleapis.com/google.protobuf.StringValue",
			Data:    []byte{1, 2, 3},
		}
		got, err := codec.Marshal(orig)
		if err != nil {
			t.Fatalf("Marshal(payload) error = %v", err)
		}
		orig.Data[0] = 99
		if got.Data[0] != 1 {
			t.Fatalf("expected cloned payload bytes, got %v", got.Data)
		}
	})

	t.Run("errors", func(t *testing.T) {
		t.Parallel()
		var typedNilMsg *wrapperspb.StringValue
		var typedNilPayload *lro.Payload

		marshalCases := []struct {
			name string
			val  any
		}{
			{"typed_nil_proto", typedNilMsg},
			{"typed_nil_payload", typedNilPayload},
			{"non_proto", "not a proto"},
		}
		for _, tc := range marshalCases {
			t.Run("marshal_"+tc.name, func(t *testing.T) {
				t.Parallel()
				if _, err := codec.Marshal(tc.val); !errors.Is(err, ErrInvalidPayload) {
					t.Fatalf("Marshal(%v) error = %v, want ErrInvalidPayload", tc.val, err)
				}
			})
		}

		validPayload, err := codec.Marshal(wrapperspb.String("ok"))
		if err != nil {
			t.Fatalf("setup Marshal() error = %v", err)
		}
		unmarshalCases := []struct {
			name    string
			payload *lro.Payload
			dst     any
		}{
			{"nil_payload", nil, &wrapperspb.StringValue{}},
			{"nil_dst", validPayload, nil},
			{"typed_nil_dst", validPayload, typedNilMsg},
			{"non_proto_dst", validPayload, new(string)},
			{"type_mismatch", validPayload, &durationpb.Duration{}},
		}
		for _, tc := range unmarshalCases {
			t.Run("unmarshal_"+tc.name, func(t *testing.T) {
				t.Parallel()
				if err := codec.Unmarshal(tc.payload, tc.dst); !errors.Is(err, ErrInvalidPayload) {
					t.Fatalf("Unmarshal() error = %v, want ErrInvalidPayload", err)
				}
			})
		}
	})

	t.Run("lro_manager_integration", func(t *testing.T) {
		t.Parallel()
		store := lro.NewMemoryStore()
		mgr := lro.MustNewManager(store, &lro.ManagerConfig{
			Codec: PayloadCodec{},
		})
		op, err := mgr.Start(context.Background(), lro.StartRequest{
			Parent:   "publishers/acme",
			Metadata: durationpb.New(5 * time.Second),
		})
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		done, err := mgr.Complete(context.Background(), op.Name, wrapperspb.String("created"), nil)
		if err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
		var meta durationpb.Duration
		if err := codec.Unmarshal(done.Metadata, &meta); err != nil {
			t.Fatalf("Unmarshal(Metadata) error = %v", err)
		}
		if meta.AsDuration() != 5*time.Second {
			t.Fatalf("meta = %v, want 5s", meta.AsDuration())
		}
		var resp wrapperspb.StringValue
		if err := codec.Unmarshal(done.Response, &resp); err != nil {
			t.Fatalf("Unmarshal(Response) error = %v", err)
		}
		if resp.GetValue() != "created" {
			t.Fatalf("resp = %q, want created", resp.GetValue())
		}
	})
}

func TestBytesCodec(t *testing.T) {
	t.Parallel()

	codec := BytesCodec{}

	t.Run("roundtrip", func(t *testing.T) {
		t.Parallel()
		in := wrapperspb.String("cached-response")
		data, err := codec.Marshal(in)
		if err != nil {
			t.Fatalf("Marshal() error = %v", err)
		}
		var out wrapperspb.StringValue
		if err := codec.Unmarshal(data, &out); err != nil {
			t.Fatalf("Unmarshal() error = %v", err)
		}
		if diff := cmp.Diff(in, &out, cmp.Comparer(proto.Equal)); diff != "" {
			t.Fatalf("roundtrip mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("errors", func(t *testing.T) {
		t.Parallel()
		var typedNil *wrapperspb.StringValue
		for _, tc := range []struct {
			name string
			val  any
		}{
			{"nil", nil},
			{"typed_nil", typedNil},
			{"non_proto", 42},
		} {
			if _, err := codec.Marshal(tc.val); !errors.Is(err, ErrInvalidPayload) {
				t.Errorf("Marshal(%s) error = %v, want ErrInvalidPayload", tc.name, err)
			}
			if err := codec.Unmarshal([]byte{0x0a, 0x01, 'a'}, tc.val); !errors.Is(err, ErrInvalidPayload) {
				t.Errorf("Unmarshal(%s) error = %v, want ErrInvalidPayload", tc.name, err)
			}
		}
		var dst wrapperspb.StringValue
		if err := codec.Unmarshal([]byte{0xff, 0xff, 0xff}, &dst); !errors.Is(err, ErrInvalidPayload) {
			t.Fatalf("Unmarshal(corrupt) error = %v, want ErrInvalidPayload", err)
		}
	})

	t.Run("idempotency_runner_integration", func(t *testing.T) {
		t.Parallel()
		store := idempotency.NewMemoryStore()
		runner := idempotency.MustNewRunner(store, &idempotency.RunnerConfig{
			Codec: BytesCodec{},
		})
		key := idempotency.Key{ID: "550e8400-e29b-41d4-a716-446655440000", Scope: "CreateBook"}
		calls := 0
		fn := func(_ context.Context) (*wrapperspb.StringValue, error) {
			calls++
			return wrapperspb.String("book-1"), nil
		}
		res1, replayed1, err := idempotency.Run(context.Background(), runner, key, fn, nil)
		if err != nil {
			t.Fatalf("first Run() error = %v", err)
		}
		res2, replayed2, err := idempotency.Run(context.Background(), runner, key, fn, nil)
		if err != nil {
			t.Fatalf("second Run() error = %v", err)
		}
		if calls != 1 || res1.GetValue() != "book-1" || replayed1 || res2.GetValue() != "book-1" || !replayed2 {
			t.Fatalf("unexpected idempotency result: calls=%d res1=%v(%v) res2=%v(%v)", calls, res1, replayed1, res2, replayed2)
		}
	})
}
