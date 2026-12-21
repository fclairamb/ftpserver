---
model: opus
effort: medium
automerge: false
---

# Failed FTP logins are never logged, so brute force goes unnoticed and can't be blocked

## Problem
Found by the security scan of 2026-12-21 (finding F1). Severity: Low. Anyone who can reach the FTP port can trigger
it, no account needed.

`AuthUser` (`server/server.go:418-471`) returns the authentication error without logging it:

- a wrong password or unknown user: `GetAccess` (`config/config.go:257-288`) or `getAccessFromWebhook` fails, and
  `AuthUser` returns at `server/server.go:431-433`;
- a backend that checks the credentials itself (keycloak, `fs/keycloak/keycloak.go:99-101`) or fails to load: the
  error comes back from `loadFs` and is returned at `server/server.go:437-439`.

ftpserverlib v0.35.0 only writes `530 Authentication error: …` to the client and disconnects
(`handle_auth.go:96-118`). It logs the exchange only when `logging.ftp_exchanges` is on, which is a debug option. The
only log lines a login attempt leaves are "Client connected" and "Client disconnected" (`server/server.go:179-184`
and `:202`), and they're the same for a success and a failure. A successful login isn't logged either.

Impact: nothing throttles or locks out failed logins (a known, accepted limit of the server). The usual answer is a
log-driven blocker (fail2ban, a SIEM alert) on the failed logins, but there's nothing to match: a password-guessing
run against a known user is invisible in the default logs, and after an incident there's no record of which accounts
were targeted, from where, or when a guess succeeded.

## Proposal
1. In `AuthUser` (`server/server.go:418`), log each failure at `Warn` with a fixed message, for example
   `"Authentication failed"`, and the fields `clientId` (`cc.ID()`), `remoteAddr` (`cc.RemoteAddr()`), `userName`
   and `err`. Cover both return paths: the credentials check (`:431-433`) and the file system load (`:437-439`,
   keycloak checks the password there). Also the `fslog.LoadFS` error path (`:455-460`) for consistency.
2. Never log the password, or anything derived from it. `err` is safe: `ErrUnknownUser`, keycloak's fixed
   `ErrLogin`, a webhook or backend error. Check that no error on these paths wraps the password before adding it.
3. Log a successful login at `Info` (`"User logged in"`, same fields plus `fs`), just before `setSession`
   (`server/server.go:464`), so a successful guess shows up after a series of failures.
4. Document the two messages in `README.md`, next to the `logging.*` settings (`README.md:200`), with a one-line
   fail2ban hint (match the message and take `remoteAddr`).

## Tests
In `server/` (internal test, reusing `fakeClientContext` from `server/fscache_internal_test.go:23`, with a
`slog.Logger` writing to a buffer through `slog.NewJSONHandler`):
- **Regression:** `AuthUser` with a wrong password for a configured user logs one `Warn` record "Authentication
  failed" with `userName` and `remoteAddr`, and the record doesn't contain the password string. Fails before the
  fix: nothing is logged.
- Same with an unknown user, and with a webhook access returning 403 (reuse the `httptest` webhook of
  `server/server_internal_test.go:37`).
- **Positive control:** a correct password logs "User logged in" at `Info` and no "Authentication failed" record,
  and `AuthUser` still returns a driver.
- Keycloak wrong password (`server/server_keycloak_test.go:75`): one "Authentication failed" record.

## Open questions
- Log the user name on failure? People sometimes type their password in the user field, which would then reach the
  logs. **Recommended: yes**, like sshd and vsftpd: the user name is what a lockout or an alert needs, and the
  password field itself is never logged.

## Resolved open questions
- Log the user name on failure: yes, like sshd and vsftpd; the password field is never logged. (autopilot: recommended answer)
