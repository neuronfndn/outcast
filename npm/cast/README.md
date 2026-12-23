# cast

Runs a Cast, a server for Git from [Outcast](https://github.com/neuronfndn/outcast):
repos, a code browser, push requests and stacks.

To try it on your own computer, with macOS or Linux:

    npx @outcasts/cast setup

On a Linux server with systemd, this asks three questions and installs it:

    sudo npx @outcasts/cast setup

The Cast does not need Node after that. If `sudo` cannot find `npx`, leave out
`sudo`: the command then shows what to run instead. Later
versions install from the admin panel, or with:

    sudo cast update

It needs Git 2.43 or later. It runs on x64 and arm64.
