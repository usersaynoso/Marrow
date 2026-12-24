# Security

This page says how Marrow protects an installation, and what it leaves to you.

## Sign-in

- **Passwords** are stored as Argon2id hashes. Sign-in attempts are rate limited per address and per account.
- **Two-factor** codes (TOTP) can be turned on per user.
- **OpenID Connect** lets an identity provider handle sign-in. An account is tied to the provider's subject, not its email address, so changing an email at the provider cannot take over someone else's account.
- **Reverse-proxy header sign-in** trusts a user name header, but only from proxies on the trusted list.
- **Home network trust** skips sign-in for private addresses. It is off by default. A request that arrives with forwarding headers is never treated as local unless it came from a trusted proxy, so traffic through a tunnel or proxy always has to sign in.
- **Sessions** are random tokens stored hashed. Signing out, a password change and `marrowctl auth reset` end them.
- **Locked out?** `marrowctl auth reset` on the server resets the admin account.

The first-run wizard only answers from the same machine, or with `MARROW_SETUP_TOKEN`.

## Roles

| Role | Can |
| --- | --- |
| Viewer | Browse the library and play. |
| Requester | Also ask for titles. |
| Editor | Also add, change and remove titles, search, and manage the queue. |
| Admin | Everything, including settings, users, storage and file deletion in bulk. |

API keys carry a scope (`read`, `request` or `admin`) and are capped by their owner's role.

## Cross-site requests

Every request that changes something needs a header that a web page on another site cannot send, unless it is signed with an API key. Marrow sends no cross-origin permissions, sets a content security policy, and refuses to be framed by other sites.

## Secrets at rest

Passwords, tokens and API keys for indexers, download clients, storage, media servers, notifications, the tunnel and each person's Trakt connection are encrypted in the database. Each value is sealed with its own random key (AES-256-GCM), and that key is sealed with the master key.

The interface never shows a stored secret again: it shows a mask, and saving a form with the mask left in place keeps the stored value. Secrets are removed from logs and from the support bundle.

Remote storage can also encrypt file contents, so a storage provider holds only ciphertext. File names are not encrypted.

## Outbound requests

Marrow makes requests to addresses you give it (indexers, clients, webhooks, tiles) and addresses found in what those return. Every outbound connection is checked when it is made, after the name has been resolved, so a hostname cannot point somewhere it should not:

- Requests to services you configure on your own network may reach private addresses, but never cloud metadata or other link-local addresses.
- Requests to the internet at large (release downloads, posters, list feeds, FlareSolverr results) may not reach private addresses at all.
- Redirects are checked the same way, and proxy settings in the environment are ignored.
- SFTP connections go through the same check.

## Rate limits

The API is rate limited per address, sign-in more tightly, and the public calendar feed on its own. Limits use the real client address, taken from forwarding headers only when the request came from a trusted proxy.

## Remote access

The built-in tunnel runs `cloudflared` as a child process. The tunnel token is handed to it through its environment, never on the command line where other users of the machine could read it. If the tunnel stays down, Marrow can notify you.

Opening Marrow to the internet makes every account reachable from anywhere. Before you do: give every account a strong password, turn on two-factor for admins, and consider putting Cloudflare Access in front.

## The calendar feed

Calendar apps cannot sign in, so the iCal feed is protected by a long random token in its address. It reveals titles and dates only. If the address leaks, an admin can replace it, which stops the old one working.

## Files

Paths that come from releases and archives are cleaned before use, so a download cannot write outside the library. Deleting goes through the trash first. Bulk file deletion needs the admin role.

## Reporting a problem

Please report security problems privately to the maintainer through GitHub's security advisories for the repository, not in a public issue.
