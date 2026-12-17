# Installation and setup

Run one mindflow instance per database. The application serves HTTP on port 8080; browsers should reach it through your HTTPS reverse proxy or Cloudflare Tunnel. All persistent data, including images, lives in `/data`.

## Docker Compose

Use the Compose example in the [README](../../README.md#installation) for a prebuilt image. From a source checkout you can build and start the supplied deployment:

```sh
docker compose -f deploy/compose.yaml up --build -d
docker compose -f deploy/compose.yaml logs mindflow
```

The image defaults to UID/GID `10001:10001` in `scratch`, with a read-only root filesystem, a writable data volume, and temporary `/tmp`. The TrueNAS configuration overrides the user to `568:568` (`apps`). Its health check is built into the application. Use a version tag or digest for stable deployments; `neokil/mindflow:latest` follows stable GitHub releases. Images are published after release verification succeeds, not on branch or tag pushes. A release tag such as `v1.2.0` publishes the image tag `1.2.0`; prereleases do not move `latest`.

## HTTPS and network configuration

Route your public hostname to the service's private HTTP address. Do not expose the upstream port directly to the internet. If the tunnel runs in another container, `localhost` refers to that container; connect it through a suitable private Docker network or host address.

Bypass proxy caching for `/api/*`, including protected images and events. Verify that server-sent events stream through your proxy; polling provides a fallback. Public URLs and secure cookies require HTTPS in production. `MINDFLOW_DEV=1` permits local HTTP for development and should remain unset on an exposed installation.

| Environment variable | Default | Meaning |
| --- | --- | --- |
| `MINDFLOW_ADDR` | `:8080` | HTTP bind address. |
| `MINDFLOW_DATA` | `data`; `/data` in the container | Persistent data directory. |
| `MINDFLOW_DEV` | Unset | Enable local HTTP development mode when set to `1`. |

The public application URL comes from setup. Forwarded headers are not trusted for authentication or client-IP limits; users behind one tunnel share the application's authentication rate limit. Configure edge limits as appropriate.

## TrueNAS Apps

1. Create a local dataset, such as `/mnt/Pool1/Apps/Mindflow`, and grant UID/GID `568:568` read/write and traversal permissions. Do not host the SQLite database on SMB/NFS.
2. Edit [the TrueNAS YAML](../../deploy/truenas.yaml), choosing an image tag, dataset path, and host port.
3. In **Apps → Discover Apps → three-dot menu → Custom App → Install via YAML**, paste the edited configuration.
4. Watch the `migrate` service: it must finish with exit code 0 before `mindflow` starts. A completed migration container is expected to remain stopped. Read the `mindflow` log for the first-run setup credential, route your HTTPS hostname, and complete setup.
5. Verify login, email, saving across restart, and dataset snapshot/restore on your installation.

The TrueNAS YAML uses a one-shot `migrate` service with `depends_on: condition: service_completed_successfully`. It runs the image's `migrate` command with the same data mount and UID/GID as the server. It has no network access, published port, or HTTP health check. The server also checks pending migrations on startup, so ordinary container restarts remain safe.

The YAML also defines a top-level `x-portals` entry for **Web UI** at `http://<TrueNAS-address>:30098/`. TrueNAS replaces the `0.0.0.0` placeholder with its address. This is portal metadata, separate from Docker's port mapping. Keep its port synchronized with the published host port.

Portal support and refresh behavior depend on your TrueNAS release. An existing YAML app may not gain the button when its configuration is edited. If it is absent, use a browser bookmark; do not recreate the app solely to add a shortcut without first protecting its data.

The direct portal uses HTTP to match the mapped service. For normal production sign-in through your reverse proxy or Cloudflare Tunnel, use the configured public HTTPS origin instead; you can set that hostname, scheme, and port in `x-portals`.

`MINDFLOW_DATA` is a directory, not a database filename. With `/data`, the app creates `/data/mindflow.sqlite` automatically; do not create an empty database file manually. Both containers need write access to the dataset and its SQLite/WAL files. The supplied `create_host_path: false` deliberately requires the host directory to exist. A migration service cannot fix a missing mount, read-only dataset, or insufficient TrueNAS ACL permissions. Grant UID/GID `568:568` access through the dataset permissions/ACL editor, including traversal where needed, while retaining your existing ACL entries.

Images are built for Linux amd64 and arm64. Use the appropriate architecture for your server.

## Initial setup and email

The server logs a random setup credential while its database is uninitialized. Copy it into the setup screen, then enter the first administrator's email/password, the exact public HTTPS origin, and SMTP settings. The public URL must have no extra path, query, or fragment. The setup credential changes on restart until setup completes; treat log access as operator access.

SMTP requires certificate-verified implicit TLS or STARTTLS. Common provider ports are 465 and 587 respectively; use your provider's actual settings and a permitted sender address. Send a test email to confirm delivery. The app does not configure DNS or the email provider for you.

## Accounts and administration

Administrators invite accounts by email; there is no public registration. They can resend invitations, send password resets, change roles, deactivate/reactivate users, and delete accounts. At least one active administrator must remain. Administration does not grant access to other users' workspaces. Deleting an account permanently removes its owned workspaces and related account data.

Passwords contain 8–128 characters. Setup, invitation acceptance, and reset screens offer a locally generated 10–15-character password suggestion made from two or three random words and punctuation. Invitations expire after seven days, reset links after one hour, and sessions after 30 days unless revoked earlier. Resending a link supersedes the old one. Email is queued and retried; user management shows delivery failures. Fix SMTP settings and resend if delivery has failed permanently. A blank SMTP password during settings updates retains the stored secret.

Continue with [Using mindflow](using-mindflow.md), [Operations](operations.md), and the [security policy](../SECURITY.md).

## OpenID Connect

Administrators can add one OpenID Connect provider under **Administration → OIDC**. Turn on **Enable OpenID Connect sign-in**, register the redirect URI shown there at your provider as a confidential client (authorization code flow with PKCE), and enter the issuer URL, client ID and client secret. The issuer must match what the provider publishes exactly, including any trailing slash, and use HTTPS. Saving checks that the provider is reachable from the server.

mindflow requests the `openid`, `profile` and `email` scopes, plus `groups` when an administrator group is set. It reads the ID token and the userinfo endpoint.

**Accounts.** Everyone your provider lets through can sign in, so restrict access to the client at the provider. On the first sign-in, an identity is matched to the account with the same email address, which also activates a pending invitation; otherwise a new account is created. Both require the provider to report `email_verified`. Later sign-ins use the provider's user ID, so a changed email does not create a second account. Users can also link a provider account with a different email from **Your profile**. Deactivated accounts stay blocked. A deleted account, including one removed for inactivity, is created again at the next provider sign-in unless you also remove access at the provider.

**Roles.** With an empty **Administrator group**, new accounts are normal users and you manage roles in mindflow. With a group name, each provider sign-in sets the role from group membership, overriding manual changes. A missing groups claim counts as no groups. The last active administrator is never demoted.

**Disabling passwords.** Both methods work by default. **Disable password sign-in** also turns off invitations and password resets. Existing sessions stay signed in. If the provider fails, use the [server recovery commands](operations.md#identity-provider-recovery). Accounts created through the provider have no password; if passwords are enabled, they can set one with **Forgot password?**.

### Authelia

```yaml
identity_providers:
  oidc:
    clients:
      - client_id: mindflow
        client_secret: "<hash from: authelia crypto hash generate pbkdf2 --random>"
        redirect_uris:
          - https://mindflow.example.com/api/v1/auth/oidc/callback
        scopes: [openid, profile, email, groups]
        require_pkce: true
        pkce_challenge_method: S256
        authorization_policy: one_factor
```

The issuer URL is Authelia's public root URL. Enter the random plain-text secret, not its hash, in mindflow.

### Pocket ID

Create an OIDC client with the redirect URI as its callback URL, keep it a confidential (not public) client, and enable PKCE. The issuer URL is Pocket ID's public URL. Make sure users' email addresses are marked verified, and limit the client to the user groups that should have access.
