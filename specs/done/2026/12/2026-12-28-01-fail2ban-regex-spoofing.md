---
model: opus
effort: low
automerge: false
---

# The documented fail2ban regex takes the IP to ban from the user name

## Problem
Found by the security scan of 2026-12-28 (finding F1). Severity: Medium. Anyone who can reach the FTP port can trigger
it, no account needed, on a server whose operator uses the fail2ban filter documented in the README. The login logging
and its README hint (#1966) aren't in a release yet (0.16.10 doesn't have them).

`README.md:210` suggests:

```
failregex = msg="Authentication failed" .*remoteAddr=<HOST>:\d+
```

`logAuthFailure` (`server/server.go:419-427`) writes `clientId`, `remoteAddr`, `userName`, `err`, in that order. The user
name comes straight from the client's `USER` command, and it's logged after the real address. `slog`'s text handler
(`main.go:85`) quotes a value containing spaces or `=`, but keeps its text as is. As `.*` is greedy, the regex matches
the **last** `remoteAddr=<ip>:<port>` of the line, so a user name containing such a pair replaces the real address.

Checked with the real binary and `logging.file`: with a Python equivalent of the regex, the captured address was the one
from the user name, not the client's. fail2ban itself wasn't run.

Impact:

- the client's own address is never reported, so it can guess passwords without being banned. This is the only
  brute-force protection the README offers, as the server doesn't throttle logins;
- it can get any address it chooses banned: the operator's, a customer's, a shared gateway's.

## Proposal
1. `README.md:210`: replace `.*` by the fixed fields that precede the address, none of which the client controls:
   `failregex = msg="Authentication failed" component=\S+ clientId=\d+ remoteAddr=<HOST>:\d+`
   (`component` is set in `main.go`, on the logger given to `server.NewServer`). A forged copy of the whole prefix inside the
   user name doesn't match either: the text handler escapes its quotes.
2. Add one sentence next to it: a custom rule (fail2ban, SIEM) must not search the whole line for `remoteAddr`, since the
   `userName` that follows is chosen by the client.
3. `server/server.go:417-418`: say in the comment of `logAuthFailure` that the README's regex depends on the order of the
   fields, and that the client-controlled ones must stay after `remoteAddr`.

## Tests
In `server/auth_log_internal_test.go`, with a logger built like the real one (`slog.NewTextHandler` with `AddSource`,
then `With("component", "driver")`) and the `failregex` **read from `README.md`**, so that the documentation is what gets
tested (`<HOST>` replaced by a group matching an IPv4 or a bracketed IPv6 address):

- **Regression:** a refused login whose user name contains another `remoteAddr` pair (documentation address, RFC 5737):
  the captured address is the client's. Fails before the fix.
- Same with a user name that imitates the whole start of the record, message included.
- **Positive control:** a refused login with an ordinary user name matches and gives the client's address, over IPv4 and
  IPv6.
- A successful login ("User logged in") doesn't match.

## To verify
- With `fail2ban-regex` if it's available: the new line matches the three kinds of records above, IPv6 included.
