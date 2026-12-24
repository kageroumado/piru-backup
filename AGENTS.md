# Agents

Rules for an agent changing this repo. [CONTRIBUTING.md](CONTRIBUTING.md) applies too.

## Never change what Piru or a data directory relies on without moving the release

People run their own servers, and every Piru build in the wild sends the requests it was built
with. A server that answers them differently stops someone's backups, and nothing on the server's
side says so. A data directory outlives the binary: the next release has to read what this one
wrote.

Every such change updates `Release` in `internal/dav/version.go`, in the same commit:

| What changed | Update |
|---|---|
| A request Piru sends gets another answer than before: a method, status code or header removed or given another meaning. Or a data directory written by an older release needs converting | Raise MAJOR |
| Something new that Piru and existing data directories keep working with: a method, a flag, a field in `GET /.health` | Raise MINOR |
| A fix that changes nothing a client or an operator relies on | Raise PATCH |

With any of these, also update README.md (Versions, Commands, Interface) and the tests that pin
the answers: `TestABackup`, `TestRefusals` and `TestHealthNamesTheRelease` in `internal/dav`.

When you cannot tell whether a change breaks an existing client, treat it as breaking and ask.

## Piru reads these answers

The app's side is `Piru/Data/Backup/BackupServer.swift` in the
[Piru repo](https://github.com/kageroumado/piru). It sends `PROPFIND` with `Depth: 0` to the
folder and takes 207 as a server it can use, uploads with `PUT` to `Piru-Backup.piruenc.part`,
then `MOVE`s that onto `Piru-Backup.piruenc` with `Overwrite: T`. It reads 401 as a wrong
password, 413 and 507 as a server with no room, and 404 on `GET` as no backup yet. It sends the
same requests to Nextcloud and other WebDAV servers, so an answer here stays what RFC 4918 says.

## Releasing

After the change is on `main`, tag the commit `v` + `Release` with an annotated tag whose message
is `piru-backup X.Y.Z`, and create a GitHub release with that title. Its notes say what changed
for someone running a server, and whether a data directory or a Piru version is affected.
