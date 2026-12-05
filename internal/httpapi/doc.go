// Package httpapi owns the HTTP transport for the LoreFrame service
// (D7 sections 6-10): the common error envelope, strict bounded
// request decoding, work/revision/proposal routes, preview through
// the shared PageView projection, capability descriptors and safe
// approved-asset serving.
//
// Handlers strictly decode bounded typed bodies, validate scope and
// delegate to the application services (internal/work, internal/player
// read projections). They never run SQL and never call the model
// directly. Session routes (creator/play) belong to T10, which reuses
// the transport and error helpers defined here.
//
// The package freezes the D7 wire contract: the error envelope, the
// work/preview DTOs and the response bounds. Any contract change
// needs a reviewed design update first.
package httpapi
