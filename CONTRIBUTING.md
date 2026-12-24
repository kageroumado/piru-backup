# Contributing

Bug reports and fixes are welcome. piru-backup is frozen in scope: it takes files Piru has
encrypted, keeps them and their older copies, and gives them back. A change that makes it read,
index or sync what it stores is declined. So is a dependency: the program is the Go standard
library and nothing else.

## Before a pull request

```bash
gofmt -l .                 # prints nothing
go vet ./...
go test -race ./...
```

## Rules

- **The requests Piru sends keep working.** `TestABackup` in `internal/dav` holds them in Piru's
  order. A change to what a client sends or reads, or to the data directory's layout, moves
  `dav.Release` in the same commit, as [AGENTS.md](AGENTS.md) says.
- **Nothing a password can reach removes an older copy.** Only `prune` in `internal/store` removes
  one, by the rule README.md gives under Commands.
- **Every bound has a test.** A new limit or refusal comes with a test that reaches it, using the
  store's clock (`Store.Now`).
- **README.md stays true.** What the server sees and how long it keeps older copies are promises
  to the people who run it. A change to either updates README.md in the same commit.
- **Logs carry no address.** No client address, password or file contents in a log line or an
  error. `TestTheLogHoldsNoAddress` holds the first.
- **Comments say what the code does.** The history is in the commit message.

Security reports go through [SECURITY.md](SECURITY.md), never a public issue.

By contributing you agree that your work is licensed under GPL-3.0-only.
