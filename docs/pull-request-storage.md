# Pull request storage

Status: approved on 2026-12-22.

Pull request data lives in the repo as Git objects. SQLite holds only an index
that can be rebuilt from them. This describes what is stored and how it compares
with Tangled and Radicle, which Outcast should bridge to later, Tangled first.

Sources read on 2026-12-22:

- Tangled core `3e5ab2b2`: `knot2/crates/knot-cob`, `knot-cobs`, `knot-record`,
  `lexicons/org/tangled/{review,track,feed}`
- Radicle heartwood `4802e2b0`: `crates/radicle-cob`, `crates/radicle/src/cob`

## Objects

There are two kinds of object: `pull` and `stack`. Each is a chain of commits,
one commit per change, and has one ref:

    refs/outcast/cobs/pull/<id>
    refs/outcast/cobs/stack/<id>

`<id>` is the ID of the object's first commit. Clients cannot see or push these
refs. Only the server writes them, always with the expected old value.

A change commit looks like this:

    tree
      manifest      {"type":"pull","version":1}
      0, 1, ...     one JSON action each, applied in order
    parents         the previous change, then any code commits to keep
    headers
      outcast-prev  ID of the previous change (absent on the first)
      outcast-actor ID of the user on this Cast
      outcast-repo  ID of the repo
      outcast-from  the Cast it came from with Outport, such as cast.example.com
    author, committer: "Outcast" and the time of the change

- Code commits are parents so that Git never garbage-collects an old revision,
  even after a force push. `outcast-prev` says which parent is the history, so
  a code commit made to look like a change cannot be mistaken for one.
- Users are stored by ID, not name or email. Names come from SQLite.
- Someone from another Cast is stored as `~sam@cast.example.com`, or with `?` in
  place of `~` if that Cast did not confirm it. Neither can be the ID of a user.
- A reader that meets an unknown version or action shows the pull request
  read-only instead of guessing.

## Actions on a pull request

| Action | Fields |
| --- | --- |
| `open` | number, title, body, target branch, source branch, ID of the source repo if it is another one, change ID if any |
| `revision` | base, head, how it was matched to the previous one, ID of the push that brought it |
| `edit` | title, body, target branch |
| `comment` | revision, body, reply to, location |
| `comment.edit`, `comment.delete` | comment, body |
| `review` | revision, `approve` or `request-changes`, body |
| `assign`, `request` | the IDs of everyone who is assigned, or still asked for a review, from now on. `request` has the reason `owners` if CODEOWNERS asked |
| `state` | `open` or `closed`, reason |
| `merge` | revision, method, resulting commit |

A location is the exact commit, path, side and line range the comment was
written on. It never changes. Where the comment belongs in a newer revision, or
that it is outdated, is computed and cached, not stored.

The first change holds `open` and `revision` together, so a pull request never
exists without code.

## Stacks

Each change in a stack is its own pull request. Its base is the commit below it.
The `stack` object records the order, bottom first, for every submission:

    {"type":"arrange","target":"main","source":"topic","entries":[
      {"changeId":"...","pull":"<id>","commit":"..."}, ...],
     "dropped":["<pull id>"],"merged":["<pull id>"]}

One submission updates the stack and all its pull requests in a single Git ref
transaction: all of it lands or none.

Changes are matched only by change ID: the `change-id` header, or else the
`Change-Id:` trailer.

| Case | Result |
| --- | --- |
| Reordered | Same pull requests, new order |
| Inserted | New pull request |
| Dropped, or squashed into another | Its pull request closes with that reason and keeps its comments. It reopens if the ID comes back |
| Two commits with one ID | Submission refused, naming both commits |
| One commit naming two IDs, as a careless squash leaves behind | Submission refused, naming the commit |
| No ID | Submission refused, with a pointer to the `commit-msg` hook |
| ID already merged, or in another open stack | Submission refused, naming that pull request |

## From a fork

A source branch can be in another repo of the same family (`sourceRepo`). Before
a change names a commit, the commit is copied into the target repo, so a pull
request does not need its fork any more and survives it. A push to the fork is
applied only if whoever pushed can see the target.

A merge never moves a branch in a fork. The rest of a partly merged stack stays
on its old commits until its author rebases.

Change IDs only have to be unique among open stacks from the same repo.

## Ordinary pull requests

Ordinary pull requests need no change IDs and can hold many commits.

## Signatures

Nothing is signed yet. A reserved `outcast-sig` header will hold a signature over
the tree, repo, object, previous change, code parents, actor and time. This is
wider than Radicle's signature, which covers only the tree, and close to
Tangled's, which also covers home, parents, author and time. It stops a signed
change from being replayed in another repo or pull request. Older unsigned
changes keep their IDs and can be vouched for by a later signed change.

## Compared with Tangled and Radicle

| | Outcast | Tangled | Radicle |
| --- | --- | --- | --- |
| Ref | `refs/outcast/cobs/<type>/<id>` | `refs/cobs/<type>/<id>` | `refs/cobs/<type>/<id>` in a namespace per peer |
| Object ID | first commit | first commit | first commit |
| Contents | `manifest` and numbered JSON actions | `payload` and `record`, both DAG-CBOR | `manifest` and numbered JSON actions |
| One pull request | one object | a ticket, plus one object per patch and per comment | one object |
| Revision | base and head | `review.patch`: base and head | `revision`: base and head |
| Line of a comment | stored | no field; a comment can name only a commit | stored: commit, path, old and new range |
| Review | approve, request changes | `commented`, `approved`, `changes-required`, `dismissed`, in a schema marked "unspecced" | accept, reject |
| Stack | own object | none found in its schemas; its web app can narrow an interdiff by `change-id` | none found in its patch code |
| Author | user ID on this Cast | knot key signs; the account's DID is in the payload | signing key |
| Signature | reserved | required, `cob-sig` header | required, `gpgsig` header |

**Bridge to Tangled.** `open`, `edit` and `state` become a `track.ticket`,
`revision` a `review.patch`, and `comment` a `feed.comment`. Lines and stacks have
no field there, so they would go into the text as links. Reviews should wait
until that schema settles. The bridge must encode records again and sign them.

**Bridge to Radicle.** Most actions map one to one. The user needs a Radicle key.

**Why not store Tangled's format directly?** It needs signing keys and network
identities, which are out of scope now. It uses one ref per comment, which is
slow for weak servers. Its schemas are also still changing. The separate ref prefix keeps our
unsigned objects from being taken for theirs.

## Limits

- **Deleting a comment hides it but does not erase it.** The text stays in Git,
  and someone who can read the repo and knows the object's ID could fetch it.
  Real erasure needs history to be rewritten and is not part of this version.
- Titles are limited to 256 characters, bodies to 64 KB and pull requests to
  10,000 changes.
- History is a single line per object. Merging changes made on several servers
  would need more than one `outcast-prev`, which the format allows.

## Landing from another Cast

[Outport](outport.md) writes every change again, because the IDs of users and the
repo differ. Only known actions with valid fields are copied; assignments and
requests for reviews are dropped, and a fork that a change came from becomes
`gone`. The changes, and so the push requests, get new IDs; their numbers stay.
A push request that makes no sense is left out, and the server log says so.

## Crashes and rebuilding

Git is written first, then SQLite. If the server stops in between, the repair job
compares each ref with the last commit indexed and replays what is missing. A
full rebuild reads all refs under `refs/outcast/cobs`. Pull request numbers are in
the `open` action, so they survive it.
