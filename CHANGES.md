# Changes

What is new for people who run a Cast. The list of a version shows up in the
admin panel of Casts that can update to it.

## 0.1.4

- Other Casts: take part from your own. Comment, reply, review, fork a repo, and open push requests or stacks from your fork. New commits follow, and answers and merges arrive in your inbox. Both Casts need this version.
- Owners choose per repo whether people from other Casts can take part, under Other Casts in its settings. It is on at first, for the Casts that the admin allows. They can also block one person or a whole Cast. Approvals from elsewhere show and do not count.
- Repos on other Casts now also have Stacks, Security, Blame and a search in their code.
- Repos on Tangled now show their push requests with the conversation, revisions and comments on lines, and blame.
- Take part in push requests on Tangled from your own Cast: comment, also on lines, change or delete your comments, and edit, close or reopen what you opened. Your provider asks once more for this, the first time you do it. Tangled has no approvals and no replies there, so those are missing.
- Fork a repo from Tangled to your Cast, and open push requests there from your fork. Your Cast makes a public fork in your account on Tangled for this and pushes the branch to it. What you push to the branch later follows by itself.
- News in push requests on Tangled that you opened or commented on arrives in your inbox. Tangled does not send it, so your Cast looks about every 15 minutes.
- The list of push requests shows where each one stands: its reviews, comments, checks and place in a stack. Narrow it down to what needs your review, yours or the approved ones, or find one by its title.
- Tick off files while you review a push request. They fold up, and the ticks are there on your other devices too. A tick goes away when the file changes. This also works for push requests on other Casts and Tangled.
- The changes of a push request have one slim line for the revision and your progress, which stays in view. Comments on older code are behind "outdated" there.
- Phones: clearer lists of push requests, more room for changes, and a shorter repo page.
- After this update a Cast reads its push requests from Git once more when it starts. That takes longer with many repos.

## 0.1.3

- Tangled: open its people and public repos from your own Cast. Paste a link or a handle such as `@sam.example.com` in the search, or choose Tangled beside Repos and People to search it for words. Those words then go to Tangled.
- Follow, star and vouch on Tangled with the account you linked. These are real and public there. Your provider asks once to allow exactly these three, never posts, and you can take it back in your settings. Linking alone still gives the Cast no access.
- Admins switch Tangled on or off under Other Casts. It is on where any Cast may be opened, and off otherwise.
- After restoring a backup, people have to allow Tangled once more, because backups leave out the key that opens the stored access.
- People and repos from elsewhere show their short name with a badge that says where they are from: Tangled, or the address of the other Cast.

## 0.1.2

- Other Casts: open their public repos and people from your own, bookmark them, and find them in the search. Admins choose under Other Casts whether any, only listed ones or none can be opened. It stays off until then.
- Themes, under Appearance in your settings: UBI as before, UBI Flat without shadows and gradients, and Mono with everything in a monospace font. Only you see yours.
- Code is in Geist Mono on every device, served by the Cast.
- Fixed: links on profiles were cut off on phones, and long lines made the changes of a push request scroll sideways there.
- Link your account from Bluesky, Tangled or a server of your own, under ATProto in your settings. Your profile then shows that it is yours. The Cast gets no access to it. This needs a public HTTPS address without a port.
- Follow people, here and on other Casts, and repos on other Casts. What they do shows up on your home page, and nobody else sees whom you follow. News from other Casts can take 15 minutes.
- Vouch for people on other Casts. It shows on both, apart from local vouches and without counting towards the checkmark. You can hide ones about you.
- An API for programs: read code, open, review and merge push requests, report checks and publish releases. `docs/api.md` describes it.
- Checks: CI reports what passed and failed, and it shows on push requests and commits. A protected branch can require some to pass.
- Webhooks: a repo can tell other programs about pushes, push requests, reviews, comments, releases and checks. They cannot reach private networks unless `webhook_networks` allows it.
- Access tokens that can only read and report checks, and ones that can also approve and merge.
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
- Calmer pages: small actions such as Edit and Remove are an icon and words, so the main button stands out. There is also much less explaining text.

## 0.1.1

- Updates in the admin panel: see new versions, install them with one click, or let them install themselves at night.
- New repos can start with a description, a README, a .gitignore and a license.
- New pages for signing in, signing up, invites and visitors.
- A + menu for new repos, imports, organizations and invites. Your repos are now a tab of your profile.

## 0.1.0

- The first version.
