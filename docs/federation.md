# Federation (proposal)

**Nothing here is built.** This is a plan to agree on first.

Your own Cast is where you see everything. You open repos and people of other Casts
there, in the same pages, with your own account. You never sign in anywhere else.
The Casts talk to each other in the background.

## What you can do

Say you are `amy` on `a.example`, and Sam has a repo on `b.example`. On your Cast it is
at `a.example/sam@b.example/kelp`. Pasting its normal address in the search works too.

| | |
|---|---|
| **Look** | Code, commits, branches, push requests, releases, profiles |
| **Bookmark** | Next to your other bookmarks |
| **Follow** | People and repos. What they do shows up on your home page |
| **Vouch** | For people anywhere. It shows on their profile, with your Cast's name |
| **Comment and review** | From your Cast. It appears on theirs as `amy@a.example` |
| **Fork** | The fork is on your Cast |
| **Open a push request** | From your fork to their repo |

Answers, mentions and merges arrive in your normal inbox.

## How it works

Every repo has one home, the Cast that it is on. That Cast has the last word on what is
in it and who may do what. This is what keeps two servers from disagreeing.

- **Looking:** your Cast asks the other one through the [API](api.md), which exists
  already, and shows the answer in its own pages. It keeps a copy for a short time. It
  asks only when somebody looks, so a small server does not have to store the world.
- **Following:** your Cast tells the other one that it wants to hear about Sam. News
  then comes the way webhooks do, signed and tried again.
- **Doing something:** your Cast sends a signed note, such as "amy comments this on
  push request 5". The other Cast checks the signature and its own rules, and says yes
  or no right away. If it cannot be reached, you keep your text and can try again.
- **Push requests:** the note says where your fork is. The other Cast fetches the
  commits from it, like an import, and keeps its own copy of them.

Each Cast signs with the key that it has for Outport. Notes name people by an ID that
never changes, so a new owner of an old name is not mistaken for the old one.

### What does not work across Casts at first

- Private repos. Only what is public leaves a Cast.
- Merging, or pushing to a repo on another Cast. Approvals from elsewhere are shown but
  do not count towards required ones.
- One search over all Casts. You can search one that you name.

## Trust and abuse

- A vouch from another Cast is shown apart from local ones and is never added to a
  total, since anyone can run a Cast with a thousand fake people. What counts is the
  path from you: "Bob, whom you vouched for, vouches for Sam".
- Distrust stays on your Cast and is not sent to anyone.
- Everything from another Cast is treated as hostile: cleaned like a comment by a
  stranger, limited in size and time, and never fetched from a private network.
  Pictures come through your Cast, so other servers do not see who looks.
- Pages from other Casts are only for people who are signed in, and hidden from search
  engines. Otherwise your Cast could be used to show anything under your name.
- A hacked Cast can speak for its own people, never for those of others. Admins can
  block a Cast, which hides everything from it, and repo owners can block a person or
  a whole Cast.
- If a Cast comes back with another key, it is refused until the old key has signed
  the new one, or an admin accepts it.
- If a Cast is gone, its pages are gone. What its people wrote elsewhere stays, and so
  do forks. Somebody who moves with Outport can be found again, if the old Cast
  confirmed the move.

Admins choose: **off**, **only Casts on a list**, or **any Cast that is not blocked**.

## Tangled, Bluesky, Radicle and Mastodon

These speak different languages, so each gets a bridge into the same pages. As of
December 2026:

**Tangled and Bluesky (AT Protocol).** The closest match. People there have one
identity for all apps, and their follows, stars and vouches are public records in
their own account. Tangled keeps code, issues and push requests on servers called knots.

1. You connect your Bluesky or Tangled account in your settings. Your Cast gets
   permission for the Tangled records only, not your posts.
2. Tangled people and repos open in your Cast, at `/sam.example.com@tangled/kelp`.
3. Following, vouching and bookmarking there writes the same records that Tangled uses,
   so they show up in Tangled too. These are public, so your Cast says so first.
4. Then comments and push requests. Their pages do not describe a way to open one from
   outside, so this needs a trial first.

The other direction, repos of a Cast showing up inside Tangled, means that a Cast also
acts as a knot. That is possible in principle and a lot of work. Their formats changed
completely with 1.0 in October, so I would wait until they have settled.

**Radicle.** No accounts or central servers, only keys and copies. Public servers offer
a read-only API, so looking and bookmarking is easy. Taking part means running a Radicle
node next to the Cast, which should be an extra for admins who want it.

**Mastodon and others (ActivityPub).** Could follow a repo or person of a Cast and see
releases in their feed. Its extension for forges, ForgeFed, is unfinished, so it is not
a good base for Casts to talk to each other.

### Why not build on AT Protocol from the start?

Then every Cast would have to run the machinery of an account server, and everything
would depend on formats that others change. Its support for private data is not finished
either. Casts get a small protocol of their own, with follows and vouches shaped like
those of Tangled, so that they translate one to one.

## Order

1. Look at repos and people of other Casts, and bookmark them.
2. Follow and vouch.
3. Comment, review, fork and open push requests.
4. Tangled: connect an account, look, follow, vouch and bookmark. Then taking part.
5. Radicle, to look. Then following from Mastodon.

Signing in on another Cast with your home account can come later as an extra, for
working on a private repo there. Nothing above needs it.

## To decide

1. Casts first, then Tangled, then Radicle? *Yes. Tangled can reuse all the pages.*
2. What is a new Cast set to? *Setup asks, with "any Cast that is not blocked" chosen.
   Casts that exist already stay off until an admin turns it on.*
3. Do vouches from elsewhere show without counting? *Yes, apart from paths through people
   you vouched for yourself.*
