# Install a Cast

This takes a Linux server with systemd, a domain name that points to it, and
Git 2.43 or later (Debian 13 and Ubuntu 24.04 have it). One CPU and 1 GB of RAM
are enough for a small group.

**Choose the domain with care.** Passkeys are tied to it: after a change, nobody
can sign in with the ones they have.

Run the commands on the server as root, except where it says otherwise.

## 1. Build it

On any machine with Go 1.27, in this repo:

    GOOS=linux GOARCH=amd64 make build      # arm64 for ARM servers

Copy `bin/outcast` and `deploy/outcast.service` to the server, then on it:

    apt install git
    install -m 755 outcast /usr/local/bin/outcast
    install -m 644 outcast.service /etc/systemd/system/outcast.service
    useradd --system --home-dir /var/lib/outcast --shell /usr/sbin/nologin outcast

## 2. Configure it

Write `/etc/outcast.toml`. Browsers need HTTPS for passkeys, and there are two
ways to get it.

**Outcast does it.** Best if nothing else uses port 443. It gets a certificate
from Let's Encrypt by itself, and you accept their terms by turning this on.

    data_dir = "/var/lib/outcast"
    public_url = "https://cast.example.com"
    http_addr = ":443"
    ssh_addr = ":2222"

    [tls]
    autocert = true
    email = "you@example.com"

**A proxy does it.** Best if the server has other sites.

    data_dir = "/var/lib/outcast"
    public_url = "https://cast.example.com"
    http_addr = "127.0.0.1:8080"
    ssh_addr = ":2222"

For Caddy, this is all of its part:

    cast.example.com {
        reverse_proxy 127.0.0.1:8080
    }

With another proxy, let it pass on bodies of any size and without buffering, or
large pushes fail, and have it set `X-Forwarded-For`. If it runs on another
machine, add its address to `trusted_proxies`; otherwise everybody shares one
rate limit.

The file can hold a mail password, so keep it from others:

    chown root:outcast /etc/outcast.toml
    chmod 640 /etc/outcast.toml

**Mail** is optional. It is for recovery links and for confirming addresses:

    [smtp]
    host = "smtp.example.com"
    port = 587
    username = "cast"
    password = "..."
    from = "cast@example.com"

**Port 22** makes for shorter clone addresses, but the server's own SSH uses it.
Move that one first, check that you can still log in, and then set
`ssh_addr = ":22"`.

Open the ports that you chose in the firewall: 443, and 2222 or 22.

## 3. Start it

    systemctl daemon-reload
    systemctl enable --now outcast
    journalctl -u outcast -n 20

The log has a link that works once. Open it to create the admin account, and
keep the recovery codes. If the link is gone, this prints a new one:

    runuser -u outcast -- outcast admin-link -config /etc/outcast.toml

Invite others from the admin panel. Outcast now starts with the server, and
again if it ever crashes.

## 4. Keep a copy elsewhere

Every day Outcast writes a backup with everything in it to
`/var/lib/outcast/backups` and keeps the last three. That does not help when the
disk breaks, so have **another machine** fetch them, for example every night:

    rsync -aH --delete root@cast.example.com:/var/lib/outcast/backups/ /srv/cast-backups/

`-H` matters: backups share files that did not change, and without it each one
takes its full size. They hold email addresses and private repos, so keep them
safe. `backup_dir` in the config file puts them on another disk; systemd must
then allow it:

    systemctl edit outcast      # add: [Service] and ReadWritePaths=/mnt/backups

**To go back to a backup:**

    systemctl stop outcast
    runuser -u outcast -- outcast restore -config /etc/outcast.toml /var/lib/outcast/backups/outcast-20261223-030000
    systemctl start outcast

What the Cast had before is kept in `/var/lib/outcast/before-restore-…` until
you delete it. On a new server, do steps 1 and 2, start and stop it once, copy
the backup there, make it readable for `outcast`, and restore it. Try this once
before you need it.

# Update a Cast

1. In the admin panel, open **Backups** and choose **Make one now**. Wait until
   it is in the list.
2. Build the new version as above and copy it to the server.
3. Keep the old one, and switch:

       cp /usr/local/bin/outcast /usr/local/bin/outcast.old
       install -m 755 outcast /usr/local/bin/outcast
       systemctl restart outcast
       journalctl -u outcast -n 20

4. The log should say `Cast is running`. Open the site, and push something.

Outcast changes its database by itself when a new version needs that. People see
an error for the few seconds that it takes, and a push that fails can simply be
repeated.

**If something is wrong,** put the old version back:

    install -m 755 /usr/local/bin/outcast.old /usr/local/bin/outcast
    systemctl restart outcast

If the update changed the database, the old version refuses to start and says
so. Then also restore the backup from step 1. What people did since then is not
in it.
