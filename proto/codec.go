package aipproto

import (
	"fmt"
	"reflect"

	"google.golang.org/protobuf/proto"

	"github.com/AndreiCocan/aip/idempotency"
	"github.com/AndreiCocan/aip/lro"
)

var (
	_ lro.Codec         = PayloadCodec{}
	_ idempotency.Codec = BytesCodec{}

	protoMessageType = reflect.TypeFor[proto.Message]()
)

// PayloadCodec implements [lro.Codec] for [proto.Message] values using
// [MarshalPayload] and [UnmarshalPayload].
//
// A zero-value PayloadCodec is ready to use and safe for concurrent use across
// goroutines.
type PayloadCodec struct{}

// Marshal encodes v into an [*lro.Payload]. A nil v encodes as
// [lro.EmptyPayload], an existing non-nil [*lro.Payload] is defensively cloned,
// and any non-nil [proto.Message] is encoded via [MarshalPayload]. Other types
// and typed-nil pointers return an error wrapping [ErrInvalidPayload].
func (PayloadCodec) Marshal(v any) (*lro.Payload, error) {
	if v == nil {
		return lro.EmptyPayload(), nil
	}
	if p, ok := v.(*lro.Payload); ok {
		if p == nil {
			return nil, fmt.Errorf("%w: payload must not be nil", ErrInvalidPayload)
		}
		return p.Clone(), nil
	}
	msg, ok := v.(proto.Message)
	if !ok {
		return nil, fmt.Errorf("%w: value of type %T does not implement proto.Message", ErrInvalidPayload, v)
	}
	return MarshalPayload(msg)
}

// Unmarshal decodes p into dst via [UnmarshalPayload]. dst may be a non-nil
// [proto.Message] or a non-nil pointer to a [proto.Message] pointer (such as
// **MyMessage, allocated on success when nil). Nil payloads, nil or invalid
// destinations, type mismatches, and decode failures return an error wrapping
// [ErrInvalidPayload].
func (PayloadCodec) Unmarshal(p *lro.Payload, dst any) error {
	if p == nil {
		return fmt.Errorf("%w: payload must not be nil", ErrInvalidPayload)
	}
	msg, commit, err := resolveProtoDestination(dst)
	if err != nil {
		return err
	}
	if err := UnmarshalPayload(p, msg); err != nil {
		return err
	}
	if commit != nil {
		commit()
	}
	return nil
}

// BytesCodec implements [idempotency.Codec] for [proto.Message] values using
// [proto.Marshal] and [proto.Unmarshal].
//
// A zero-value BytesCodec is ready to use and safe for concurrent use across
// goroutines.
type BytesCodec struct{}

// Marshal encodes a non-nil [proto.Message] into protobuf wire bytes. Nil
// values, typed-nil messages, non-[proto.Message] values, and marshal failures
// return an error wrapping [ErrInvalidPayload].
func (BytesCodec) Marshal(v any) ([]byte, error) {
	msg, ok := v.(proto.Message)
	if !ok || !isValidProtoMessage(msg) {
		return nil, fmt.Errorf("%w: value of type %T must be a non-nil proto.Message", ErrInvalidPayload, v)
	}
	data, err := proto.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal %s: %w", ErrInvalidPayload, msg.ProtoReflect().Descriptor().FullName(), err)
	}
	return data, nil
}

// Unmarshal decodes protobuf wire bytes into dst, which may be a non-nil
// [proto.Message] or a non-nil pointer to a [proto.Message] pointer (such as
// **MyMessage passed by [idempotency.Run], allocated on success when nil).
// Invalid destinations and unmarshal failures return an error wrapping
// [ErrInvalidPayload].
func (BytesCodec) Unmarshal(data []byte, dst any) error {
	msg, commit, err := resolveProtoDestination(dst)
	if err != nil {
		return err
	}
	if err := proto.Unmarshal(data, msg); err != nil {
		return fmt.Errorf("%w: unmarshal %s: %w", ErrInvalidPayload, msg.ProtoReflect().Descriptor().FullName(), err)
	}
	if commit != nil {
		commit()
	}
	return nil
}

func resolveProtoDestination(dst any) (proto.Message, func(), error) {
	if dst == nil {
		return nil, nil, fmt.Errorf("%w: destination must not be nil", ErrInvalidPayload)
	}
	if msg, ok := dst.(proto.Message); ok {
		if !isValidProtoMessage(msg) {
			return nil, nil, fmt.Errorf("%w: destination of type %T must be a non-nil proto.Message", ErrInvalidPayload, dst)
		}
		return msg, nil, nil
	}
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Pointer {
		return nil, nil, fmt.Errorf("%w: destination of type %T must be a non-nil proto.Message", ErrInvalidPayload, dst)
	}
	target := rv.Elem()
	elemType := target.Type()
	if !elemType.Implements(protoMessageType) {
		return nil, nil, fmt.Errorf("%w: destination of type %T must be a non-nil proto.Message", ErrInvalidPayload, dst)
	}
	if target.IsNil() {
		alloc := reflect.New(elemType.Elem())
		if msg, ok := reflect.TypeAssert[proto.Message](alloc); ok && isValidProtoMessage(msg) {
			return msg, func() { target.Set(alloc) }, nil
		}
		return nil, nil, fmt.Errorf("%w: destination of type %T must be a non-nil proto.Message", ErrInvalidPayload, dst)
	}
	if msg, ok := reflect.TypeAssert[proto.Message](target); ok && isValidProtoMessage(msg) {
		return msg, nil, nil
	}
	return nil, nil, fmt.Errorf("%w: destination of type %T must be a non-nil proto.Message", ErrInvalidPayload, dst)
}
