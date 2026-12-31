// Package controlplaneroutes holds the plain-HTTP routes control-plane calls
// on the API listener with the internal-service secret
// (auth.InternalServiceKeys.ValidBearer), never with a user's credential. Each file
// is one route: its path, its request and response, and the store interface it
// reads or writes through. internal/app builds the handlers; internal/grpc's
// APIHTTPRoutes and the sign-in routes mount them.
//
//forge:exclude-contract: HTTP handlers internal/app builds and the API listener mounts; each declares the store interfaces it needs
package controlplaneroutes
