// Package auth handles passwords, tokens, sessions, sign-in limits and
// permissions. Spec sections 2.2, 2.4 and 3.
//
// # Planes
//
// A request authenticates with one credential, and every credential belongs to
// a Plane: user (access tokens, API keys), worker or delivery. Service.Authenticate
// turns an Authorization header into a Principal, and the middleware in package
// api (Authenticated, Require, RequirePlane) refuses a principal of the wrong
// plane with PERMISSION_DENIED. A handler behind that middleware reads its caller
// with FromContext. Refresh tokens, and enrollment and ticket tokens, are never
// bearer credentials of any plane and always answer UNAUTHENTICATED.
//
// Other packages add credential kinds with Service.RegisterVerifier, naming the
// token prefix that selects their Verifier.
//
// # Tokens and sessions
//
// An access token is a signed JWT that names a user, a session and the user's
// password_update_time. It is checked against the database on every request,
// so signing out, disabling the user, changing the password and changing the
// user's role all take effect at once. A Session row is one refresh-token
// family: revoking it deletes the row. Refresh tokens rotate, and presenting
// one that has already been used revokes the whole session.
//
// # Export
//
// The token signing key (store.MetaTokenSigningKey) and the users' password
// hashes are secrets. An export must never include either.
package auth
