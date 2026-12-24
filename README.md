# Outcast

A Git forge made of independent servers. One server is a **Cast**. This is an
early alpha: accounts, repositories, a code browser, push requests and stacks.

There are two programs: `cast` is the server, and `outcast` is for the people
who use one.

## Run a Cast

The server needs Git 2.43 or later.

    sudo npx @outcasts/cast setup

Without Node, take a download from the releases page and run `sudo ./cast setup`.
Or build it with Go 1.27, and run `sudo bin/cast setup`:

    make build

On a Linux server with systemd, this asks three questions and starts your Cast.
Elsewhere, and without `sudo`, it starts one to try out on your own computer.

It ends with a one-time link for creating the admin. Admins invite
others from the admin panel; no mail server is needed. If you lose access,
`cast admin-link` prints a new link.

Every day the server makes a backup of everything, repos included, in `backups`
in the data directory, and keeps the last three. Copy that folder to another
machine too. `cast restore <folder>` goes back to one.

[How to install a Cast on a server, keep it running and update it](docs/install.md)

Settings come from a TOML file (`-config`), and `CAST_*` variables override
it. [`internal/config`](internal/config/config.go) lists all of them. Git over
SSH listens on port 2222 unless you change it.

## Use a Cast

Put `outcast` on your computer and sign in once:

    npm install -g @outcasts/cli    # or: make install, for ~/.local/bin
    outcast login cast.example.com

The browser opens and asks for your passkey. From then on `git clone`, `pull`
and `push` over HTTPS just work. On a machine without a browser, it shows a code
to type in on another device. Your settings on the Cast list every machine, with
a button to sign it out.

    outcast push      # push this branch and open a push request
    outcast status    # where this machine is signed in
    outcast logout

`make install` also adds the short name `oc`, unless something else has it, such
as OpenShift; npm does not. `make clients` builds the program for macOS, Linux
and Windows.
Servers and scripts use an access token from the settings instead.

[How signing in works](docs/sign-in.md)

### Bots

Give a coding agent or a script a name of its own: make a bot in your settings,
then put its name in the address.

    git clone https://amy-bot@cast.example.com/amy/kelp

It uses your sign-in, so there is nothing else to set up. Everyone sees that it
was the bot, and it cannot approve changes or push to the default branch.

[What bots can do](docs/bots.md)

Teach coding agents such as Claude Code and Codex how to use a Cast:

    outcast skill install

### CI and other programs

A repo can tell your CI about pushes with a webhook, and CI reports back what
passed. A protected branch can require that before anything is merged.

[The API, checks and webhooks](docs/api.md)

### Outport

Take your repos, push requests and profile with you in one file, and land them on
another Cast. It is in your settings, and in the outcast program:

    outcast outport pack

`outcast outport auto on` keeps a fresh copy on your computer.

[What is in the file](docs/outport.md)

## Push requests and stacks

Push a branch, then choose "Push requests" on the repo page. A branch is one
ordinary push request, or, if each commit is a change of its own, a stack with
one push request per commit. (Other forges say "pull request".)

Or open it while you push. `outcast push` does this, and so does plain Git:

    git push -o title="Fix the login bug" origin my-branch

The options are `push-request` (title and description from the commit), `title`,
`description` (once per line), `into` (a branch), `repo` (another repo that this
one was forked from) and `stack`.

A stack recognises a change after you amend, reorder or rebase it by its change
ID. Jujutsu adds one by itself. For plain Git, install the hook that every Cast
serves:

    curl -fo .git/hooks/commit-msg https://cast.example.com/-/static/commit-msg
    chmod +x .git/hooks/commit-msg

Push the branch again to submit a new revision. Stacks merge from the bottom up.

[How push requests are stored](docs/pull-request-storage.md)

## Develop

    make check      # everything CI runs
    make web        # rebuild the diff view, code view and file tree; needs Node 22 or later
    make release VERSION=0.1.0  # downloads and npm packages, see docs/release.md
    test/load/run.sh  # load test with 1 CPU and 1 GB of RAM; needs Docker
