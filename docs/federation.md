# Federation

**Built so far:** everything between Casts, and on Tangled looking, searching, starring,
following, vouching and push requests. These are steps 1 to 4 of the [order](#order).

Your own Cast is where you see everything. You open repos and people of other Casts
there, in the same pages, with your own account. You never sign in anywhere else.
The Casts talk to each other in the background.

## What you can do

Say you are `amy` on `a.example`, and Sam has a repo on `b.example`. On your Cast it is
at `a.example/sam@b.example/kelp`. Pasting its normal address in the search works too.
Typing only `kelp` finds it as well, once your Cast knows `b.example`.

| | |
|---|---|
| **Look** | Code, blame, commits, branches, push requests, stacks, releases, published security advisories, profiles |
| **Search** | Repos and people, and the code of one repo |
| **Bookmark** | Next to your other bookmarks |
| **Follow** | People and repos. What they do shows up on your home page |
| **Vouch** | For people anywhere. It shows on their profile, with your Cast's name |
| **Comment and review** | From your Cast. It appears on theirs as `amy@a.example` |
| **Fork** | The fork is on your Cast |
| **Open a push request** | From your fork to their repo |

Answers, mentions and merges arrive in your normal inbox.

Owners decide per repo whether people from other Casts may take part. It is on at first,
under **Other Casts** in the settings of the repo. There they can also block one person
or a whole Cast, from all of their repos at once.

## How it works

Every repo has one home, the Cast that it is on. That Cast has the last word on what is
in it and who may do what. This is what keeps two servers from disagreeing.

- **Looking:** your Cast asks the other one through the [API](api.md), which exists
  already, and shows the answer in its own pages. It keeps a copy for a short time. It
  asks only when somebody looks, so a small server does not have to store the world.
- **Searching:** each Cast publishes a list of its public repos and people. Yours keeps
  a copy of the lists of the Casts it knows and asks for new ones every six hours. It
  gets to know a Cast when somebody opens something there, or when an admin lists it.
  Names that match exactly come first. Among equal ones it is your own repos, then
  those you bookmarked or whose owner you vouch for, then the rest of your Cast, then
  other Casts. Jumping straight to the most likely one could come later.
- **Following:** your Cast asks the other one every 15 minutes what Sam did in public.
  It does not say who wants to know, and no Cast keeps lists of followers. The price is
  that news can be that late.
- **Vouching:** your Cast sends a signed note, and tries again for about three days if
  the other one does not answer. Taking a vouch back works the same way.
- **Doing something:** your Cast sends a signed note, such as "amy comments this on
  push request 5". The other Cast checks the signature and its own rules, and says yes
  or no right away. If it cannot be reached, nothing is written and you can try again.
- **Push requests:** the note says where your fork is. The other Cast asks yours which
  commit the branch is at, fetches the commits like an import, and keeps its own copy of
  them. When you push to the branch again, your Cast tells it so.
- **News:** the other Cast sends a note about answers, reviews and merges to the Casts of
  those who take part. It waits and tries again if one is away.

Each Cast signs with the key that it has for Outport. Notes name people by username,
which is safe because a username never changes and is never given to someone else.

### Notes

A note is a `POST` to `/-/api/v1/notes`. This one vouches for someone:

```json
{"type": "vouch", "from": "a.example", "to": "b.example", "sent": 1798106400,
 "by": "amy", "for": "sam", "on": true, "changed": 1798106400}
```

`Outcast-Signature` has the Ed25519 signature, in Base64, of `outcast note 1`, a line
break and the body. The public key is at `/-/outport/key` of the Cast in `from`. A note
is refused if it is for another Cast, was sent more than 10 minutes ago, or comes from a
Cast that is blocked. Of two about the same people, the one with the higher `changed`
counts, so an old one cannot be replayed.

Taking part in a push request has `type` `pull`, an `id` that is used only once, `by`,
`repo` and what to `do`:

| `do` | With |
|---|---|
| `open`, `open-stack` | `fork`, `source`, `target`, `title`, `body`. The answer has the `number` |
| `comment` | `number`, `body`, `reply_to`, or for lines `revision`, `path`, `side`, `start`, `end` |
| `comment-edit`, `comment-delete` | `number`, `comment`, `body` |
| `review` | `number`, `verdict`, `body`, `head` |
| `edit`, `close`, `reopen` | `number`, `title`, `body`, `target` |
| `pushed` | `number`. The source branch has new commits |

`news` goes the other way: `for`, `repo`, `number`, `title`, `state`, `what` happened and
`actor`. It counts only for someone who takes part in that push request.

A refused note gets a status and `{"error": "…"}`: 422 for what does not fit, 403 for what
the person may not do, 404 if there is nothing like it, 429 for too many.

### What does not work across Casts

- Private repos and private security reports. Only what is public leaves a Cast. Report
  a problem opens on the Cast of the repo.
- Merging, or pushing to a repo on another Cast. Approvals from elsewhere are shown but
  do not count towards required ones.
- Asking for reviews, assigning people and other things that need write access.
- Reporting to the staff. It goes to those of the Cast that the repo is on, there. They can
  hide what someone from elsewhere wrote, and block the Cast.
- Searching Casts that yours has never met.

## Trust and abuse

- A vouch from another Cast is shown apart from local ones and is never added to a
  total, since anyone can run a Cast with a thousand fake people. What counts is the
  path from you: "Bob, whom you vouched for, vouches for Sam".
- The person it is about can hide a vouch from another Cast on their profile. At most 200
  from one Cast are kept for each person, and 2,000 from all.
- Distrust stays on your Cast, is not sent to anyone, and is only for people on it.
- Everything from another Cast is treated as hostile: cleaned like a comment by a
  stranger, limited in size and time, and never fetched from a private network.
  Pictures come through your Cast, so other servers do not see who looks.
- Pages from other Casts are only for people who are signed in, and hidden from search
  engines. Otherwise your Cast could be used to show anything under your name.
- A hacked Cast can speak for its own people, never for those of others. Admins can
  block a Cast, which hides everything from it, and repo owners can block a person or
  a whole Cast.
- One person can do 30 things at once and then one every 10 seconds, and open 10 push
  requests and then one every 5 minutes. There are limits for each Cast as well.
- Your Cast remembers the key that another one first signed with. If it comes back with
  a different one, its notes are refused until an admin accepts the new key under
  **Other Casts**. Reading it goes on, as that relies on its HTTPS certificate.
- If a Cast is gone, its pages are gone. What its people wrote elsewhere stays, and so
  do forks. Somebody who moves with Outport can be found again, if the old Cast
  confirmed the move.

Admins choose under **Other Casts**: **none**, **only those on a list**, or **any that is
not blocked**. The setup of a new Cast asks, and suggests any. Casts from before 0.1.2
stay off until an admin turns it on. While it is off, the Cast does not publish its list.

## Tangled, Bluesky, Radicle and Mastodon

These speak different languages, so each gets a bridge into the same pages. As of
December 2026:

**Tangled and Bluesky (AT Protocol).** The closest match. People there have one
identity for all apps, and their follows, stars and vouches are public records in
their own account. Tangled keeps code, issues and push requests on servers called knots.

1. You connect the account you have in your settings, from Bluesky, Tangled or a server
   of your own. Your provider asks you to approve it, and your Cast never sees the
   password. *Built.* This proves that the account is yours, and your profile shows it.
   Alone it gives the Cast no access, only a copy of its name and picture for your
   settings.
2. Tangled people and repos open in your Cast, at `/sam.example.com@tangled/kelp`.
   *Built.*
3. Following, vouching and bookmarking there writes the same records that Tangled uses,
   so they show up in Tangled too. These are public, so your Cast says so first. The
   first time, your provider asks you to allow exactly these records and not your posts.
   *Built,* and tried against a pretend provider only so far.
4. Then comments and push requests. *Built,* and also tried against a pretend server only.

**Casts do not host accounts for AT Protocol.** Whoever runs an account server (PDS)
holds the whole online identity of people, so a small Cast that loses its disk would
take their Bluesky account with it. It is also one more service to run, on servers that
are often weak. An admin who wants one can run the official one beside the Cast and
connect accounts from there like any other.

- Connecting is optional. People still sign in to their Cast with a passkey.
- Each Cast asks for permission by itself, so there is no central Outcast server. It
  needs a public HTTPS address for that.
- A name counts only while it leads to the account and the account names it. The Cast
  looks once a day, because someone else can get a name that was given up.
- An account belongs to one person on a Cast, and each person has one.
- What a Cast stores to act for someone is encrypted, and goes when they disconnect. The
  key is the file `atproto.key` in the data folder. Backups leave it out, so a stolen
  backup cannot write to anyone's account. After a restore, people allow it once more.
- Everything written to a connected account is public. The Cast says so first, and never
  writes anything about private repos.

**How looking at Tangled works.** Its public index (`api.tangled.org`) knows people,
repos and names, and the knot of a repo has the code. Your Cast asks them when somebody
looks, without saying who, and keeps answers for a minute. It checks everything that they
say, and builds the diffs itself. A few things stay on Tangled and get a link: the changes
of a first commit, very large ones, and commits far back. Words go to Tangled only when
someone chooses to search there. News comes from its public feed every five minutes, and
the Cast picks what its people follow by itself, so Tangled does not learn whom that is.
Names are the handles of people; if one changes, its pages move along.

**How taking part on Tangled works.** Push requests and comments are in the account of the
repo, on its knot. For each one, your Cast asks your account server for a token that is
good for one kind of change on that knot and for five minutes. The repo itself has to name
the same knot as the index does, or no token is sent. Your account then gets a note that
the comment is yours, but only when the knot stored exactly what you wrote.

**How a push request gets to Tangled.** You work in a public fork on your Cast. When you
open a push request, your Cast looks for a fork of the same repo in your account on
Tangled, or makes one, first on the knot of the original and else on the public one. It
pushes your branch there with a token that is good for that fork and five minutes, and
then opens the push request. If any step fails, no half push request is left. Later pushes to the
branch follow within seconds, or after a while if a server is down. A branch there that has
commits your Cast does not know is never replaced. Only the person who opened the push
request sends anything, and only while they can still push to a fork that is public.

**News from Tangled.** Tangled does not tell your Cast about answers. It looks at push
requests that someone here opened or commented on about every 15 minutes, 20 a minute at
most, and stops two weeks after the last news of closed ones.

Follows, stars and vouches that someone makes on Tangled itself are copied here too. When
someone has denounced a person there, a vouch here does not replace it.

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

1. Look at repos and people of other Casts, bookmark and search them. **Done.**
2. Follow and vouch. **Done.**
3. Comment, review, fork and open push requests. **Done.**
4. Tangled: connect an account, look, follow, vouch and star. **Done**, and so are
   push requests: reading, commenting, and opening them from a fork.
5. Radicle, to look. Then following from Mastodon.

Signing in on another Cast with your home account can come later as an extra, for
working on a private repo there. Nothing above needs it.

## To decide

1. Casts first, then Tangled, then Radicle? *Yes. Tangled can reuse all the pages.*
2. What is a new Cast set to? *Setup asks, with "any Cast that is not blocked" chosen.
   Casts that exist already stay off until an admin turns it on.*
3. Do vouches from elsewhere show without counting? *Yes, apart from paths through people
   you vouched for yourself.*
4. Host accounts for AT Protocol, or connect existing ones? *Connect existing ones.*
