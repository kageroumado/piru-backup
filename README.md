# piru-backup

A server of your own for [Piru](https://piruapp.com)'s encrypted backups. Piru is a dose
journal that keeps its data on the device; this keeps a copy somewhere you control, with no Apple
or Google account involved.

- **Piru encrypts the backup before it leaves the device.** The server stores a file it cannot
  open, and neither can whoever runs it.
- **It keeps 30 days of older copies**, so a backup that went wrong never replaces the only good
  one.
- **No request deletes an older copy.** A stolen password can add backups and nothing more.
- **One static binary and a folder of files.** No database, no dependencies, no accounts beyond
  the ones you add.

Piru uploads a new copy each time you leave the app, if anything changed.

## Run it

Piru connects over https only, so the server needs a name with a certificate. The server itself
speaks plain http on port 8788 and listens on this machine alone: put one of these in front, and
never open that port to a network. Three ways:

### Docker

Put your host name in `compose.yaml` in place of `backup.example.org`, then:

```bash
docker compose up -d --build
docker compose exec backup /piru-backup user add alex
```

### Tailscale, with no open port

With [Tailscale](https://tailscale.com) on the server and on your phone, HTTPS turned on for your
tailnet, and Go 1.27.1 or later:

```bash
go install github.com/kageroumado/piru-backup/cmd/piru-backup@latest
export PIRU_BACKUP_DATA=~/piru-backup
piru-backup user add alex
tailscale serve --bg 8788
piru-backup serve
```

The address is the one `tailscale serve` prints. The phone reaches it while Tailscale is
connected.

### systemd and Caddy

```bash
CGO_ENABLED=0 go build -trimpath -o piru-backup ./cmd/piru-backup
sudo install piru-backup /usr/local/bin/
sudo useradd --system --home-dir /var/lib/piru-backup --shell /usr/sbin/nologin piru-backup
sudo cp deploy/piru-backup.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now piru-backup
sudo -u piru-backup PIRU_BACKUP_DATA=/var/lib/piru-backup piru-backup user add alex
```

Then add the site in `deploy/Caddyfile` to `/etc/caddy/Caddyfile`, with your host name.

## Connect Piru

`user add` prints a user name and a password. In Piru 1.20 or later, open Settings ▸ Devices &
Backup ▸ Backup ▸ Encrypted on Your Server and enter the address, the user name and the password.

**Add one user per person, and one per device that keeps its own journal.** Two devices with the
same user replace each other's backup.

## Restore

- **On a new device:** connect Piru to the server. It finds the backup there and offers to merge it
  before backing up over it.
- **On a device already connected:** choose Restore from Your Server… on the same screen.
- **An older one:** older copies are in `files/<user>/history/` in the data directory, named by the
  time they were written, in UTC. Copy one to the device with a name that ends in `.piruenc` and
  open it with Settings ▸ Devices & Backup ▸ Import….

Each way, Piru needs what sealed the backup: the Backup Key from the device that made it, or its
passphrase. **The server cannot recover either.** Keep the key somewhere other than the device it
backs up.

## Commands

| Command | |
|---|---|
| `piru-backup serve` | Answer Piru |
| `piru-backup user add NAME` | Add someone and print the password made for them |
| `piru-backup user password NAME` | Make them a new password; the old one stops working |
| `piru-backup user remove NAME` | End their access; their files stay in the data directory |
| `piru-backup user list` | |
| `piru-backup version` | Print the release |

`user` commands take effect at once, with the server running. Run them as the user the server
runs as, one at a time. A name that is removed and added again gets the files left under it:
move `files/<name>` away first when the name goes to someone else.

| Flag | Env | Default |
|---|---|---|
| `-data` | `PIRU_BACKUP_DATA` | required; the data directory |
| `-listen` | `PIRU_BACKUP_LISTEN` | `127.0.0.1:8788` |
| `-keep` | `PIRU_BACKUP_KEEP` | `30`: days of older copies, `0` for none |
| `-max-mb` | `PIRU_BACKUP_MAX_MB` | `256`: the largest backup taken, in MiB |
| `-quota-mb` | `PIRU_BACKUP_QUOTA_MB` | `10240`: the most one user keeps, older copies included, in MiB |

### Older copies

A file that is replaced or deleted over the network moves to the older copies. The server keeps
one per day, each day's last, plus every copy from today. Only days that have a backup count, so
a phone left in a drawer loses nothing.

Older copies cannot be read, changed or removed over the network, with or without a password.
What someone with a stolen password can do is add backups of their own:

- Each day they write counts as one of the 30 and pushes your oldest day out, so removing every
  copy of yours takes them 30 days.
- Of the day they start, the copy that stays is that day's last, which may be theirs. The days
  before it keep yours.
- They can fill the user's quota. The server then refuses new backups and keeps every older copy,
  until you make room in the data directory yourself.

`user password NAME` ends their access. With `-keep 0` there are no older copies, and deleting
deletes.

## Versions

The server reports its release without a password, and so does the binary:

```bash
curl -s https://backup.example.org/.health    # {"release":"1.0.0","service":"piru-backup"}
piru-backup version                           # piru-backup 1.0.0
```

It also logs the release when it starts. A release is MAJOR.MINOR.PATCH, tagged `vX.Y.Z` on the
[releases page](https://github.com/kageroumado/piru-backup/releases): PATCH for a fix, MINOR for
something new that Piru and your data directory keep working with, MAJOR when a request Piru
sends stops working or a data directory needs converting.

| Piru | piru-backup |
|---|---|
| 1.20 and later | Any release |

## What the server sees

| | |
|---|---|
| The backup's contents | Never. AES-256-GCM, with a key that stays on your devices |
| Its size, and when it was written | Yes, for each copy it keeps |
| The user name you added | Yes |
| The password | Its SHA-256 only. It is 100 random bits the server made, so there is nothing to guess |
| Your address | Never stored or logged. Your reverse proxy may log it |

## Interface

The server speaks the part of WebDAV that backing up a file needs, with one flat folder per user at
the root: `OPTIONS`, `GET`, `HEAD`, `PUT`, `DELETE`, `MOVE` and `PROPFIND`, with HTTP Basic
authentication. Piru uses the same requests with Nextcloud and other WebDAV servers, and any
WebDAV client can fetch the file from here. `GET /.health` answers without a password.

A request has 30 seconds to arrive. An upload with a password has an hour.

A user keeps at most 16 files, older copies aside, and sends at most 4 at once. A name is up to
100 letters, digits, dots, dashes and underscores, starting with a letter or digit.

| Status | When |
|---|---|
| 400 | `PUT` with `Content-Range`: a file arrives whole. `MOVE` without a `Destination` |
| 401 | No password, or a wrong one |
| 403 | A name the server does not take, or a folder: there is only the root |
| 404 | No such file |
| 412 | `MOVE` with `Overwrite: F` onto a file that exists |
| 413 | Larger than `-max-mb` |
| 503 | The user is already sending 4 files |
| 507 | The user is at the quota or at 16 files |

## Tests

```bash
go test -race ./...
```

## License

GPL-3.0-only, like Piru.
