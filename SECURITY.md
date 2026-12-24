# Security Policy

piru-backup holds files Piru encrypted before sending them. Reports on anything that breaks what
README.md says under "Older copies" and "What the server sees" are welcome.

## Reporting a vulnerability

Please report privately, never as a public issue:

- GitHub's [private vulnerability reporting](https://github.com/kageroumado/piru-backup/security/advisories/new), or
- [@kageroumado on X](https://x.com/kageroumado).

Include what you found, the commit you tested, and steps to reproduce. Expect an answer within a
few days. Once a fix is released you are credited, or kept anonymous if you prefer.

## In scope

- **Getting in without a password**, or with another user's.
- **Reaching past a user's folder:** reading, listing or changing another user's files, an older
  copy, an upload in progress or `users.json`.
- **Removing an older copy with only the user's password**, sooner than README.md says under
  "Older copies".
- **Exhausting the host:** disk, memory or connections taken without a password, or past the
  quota and the limits README.md gives with one.
- **The server keeping more than it says:** a client's address or a password reaching a log or
  the data directory.

How a backup is encrypted is the app's side: report that to
[Piru](https://github.com/kageroumado/piru/security/advisories/new).

Test against a server you run yourself (`go run ./cmd/piru-backup serve -data /tmp/piru-backup-dev`).
