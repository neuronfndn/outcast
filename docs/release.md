# Make a release

Before the first one, make the key that signs releases, see
[The key](#the-key).

1. Write what is new under the new version in `CHANGES.md`. Admins see that list
   next to the Update button. Commit it, tag the commit and push the tag:

       git tag v0.1.1
       git push origin v0.1.1

   GitHub checks it, builds the downloads and makes a **draft** release. Look it
   over and publish it there.

2. Publish the npm packages from a clean checkout of the same tag, signed in to
   npm as a member of `@outcasts`:

       git switch --detach v0.1.1
       make release VERSION=0.1.1
       make publish VERSION=0.1.1

   The last one signs first, and asks for the passphrase of the key. If it stops
   halfway, run it again. A version on npm can never be replaced: to fix
   something, make a new one.

Casts see the new version within a day. Those that update by themselves install
it the night after it is a day old.

## Take a release back

If a version turns out to be bad, do this at once. Casts then no longer offer or
install it; those that have it already keep it until there is a newer one.

    npm deprecate @outcasts/cast-linux-x64@0.1.1 "Use 0.1.2"
    npm deprecate @outcasts/cast-linux-arm64@0.1.1 "Use 0.1.2"

## The key

A Cast installs an update only if it is signed with this key. So whoever takes
over the npm account can still not run anything on the servers of others.

    ssh-keygen -t ed25519 -f ~/.ssh/outcast-release -C outcast-release
    cp ~/.ssh/outcast-release.pub internal/update/release.pub

Commit `release.pub`, and only that one. Give the key a passphrase, and keep a
copy of `~/.ssh/outcast-release` and the passphrase away from this computer.
**Without the key there are no more updates:** Casts have its public half built
in, so every admin would have to install the next version by hand.

`make release` on anything but the tag works too, to try things out. It says so,
and the programs show the commit as their version.

## How the npm packages work

`@outcasts/cli` and `@outcasts/cast` are a small script each. They depend on one package for each system, and
npm installs only the one that fits. Nothing runs during the install. Git calls
the program itself, not the script, so it does not wait for Node.
`cast setup` copies the program to `/usr/local/bin`, so a Cast needs no Node either.
