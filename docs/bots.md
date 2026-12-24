# Bots

A bot is an account for a program, such as a coding agent. It has an owner: a
person, or an organization whose owners manage it. Make one in your settings, or
in those of the organization. Each can have 10.

## Signing in

A bot has no password, token or passkey. Whoever manages it uses their own
sign-in and puts the name of the bot where the username goes:

    git clone https://amy-bot@cast.example.com/amy/kelp
    git clone ssh://amy-bot@cast.example.com:2222/amy/kelp

This works with `outcast login`, access tokens and SSH keys. `outcast push` in
such a clone opens the push request as the bot. To put its name on commits too:

    git config user.name amy-bot
    git config user.email amy-bot@users.noreply.cast.example.com

If the bot is suspended, deleted or not yours, Git says so. It never falls back
to your own name.

The [API](api.md) takes the name the same way, with Basic authentication.

## Teaching a coding agent

`outcast skill install` puts a skill where Claude Code (`~/.claude/skills`), and
Codex and others (`~/.agents/skills`) look. It explains push requests, stacks and
bots, and tells the agent to leave approving and merging to you. The program
renews it after an update, and `outcast skill remove` takes it away. For other
agents, `outcast skill show` prints it.

## What it can do

- Clone and push wherever its owner can, open push requests and comment. A bot of an
  organization reaches the repos of that organization only.
- It cannot change the default branch. The owner of a repo can allow it in the
  settings of the repo; required reviews hold even then.
- It cannot review, vouch, join organizations or sign in to the web pages.
- What it does counts as done by the person who owns it: they cannot approve its
  push requests. Owners of an organization can approve those of its bots.
- It shares the rate limits of whoever signed in, and suspending its owner stops it.

## What this does not protect against

The limits hold for what is done under the name of the bot. A program that has
your sign-in can leave the name out and push as you, wherever you can push. It
still cannot approve or merge, since that takes your browser, or an access token
that you made for it. `outcast login` never gives one.
Protect branches that matter with required reviews, and give a program you do not
trust an account of its own.
