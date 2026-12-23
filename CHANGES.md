# Changes

What is new for people who run a Cast. The list of a version shows up in the
admin panel of Casts that can update to it.

## 0.1.2

- Search for repos and people from every page, and for files and code inside a repo.
- Merging a push request can also move those that build on its branch, and a Restack button moves a stack onto the newest commits of its target.
- A private fix for a security report works like a branch: the report shows the commands to push it, lists its commits, and merges it with one button.
- Alerts when a repo uses a package that a published advisory names. Advisories count from the same owner, from verified accounts, from people an owner vouches for, and for Go packages from the repo that is the package.
- Distrust, beside vouching: you and the people who vouch for you see a warning next to a name. It is not public and has no number.
- Passwords and keys in a push: each repo can warn, block or do nothing. It starts with a warning.
- Code owners: a `CODEOWNERS` file on the target branch says who is asked to review which files.
- An inbox for reviews, replies, mentions and releases, with email for those who want it. Watch a repo to hear of everything in it, and mute what you are done with.
- Releases: notes and files for a tag, drafts, and source code as zip or tar.gz.
- Security advisories name what is affected: the kind of package, its name, and the affected and patched versions. Scanners can read it.
- The newest commit of a branch stands above its files.
- Much less explaining text.

## 0.1.1

- Updates in the admin panel: see new versions, install them with one click, or let them install themselves at night.
- New repos can start with a description, a README, a .gitignore and a license.
- New pages for signing in, signing up, invites and visitors.
- A + menu for new repos, imports, organizations and invites. Your repos are now a tab of your profile.

## 0.1.0

- The first version.
