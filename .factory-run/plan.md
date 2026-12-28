# Task 07 plan: Users, sessions and API keys

GitHub issue #3. Phase 2, task 07 of `plan.md`. Spec = `docs/media-server-api-design.md`.

The owner's instruction on the issue is "use your recommendations", so every gap in the spec below is settled by the recommendation recorded under **Decisions**, and those decisions go into the spec in the same change (plan.md rule 2).

**Revision 2** addresses the plan review (see §8): the Done-when (a) test now catches a missing intersection, every endpoint has named invalid-input tests, `Principal` carries the key's stored list, validator field paths are explicit, `preferences` is normalised the same way by create and update, and the hashing test checks the actual hash.

## 1. Scope

**Build**

| # | Method | HTTP |
|---|---|---|
| 7 | `CreateUser` | `POST /v1/users` |
| 8 | `GetUser` | `GET /v1/users/{user}` (also serves `GET /v1/users/me`, method 9, built in task 06) |
| 10 | `ListUsers` | `GET /v1/users` |
| 11 | `UpdateUser` | `PATCH /v1/users/{user}` |
| 12 | `DeleteUser` | `DELETE /v1/users/{user}` |
| 13 | `ChangePassword` | `POST /v1/users/{user}:changePassword` |
| 15 | `ListSessions` | `GET /v1/users/{user}/sessions` |
| 16 | `GetSession` | `GET /v1/users/{user}/sessions/{session}` |
| 17 | `DeleteSession` | `DELETE /v1/users/{user}/sessions/{session}` |
| 18 | `CreateApiKey` | `POST /v1/users/{user}/apiKeys` |
| 19 | `ListApiKeys` | `GET /v1/users/{user}/apiKeys` |
| 20 | `GetApiKey` | `GET /v1/users/{user}/apiKeys/{apiKey}` |
| 21 | `DeleteApiKey` | `DELETE /v1/users/{user}/apiKeys/{apiKey}` |

Plus:
- `me` resolution in every `/v1/users/{user}…` path.
- API keys as a bearer credential: verified in `auth.Service.Authenticate`, with permissions intersected with the owner's live set on every request.
- Owner protections and the self-service field limit.
- Spec edits that write down the decisions below (§3.6, §3.7).

**Left to later tasks (do not build)**
- `SetUserAvatar` (#14): needs the image store (task 15).
- Checking that `library_ids` name existing libraries, and removing a deleted library from users: task 12, which creates the `libraries` table. This task checks only the ID format.
- Events: §11.4 has no topic for users, sessions or keys, and task 11 does not exist yet. Force-unsubscribing topics when permissions change (§11.4) is task 11's job.
- Web screens: task 46 (users, API keys) and task 50 (account).
- A persistent `requestId` store: task 16. `CreateUser` uses the in-memory `ReplayCache`.

## 2. Acceptance criteria

- [ ] **Done when (a):** demoting a user with `UpdateUser` immediately narrows the effective permissions of their existing API keys. The next request with the key is refused, with no new key and no restart.
- [ ] **Done when (b):** a user without `SERVER_MANAGE` cannot change their own `role`, `libraryIds`, `permissionOverrides`, `enabled`, `username` or `maxConcurrentStreams` (`PERMISSION_DENIED`, nothing stored), but can change `displayName`, `email` and `preferences`.
- [ ] The OWNER cannot be demoted, disabled or deleted by anyone, including themselves (`FAILED_PRECONDITION`). `OWNER` cannot be given to anyone else (`INVALID_ARGUMENT`). Only the owner can change the owner's password (`PERMISSION_DENIED`).
- [ ] `me` resolves to the caller in every user-parented path, for access tokens and API keys alike. `GET /v1/users/me` still works.
- [ ] An API key's `secret` is returned only by `CreateApiKey`. Only its SHA-256 hash is stored. `prefix` identifies it in lists.
- [ ] A key is refused (401) once deleted, once expired, when its user is disabled or deleted, and while `AuthSettings.allow_api_keys` is off.
- [ ] A key's explicit permission list stays in force: a key created with `[LIBRARY_READ]` by an admin cannot use `SERVER_MANAGE`.
- [ ] A key cannot be used to mint a key with more permissions than it has itself; a restricted key creating a key with no list passes on its stored list.
- [ ] `PATCH ?updateMask=preferences` and `CreateUser` treat the same `preferences` body the same way.
- [ ] `ListSessions` lists live sessions with `isCurrent` set on the caller's own. `DeleteSession` revokes at once: the session's access token gets 401 and its refresh token stops working.
- [ ] `ChangePassword` on yourself needs `currentPassword`. Failed attempts count toward the sign-in limiter. It keeps the caller's session and revokes the others. An admin resetting someone else's password revokes all of that user's sessions.
- [ ] Every endpoint has tests for success, missing permission, not found and invalid input (plan.md rule 4).
- [ ] The spec's §3.6 and §3.7 describe the decisions below. No JSON examples are added, so `contract_test.go` needs no change.
- [ ] `make check` passes.

## 3. Design

### 3.1 Files

```
internal/store/migrations/0003_api_keys.sql   new
internal/auth/user.go        + CreateUser, UpdateUser, DeleteUser, ChangePassword, ListUsers, validators
internal/auth/session.go     + ListSessions, GetSession, DeleteSession; SetPassword bumps update_time like UpdateUser
internal/auth/apikey.go      new: API key type, create/list/get/delete, authenticateAPIKey
internal/auth/authenticate.go  route the API key prefix to authenticateAPIKey; refuse it in RegisterVerifier
internal/auth/token.go       + apiKeyPrefix constant
internal/auth/principal.go   + Principal.APIKeyPermissions
internal/auth/password.go    ValidateUsername and ValidatePassword take the field path
internal/auth/doc.go         API key paragraph; API key hashes are secrets for export
internal/api/users.go        methods 7, 8 (+9), 10–13; userResource stays here
internal/api/sessions.go     new: methods 15–17
internal/api/api_keys.go     new: methods 18–21
internal/api/handler.go      Options.Replay; NewHandler registers sessions and API keys
internal/api/users_test.go, sessions_test.go, api_keys_test.go   new
internal/auth/apikey_test.go new (unit: intersection, secret format, hashing)
docs/media-server-api-design.md  §3.6, §3.7 additions
CLAUDE.md                    one phrase: `internal/auth` also covers users and API keys
```

Split as in task 06: SQL, validation and invariants (owner protections, uniqueness) live in `auth.Service`. Proto handling (decoding, update masks, `me`, the self-service check, conversion) lives in `api`.

### 3.2 Migration `0003_api_keys.sql`

```sql
-- +goose Up
-- A long-lived user-plane credential (spec 3.6). Only the hash of the secret is kept.
CREATE TABLE api_keys (
    id             TEXT PRIMARY KEY,                       -- ak_
    user_id        TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    display_name   TEXT NOT NULL,
    permissions    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(permissions)), -- Permission names; [] = all of the owner's
    prefix         TEXT NOT NULL,                          -- first 12 characters of the secret
    secret_hash    TEXT NOT NULL UNIQUE,                   -- hex SHA-256 of the secret
    expire_time    INTEGER,                                -- NULL = never
    last_used_time INTEGER,
    create_time    INTEGER NOT NULL
) STRICT;
CREATE INDEX api_keys_user ON api_keys (user_id, create_time, id);
CREATE INDEX sessions_user_created ON sessions (user_id, create_time, id);
```

`users_one_owner` from 0002 stays as the database's guarantee of a single OWNER.

### 3.3 `me` and access rules (package api)

```go
// targetUser resolves the {user} path value: "me" is the caller.
func targetUser(r *http.Request) (p *auth.Principal, id string)

// selfOrManage returns PERMISSION_DENIED unless id is the caller or the caller has SERVER_MANAGE.
func selfOrManage(p *auth.Principal, id string) error
```

The permission check comes **before** any lookup. A caller without `SERVER_MANAGE` who asks about another user gets 403 whether or not that user exists, so nothing reveals which IDs exist. An unknown ID (or one that is not well-formed) for a `SERVER_MANAGE` caller is `NOT_FOUND`.

Remove the literal `GET /v1/users/me` route from task 06. `GetUser` on `{user}` handles `me`, and self is always allowed, so `GetCurrentUser` behaves as before. Keep a test that `/v1/users/me` resolves.

### 3.4 Endpoints

Every route is wrapped in `Authenticated(svc)` or `Require(svc, SERVER_MANAGE)` and written with `Unary`. Path values overwrite request fields. Every route also answers 400 for an undefined query parameter (`internal/api/query.go`) and an unknown body field.

| # | Route | Guard | Body | Errors beyond 401 |
|---|---|---|---|---|
| 7 | `POST /v1/users` | `Require(SERVER_MANAGE)` | `"user"` | 403; 400 invalid fields, role `OWNER`; 409 `ALREADY_EXISTS` username taken (case-insensitive, `username_key`) |
| 8 | `GET /v1/users/{user}` | `Authenticated` + `selfOrManage` | none | 403, 404 |
| 10 | `GET /v1/users` | `Require(SERVER_MANAGE)` | none | 403; 400 bad filter, orderBy or pageToken |
| 11 | `PATCH /v1/users/{user}` | `Authenticated` + `selfOrManage` | `"user"` | 403 self-service limit or not self; 404; 400 mask, fields, `password` in mask, role `OWNER`; 409 `ALREADY_EXISTS` username; 400 `FAILED_PRECONDITION` owner protection; 409 `ABORTED` stale etag |
| 12 | `DELETE /v1/users/{user}` | `Require(SERVER_MANAGE)` | none | 403, 404, `FAILED_PRECONDITION` owner, `ABORTED` stale `?etag=` |
| 13 | `POST /v1/users/{user}:changePassword` | `Authenticated` + `selfOrManage` | `*` | 403 (also non-owner on the owner), 404, 400 short password / missing or wrong `currentPassword` |
| 15 | `GET /v1/users/{user}/sessions` | `Authenticated` + `selfOrManage` | none | 403, 404 user, 400 pageToken |
| 16 | `GET …/sessions/{session}` | same | none | 403, 404 (also another user's session, or expired) |
| 17 | `DELETE …/sessions/{session}` | same | none | 403, 404 |
| 18 | `POST /v1/users/{user}/apiKeys` | `Authenticated`, **self only** | `"api_key"` | 403 another user, or a permission the caller lacks; 400 fields; `FAILED_PRECONDITION` keys disabled |
| 19 | `GET /v1/users/{user}/apiKeys` | `Authenticated` + `selfOrManage` | none | 403, 404 user, 400 pageToken |
| 20 | `GET …/apiKeys/{apiKey}` | same | none | 403, 404 |
| 21 | `DELETE …/apiKeys/{apiKey}` | same | none | 403, 404 |

`FAILED_PRECONDITION` is HTTP 400 in AIP-193. Use `apierr.FailedPrecondition` with a `PreconditionFailure_Violation{Type: "OWNER", Subject: "users/<id>", Description: …}`.

#### CreateUser (#7)

- Input fields: `username` (required, `ValidateUsername("user.username", …)`), `password` (required, `ValidatePassword("user.password", …)` with `min_password_length`), `displayName`, `email`, `role`, `permissionOverrides`, `libraryIds`, `preferences`, `maxConcurrentStreams`. Validation is shared with UpdateUser (§3.5).
- `role`: `ROLE_UNSPECIFIED` becomes `MEMBER`. `OWNER` is `INVALID_ARGUMENT`.
- `enabled` is ignored: a new user is always enabled (decision D6).
- `preferences` absent: `{resumeThresholdPercent: 2, playedThresholdPercent: 90}`, as Setup does. Present: normalised and checked by the shared preferences validator (§3.5), so `playedThresholdPercent` 0 becomes 90 here exactly as in UpdateUser.
- Hash the password **before** `db.Write`, as Setup does. Insert in one transaction. Unique violation on `username_key` gives `ALREADY_EXISTS`.
- `requestId`: wrap in `api.Replay(ctx, opts.Replay, p.UserID, req, …)` after the permission check. The response holds no secret, so replay is safe.
- Returns the `User` (`activeSessionCount` 0).

#### GetUser (#8, also #9)

`svc.GetUser` + `svc.ActiveSessionCount` + `userResource`, as task 06's `/users/me` does now.

#### ListUsers (#10)

`filter.Schema` declared in `auth`, beside the query (alias `u`):

| JSON field | Column | Type | Sortable |
|---|---|---|---|
| `username` | `u.username` (sort `u.username_key`) | String | yes, NotNull |
| `displayName` | `u.display_name` | String | yes, NotNull |
| `email` | `u.email` | String | no |
| `role` | `u.role` | Enum `Role` | yes, NotNull |
| `enabled` | `u.enabled` | Bool | no |
| `createTime` | `u.create_time` | Timestamp | yes, NotNull |
| `lastSignInTime` | `u.last_sign_in_time` | Timestamp | yes |

`Key: ["u.id"]`, `DefaultOrder: "username"`. Page with `store.Page` and set `totalSize` with `store.Count`. The active-session count is a correlated subquery in `Select`, `(SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND s.expire_time > ?)`, so there is no N+1. The spec has no user filter examples, so `filtertest` is unchanged.

```go
// auth
var UserListSchema *filter.Schema
type UserRow struct{ *User; ActiveSessions int }
func (s *Service) ListUsers(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (rows []UserRow, next *filter.Cursor, total int, err error)
```

#### UpdateUser (#11)

```go
// auth: runs mutate inside the write transaction on the current row; validates and stores what it returns.
func (s *Service) UpdateUser(ctx context.Context, id string, mutate func(cur *User) (*User, error)) (*User, int /*active sessions*/, error)
```

Handler flow:
1. `targetUser`, `selfOrManage`. `manage := p.Has(SERVER_MANAGE)`.
2. In `mutate`: `CheckETag(etagOf(cur), req.User.Etag)`. Then `dst := userResource(cur, 0)`, `applied, err := codec.ApplyUpdate(dst, req.User, req.UpdateMask)` (it already rejects a missing mask, `*`, and unknown paths, and it skips id, etag and output-only paths).
3. Check the **applied** paths by top-level field:
   - `password` → `INVALID_ARGUMENT` "use :changePassword" (for everyone).
   - `!manage` and any top-level field other than `display_name`, `email`, `preferences` → `PERMISSION_DENIED` "only displayName, email and preferences can be changed on your own account". This is Done-when (b). It holds even when the caller is the target.
4. Convert `dst` back to an `auth.User` (`userFromResource(dst, cur)`, which copies only the writable fields) and return it.
5. `auth.UpdateUser` then validates (§3.5), applies the owner protections against `cur` (D2), writes every writable column and sets `update_time = MAX(now, update_time + 1)` so that the etag always changes. A unique violation gives `ALREADY_EXISTS`.

Changing `role`, `permissionOverrides` or `libraryIds` needs nothing else: `authenticateAccess` and `authenticateAPIKey` read them on every request. Disabling revokes nothing (D9): every credential of a disabled user is refused while it stays disabled.

#### DeleteUser (#12)

`auth.DeleteUser(ctx, id, etag string)`: in one write, load, `CheckETag`, refuse the OWNER, `DELETE FROM users` (cascades sessions, refresh tokens, API keys). An admin may delete themselves. Returns `Empty`.

#### ChangePassword (#13)

```go
type ChangePasswordInput struct {
	UserID, CurrentPassword, NewPassword string
	Self          bool       // the caller is the target: CurrentPassword is required and checked
	KeepSessionID string     // the caller's session when Self; "" otherwise
	IP            netip.Addr // for the limiter
}
func (s *Service) ChangePassword(ctx context.Context, in ChangePasswordInput) (*User, error)
```

- Not self, and the target is the OWNER → `PERMISSION_DENIED` (D3). Check this in the handler after loading the target, before any hashing.
- Self: `currentPassword` is required (`INVALID_ARGUMENT` field `currentPassword`). Check it under the sign-in limiter: `limiter.begin(usernameKey(u.Username), addressKey(ip), …)`. A wrong password, or a refusal because of a lock, is `INVALID_ARGUMENT` "currentPassword is incorrect" (one message for both). Report the outcome as SignIn does. This applies to admins changing their own password too.
- Then call the existing `SetPassword(ctx, id, new, keep)`. `keep` is `p.SessionID` for self (empty with an API key, so all sessions are revoked) and `""` for an admin reset. `SetPassword` calls `ValidatePassword("newPassword", …)`, so its error names the request field. (Its only callers are this method and `auth_test.go`.)
- API keys survive a password change (D10).
- Returns the updated `User`.

#### Sessions (#15–17)

```go
type Session struct{ ID, UserID, DeviceName, DeviceID, IPAddress, UserAgent string; CreateTime, LastActiveTime, ExpireTime time.Time }
func (s *Service) ListSessions(ctx context.Context, userID string, after filter.Cursor, size int) ([]Session, *filter.Cursor, int, error)
func (s *Service) GetSession(ctx context.Context, userID, id string) (*Session, error)   // NOT_FOUND if absent, another user's or expired
func (s *Service) DeleteSession(ctx context.Context, userID, id string) error           // same NOT_FOUND rule; deleting cascades refresh tokens
```

- List only live sessions (`expire_time > now`), newest first: a schema with `createTime` and `Key: ["s.id"]`, `DefaultOrder: "createTime desc"`. The request has no filter or orderBy. `create_time` never changes, so paging is stable. `last_active_time` changes on every refresh and would not be.
- List and get first check that the user exists (404 for an unknown user, for a `SERVER_MANAGE` caller).
- `isCurrent = session.ID == p.SessionID`. It is always false for an API key.
- Deleting your own current session is allowed. It is a sign-out.
- An admin may list and revoke the owner's sessions. That is a defensive action and no takeover (D3).

#### API keys (#18–21)

```go
type APIKey struct{ ID, UserID, DisplayName, Prefix string; Permissions []fractalv1.Permission; ExpireTime, LastUsedTime, CreateTime time.Time /*zero = unset*/ }
type CreateAPIKeyInput struct{ UserID, DisplayName string; Permissions []fractalv1.Permission; ExpireTime time.Time; Caller *Principal }
func (s *Service) CreateAPIKey(ctx context.Context, in CreateAPIKeyInput) (key *APIKey, secret string, err error)
func (s *Service) ListAPIKeys(ctx context.Context, userID string, after filter.Cursor, size int) ([]APIKey, *filter.Cursor, int, error)
func (s *Service) GetAPIKey(ctx context.Context, userID, id string) (*APIKey, error)
func (s *Service) DeleteAPIKey(ctx context.Context, userID, id string) error
```

Create:
- Self only (D4): `id != p.UserID` → `PERMISSION_DENIED`, even with `SERVER_MANAGE`.
- `allow_api_keys` off → `FAILED_PRECONDITION`. List, get and delete keep working so that keys can be cleaned up.
- `displayName` required, trimmed, 1–128 runes. `expireTime`, if set, must be in the future.
- `permissions`: each a known value other than `PERMISSION_UNSPECIFIED`; deduplicated and sorted. Each must be held by the caller now (`p.Permissions`), or `PERMISSION_DENIED` naming it (D7).
- Caller is an API key with a non-empty stored list, `p.APIKeyPermissions` (D8): an empty request inherits that **stored** list as is (not the intersection), so the new key narrows and widens with its user exactly as its parent does and can never reach further. A non-empty request must be a subset of the stored list, or `PERMISSION_DENIED` naming the first permission outside it, and also passes the D7 check above. A key with an empty stored list (`APIKeyPermissions == nil`) has no extra limit beyond D7. No database read is needed: the stored list is already on the `Principal`.
- Secret: `frk_` + base64url (no padding) of 32 random bytes. `prefix` is its first 12 characters. Store `hashToken(secret)` (the existing hex SHA-256 helper). The secret has 256 bits of entropy, so a fast hash is enough and Argon2 is not needed.
- The response sets `secret` once. `apiKeyResource` never sets it otherwise.

List: all of the user's keys, expired ones included (they show `expireTime`, and can be deleted), newest first, same paging shape as sessions. Get and delete: `NOT_FOUND` for an unknown key or another user's.

### 3.5 Validation shared by create and update (auth)

Move the email and display-name checks out of `validateSetup` into helpers that it calls too. Every helper takes the **field path** it reports, so that the error names the request field:

```go
func ValidateUsername(field, name string) (string, error)       // Setup: "username"; CreateUser/UpdateUser: "user.username"
func ValidatePassword(field, pw string, minLen int) error        // Setup: "password"; CreateUser: "user.password"; SetPassword: "newPassword"
func validateDisplayName(field, s string) (string, error)        // "displayName" / "user.displayName"
func validateEmail(field, s string) (string, error)              // "email" / "user.email"
func validateUser(prefix string, u *User, minPassword int) error // prefix "user."; the remaining fields below, named prefix+<jsonName>
func normalisePreferences(prefix string, p *fractalv1.UserPreferences) error // normalises, then checks; shared by create and update
```

Setup keeps its bare names, so its existing tests are unchanged. Update the two existing call sites and `password_test.go` for the new signatures.

- `username`: `ValidateUsername`. The case-insensitive key is `filter.Fold`.
- `displayName`: trimmed, valid UTF-8, ≤ 128 runes. `email`: trimmed, empty or (≤ 254 bytes and contains `@`).
- `role`: `ADMIN`, `MEMBER` or `GUEST` for anyone but the owner. `OWNER` (or a change away from it) is handled by D2.
- `permissionOverrides`: each passes `ParseOverride`; exact duplicates removed, order kept. At most 16 entries.
- `libraryIds`: each `store.ValidID`; deduplicated. At most 1000 entries.
- `maxConcurrentStreams` ≥ −1.
- `preferences` (`normalisePreferences`, used by both CreateUser and UpdateUser after the mask is applied): first, `playedThresholdPercent` 0 (unset in proto3) becomes 90. Then: the language fields ≤ 35 bytes; `maxStreamingBitrateBps` ≥ 0; `resumeThresholdPercent` 0–99 (0 is a legitimate value, so it is not defaulted); `playedThresholdPercent` 1–100 and greater than `resumeThresholdPercent`. So `PATCH ?updateMask=preferences` with `{"preferences":{"autoPlayNextEpisode":true}}` is accepted and stores played = 90, as the same body would on create.
- For the OWNER: `permissionOverrides` and `libraryIds` must stay empty (`FAILED_PRECONDITION`). The owner's permissions are all and non-removable, and a library limit would remove some.

Errors are `apierr.InvalidField("user.<jsonName>", …)` for CreateUser and UpdateUser, e.g. `user.email`, `user.preferences.playedThresholdPercent`, `user.libraryIds`.

### 3.6 API key authentication (auth)

In `Authenticate`, before the verifier lookup: `case strings.HasPrefix(token, apiKeyPrefix): return s.authenticateAPIKey(ctx, token)`. Add `apiKeyPrefix` to the prefixes `RegisterVerifier` refuses.

`authenticateAPIKey`:
1. Length sanity check (≤ 256). Read `allow_api_keys`. If it is off → `UNAUTHENTICATED` "API keys are disabled on this server".
2. One read: `SELECT k.id, k.user_id, k.permissions, k.expire_time, k.last_used_time, u.role, u.permission_overrides, u.library_ids, u.enabled FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.secret_hash = ?`.
3. No row, expired, or user disabled → `UNAUTHENTICATED` "the API key is invalid, expired or revoked" (one message).
4. `Principal{Plane: PlaneUser, UserID, APIKeyID: k.id, APIKeyPermissions: keyPerms, Role: u.role, LibraryIDs: u.library_ids, Permissions: intersect(Resolve(role, overrides), keyPerms)}`, where an empty stored list gives `keyPerms == nil` and means the whole resolved set. `SessionID` stays empty, so `auth:signOut` already answers `FAILED_PRECONDITION`.
5. `last_used_time`: write it only when the stored value is unset or more than 60 s old (`UPDATE … WHERE id = ? AND (last_used_time IS NULL OR last_used_time < ?)`), so that there is no write per request. Do it synchronously. On failure, log it and still authenticate.

`func intersect(user, key []fractalv1.Permission) []fractalv1.Permission`: unexported, unit-tested.

`Principal` gains one field:

```go
APIKeyPermissions []fractalv1.Permission // API keys: the key's stored list; nil = everything its user holds
```

### 3.7 Wiring

- `api.Options` gains `Replay *ReplayCache`. If it is nil, `NewHandler` creates `NewReplayCache(12*time.Hour, 10000)`, and so does `registerUsers` (for tests that call it directly).
- `NewHandler` calls `registerUsers`, `registerSessions` and `registerAPIKeys` when `Auth` is set.
- `newAuthEnv` in `auth_test.go` registers the two new route groups as well.

### 3.8 Spec edits (`docs/media-server-api-design.md`)

In §3.7, after the method table, add a second table and a short list:

| Method | Permission |
|---|---|
| `ListSessions`, `GetSession`, `DeleteSession` | Self, or `SERVER_MANAGE` |
| `CreateApiKey` | Self only |
| `ListApiKeys`, `GetApiKey`, `DeleteApiKey` | Self, or `SERVER_MANAGE` |

- `me` resolves to the caller in every `/v1/users/{user}` path.
- Self-service update accepts only `display_name`, `email` and `preferences`. Any other path is `PERMISSION_DENIED`. `password` is never updated here, only with `:changePassword`.
- The OWNER cannot be demoted, disabled or deleted (`FAILED_PRECONDITION`). The OWNER's `permission_overrides` and `library_ids` stay empty. `OWNER` cannot be assigned. Only the OWNER changes the OWNER's password.
- `CreateUser` always creates an enabled user. An unspecified role is `MEMBER`.
- `ChangePassword` on one's own account requires `current_password`, whose failures count toward the sign-in limits of §3.4.

In §3.6, add: keys may be created only with permissions the caller holds, and a key can create keys only within its own list (an empty request inherits it). The secret begins `frk_`. A key is refused while its user is disabled and while `allow_api_keys` is off. A password change does not revoke keys. Self-scoped methods need no permission, so any key, even one limited to `LIBRARY_READ`, can edit its user's profile and revoke that user's sessions and other keys: a key is as trusted as its user for account management, and its list limits only what needs a permission.

In §1.3's list of ID prefixes (line ~132), add API keys (`ak_`).

Do not add JSON examples, so the `contract_test.go` table is untouched. Do not touch the copy in `docs/design/src/imports/`.

## 4. Steps

1. Migration `0003_api_keys.sql`. Run `go test ./internal/store` to see it apply.
2. `auth`: shared validators with field-path arguments (refactor `validateSetup`, `SetPassword` and `password_test.go` onto them; `normalisePreferences`); `CreateUser`; `UpdateUser`; `DeleteUser`; `ChangePassword` (limiter); `SetPassword` uses `MAX(now, update_time + 1)` for `update_time`; `UserListSchema` and `ListUsers`.
3. `auth`: session list, get and delete.
4. `auth/apikey.go`: prefix constant, secret generation, CRUD, `authenticateAPIKey` (sets `Principal.APIKeyPermissions`), `intersect`; hook into `Authenticate` and `RegisterVerifier`. Update `doc.go`.
5. `api/users.go`: `targetUser`, `selfOrManage`, `userFromResource`, methods 7, 8, 10–13. Remove the literal `/users/me` route.
6. `api/sessions.go`, `api/api_keys.go`; `Options.Replay`; registration in `NewHandler`.
7. Tests (§5).
8. Spec edits (§3.8). `CLAUDE.md`: mention users and API keys in the `internal/auth` bullet.
9. `make check`.

## 5. Tests

Use `newAuthEnv`, cheap hash params and the test clock from `internal/api/auth_test.go`. Add helpers `createUser(adminTok, username, role)`, `patch(path, tok, body)`, `del(path, tok)` and `createKey(tok, body) (*fractalv1.ApiKey)`.

| Test | Proves |
|---|---|
| `TestAPIKeyNarrowsOnDemotion` | **Done (a).** Owner creates an ADMIN. The admin creates key A with an **explicit** `[LIBRARY_READ, SERVER_MANAGE]` list and key B with no list. Both get `GET /v1/users` 200. Owner `PATCH`es the admin to `MEMBER`: A and B each get 403 on `GET /v1/users` on the very next request, and both still get 200 on `GET /v1/users/me`. Owner promotes back to `ADMIN`: both get 200 again. Key A is the one that fails if `authenticateAPIKey` uses a non-empty stored list without intersecting it. Also: key C with `[LIBRARY_READ]` gets 403 on `GET /v1/users` while its user is ADMIN (a stored list is a limit). |
| `TestSelfServiceLimit` | **Done (b).** A MEMBER (access token, and then an API key) `PATCH`es `/v1/users/me` with each of `role`, `libraryIds`, `permissionOverrides`, `enabled`, `username`, `maxConcurrentStreams` → 403, and `displayName,role` together → 403. The stored row is unchanged each time (compare `GET`). `displayName,email,preferences.autoPlayNextEpisode` → 200 and stored. The same member on another user → 403. An admin `PATCH`es the member's `role` and `libraryIds` → 200. |
| `TestOwnerProtections` | Admin and owner each try: owner `role` → `ADMIN` (400 `FAILED_PRECONDITION`), `enabled=false`, `DELETE` the owner, owner `libraryIds`. Promote a user to `OWNER` → 400 `INVALID_ARGUMENT`. Create with role `OWNER` → 400. Admin `:changePassword` on the owner → 403. The owner can change their own password. |
| `TestCreateUser` | 200 with defaults (MEMBER, enabled, preference defaults, `password` absent from the response); sign-in with the new credentials works; member → 403; missing username, short password, bad email, bad override, bad library ID → 400 (assert one field path: a bad email reports `user.email`); duplicate username in another case → 409; same `requestId` twice → one row, same ID; same `requestId` with another body → 400. |
| `TestGetUser` | Self by ID and by `me` → 200; admin on another → 200; member on another (existing and non-existent ID) → 403; admin on unknown → 404; no token → 401. **Invalid input:** `?foo=1` → 400. |
| `TestListUsers` | Admin lists all users with `activeSessionCount` and `totalSize`; `filter=role = ADMIN`; `orderBy=createTime desc`; paging with `pageSize=1` visits everyone once; unknown filter field → 400; member → 403. |
| `TestUpdateUser` | Missing `updateMask` → 400; a bad email reports field `user.email`; `updateMask=preferences` with `{"preferences":{"autoPlayNextEpisode":true}}` → 200 and stores `playedThresholdPercent` 90; `preferences.playedThresholdPercent` 101 → 400 `user.preferences.playedThresholdPercent`; `updateMask=*` → 400; `password` path → 400; stale etag → 409 `ABORTED`; the etag changes on update; username taken → 409; unknown user → 404; disabling a user makes their token and key 401 and re-enabling restores them. |
| `TestDeleteUser` | 200; the deleted user's token and key → 401, sessions and keys gone (count rows); member → 403; unknown → 404; owner → 400; stale `?etag=` → 409. **Invalid input:** `?foo=1` → 400 and the user still exists. |
| `TestChangePassword` | Self with correct current → 200, other sessions revoked, own refresh works; missing or wrong current → 400; repeated wrong current locks: a correct one is then refused as well, and sign-in is locked too; admin reset of another needs no current and revokes all their sessions; member on another → 403; unknown (admin) → 404; short new password → 400 with field `newPassword`; an API key survives the change; unknown body field → 400. |
| `TestSessions` | Two sign-ins → list shows both, newest first, `isCurrent` only on the caller's; get one → 200; another user's session ID under your path → 404; expired session → 404 and absent from the list; delete → its access token 401 and refresh 401; member on another's sessions → 403; admin on them → 200; unknown user (admin) → 404; paging with `pageSize=1`. **Invalid input:** list with `pageSize=-1` → 400; a pageToken from `/v1/users/me/sessions` replayed on `/v1/users/{id}/sessions` (the same user by ID) → 400, and a sessions pageToken on `/apiKeys` → 400; get and delete with an undefined query parameter (`?foo=1`) → 400. |
| `TestAPIKeyLifecycle` | Create → `secret` starts `frk_`, `prefix` is its first 12 characters; get and list → no `secret`, same prefix. **Stored hashed:** read the row and assert `secret_hash == hex(sha256(secret))`, and that no column contains the part of the secret after the prefix: `SELECT count(*) FROM api_keys WHERE instr(id \|\| user_id \|\| display_name \|\| permissions \|\| prefix \|\| secret_hash, ?)` with `secret[12:]` → 0. The key authenticates on `/v1/users/me`; `auth:signOut` with it → 400 `FAILED_PRECONDITION`; delete → 401 at once; delete again → 404. |
| `TestAPIKeyCreateRules` | Admin creating for another user → 403; member asking for `SERVER_MANAGE` → 403; `PERMISSION_UNSPECIFIED` or missing `displayName` → 400; `expireTime` in the past → 400; a `[LIBRARY_READ]` key creating a key with `[]` gets `[LIBRARY_READ]`, and with `[TRANSCODE_MANAGE]` gets 403; key A `[LIBRARY_READ, SERVER_MANAGE]` held by a user later demoted to MEMBER, creating with `[]`, stores `[LIBRARY_READ, SERVER_MANAGE]` (inherits the stored list) and the new key still gets 403 on `GET /v1/users`; `allow_api_keys` off → create 400 `FAILED_PRECONDITION`, existing key 401, list 200; unknown body field → 400. |
| `TestAPIKeyExpiryAndLastUsed` | Clock: `lastUsedTime` set on first use, unchanged within 60 s, updated after; past `expireTime` → 401. |
| `TestAPIKeyAccess` | List, get and delete another user's keys: member → 403, admin → 200; unknown key → 404; another user's key ID under your path → 404. **Invalid input:** list with `pageSize=-1` → 400; an apiKeys pageToken on `/sessions` → 400; list paging with `pageSize=1`; get and delete with `?foo=1` → 400. |
| `TestUsersMeRoute` | `/v1/users/me` and `/v1/users/{id}` both resolve, including `me/sessions` and `me/apiKeys`. |
| `auth` unit: `TestIntersect`, `TestAPIKeySecretFormat`, `TestRegisterVerifierRefusesAPIKeyPrefix` (extend the existing panics test with `frk_`), `TestNormalisePreferences` | Intersection with an empty key list; secret entropy and length; the prefix is reserved; played 0 → 90, resume 0 kept, played ≤ resume refused. |
| Existing Setup tests | Unchanged, and still pass: Setup reports bare field names (`username`, `password`, `email`). |

## 6. Decisions and assumptions

The owner asked for my recommendations, so these are decided. D1–D8 and D10 go into the spec (§3.8).

- **D1 — Session and API key permissions.** The spec gives none. Sessions and key list, get and delete: self, or `SERVER_MANAGE`, matching `GetUser` and §2.4's "users" under `SERVER_MANAGE`.
- **D2 — Owner protections.** No one, the owner included, can change the owner's role, disable them or delete them (`FAILED_PRECONDITION`, because it is a state rule rather than a matter of who asks). The owner's overrides and library list stay empty. `OWNER` is never assignable (`INVALID_ARGUMENT`), and there is no ownership transfer (not in the spec).
- **D3 — Only the owner changes the owner's password.** Otherwise any admin could take the owner's account with `:changePassword`, which would defeat D2. Admins may still read the owner and revoke the owner's sessions and keys, which is defensive and not a takeover.
- **D4 — `CreateApiKey` is self only.** A key acts as its owner. An admin minting one for someone else would create an impersonation credential the user never sees.
- **D5 — The self-service check uses the applied mask paths.** It answers `PERMISSION_DENIED` (not `INVALID_ARGUMENT`), and it is decided by whether the caller has `SERVER_MANAGE`, not by role. Changing `password` through `UpdateUser` is `INVALID_ARGUMENT` for everyone.
- **D6 — CreateUser always creates an enabled user; an unspecified role becomes MEMBER.** proto3 cannot tell an omitted `enabled` from `false`, and treating it as false would make every `curl` create a disabled account.
- **D7 — A key cannot name a permission its creator lacks.** That is `PERMISSION_DENIED`, rather than storing a permission that would only take effect after a promotion.
- **D8 — A key cannot widen itself.** A restricted key that creates keys passes its own list on. Without this rule, a `LIBRARY_READ` key could mint an unrestricted one.
- **D9 — Disabling does not revoke sessions or keys.** All of them are refused while the user is disabled, and re-enabling restores them. An admin who suspects compromise revokes sessions and keys explicitly.
- **D10 — A password change does not revoke API keys.** They are deliberate, separately managed credentials. Deleting keys is the explicit action.
- **D11 — Secret format `frk_` + 43 base64url characters, hashed with SHA-256.** The prefix is distinct from every other token prefix (`eyJ`, `rt_`, `dt_`, `wtk_`, `wet_`, `et_`) and from the `ak_` ID prefix, so a pasted ID is never mistaken for a secret. `prefix` = the first 12 characters.
- **D12 — `currentPassword` checks use the sign-in limiter** with one generic `INVALID_ARGUMENT`. They do not answer `UNAUTHENTICATED`, which clients would take to mean their token expired.
- **D13 — Sessions are listed newest first by `create_time`** (immutable, so paging is stable). Expired sessions are absent and `NOT_FOUND`. Keys list expired ones too.
- **D14 — `last_used_time` is written at most once a minute per key**, synchronously, and best effort.
- **D15 — `CreateUser` replay uses the in-memory `ReplayCache`**, scoped by the caller's user ID, as task 04 built it.
- Assumption: `library_ids` are checked only for ID format until task 12 creates libraries.
- Assumption: no limit on keys per user. The spec states none, and adding one would be an undocumented limit.

## 7. Risks

- **Privilege escalation through self-scoped methods.** The self-service mask check, D3, D4, D7 and D8 each close a path. The tests in §5 cover every one, and the reviewer should check them specifically.
- **Task 12 and `library_ids`.** An empty list means *all* libraries. When task 12 removes a deleted library from users, a user restricted to only that library must not end up unrestricted. Put a comment on `auth.User.LibraryIDs` saying so.
- **Mask path forms.** `ApplyUpdate` accepts JSON or proto names and returns proto names. The self-service check must use the returned (applied) paths, never the raw mask. Otherwise `displayName` and `display_name` could disagree, or an ignored path could be counted.
- **Etag stability.** `update_time` must change on every write (`MAX(now, update_time + 1)`), or two updates in the same microsecond share an etag. `SetPassword` needs the same fix.
- **Writer contention.** `last_used_time` and `ChangePassword` add writes. Keep Argon2 outside `db.Write`, as task 06 does.
- **Route specificity.** Removing the literal `/v1/users/me` route makes `me` a value of `{user}`. Every handler must resolve it before using the ID, so `targetUser` is the only way to read the path value.

## 8. Plan review responses (revision 2)

1. **Done (a) test could not catch a missing intersection.** Fixed: key A has an explicit `[LIBRARY_READ, SERVER_MANAGE]` list and goes 200 → 403 → 200 across demote and promote (§5).
2. **Invalid-input tests missing.** Added for GetUser, DeleteUser, ListSessions, GetSession, DeleteSession, ListApiKeys, GetApiKey and DeleteApiKey: negative `pageSize`, pageTokens from another path, undefined query parameters (§5).
3. **D8 needs the stored list.** Added `Principal.APIKeyPermissions`, set by `authenticateAPIKey`; CreateAPIKey inherits the stored list, not the intersection (§3.4, §3.6).
4. **Validator field paths.** The shared helpers take the field path; Setup keeps bare names, CreateUser and UpdateUser use `user.…`, SetPassword uses `newPassword`. Tests assert one path each (§3.5, §5).
5. **`preferences` create/update mismatch.** The 0 → 90 normalisation moved into the shared `normalisePreferences`, with a whole-`preferences` PATCH test (§3.5, §5).
6. **Weak hashing test.** It now asserts `secret_hash == hex(sha256(secret))` and that no column contains the secret after its prefix (§5).
- Non-blocking: `ak_` goes into §1.3, and §3.6 gets the sentence about self-scoped methods and keys (§3.8).
