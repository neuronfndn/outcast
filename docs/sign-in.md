# How programs sign in

`outcast login` uses OAuth 2 against the Cast itself. No other service is
involved. The code is in [`internal/account/machines.go`](../internal/account/machines.go),
[`internal/httpd/oauth.go`](../internal/httpd/oauth.go) and [`internal/cli`](../internal/cli).

- **With a browser:** the authorization code flow with PKCE (RFC 7636, 8252). The
  answer can only go to `http://127.0.0.1:<port>`, so never to another site.
- **Without one:** the device flow (RFC 8628). The page warns that a code from
  somebody else gives them access, and shows where the request came from.
- **Saying yes** needs a passkey check in the last 10 minutes.

A signed-in machine has two secrets. The Cast stores only their hashes.

| | Lasts | Used for |
|---|---|---|
| Access token | 1 hour | Git over HTTPS, as the password |
| Refresh token | 90 days, from its last use | Getting the next pair |

Each refresh token works once. If an older one shows up after its successor was
used, somebody has a copy: the machine is signed out and its owner gets a notice.
An older one is accepted within a minute, or when the answer with the new one
never arrived.

A machine can read and push, or only read, whatever its owner can. With the
[API](api.md) it can also open push requests and comment. It cannot approve,
merge or change the account. Suspending someone stops their machines at once.

On the computer, the secrets are in the macOS keychain, in the keyring on Linux
(through `secret-tool`), or in a file that Windows encrypts for the user. Without
any of these they are in a file that only the user can read; `outcast login` says
so. Git asks `outcast credential`, which is set in `~/.gitconfig` for that Cast
only.

Other Git login helpers that speak OAuth can use the client ID `git`, without a
secret. `/.well-known/oauth-authorization-server` lists the addresses.

For containers and tests: `OUTCAST_CONFIG_DIR` moves the files, `OUTCAST_KEYCHAIN=off`
keeps secrets out of the keychain, and `BROWSER` names the browser to open.
