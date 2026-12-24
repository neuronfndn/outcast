# Federation (proposal)

**Nothing here is built.** This is a plan to agree on first.

Federation means that people on one Cast can work with repos on another without
making a new account there.

## The first version

Amy has an account on `a.example`. Kelp is a repo on `b.example`.

1. On `b.example` Amy chooses "Sign in with another Cast" and types `amy@a.example`.
2. Her own Cast opens, checks her passkey if needed, and asks: "Let b.example know
   that you are amy@a.example?"
3. She is back on `b.example`, signed in as a **guest**, shown as `amy@a.example`.

As a guest she can fork Kelp there, push to her fork, open push requests, comment
and review. She can get access to a repo like anybody else.

Repos stay where they are. Everything about Kelp, her push request included, is on
`b.example`. Nothing has to be kept in sync, so nothing can drift apart, and a small
server does no more work than for one more user.

### What a guest cannot do

- Own repos other than forks, make organizations or bots, invite people, or be staff.
- Vouch, or have a checkmark. Vouches do not count across Casts: anyone can run a
  Cast with a thousand people who vouch for each other.
- See more than any other signed-in user. Private repos stay "not found".

An approval by a guest counts only if an owner of the repo gave them write access.

### What admins choose

Settings, Federation:

| | |
|---|---|
| **Off** | Default. Nobody signs in from elsewhere |
| **Listed Casts** | Only from the addresses in a list |
| **Any Cast** | From everywhere, except those that are blocked |

A second switch says whether people of this Cast can sign in elsewhere. Guests have
their own, smaller limits for storage and requests, and a limit for all guests of one
Cast together.

## How signing in works

It is the OAuth flow that `outcast login` uses already, between two Casts:

- `b.example` looks up the key and addresses of `a.example` over HTTPS, the way
  Outport asks for a key today. It only reaches the public internet.
- The browser goes to `a.example` with a random value. After Amy agrees, it comes
  back with a code that works once, for one minute, and only for `b.example`.
- `b.example` trades the code for a short statement, signed with the key of
  `a.example`: who this is, for which Cast, when they last used their passkey.
- `b.example` stores a new kind of identity next to passkeys, with Amy's permanent ID
  on `a.example`. Names can change hands later; IDs cannot.

`a.example` never learns what Amy does on `b.example`, and `b.example` never gets a
password, passkey, email address or anything that works on `a.example`.

Guests stay signed in for 7 days. Adding an SSH key or token takes a fresh passkey
check at home. These have an end date as well: they stop 30 days after the last
sign-in, so access ends if the home Cast suspends someone.

## When things go wrong

| | |
|---|---|
| **A home Cast is hacked** | It can pretend to be any of its own users, never those of others. An admin of `b.example` blocks the Cast, which signs all its guests out and stops their keys at once |
| **Its address is taken over** | `b.example` remembers the first key. Another key is refused until the old one has signed it, or an admin accepts it |
| **It is gone for good** | Guests can no longer sign in once their 7 days are over. While they still can, they can turn a guest account into a normal one, if `b.example` lets them join |
| **A guest misbehaves** | Staff of `b.example` suspend or report them like anyone else. That has no effect at home |
| **Someone makes a Cast to spam** | "Any Cast" is not the default, limits count for the whole Cast, and one click blocks it |

What a guest wrote stays when they leave, under `amy@a.example`.

## How it is stored

Push requests in Git name people by their ID on this Cast. A guest has one too, so
the format does not change. In a pod, guests are written as `~amy@a.example`, which
Outport already understands. `outcast-sig`, for signed changes, is not needed yet.

## Later, each as its own plan

- An inbox at home that also shows what happens to you elsewhere.
- Following people and repos on other Casts, and finding them in search.
- Copies of a repo on several Casts, in case one goes away.
- Forks at home with push requests to elsewhere. Both Casts then have to agree on
  what the push request says, which is what `outcast-sig` is for.
- Tangled, then Radicle and GitHub. They work differently, so each needs a bridge.

## To decide

1. Do repos stay on their own Cast, with guests coming to them? *I would say yes: it is
   far simpler and safer than sending push requests around.*
2. Is it off by default? *Yes. An admin should choose to let strangers in.*
3. Do vouches from other Casts count? *No, not even as a hint.*
4. Can guests have forks, which take space on the other Cast? *Yes, with a small limit.
   Without a fork they could only comment.*
