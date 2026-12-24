# Install a Cast

This takes a Linux server with systemd, a domain name that points to it, and
Git 2.43 or later (Debian 13 and Ubuntu 24.04 have it). One CPU and 1 GB of RAM
are enough for a small group.

**Choose the domain with care.** Passkeys are tied to it: after a change, nobody
can sign in with the ones they have.

Run the commands on the server as root, except where it says otherwise.

## 1. Get it

Take `cast-linux-amd64.tar.gz` from the releases page, or `cast-linux-arm64.tar.gz`
for ARM servers, and copy it to the server. Any 64-bit processor will do. Then:

    tar xzf cast-linux-amd64.tar.gz && cd cast-linux-amd64

With Node on the server, `sudo npx @outcasts/cast setup` does this and the next
step. If `sudo` cannot find `npx`, leave out `sudo` and run the command it shows.

Or build it, on any machine with Go 1.27, in this repo, and copy `bin/cast` and
the units in `deploy` to the server:

    GOOS=linux GOARCH=amd64 make build

## 2. Set it up

On the server, in the folder with `cast`:

    sudo ./cast setup

It asks for the domain, how HTTPS should work, and whether to send email. Then it
installs Git if that is missing, creates the user `cast`, writes `/etc/cast.toml`,
starts Outcast, and prints a link that works once. Open the link to create the
admin account, and keep the recovery codes.

Nothing changes before you say yes at the end. Run `sudo cast setup` again at any
time to change the answers; other settings in the file stay, though comments do
not. The file from before is kept as `/etc/cast.toml.old`.

Scripts can give the answers as options, see `cast setup -h`. This accepts the
terms of Let's Encrypt:

    sudo ./cast setup --yes --address cast.example.com --https outcast

Open the ports in the firewall: 443 and 2222. Then go on with
[Keep a copy elsewhere](#4-keep-a-copy-elsewhere). The next part is only for
doing all this by hand, or for other settings.

## 3. Or do it by hand

    apt install git
    install -m 755 cast /usr/local/bin/cast
    install -m 644 cast.service cast-update.service cast-update.path /etc/systemd/system/
    useradd --system --home-dir /var/lib/cast --shell /usr/sbin/nologin cast

Write `/etc/cast.toml`. Browsers need HTTPS for passkeys, and there are two
ways to get it.

**Outcast does it.** Best if nothing else uses port 443. It gets a certificate
from Let's Encrypt by itself, and you accept their terms by turning this on.

    data_dir = "/var/lib/cast"
    public_url = "https://cast.example.com"
    http_addr = ":443"
    ssh_addr = ":2222"

    [tls]
    autocert = true
    email = "you@example.com"

**A proxy does it.** Best if the server has other sites.

    data_dir = "/var/lib/cast"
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

    chown root:cast /etc/cast.toml
    chmod 640 /etc/cast.toml

**Mail** is optional. It is for recovery links and for confirming addresses:

    [smtp]
    host = "smtp.example.com"
    port = 587
    username = "cast"
    password = "..."
    from = "cast@example.com"

**Webhooks** only reach the public internet. If your CI is on the same server or
network, allow its addresses. Every owner of a repo can then send requests there:

    webhook_networks = ["10.0.0.5/32"]

This line goes above the first `[section]` of the file.

**Other Casts** are only looked for on the public internet, too. If some are in your
own network, allow their addresses the same way. Those may use plain HTTP and ports:

    federation_networks = ["10.0.0.0/24"]

The same goes for servers of Bluesky and Tangled accounts that people connect.

**Port 22** makes for shorter clone addresses, but the server's own SSH uses it.
Move that one first, check that you can still log in, and then set
`ssh_addr = ":22"`.

Open the ports that you chose in the firewall: 443, and 2222 or 22.

Then start it:

    systemctl daemon-reload
    systemctl enable --now cast cast-update.path
    journalctl -u cast -n 20

The log has a link that works once. Open it to create the admin account, and
keep the recovery codes. If the link is gone, this prints a new one:

    runuser -u cast -- cast admin-link -config /etc/cast.toml

Invite others from the admin panel. Outcast now starts with the server, and
again if it ever crashes.

## 4. Keep a copy elsewhere

Every day Outcast writes a backup with everything in it to
`/var/lib/cast/backups` and keeps the last three. That does not help when the
disk breaks, so have **another machine** fetch them, for example every night:

    rsync -aH --delete root@cast.example.com:/var/lib/cast/backups/ /srv/cast-backups/

`-H` matters: backups share files that did not change, and without it each one
takes its full size. They hold email addresses and private repos, so keep them
safe. Only `atproto.key` is left out: it opens the access that people gave to
their linked accounts, and they allow it again after a restore. `backup_dir`
in the config file puts the backups on another disk; systemd must then allow it:

    systemctl edit cast      # add: [Service] and ReadWritePaths=/mnt/backups

**To go back to a backup:**

    systemctl stop cast
    runuser -u cast -- cast restore -config /etc/cast.toml /var/lib/cast/backups/cast-20261223-030000
    systemctl start cast

What the Cast had before is kept in `/var/lib/cast/before-restore-…` until
you delete it. On a new server, do steps 1 and 2, stop it, copy
the backup there, make it readable for `cast`, and restore it. Try this once
before you need it.

# Update a Cast

**In the admin panel**, open **Updates**. It shows new versions and what is in
them. **Update** installs the newest one: the Cast is away for a few seconds. If
the new version does not start, the one before comes back with its data. There
you can also have updates installed automatically, at night and a day after they
come out.

A Cast cannot replace its own program, so that nobody who breaks into it can
either. It only leaves a note for a small helper, `cast-update.service`, which
always installs the newest version and accepts it only with the signature of
Outcast. `cast setup` installs the helper. A Cast from before 0.1.1 needs this
once; the settings stay:

    sudo npx @outcasts/cast@latest setup --yes

To do the same as the button from a terminal:

    sudo cast update

This tells what the helper did:

    journalctl -u cast-update

Once a day the Cast asks npm for the newest version. It says nothing about
itself, and you can turn this off on the same page.

## By hand

This is for a Cast that you built yourself or that cannot reach npm.

1. In the admin panel, open **Backups** and choose **Make one now**. Wait until
   it is in the list.
2. Get the new version as above, copy it to the server, and run it there:

       sudo ./cast setup --yes

3. Open the site, and push something.

Outcast changes its database by itself when a new version needs that. If the new
version does not work, install the one you had in the same way. If that refuses
to start because the database is newer, also restore the backup from step 1.
What people did since then is not in it.
