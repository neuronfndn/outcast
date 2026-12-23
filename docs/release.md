# Make a release

1. Tag the commit and push the tag:

       git tag v0.1.0
       git push origin v0.1.0

   GitHub checks it, builds the downloads and makes a **draft** release. Look it
   over and publish it there.

2. Publish the npm packages from a clean checkout of the same tag, signed in to
   npm as a member of `@outcasts`:

       git switch --detach v0.1.0
       make release VERSION=0.1.0
       for p in bin/release/npm/cli-* bin/release/npm/cli; do npm publish "./$p" || break; done

   `cli` goes last, because it needs the others. A version on npm can never be
   replaced: to fix something, make a new one.

`make release` on anything but the tag works too, to try things out. It says so,
and the programs show the commit as their version.

## How the npm package works

`@outcasts/cli` is a small script. It depends on one package for each system, and
npm installs only the one that fits. Nothing runs during the install. Git calls
the program itself, not the script, so it does not wait for Node.
