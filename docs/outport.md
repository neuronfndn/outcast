# Outport

Everything you have on a Cast fits in one file, a pod. Take it to another Cast,
or keep it in case yours disappears.

## Packing

- In the browser: Settings, Outport, "Download pod". It asks for your passkey
  first if you have not used it recently.
- With the outcast program, which uses the sign-in it already has:

      outcast outport pack
      outcast outport check cast.example.com-amy.pod

- By itself: `outcast outport auto on` saves a pod in the folder "Outcast pods"
  in your home folder. It is renewed at most once a day, when you use Git over
  HTTPS with that Cast, and only if something changed. If the new one lacks a
  repo that the last one had, or is much smaller, the last one is kept next to
  it. Clones over SSH do not start it.

A pod has your own repos and those of organizations that you are an owner of,
with their push requests, comments and reviews; your profile, picture, showcase
and bookmarks; and your public SSH keys. It has no passkeys, tokens or email
address. Private repos are in it, so keep it where nobody else can read it.

## Landing

On the other Cast, go to Settings, Outport, "Land a pod", and choose what to
bring. Repos can get another name or owner. A pod stays there for a week or
until you remove it.

What others wrote keeps their name and the Cast it comes from, such as "sam from
cast.example.com". They are not the sam of this Cast: nothing links to that
profile, and nobody here is told about old mentions. What you wrote yourself is
yours again. Old approvals are shown but do not count.

These stay behind:

- vouches, checkmarks, bots, collaborators and the members of organizations
- the settings of repos, such as required reviews
- who a push request was assigned to, and whose review was asked for
- security advisories
- the link between a fork and its original
- text that a moderator took down. The new Cast does not show it, but the pod
  still has it, like comments that were deleted

## Whether a pod is genuine

Each Cast signs its pods, and shows its public key at `/-/outport/key`. On
arrival the new Cast asks the old one for that key over HTTPS. If it differs, the
pod is refused. If the old Cast does not answer, or if this Cast does not allow
imports, the pod can land, but names in it are marked as not confirmed: someone
could have made it up. A signature says that the old Cast made the pod, not that
what is in it is true.

## The format

A pod is a zip file without compression, with these entries in this order:

| Entry | Contents |
| --- | --- |
| `repos/N.bundle` | A Git bundle (version 2) with all refs of a repo, also `refs/outcast/cobs/`. Missing for empty repos. |
| `pod.json` | Everything else: version, address and public key of the Cast, user, and a list of repos with the size and SHA-256 hash of their bundles |
| `pod.sig` | Ed25519 signature of `outcast pod 1`, a newline, and `pod.json` |

So even without Outcast you can get your code back:

    unzip my.pod
    git clone repos/0.bundle

The types are in [internal/pod](../internal/pod/pod.go). [How push requests are
stored](pull-request-storage.md) describes the refs, and what landing changes in
them.
