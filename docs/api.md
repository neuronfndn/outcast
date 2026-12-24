# API

JSON over HTTPS, at `https://cast.example.com/-/api/v1`. It follows the same rules
as the web pages: what you cannot see there is `404` here.

    curl -H "Authorization: Bearer $TOKEN" https://cast.example.com/-/api/v1/user

Public repos can be read without a token. Everything else takes an access token
from your settings:

| Token | Scope | Can |
|---|---|---|
| Read | `repo:read` | read |
| Read and report checks | `checks:write` | read, and report checks where you can write |
| Read and write | `repo:write` | also push, open and edit push requests, comment, publish releases |
| Read, write, approve and merge | `repo:merge` | also approve and merge |

The token of `outcast login` works too, and never approves or merges. To act as one
of your [bots](bots.md), use Basic authentication with its name as the username and
your token as the password.

## Requests

Send JSON objects, up to 256 KB. A field that does not exist is an error. Answers
can get new fields at any time; none will be renamed or taken away in `v1`.

Errors look like `{"error": "Not found."}`:

| Status | Means |
|---|---|
| 401 | The token is missing or wrong |
| 403 | You, or this token, may not do that |
| 404 | It does not exist, or you may not know that it does |
| 422 | Something in the request is wrong; the text says what |
| 429 | Too many requests; wait for `Retry-After` seconds |

You can send 5 requests a second, with bursts of 300. Changes are limited to one
every 2 seconds, with bursts of 60. Without a token it is two a second, with
bursts of 120.

## Addresses

The first five stand alone. All others start with `/repos/{owner}/{repo}`.

| | |
|---|---|
| `GET /user` | Whose token this is |
| `GET /repos` | Repos you own or work on |
| `GET /users/{name}` | A profile with its public repos |
| `GET /cast` | The name and address of this Cast |
| `GET /directory?page=` | All public repos and people, 500 at a time. Only if the Cast is open to [others](federation.md) |
| `GET /news?about=sam&about=sam/kelp` | What people did in public, or what happened in public repos, in the last 14 days. Up to 50 names. Only if the Cast is open to others |
| `POST /notes` | For other Casts, which sign what they send. See [federation](federation.md#notes) |
| `GET` | The repo, its default branch and your access |
| `GET /branches` | Up to 500 with their newest commits, the default one first |
| `GET /files/{branch}/{path}` | A folder, or a file with its text. `?around=1` adds what a page around it needs |
| `GET /commits?branch=&page=` | 50 at a time |
| `GET /commits/{id}` | With what it changed. Only commits on a branch or tag |
| `GET /commits/{id}/checks` | |
| `POST /commits/{id}/checks` | `name`, `state`, `summary`, `url` |
| `GET /pulls?state=&before=` | `open` or `closed`, 50 at a time, below the number `before`. With `review` (`waiting`, `approved` or `changes`), `comments`, `stack_place` and `stack_size` |
| `POST /pulls` | `source`, `target`, `title`, `body`, `fork`, `stack` |
| `GET /pulls/{number}` | With commits, checks, reviews and comments, and what a merge still needs. `?view=1` adds what a page about it needs |
| `PATCH /pulls/{number}` | `title`, `body`, `target`, `state` (`open` or `closed`) |
| `GET /pulls/{number}/files?revision=&from=` | The changes of a revision, or since an older one |
| `GET /pulls/{number}/commits/{id}` | One of its commits |
| `GET /stacks` | The open ones |
| `GET /blame/{branch}/{path}` | Which commit last changed which lines |
| `GET /search?q=&branch=` | Files and code of one branch |
| `GET /advisories`, `GET /advisories/{id}` | Published ones |
| `POST /pulls/{number}/comments` | `body`, `reply_to`, or for lines `revision`, `path`, `side`, `start`, `end` |
| `POST /pulls/{number}/reviews` | `verdict` (`approve` or `request-changes`), `body`, `head` |
| `POST /pulls/{number}/merge` | `method` (`merge`, `squash` or `rebase`), `head`, `above` |
| `GET /releases`, `GET /releases/{id}` | Drafts only for people who can write |
| `POST /releases` | `tag`, `target`, `title`, `notes`, `early`, `draft` |
| `POST /releases/{id}/files?name=` | The body is the file |
| `GET /releases/{id}/files/{file}/{name}` | The file |

`fork` is the full name of the repo that `source` is in, if it is another one.
`stack` opens one push request for each commit. `head` is the commit you looked at:
if there is a newer one, nothing happens.

Settings, members, webhooks and new repos are not part of the API.

## Checks

A check is what a program such as CI says about a commit:

    curl -H "Authorization: Bearer $TOKEN" \
      -d '{"name": "test", "state": "passed", "summary": "212 tests", "url": "https://ci.example.com/42"}' \
      https://cast.example.com/-/api/v1/repos/amy/kelp/commits/$COMMIT/checks

The state is `running`, `passed` or `failed`. Reporting the same name again replaces
it. A commit can have 50 checks, and they are forgotten 180 days after their last report.

In the settings of a repo, a protected branch can name checks that have to pass. They
belong to one commit, so a push, or moving a stack, asks for them again. In a stack,
everything below has to pass, too.

- Anyone who can write to the repo can report any check. The name of whose token it
  was stands next to it.
- Outcast does not run anything itself. If your CI does, treat code from forks as
  hostile: never give it a token or other secrets.

## Webhooks

In the settings of a repo, its owners can add addresses to tell about pushes, push
requests, reviews, comments, releases and checks. The Cast sends a `POST` for each:

    {
      "type": "pull.opened",
      "timestamp": "2027-01-05T09:30:00Z",
      "data": {"repo": {...}, "actor": "amy", "pull": {...}}
    }

`type` is `push`, `pull.opened`, `pull.edited`, `pull.pushed`, `pull.merged`,
`pull.closed`, `pull.reopened`, `pull.review_requested`, `pull.assigned`,
`review.approved`, `review.changes_requested`, `comment.created`,
`release.published`, `check.changed` or `test`. `data` has the same objects as the
API, as they are when it is written: `refs` for a push, and `pull`, `review`,
`comment`, `release` or `check`. Long texts are cut, and then `more` is `true`.

**Check the signature**, or anyone can pretend to be your Cast. It follows
[Standard Webhooks](https://www.standardwebhooks.com), which has libraries for most
languages. By hand: take the part of the secret after `whsec_` and decode it from
Base64. Use it as the key for HMAC-SHA256 over `{Webhook-Id}.{Webhook-Timestamp}.{body}`.
`Webhook-Signature` is `v1,` and the result in Base64. Refuse old timestamps.

Answer with any `2xx` within 10 seconds, and do slow work afterwards. Otherwise the
Cast tries again after 10 seconds, and then less and less often for about a day. The
same message always has the same `Webhook-Id`, and can come twice or out of order. An
address that fails for 3 days, or answers `410`, is paused.

Addresses need `https://` on the usual port and cannot be on a private network.
Whoever runs the Cast can allow some networks, see [install.md](install.md).
