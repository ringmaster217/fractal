# Task 06 — Setup, sign-in and permissions: implementation plan

Source: `plan.md` task 06 (GitHub issue #2). Spec = `docs/media-server-api-design.md`.
Spec sections read: §2.2, §2.4, §2.16, §3.1–§3.4, §3.5 (session model), §7.6 `AuthSettings`, §12 (methods 1–6, 9), §14, §15.

**Revision 2** addressed the plan review: atomic limiter reservation (§3.9), a cheap setup pre-check (§3.10), non-positive settings meaning "default" (§3.3), the smaller clarifications, and two questions for the project owner (§0). See §8 for how each finding was handled.

**Revision 3** applies the owner's answers (§0): a locked-out sign-in gets the generic 401, not a 429, and the recommended `AuthSettings` defaults with "≤ 0 = default" are confirmed.

## 0. Owner decisions (gate answered)

plan.md Rule 2 says to ask before changing the spec where it is silent. Both questions have been answered by the project owner; these are decisions, and the spec edits in §3.12 follow them.

- **Q1 — Response while locked out → the generic 401.** A sign-in refused by the limiter (username locked, address locked, threshold full of in-flight attempts, or limiter map full) returns exactly the same `apierr.Unauthenticated("The username or password is incorrect.")` as a wrong password, byte for byte. No `RESOURCE_EXHAUSTED`, no `RetryInfo`, no 429. See D2 and §3.9.
- **Q2 — `AuthSettings` defaults → the recommendations.** Min password 8, 5 failed attempts, 15m lockout, address threshold 4× the username threshold, access 1h, refresh 30d sliding with no absolute cap, delivery 8h, worker 1h, `allow_api_keys` true. A value ≤ 0 in any numeric or duration field means "use the default", so lockout and the password minimum cannot be switched off. See D1 and D14.

## 1. Scope

**Built in this task**

- Methods **1** `GetServerInfo`, **2** `Setup`, **3** `SignIn`, **4** `Refresh`, **5** `SignOut`, **6** `SignOutAll`, **9** `GetCurrentUser`.
- `internal/auth`: Argon2id password hashing (PHC strings), permission resolution (role defaults plus `+X`/`-X` overrides), HS256 access tokens, rotating refresh tokens with family revocation on reuse, a sign-in limiter per username and per address, the user and session tables and the queries on them, a `Principal` and its context helpers, and a pluggable bearer authenticator that knows which *plane* each credential belongs to.
- `internal/api`: the auth middleware (`Authenticated`, `Require`, `RequirePlane`), handlers for the seven methods, the `User` proto conversion, and wiring through `api.Options`.
- Migration `0002_identity.sql`.
- An internal `auth.Service.SetPassword` (no endpoint), because the "Done when" needs a password change. Task 07's `ChangePassword` will call it.
- Spec clarifications for points the spec leaves open (§6 D1–D4): `AuthSettings` defaults, the error for a repeated setup, the lockout response (the generic 401), and what a password change does to sessions.

**Left to later tasks (do not build)**

- Task 07: `CreateUser`, `GetUser`, `ListUsers`, `UpdateUser`, `DeleteUser`, `ChangePassword` endpoints, owner protections, session list/get/delete endpoints, API keys. This task leaves a hook for API keys (`RegisterVerifier`) and a `Principal.APIKeyID` field, but registers no API key verifier.
- Task 08: the `Settings` singleton. This task reads `AuthSettings` through an injectable function that defaults to `auth.DefaultSettings()`. Task 08 plugs the real settings in and moves `server_name` (see D7).
- Task 11: events. Nothing is published here.
- Tasks 17 and 22: worker and delivery tokens. This task defines the planes and the verifier hook, and tests it with fake verifiers only.
- Task 25: the web sign-in screen. No web changes.
- Method 14 (`SetUserAvatar`) and the avatar column.

## 2. Acceptance criteria

- [ ] `GET /v1/serverInfo` works without a token. It returns `apiVersion: "v1"`, the build version, a stable `serverId`, `setupRequired: true` and `serverName: ""` before setup, and `setupRequired: false` with the server name afterwards. `supportedAuthMethods` is `[PASSWORD, API_KEY]`, or `[PASSWORD]` when `allow_api_keys` is off.
- [ ] `POST /v1/auth:setup` creates the one `OWNER` and returns a `SignInResponse` (tokens, session, user with all five permissions). Afterwards it returns `FAILED_PRECONDITION` without validating or hashing, even for a body with invalid field values. When N calls race, exactly one succeeds and the database holds exactly one user.
- [ ] Passwords are stored only as Argon2id PHC strings. Verification reads the parameters from the stored string, and a successful sign-in rehashes when the parameters have changed.
- [ ] `POST /v1/auth:signIn` returns a `SignInResponse` matching the §3.4 example (`tokenType: "Bearer"`, `expiresIn: "3600s"`, `refreshTokenExpiresIn: "2592000s"` with default settings, `rt_` refresh token, `s_` session ID).
- [ ] An unknown user, a wrong password and a disabled user get byte-identical `UNAUTHENTICATED` responses.
- [ ] After `max_failed_sign_in_attempts` failures for one username (whether or not it exists), further attempts for that username, even with the right password, get the **same generic 401** as a wrong password (byte-identical body, no hashing) until `sign_in_lockout_duration` has passed. An address is locked after 4× that many failures, across usernames. Concurrent attempts cannot exceed the limit: in-flight attempts count toward it, so 3N parallel wrong guesses for one username cause at most N password verifications. Locked entries are never evicted from the limiter. Non-positive `AuthSettings` values fall back to the defaults.
- [ ] `POST /v1/auth:refresh` rotates: it returns a new refresh token and access token for the same session, and the old refresh token stops working. **Presenting an already-rotated refresh token revokes the whole session.** The current refresh token and every access token of that session then get 401.
- [ ] Access tokens are rejected (401) when expired or tampered with, when the user's `password_update_time` differs from the token's claim, when the user is disabled, and when the session has been revoked or has expired.
- [ ] **A password change (`SetPassword`) invalidates outstanding access tokens** and revokes every other session. The session the caller keeps can refresh and gets a working access token.
- [ ] `POST /v1/auth:signOut` revokes the caller's session. `POST /v1/auth:signOutAll` revokes all of the caller's sessions. Both return `{}`.
- [ ] `GET /v1/users/me` returns the caller's `User`, with resolved `permissions`, `activeSessionCount` (unexpired sessions only) and `etag`, and never `password`.
- [ ] No `Authorization` header, a malformed one, an unknown token or a refresh token used as a bearer each get 401 with `WWW-Authenticate: Bearer`. **A valid token from another plane gets 403** on a user-plane endpoint, and an access token gets 403 on a worker-plane route.
- [ ] `Require(perms...)` returns 403 when a permission is missing. Role defaults follow §3.3, overrides apply, and the `OWNER` cannot lose permissions.
- [ ] The spec and `settings.proto` state the `AuthSettings` defaults. The spec states the new error cases. `make gen` output is committed.
- [ ] `make check` passes.

## 3. Design

### 3.1 Packages and files

```
internal/auth/
  doc.go          package doc: planes, how middleware and handlers use Principal
  service.go      Service, Options, New, DefaultSettings, settings(ctx), clock
  password.go     HashParams, HashPassword, VerifyPassword, hashing semaphore, dummy hash
  permission.go   Resolve, ParseOverride, AllPermissions
  principal.go    Plane, Principal, NewContext, FromContext, Has
  token.go        access token sign/verify (HS256 JWT), signing key load, refresh token generate/hash
  authenticate.go Verifier, RegisterVerifier, Authenticate
  limiter.go      sign-in limiter (in memory)
  user.go         User struct, validation, createUser, getUser, getUserByUsername, SetPassword, SetupRequired
  session.go      Client, Tokens, Setup, SignIn, Refresh, SignOut, SignOutAll, ActiveSessionCount
  *_test.go
internal/api/
  auth.go         middleware: Authenticated, Require, RequirePlane
  auth_methods.go routes for methods 2–6 (registerAuth)
  server_info.go  method 1
  users.go        method 9, userResource(...) conversion (task 07 adds to this file)
  handler.go      Options gains DB, Auth, Version; NewHandler calls the register funcs when Auth != nil
internal/store/
  meta.go         GetMeta(ctx, q, key) (string, bool, error), SetMeta(ctx, tx, key, value) error
  migrations/0002_identity.sql
cmd/fractal/serve.go   build auth.Service, pass DB/Auth/Version to api.Options
```

Dependency direction: `api → auth → store, apierr, gen`. `auth` must not import `api`; it returns `*apierr.Error` values directly.

### 3.2 Schema: `internal/store/migrations/0002_identity.sql`

Follow the store package conventions (STRICT, INTEGER microseconds, JSON arrays for repeated scalars).

```sql
-- +goose Up
CREATE TABLE users (
    id                     TEXT PRIMARY KEY,                 -- u_
    username               TEXT NOT NULL,
    username_key           TEXT NOT NULL UNIQUE,             -- filter.Fold(username)
    display_name           TEXT NOT NULL DEFAULT '',
    email                  TEXT NOT NULL DEFAULT '',
    password_hash          TEXT NOT NULL,                    -- Argon2id PHC string
    role                   INTEGER NOT NULL CHECK (role BETWEEN 1 AND 4),
    permission_overrides   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(permission_overrides)),
    library_ids            TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(library_ids)),
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    preferences            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(preferences)), -- protojson UserPreferences
    max_concurrent_streams INTEGER NOT NULL DEFAULT 0,
    last_sign_in_time      INTEGER,
    password_update_time   INTEGER NOT NULL,
    create_time            INTEGER NOT NULL,
    update_time            INTEGER NOT NULL
) STRICT;
-- At most one OWNER, whatever the code does.
CREATE UNIQUE INDEX users_one_owner ON users (role) WHERE role = 1;

-- One refresh-token family (spec 3.5). Revoking a session deletes its row.
CREATE TABLE sessions (
    id               TEXT PRIMARY KEY,                       -- s_
    user_id          TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    device_name      TEXT NOT NULL DEFAULT '',
    device_id        TEXT NOT NULL DEFAULT '',
    ip_address       TEXT NOT NULL DEFAULT '',
    user_agent       TEXT NOT NULL DEFAULT '',
    create_time      INTEGER NOT NULL,
    last_active_time INTEGER NOT NULL,
    expire_time      INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions (user_id, id);

-- Every refresh token a session has been given, kept after use so that reuse
-- can be recognised.
CREATE TABLE refresh_tokens (
    token_hash  TEXT PRIMARY KEY,                            -- hex SHA-256 of the token
    session_id  TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    create_time INTEGER NOT NULL,
    expire_time INTEGER NOT NULL,
    used_time   INTEGER                                      -- set when rotated
) STRICT;
CREATE INDEX refresh_tokens_session ON refresh_tokens (session_id);

INSERT INTO server_meta (key, value) VALUES ('server_id', lower(hex(randomblob(10))));
```

The `server_id` is not a secret, so SQLite's `randomblob` is fine for it. The **token signing key** is a secret. It is made in Go with `crypto/rand` (32 bytes, base64) and stored in `server_meta` under `token_signing_key` on first use (`INSERT OR IGNORE`, then read back), so two first uses agree on one key. `server_name` is also stored in `server_meta` (D7).

`store/meta.go`: `GetMeta(ctx, q Querier, key) (value string, ok bool, err error)` and `SetMeta(ctx, tx *sql.Tx, key, value string) error` (upsert). Add an `InsertMetaIfAbsent` if it is handy for the key. Define the keys as exported constants (`MetaServerID`, `MetaServerName`, `MetaTokenSigningKey`). **`MetaServerName` carries a doc comment saying it is the only copy of the server name and that task 08 must make `Settings.server_name` read and write it (or migrate it) rather than add a second copy** (D7). `MetaTokenSigningKey` carries a comment that export must never include it.

### 3.3 `auth.Service`

```go
type Options struct {
    Log      *slog.Logger                                            // nil discards
    Now      func() time.Time                                        // nil = time.Now; tests inject a clock
    Settings func(context.Context) (*fractalv1.AuthSettings, error) // nil = DefaultSettings; task 08 replaces
    Hash     HashParams                                              // zero = DefaultHashParams
}
func New(db *store.DB, opts Options) *Service
func DefaultSettings() *fractalv1.AuthSettings
```

`DefaultSettings` (D1): access 1h, refresh 30d (720h), delivery 8h, worker 1h, `min_password_length` 8, `max_failed_sign_in_attempts` 5, `sign_in_lockout_duration` 15m, `allow_api_keys` true. `s.settings(ctx)` returns a copy in which **every unset or non-positive duration and every non-positive `min_password_length` / `max_failed_sign_in_attempts` is replaced by its default** (D14). A half-filled settings row from task 08 therefore cannot produce zero-length tokens, switch off lockout, or remove the password minimum. `allow_api_keys` is a bool and is taken as is (task 08 seeds it true).

### 3.4 Passwords (`password.go`)

- `golang.org/x/crypto/argon2` (add the module; `go mod tidy`).
- `DefaultHashParams = {Memory: 64*1024 KiB, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}`.
- Format: `$argon2id$v=19$m=65536,t=2,p=1$<b64 salt>$<b64 key>` (RawStdEncoding, the PHC convention).
- `HashPassword(pw string, p HashParams) (string, error)`.
- `VerifyPassword(encoded, pw string, current HashParams) (ok, rehash bool, err error)`: parses the parameters from `encoded`, rejecting a bad version, unparseable fields, and memory above 1 GiB or time above 10 so a corrupt row cannot exhaust the host. It compares with `subtle.ConstantTimeCompare`. `rehash` is true when the parameters differ from `current`.
- The service runs hashing under a semaphore of `min(4, max(1, NumCPU))` slots, so a burst of sign-ins cannot allocate unbounded memory. Waiting respects `ctx`.
- **Unknown users:** the service computes a dummy hash once, lazily, with the current parameters, and verifies against it, so timing does not reveal whether the username exists.
- Password rules (`ValidatePassword(pw, minLen)`): at least `min_password_length` runes, at most 1024 bytes, valid UTF-8. No normalisation. Over-long passwords at sign-in skip validation and simply fail.

### 3.5 Permissions (`permission.go`)

```go
func Resolve(role fractalv1.Role, overrides []string) []fractalv1.Permission // sorted by number, no duplicates
func ParseOverride(s string) (p fractalv1.Permission, grant bool, err error) // "+METADATA_EDIT" / "-TRANSCODE_MANAGE"
```

- Defaults (§3.3): OWNER and ADMIN get all five; MEMBER gets `LIBRARY_READ` and `TRANSCODE_MANAGE`; GUEST gets `LIBRARY_READ`; unspecified gets none.
- Overrides are applied in order: `+` adds and `-` removes.
- **OWNER ignores overrides entirely** ("All, non-removable").
- Resolution ignores malformed or unknown overrides; task 07 rejects them on write with `ParseOverride`.

### 3.6 Principal and planes (`principal.go`)

```go
type Plane int
const (PlaneUser Plane = iota + 1; PlaneWorker; PlaneDelivery)

type Principal struct {
    Plane       Plane
    UserID      string                 // user plane, and delivery (the session's user)
    SessionID   string                 // set for access tokens; empty for API keys (task 07)
    APIKeyID    string                 // task 07
    WorkerID    string                 // task 17
    ItemID      string                 // delivery tokens, task 22
    Role        fractalv1.Role
    Permissions []fractalv1.Permission // resolved live on every request
    LibraryIDs  []string               // empty = all
}
func (p *Principal) Has(perms ...fractalv1.Permission) bool
func NewContext(ctx context.Context, p *Principal) context.Context
func FromContext(ctx context.Context) *Principal // nil if none
```

### 3.7 Tokens (`token.go`)

**Access token**: a compact JWT, HS256, signed with the server key.

- The header is the fixed bytes `{"alg":"HS256","typ":"JWT"}`, so tokens start with `eyJ` as in the spec example and are caught by the existing log redaction.
- Claims: `{"typ":"access","sub":userID,"sid":sessionID,"pwt":<password_update_time µs>,"iat":<s>,"exp":<s>}`.
- Hand-written, with no JWT dependency. Verification:
  1. Exactly three segments.
  2. The **header segment must equal the constant encoded header byte for byte**, which defeats `alg: none` and algorithm confusion.
  3. HMAC checked with `hmac.Equal` before the claims are decoded.
  4. Claims decoded strictly (`DisallowUnknownFields`); `typ == "access"`; `sub` and `sid` non-empty; `exp > now`.
- Any failure is `apierr.Unauthenticated("the access token is invalid or has expired")`, and the cause is never sent.

**Refresh token**: `"rt_" + base64.RawURLEncoding(32 random bytes)`. Only `hex(sha256(token))` is stored. The format is already covered by the log redaction `rt_` pattern.

**Signing key**: loaded lazily and cached in an `atomic.Pointer`. A failed load is retried on the next call. `/v1` is gated until migration completes, so first use always finds the tables.

### 3.8 Authentication (`authenticate.go`)

```go
type Verifier func(ctx context.Context, token string) (*Principal, error)
func (s *Service) RegisterVerifier(prefix string, v Verifier) // before serving; panics on a duplicate
func (s *Service) Authenticate(ctx context.Context, authorization string) (*Principal, error)
```

`Authenticate` handles the `Authorization` header value:

1. Missing, or not `Bearer <token>`: 401 "a bearer token is required". The scheme is case-insensitive, and an empty token counts as missing.
2. A token starting `eyJ` is an access token: verify the JWT, then run **one read** joining `sessions` and `users` on `s.id = sid AND u.id = sub`. Return 401 if there is no row, `s.expire_time <= now`, `u.enabled = 0`, or `u.password_update_time != pwt`. Otherwise return a `PlaneUser` principal with live `Resolve(role, overrides)` and `library_ids`.
3. A token starting `rt_`, `wet_` or `et_`: **401 without a lookup**. These are never bearers (§2.2). Not looking them up also means a refresh token sent as a bearer can never trigger reuse detection.
4. A registered prefix: call its verifier. In this task only tests register any.
5. Anything else: 401.

`Authenticate` does not check the plane; the middleware does.

### 3.9 Sign-in limiter (`limiter.go`)

The limiter is in memory (D3). Keys are `"u:" + filter.Fold(trim(username))` and `"a:" + address`, where an IPv6 address is reduced to its /64. A zero client address (tests, odd transports) skips the address key.

```go
type limiter struct { mu sync.Mutex; m map[string]*limitEntry; max int }
type limitEntry struct { failures, pending int; last, lockedUntil time.Time }

type outcome int
const (outcomeFailed outcome = iota + 1; outcomeSucceeded; outcomeAborted)

// begin atomically checks both keys and, if allowed, reserves one pending
// attempt on each. The caller must call the returned finish exactly once.
func (l *limiter) begin(now time.Time, userKey, addrKey string, n int, lockout time.Duration) (finish func(outcome), ok bool)
```

Everything happens under the one mutex, so **checking and reserving is atomic**. That closes the concurrent-request bypass: an attempt that has started but not yet been verified already counts toward the threshold.

- The username threshold is `max_failed_sign_in_attempts` (N, never ≤ 0 after §3.3 fill-in), and the address threshold is 4×N.
- `begin`, for each key:
  1. If the entry is unlocked (or its `lockedUntil` has passed), has `pending == 0` and `now - last > lockout`, reset `failures` to 0 and clear `lockedUntil`.
  2. Refuse if `lockedUntil > now` or `failures + pending >= threshold` (the limit is full of in-flight attempts).
  3. Only if **both** keys pass, increment `pending` on both. Otherwise reserve nothing and return `ok = false`.
- `finish(outcomeFailed)`: `pending--`, `failures++`, `last = now`; reaching the threshold sets `lockedUntil = now + lockout`.
- `finish(outcomeSucceeded)`: `pending--` on both; on the username key set `failures = 0` and clear `lockedUntil`. The address key keeps its failures, so an attacker cannot reset an address's count with one valid account of their own.
- `finish(outcomeAborted)` (context cancelled while waiting for a hashing slot, or a store error): `pending--` only.
- Refusal (Q1): `SignIn` returns the package-level generic `Unauthenticated` error, the same value a wrong password returns, **before any hashing**. A refusal is not itself counted as a failure (the entry is already at its threshold), so it does not extend the lock: the lock ends `sign_in_lockout_duration` after the failure that set it. The response time of a refusal is shorter than that of a verified wrong password; that reveals only that a lockout is in effect, which is equally true for unknown usernames, so it says nothing about which accounts exist (D2). Do not add a dummy hash to equalise timing: that would hand the hashing cost back to an attacker.
- Unknown usernames are tracked like known ones, so lockout reveals nothing.
- **Size cap: 100,000 entries** (about 10 MB). When inserting a new key into a full map, sweep first: delete entries that are unlocked (or whose lock has passed), have `pending == 0`, and whose `last` is older than `lockout`. If still full, evict the unlocked, non-pending entry with the oldest `last`. **An entry that is locked or has pending attempts is never evicted**, so a flood of junk usernames cannot unlock a target. If nothing can be evicted, `begin` refuses (fail closed) and logs a warning at most once a minute; see Risks.
- Sweeping is O(n) but happens only when the map is full; record the sweep time and do not sweep again within one second.

### 3.10 Flows (`session.go`, `user.go`)

```go
type Client struct{ DeviceName, DeviceID, UserAgent string; IP netip.Addr }
type Tokens struct {
    AccessToken string; ExpiresIn time.Duration
    RefreshToken string; RefreshExpiresIn time.Duration
    SessionID string; User *User; ActiveSessions int
}
type SetupInput struct{ Username, Password, DisplayName, Email, ServerName string }

func (s *Service) SetupRequired(ctx) (bool, error)          // NOT EXISTS (SELECT 1 FROM users)
func (s *Service) Setup(ctx, in SetupInput, c Client) (*Tokens, error)
func (s *Service) SignIn(ctx, username, password string, c Client) (*Tokens, error)
func (s *Service) Refresh(ctx, refreshToken string, c Client) (*Tokens, error)
func (s *Service) SignOut(ctx, sessionID string) error
func (s *Service) SignOutAll(ctx, userID string) error
func (s *Service) SetPassword(ctx, userID, password, keepSessionID string) error
func (s *Service) GetUser(ctx, q store.Querier, id string) (*User, error)        // apierr.NotFound
func (s *Service) ActiveSessionCount(ctx, q store.Querier, userID string) (int, error) // counts expire_time > now only
```

`User` is a plain Go struct mirroring the table. It holds the timestamps as `time.Time`, plus `Preferences *fractalv1.UserPreferences` and `PasswordHash`, which never leaves the package except through `SetPassword` and verification.

`Client` fields are trimmed. Device name and ID are capped at 128 runes and the user agent at 512; they are stored as the session's columns.

**Setup**

0. **Cheap pre-check:** if `SetupRequired` is false, return `FAILED_PRECONDITION` "setup has already been completed" immediately, before validating fields or hashing. After setup this unauthenticated endpoint therefore costs one indexed read, never an Argon2 hash. (A body that fails JSON decoding, such as an unknown field, is rejected by `Unary` before the handler runs, so it still gets `INVALID_ARGUMENT`; a well-formed body with bad field values gets `FAILED_PRECONDITION`.)
1. Validate the input:
   - Username: trimmed, 1–64 runes, no whitespace or control characters (`ValidateUsername`, which task 07 reuses).
   - Password: `ValidatePassword` with `min_password_length`.
   - Email: if set, ≤ 254 bytes and contains `@`.
   - Display name: ≤ 128 runes.
   - Server name: trimmed, ≤ 100 runes; empty becomes `"Fractal"`.

   Errors are `apierr.InvalidField("username" | "password" | ...)`.
2. Hash the password **before** opening the write transaction. Argon2 must not hold the single writer.
3. In one `db.Write`:
   - If `EXISTS (SELECT 1 FROM users)`, return the same `FAILED_PRECONDITION` (the race between two setups that both passed step 0).
   - Insert the user: `OWNER`, enabled, preferences `{resumeThresholdPercent: 2, playedThresholdPercent: 90}`, `password_update_time = create_time = update_time = last_sign_in_time = now`.
   - `SetMeta("server_name", name)`.
   - Create the session and refresh token (shared helper `newSession(tx, user, c)`).

   The writer is a single connection with `BEGIN IMMEDIATE`, so two setups serialise and the second sees the first's user. The `users_one_owner` index backs this up; map a unique violation there to the same `FAILED_PRECONDITION`.
4. After the commit, mint the access token.

**SignIn**

1. `limiter.begin` for both keys. If refused, return the generic `Unauthenticated` error (step 4's value). Otherwise `defer` a guard that calls `finish(outcomeAborted)` unless an outcome was already reported.
2. Read the user by `username_key = filter.Fold(trim(username))`.
3. Verify against the user's hash, or against the dummy hash if there is no user (waiting for a hashing slot respects `ctx`).
4. If there is no user, the password is wrong or the user is disabled: `finish(outcomeFailed)` and return **the same** `apierr.Unauthenticated("The username or password is incorrect.")`. This is one package-level constructor, so the bytes are identical.
5. On success, `finish(outcomeSucceeded)`. Then, in `db.Write`:
   - Re-check `enabled = 1 AND password_update_time = <read value>`. If that fails, return the generic error.
   - Set `last_sign_in_time`.
   - If `rehash`, store a new hash computed beforehand, **without** changing `password_update_time`.
   - Delete this user's sessions with `expire_time <= now`.
   - Call `newSession`.

   Mint the access token after the commit.

**Refresh** (the most delicate path)

1. Hash the token and run one `db.Write`:
   - `SELECT session_id, expire_time, used_time FROM refresh_tokens WHERE token_hash = ?`. No row: 401.
   - If `used_time IS NOT NULL`, this is **reuse**:
     - Delete the session; `refresh_tokens` cascades.
     - Log a warning with the user and session IDs, never the token.
     - **Return nil from the transaction function** and keep the 401 in a variable. `db.Write` rolls back on error, which would undo the revocation.
   - If the token's `expire_time <= now`, delete the session (it is dead anyway) and keep a 401 the same way.
   - Load the user. If it is disabled, keep a 401 without revoking.
   - Otherwise:
     - Set `used_time = now`.
     - Insert a new token with `expire_time = now + refresh lifetime`.
     - Update the session's `last_active_time`, `expire_time` (sliding, D5), `ip_address` and `user_agent`.
     - Prune this session's tokens with `used_time < now - refresh lifetime`.
2. After the commit, return the kept error if there is one. Otherwise mint the access token with the user's `password_update_time`.

**SignOut / SignOutAll**: `DELETE FROM sessions WHERE id = ?` or `WHERE user_id = ?`. The cascade removes the refresh tokens, and the access tokens fail at their next request because the session row has gone.

**SetPassword**:

1. Validate and hash outside the transaction.
2. In `db.Write`, update `password_hash`, `password_update_time = now`, `update_time = now`, then `DELETE FROM sessions WHERE user_id = ? AND id != ?keep`.
3. Every access token (including the kept session's) now fails the `pwt` check. The kept session's refresh token still works and mints a token carrying the new `pwt` (D4).

**Timestamps**: everything uses `s.now()`, stored with microsecond precision. Truncate `now` to microseconds before comparing or embedding `pwt`, so the claim round-trips exactly.

### 3.11 API layer

**`api.Options`** gains:

```go
DB      *store.DB
Auth    *auth.Service // nil: no auth or user routes (tests of other parts)
Version string        // ServerInfo.version
```

`NewHandler` calls `registerServerInfo(rt, opts)`, `registerAuth(rt, opts)` and `registerUsers(rt, opts)` when `opts.Auth != nil`.

**Middleware (`api/auth.go`)**, written as the existing `Middleware` type:

```go
func Authenticated(a *auth.Service) Middleware                       // user plane, any permission
func Require(a *auth.Service, perms ...fractalv1.Permission) Middleware // user plane + all perms
func RequirePlane(a *auth.Service, plane auth.Plane) Middleware        // for tasks 17/22
```

Each one calls `a.Authenticate(ctx, r.Header.Get("Authorization"))`:

- On 401 it just returns the error: `writeError` (`internal/api/errors.go`) already sets `WWW-Authenticate: Bearer` on every 401, so the middleware must not set it again.
- If the principal's plane is wrong, it returns `apierr.PermissionDenied("this credential cannot be used here")`.
- If a permission is missing, it returns `apierr.PermissionDenied("missing permission %s")`.
- Otherwise it calls the next handler with `r.WithContext(auth.NewContext(...))`. The shallow copy keeps the path values.

Document in the `api` package comment that a handler reads the caller with `auth.FromContext`.

**Endpoints**

All endpoints go through `Router.Handle` and `Unary`.

| # | Route | Wrapper | Body / request | Response | Errors |
|---|---|---|---|---|---|
| 1 | `GET /v1/serverInfo` | none | `NoBody`, `*emptypb.Empty` | `ServerInfo` | — |
| 2 | `POST /v1/auth:setup` | none | `WholeBody`, `SetupRequest` | `SignInResponse` | 400 `INVALID_ARGUMENT` (fields, unknown body field), 400 `FAILED_PRECONDITION` (already set up) |
| 3 | `POST /v1/auth:signIn` | none | `WholeBody`, `SignInRequest` | `SignInResponse` | 401 generic (also while locked out), 400 unknown body field |
| 4 | `POST /v1/auth:refresh` | none | `WholeBody`, `RefreshRequest` | `SignInResponse` | 401 invalid/rotated/expired, 400 empty `refreshToken` |
| 5 | `POST /v1/auth:signOut` | `Authenticated` | `WholeBody`, `*emptypb.Empty` | `Empty` | 401, 403 wrong plane, 400 `FAILED_PRECONDITION` when the principal has no session (API key, task 07) |
| 6 | `POST /v1/auth:signOutAll` | `Authenticated` | `WholeBody`, `*emptypb.Empty` | `Empty` | 401, 403 |
| 9 | `GET /v1/users/me` | `Authenticated` | `NoBody`, `*emptypb.Empty` | `User` | 401, 403 |

- `WholeBody` with `Empty` accepts no body or `{}` and rejects unknown fields (§2.1).
- `Client` is built from the request: `api.ClientIP(r)` (which honours trusted proxies), `User-Agent`, and the request's `device_name`/`device_id`.
- `SignInResponse`: `token_type "Bearer"`, `expires_in`/`refresh_token_expires_in` as `durationpb`, `session_id`, and `user` from `userResource`.
- `userResource(u *auth.User, activeSessions int) *fractalv1.User`, in `api/users.go`:
  - Sets every stored field, plus `permissions = auth.Resolve(...)`, `active_session_count` and `etag = NewETag(u.ID, strconv.FormatInt(u.UpdateTime.UnixMicro(), 10))`.
  - Never sets `password`; the codec strips `INPUT_ONLY` anyway.
- ServerInfo:
  - `server_name` comes from `GetMeta("server_name")`, or `""`.
  - `server_id` comes from `GetMeta("server_id")`.
  - `setup_required` comes from `SetupRequired`.
  - `supported_auth_methods` is `[PASSWORD]`, plus `API_KEY` when `allow_api_keys` is set.
  - `version` is `opts.Version`; `api_version` is `"v1"`.

**`cmd/fractal/serve.go`**: `authSvc := auth.New(db, auth.Options{Log: log})`, then pass `DB: db, Auth: authSvc, Version: version` in `api.Options`.

### 3.12 Spec and proto changes (same commit as the code)

- §7.6 `AuthSettings` and `proto/fractal/v1/settings.proto`: add a default comment to each field, of the form `// default 8; ≤ 0 = default` (Q2), on `sign_in_lockout_duration` note that a locked-out sign-in gets the generic `UNAUTHENTICATED` error, and on `max_failed_sign_in_attempts` note the per-address threshold of 4×. Run `make gen` and commit `internal/gen` and `web/src/gen`.
- §3.4, after the existing paragraph, state:
  - Setup after completion returns `FAILED_PRECONDITION`.
  - A failed sign-in is `UNAUTHENTICATED` with one message for an unknown user, a wrong password and a disabled user. While a username or address is locked out, sign-in returns that same error even for the correct password, and it applies to unknown usernames in the same way.
  - The address threshold is 4× `max_failed_sign_in_attempts`.
  - Each refresh extends the session to `refresh_token_lifetime` from now.
  - A password change revokes every session except the caller's.
  - `auth:signOut` with an API key returns `FAILED_PRECONDITION`.
- §2.16 table: add a row for "`auth:setup` once setup is complete → `FAILED_PRECONDITION` 400". Add **no** lockout row: a lockout is not a distinct error (Q1); the §3.4 text covers it.
- No JSON example changes, so `contract_test.go` tables are untouched. Verify that with `go test ./internal/api -run Contract`.
- `CLAUDE.md`, Layout: one line for `internal/auth`. It covers `auth.Service`, which `api.Authenticated`/`api.Require` wrap around handlers, and `auth.FromContext`, which gives a handler its caller. Routes that need no token are only those listed in §2.2.

## 4. Steps

1. `go get golang.org/x/crypto` (argon2); `go mod tidy`.
2. Migration `0002_identity.sql` and `store/meta.go` with a test. Check that `store` migration tests still pass; they count migrations, so look for a hard-coded version.
3. `auth/permission.go` and `principal.go`, with tests.
4. `auth/password.go`, with tests.
5. `auth/service.go` (Options, defaults, settings fill-in, clock).
6. `auth/token.go`: signing key, access JWT and refresh token helpers, with tests.
7. `auth/limiter.go`, with tests.
8. `auth/user.go` and `auth/session.go`: Setup, SignIn, Refresh, SignOut, SignOutAll, SetPassword, GetUser, ActiveSessionCount, SetupRequired.
9. `auth/authenticate.go`: Authenticate and RegisterVerifier.
10. `api/auth.go` middleware; `api/server_info.go`, `api/auth_methods.go`, `api/users.go`; extend `Options`/`NewHandler`.
11. Wire `serve.go`. Extend `cmd/fractal/serve_test.go` to check that `GET /v1/serverInfo` answers through the real binary path.
12. Spec, `settings.proto`, `make gen`, `CLAUDE.md`.
13. `make check`.

## 5. Tests

Use a test helper `newAuthServer(t, opts)` in `internal/api`. It builds `storetest.Open`, `auth.New` with **cheap hash parameters** (`{Memory: 64, Time: 1, Threads: 1, ...}`) and a **settable fake clock**, then `api.Root` with the registered routes and `httptest`. Set `RemoteAddr` per request to exercise address limits.

| Acceptance criterion | Test |
|---|---|
| ServerInfo before/after, stable id, auth methods | `api.TestServerInfo` (also with a `Settings` func turning `allow_api_keys` off) |
| Setup creates OWNER, response shape | `api.TestSetup`: decodes `SignInResponse`, checks `role OWNER`, 5 permissions, `rt_` and `s_` prefixes, `expiresIn "3600s"`, `refreshTokenExpiresIn "2592000s"`; `/users/me` with the token works |
| Setup only once; concurrent safety | `api.TestSetupTwice`: a second valid setup → `FAILED_PRECONDITION`; **a second setup with an empty username and a 1-character password also → `FAILED_PRECONDITION`** (this proves the pre-check runs before validation, and so before hashing); `api.TestSetupConcurrent`: 8 goroutines → exactly 1 × 200, 7 × 400 `FAILED_PRECONDITION`, `SELECT COUNT(*) FROM users` = 1 |
| Setup invalid input | `api.TestSetupInvalid`: table with an empty username, a username with a space, a short password, a bad email and an unknown body field → 400 `INVALID_ARGUMENT` |
| Argon2id PHC, params from string, rehash | `auth.TestHashPassword` (round trip, wrong password, `$argon2id$v=19$` prefix, distinct salts), `auth.TestVerifyPasswordParams` (a hash made with other params verifies and reports `rehash`), `auth.TestVerifyPasswordMalformed` (bad version, huge `m`, truncated); `api.TestSignInRehash` (the stored hash changes and `password_update_time` does not) |
| Sign-in success | `api.TestSignIn`: case-insensitive username, session row with device name, ID, IP and user agent, `lastSignInTime` set |
| One generic error | `api.TestSignInGenericFailure`: unknown user, wrong password and disabled user give equal status and **byte-identical bodies** |
| **Lockout** | `api.TestSignInLockoutUsername`: 5 wrong-password failures → the 6th, with the **correct** password, is 401 with a body **byte-identical** to the wrong-password body (and no `RetryInfo`/429 anywhere); advance the clock 15m → 200. The same for a username that does not exist (401 identical to the existing-user case). `api.TestSignInLockoutAddress`: 20 failures from one address across different usernames → the correct password for a fresh, real username from that address gets the generic 401; from another address → 200. `auth.TestSignInConcurrentLimit` (in the `auth` package, so it can count verifications through an unexported test hook `s.onVerify func()` called each time a password hash is checked): 15 concurrent wrong-password `SignIn` calls (N = 5) for one username → all 15 return the generic error and **`onVerify` runs at most 5 times**; a following correct-password `SignIn` → the generic error and `onVerify` does not run. `auth.TestLimiter`: **5 `begin` calls without `finish` → the 6th is refused (reservation counts)**; aborted attempts release without counting; window expiry; success clears the user key but not the address key; IPv6 /64 grouping; a full map evicts stale and unlocked entries but **never a locked or pending one**, and refuses when nothing is evictable. `auth.TestSettingsFill`: a settings func returning zeros/negatives for every numeric field yields the defaults |
| **Refresh reuse revokes the family** | `api.TestRefreshRotation`: refresh → new tokens, same `sessionId`, new access token works. `api.TestRefreshReuseRevokesFamily`: sign in (RT1, AT1) → refresh (RT2, AT2) → present RT1 → 401; then RT2 → 401, AT1 and AT2 on `/users/me` → 401, and the session row is gone. Another session of the same user is unaffected |
| Refresh invalid | `api.TestRefreshInvalid`: garbage, empty (400), expired (advance the clock past 30d → 401), disabled user → 401 |
| **Password change invalidates tokens** | `api.TestPasswordChangeInvalidatesTokens`: two sessions A and B; `SetPassword(user, new, keep=A)` → A's and B's access tokens 401; B's refresh 401; A's refresh 200 and its new access token works; sign-in with the old password fails and with the new one succeeds |
| Access token rejections | `auth.TestAccessToken`: tampered payload, tampered signature, `alg: none` header, `HS512` header, unknown claim, wrong `typ`, empty `sub`, empty `sid`, expired. `api.TestAccessTokenRejected`: expired via the clock, disabled user (direct `UPDATE users SET enabled = 0`), revoked session |
| SignOut / SignOutAll | `api.TestSignOut`: the access token and refresh token of that session → 401, another session still works. `api.TestSignOutAll`: every session → 401. Both without a token → 401, and with an unknown body field → 400 |
| users/me | `api.TestCurrentUser`: fields, permissions, `activeSessionCount` = 2 with two live sessions **plus a third whose `expire_time` is in the past (set by SQL), which is not counted**, no `password` key, `etag` set. Without a token → 401 + `WWW-Authenticate: Bearer` (exactly one header value) |
| Bearer parsing | `api.TestBearerParsing`: no header, `Basic x`, `Bearer` with nothing after it, lowercase `bearer <AT>` (accepted), a refresh token as the bearer → 401, and the refresh token still refreshes afterwards (no reuse triggered) |
| **Wrong plane → 403** | `api.TestWrongPlane`: `Auth.RegisterVerifier("wtk_", fake → PlaneWorker)` and `("dt_", fake → PlaneDelivery)`. `GET /v1/users/me` with `Bearer wtk_valid` → 403 `PERMISSION_DENIED`, with `Bearer dt_valid` → 403, with `Bearer wtk_bad` (verifier returns 401) → 401. A test route wrapped in `RequirePlane(PlaneWorker)`: an access token → 403 and `wtk_valid` → 200 |
| Permission checks and resolution | `auth.TestResolve`: table over every role, `+`/`-`, OWNER ignoring `-SERVER_MANAGE`, ADMIN with `-SERVER_MANAGE`, malformed and unknown overrides ignored, sorted and unique output. `auth.TestParseOverride`. `api.TestRequire`: a test route with `Require(SERVER_MANAGE)`; insert MEMBER and GUEST users and an ADMIN with `-SERVER_MANAGE` through an unexported test helper or SQL → 403; MEMBER with `+SERVER_MANAGE` → 200; OWNER → 200 |
| Wiring | `cmd/fractal` serve test: `/v1/serverInfo` returns `setupRequired: true` |
| Spec/gen up to date | `make lint` (gen-check) and `go test ./internal/api -run Contract` |

Rule 4 mapping for these endpoints:

- *Missing permission*: these methods have none beyond authentication, so it is covered by the 401 and wrong-plane 403 tests.
- *Not found*: not applicable (no IDs in the paths). The router's existing 404/405 tests cover the paths.
- *Invalid input*: the setup and refresh validation tests, and the unknown body field on every POST.

## 6. Decisions and assumptions

- **D1 — `AuthSettings` defaults** (the spec is silent).
  - Lifetimes: access 1h, delivery 8h and worker 1h come from §2.2. Refresh 30d comes from the §3.4 example.
  - `min_password_length` 8, `max_failed_sign_in_attempts` 5, `sign_in_lockout_duration` 15m and `allow_api_keys` true are proposed here.
  - They are written into the spec and `settings.proto` so that task 08 ("every default from the spec") picks them up.
- **D2 — Error codes.**
  - A repeated or losing setup gets `FAILED_PRECONDITION`.
  - A bad sign-in gets one `UNAUTHENTICATED` message for unknown user, wrong password and disabled user.
  - A lockout gets the **same generic `UNAUTHENTICATED` 401** (owner decision, Q1). The response body cannot tell a locked account from a wrong password. A refusal skips hashing, so it is faster than a verified wrong password; that reveals only that a lockout is in effect, and lockout treats unknown usernames identically, so account existence still leaks nothing. The cost is that a real user is not told to wait; the web sign-in screen (task 25) may say generically "check your username and password, or try again later".
  - A refresh token reuse gets plain `UNAUTHENTICATED`.
  - A refresh, enrollment or ticket token used as a bearer is 401, not 403. These are not bearer credentials of any plane, and looking them up would risk triggering reuse detection.
- **D3 — The limiter is in memory, with atomic reservation.** Pending attempts count toward the threshold, so concurrent requests cannot each get a guess before the first failure is recorded. A restart clears lockouts. That is acceptable for a single-process server and avoids a write on every failed attempt. The address threshold is 4× the username threshold, so one household behind NAT does not lock itself out. A success does not reset the address count.
- **D4 — A password change revokes every other session.** The `pwt` claim alone would be undone by the next refresh, so the change also deletes all sessions except the one that made it. Task 07's `ChangePassword` passes the caller's session; an admin resetting someone else passes `""`.
- **D5 — Refresh expiry slides.** Each refresh issues a token valid for `refresh_token_lifetime` and moves `Session.expire_time` to match. There is no absolute cap; the spec has none.
- **D6 — Revocation deletes the session row.** The cascade deletes the refresh tokens. That keeps "is this session live" a row-exists check. Expired sessions are pruned per user at sign-in.
- **D7 — `server_name` lives in `server_meta` for now.** Setup writes it and ServerInfo reads it. **Task 08 must make `Settings.server_name` read and write the same value**, or migrate it into its settings row. This is noted here so task 08 does not create a second copy.
- **D8 — Access tokens are checked against the database on every request.** One indexed read joins sessions and users. This is the only way to honour session revocation, disabled users and live permissions immediately. `last_active_time` is updated at refresh (about hourly) rather than per request, to avoid a write on every call.
- **D9 — Hand-written HS256 JWT, no library.** About 80 lines with a fixed-header check. It keeps the dependency list short and removes algorithm negotiation entirely. Tokens still look like the spec's `eyJ…` example.
- **D10 — Argon2id parameters.** m = 64 MiB, t = 2, p = 1, with at most 4 concurrent hashes, which bounds memory at about 256 MiB. Stored PHC strings carry their parameters, and a sign-in upgrades old hashes.
- **D11 — Usernames.** 1–64 runes, no whitespace or control characters, unique case-insensitively through `username_key = filter.Fold(username)`, and the original case is kept for display. There is no Unicode normalisation; that would need `x/text`.
- **D12 — Setup details.** An empty server name becomes `"Fractal"`. The owner's preferences start with the documented thresholds (resume 2, played 90). Setup signs the owner in and returns a `SignInResponse` (§13 walkthrough: "tokens, OWNER user").
- **D14 — Non-positive settings mean "default"** (owner decision, Q2). Proto3 cannot distinguish unset from 0, so treating 0 as "disabled" would let a half-written settings row silently remove lockout or the password minimum. The spec's `AuthSettings` comments say "≤ 0 = default N". There is no way to switch lockout off.
- **D15 — Setup checks `setup_required` before anything else.** The in-transaction check and the `users_one_owner` index still handle the race.
- **D13 — No device de-duplication.** Signing in again with the same `deviceId` creates a new session. The spec does not ask for replacement; the old session simply expires or is revoked from the sessions list (task 07).

## 7. Risks

- **Rolling back the reuse revocation.** `db.Write` rolls back when the function returns an error, so returning the 401 from inside the transaction would silently undo the family revocation, and the reuse test would still see a 401. The test must check that the *newer* token (RT2) and the access tokens fail afterwards, and that the session row is gone.
- **Concurrent legitimate refreshes** (two browser tabs refreshing with the same token) will look like reuse and sign the user out. This is the spec's stated behaviour. Note it in the report so task 25's web client serialises refreshes in one place.
- **Precision of `pwt`.** If `now` is not truncated to microseconds before it is stored and embedded, the equality check fails for every token. Use one `s.now()` that truncates.
- **Argon2 cost in tests.** With default parameters and `-race`, the api tests would take minutes. Tests must pass cheap `HashParams`. Keep one test with the defaults, to prove they work.
- **Holding the single writer during hashing** would stall every write on the server. Always hash before `db.Write`.
- **Timing differences** between unknown and known users if the dummy hash uses different parameters. Compute it with the current parameters.
- **Generated code drift.** Proto comment edits change `internal/gen` and `web/src/gen`. Forgetting `make gen` fails `make lint`.
- **Export (task 38)** must never include `server_meta.token_signing_key` or `users.password_hash`. Mention this in the package doc for whoever builds export.
- **Limiter fails closed under an extreme flood.** If 100,000 keys are all locked or pending, new keys are refused. Reaching that needs thousands of source addresses (each address locks after 20 failures); a warning is logged. Preferable to evicting locks, which would let a flood unlock a target.
- **Lockout is silent (Q1).** A locked-out user, or anyone refused while the limiter fails closed, just sees "username or password is incorrect" and may keep retrying. Retries do not extend the lock (refusals are not counted), so the user gets in once `sign_in_lockout_duration` has passed. The server logs each lock at `Info` with the username key and address, so the owner can tell why someone could not sign in. Note this in the report for task 25's sign-in wording.
- **Leaked reservations.** Every path after `begin` must call `finish` exactly once, including panics and store errors; use the deferred guard. A leak would permanently consume one slot of a username's threshold until restart. `auth.TestLimiter` and the concurrent test cover the common paths.
- **Route specificity.** Task 07 adds `GET /v1/users/{user}`. The router prefers the literal `/v1/users/me`, so no change is needed, but keep a test that `/v1/users/me` still resolves once both exist.

## 8. Plan review responses (revision 2)

1. **Concurrent bypass of the limiter** — fixed: atomic `begin` with pending counts (§3.9), outcome-based `finish`, locked/pending entries never evicted, cap raised to 100,000 with fail-closed. Tests: `api.TestSignInLockoutConcurrent`, reservation and eviction cases in `auth.TestLimiter`.
2. **Setup hashes before checking** — fixed: step 0 pre-check returns `FAILED_PRECONDITION` before validation or hashing (§3.10, D15). Test: invalid-field second setup in `api.TestSetupTwice`. Malformed JSON is still rejected by `Unary` first; noted.
3. **Zero settings disable protection** — fixed: ≤ 0 means default for every numeric field (§3.3, D14), written into the spec comments; confirmed by the owner (Q2).
4. **Questions for the owner** — asked as Q1 and Q2 and answered (§0): Q1 locked-out sign-in gets the generic 401 (applied in §2, §3.9, §3.10, §3.11, §3.12, §5, D2; the 429/`RetryInfo` design and the §2.16 lockout row are dropped, and the concurrency test now counts verifications instead of statuses); Q2 the recommended defaults and "≤ 0 = default" stand.
5. **Clarifications** — `ActiveSessionCount` counts only `expire_time > now` and `TestCurrentUser` includes an expired session; empty `sub`/`sid` rejected; the middleware relies on `writeError` for `WWW-Authenticate`; D7 is recorded on the `store.MetaServerName` doc comment and must also appear in the final report.
