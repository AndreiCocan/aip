// Package aipgrpc adapts gRPC servers and clients to the transport-agnostic
// core packages in aip.
//
// It provides bidirectional conversions between [aipstatus.Error] and gRPC
// status values and errors with standard google.rpc error details, incoming
// and outgoing metadata helpers for side-channel partial-response field masks
// and Accept-Language preferences backed by [codes], and unary and streaming
// server interceptors that attach extracted request state via
// [fields.WithMask] and [codes.WithLanguage].
//
// Functions accepting optional configuration take a pointer to an options or
// config struct where nil selects defaults. All configured interceptors are
// immutable after construction and safe for concurrent use. Configuration and
// nil-argument errors return plain errors wrapping [ErrInvalidOption]; client
// metadata validation failures return structured [*aipstatus.Error] values
// whose causes match the exported Err* sentinels (or core [fields] and [codes]
// sentinels) via [errors.Is].
package aipgrpc
