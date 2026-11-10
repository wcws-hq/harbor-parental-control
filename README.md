# Harbor

**Free, self-hosted parental controls for Windows and Mac. You run it, you own the data, and nobody else is in the loop.**

Copyright (c) 2026 WCWS Internet. Free to use, not to sell or modify. See [License](#license).

Harbor puts a small, quiet agent on the computers your children use and gives you an app on your phone to manage them. You decide which sites they can reach, when the computer is available, and what they are searching for. When a child hits a blocked page, they can ask permission, and you answer from your phone in a few seconds.

## Why this exists

Children are online earlier and for longer than any generation before them, and the internet they find is not built for them. Adult content, gambling, self-harm forums, strangers who want to talk to them privately, and games designed to keep them playing are one mistyped search away.

Most parental control products have the same problems:

- They are monthly subscriptions that stop working when you stop paying.
- Your child's browsing history and your family's habits live on a company's servers.
- They are black boxes. You cannot see how they decide what to block.
- The good features are locked behind higher plans.

Harbor was built to be the opposite. It runs on a small server you control. The agent connects out to your server, so the child's computer needs no open ports and no third-party cloud. The rules are visible and editable. There is no account with a vendor, no tracking, and no ads.

The goal is simple: **help parents keep children away from harmful content, and notice the moments when a child needs a conversation, not a lecture from software.**

## What it does

- **Live view of the family.** See who is signed in on which account, which app is in front, and which site they are on, in real time.
- **Locks and time.** Lock a computer now, on a schedule (school nights, bedtime), or when the daily limit is used up. Add time from your phone.
- **Website rules per child.**
  - A blacklist: blocked, and the child cannot ask.
  - Categories: adult content, gambling, drugs, malware and scams, proxies and VPNs, social media, games, video streaming, chat. Each category is Allow, Ask first, or Block.
  - "Approved sites only" mode for younger children.
  - Blocking a main domain blocks the whole service. Blocking `youtube.com` also blocks its video servers, thumbnails, short links and embeds.
- **A block page that treats the child like a person.** A clear page on the child's own screen. If asking is allowed, they tap **Ask permission**. You get a push notification and choose 15 minutes, 1 hour, today, always, or no. The page reloads by itself when you say yes.
- **Ask for more time.** A child can request extra computer time from a simple page, and you approve or decline from the notification.
- **Search safety.** SafeSearch is enforced. Ready-made **word packs** cover sexual content, violence, self-harm, drugs, weapons, hate, bullying, contact from strangers and ways of getting around controls. Each pack can be off, alert, or block for each child. Self-harm is always alert-only, so a child searching for help is not met with a wall and you still hear about it.
- **Two layers of blocking.** A local filtering proxy protects browsers and shows the block page. A DNS filter inside the agent also catches apps and games that ignore browser settings.
- **Everything is logged.** Sites, searches, blocked attempts, apps, sign-ins, locks and requests, with live charts on the home screen and a day-by-day activity view.
- **Reports.** A weekly report in the app, or emailed to you through Amazon SES.
- **Live screen view.** On request, see what is on a child's screen. Frames are relayed to you and are not stored.
- **Modern, private parent app.** Installable on your phone, OLED black, passkey sign-in, multiple parents, invite links, session management, and step-up checks for sensitive actions.

## What it deliberately does not do

- **No keystroke logging.** Harbor does not record what a child types. That would capture passwords and private conversations, and it is not the right trade-off for a family tool.
- **No cloud, no vendor.** Nothing is sent to anyone but your own server and, if you enable it, your own email provider.
- **No secrecy.** Please tell your children that the computer is monitored and why. Rules that a child understands are rules they are more likely to respect, and trust matters more than any filter.

## How it works

```
 your phone (installed web app)
        |
        | https
        v
 Harbor server (Go + SQLite)  <------ wss ------  agent on each child's computer
                                                    |- filtering proxy (browsers, block page)
                                                    |- DNS filter (apps and games)
                                                    |- helper in the signed-in session
                                                       (lock, screenshots, active app)
```

- The agent runs as a service (Windows service, macOS launch daemon) and dials out to your server. Nothing connects in.
- The agent is the system proxy. It decrypts HTTPS with a local certificate that is installed during setup, and only when it has to: blocked sites, search engines, approved-only mode, or everything if you turn on "inspect all HTTPS".
- Chrome and Edge (and the system Firefox) are locked to the proxy by policy, and QUIC is blocked so browsers fall back to a path Harbor can see.
- Rules are enforced on the computer, even when it is offline.
- Whoever is signed in is the one being protected. Standard accounts are monitored automatically. Administrator accounts are treated as parents and are never monitored.

## Run it yourself

### 1. Server

You need a small machine reachable over HTTPS from your phone and from the children's computers. Any cheap cloud server works.

```
cp deploy/env.example deploy/.env       # set your domain, timezone and email settings
docker buildx build --platform linux/amd64 -f deploy/Dockerfile -t harbor-server .
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d
```

Without Docker, build the binary (`go build ./cmd/server`) and run it behind your own HTTPS reverse proxy. A systemd unit is in `deploy/harbor-server.service`.

Settings are environment variables:

| Variable | Purpose |
|---|---|
| `HARBOR_ADDR` | Listen address, default `:8080` |
| `HARBOR_DB` | SQLite file path |
| `HARBOR_PUBLIC_URL` | The public https address (required for passkeys and install links) |
| `HARBOR_DOWNLOADS` | Folder with the built installers |
| `HARBOR_TZ` | Default time zone, for example `America/New_York` |
| `HARBOR_TRUST_PROXY` | `true` when behind a reverse proxy |
| `HARBOR_CLIENT_IP_HEADER` | Header carrying the visitor address, for example `CF-Connecting-IP` behind Cloudflare. Used for sign-in limits and audit, so set it correctly |
| `HARBOR_SETUP_TOKEN` | Secret the first-run screen asks for, so nobody can claim an unclaimed server |
| `HARBOR_PUSH_HOSTS` | Extra push-service hosts to allow |
| `SES_FROM`, `AWS_REGION` and the usual AWS credentials | Email through Amazon SES. Without `SES_FROM`, emails are written to the log |
| `HARBOR_SIGNING_PUBKEY` | Public key that verifies signed installers (see `docs/signing.txt`) |

Block lists are downloaded automatically from the Block List Project on first start and refreshed weekly.

### 2. The phone app

Open your server address on your phone and create the first parent account. Add it to the home screen (Share, then Add to Home Screen on iPhone; Install app on Android), then turn on notifications under More. On iPhone, notifications work only from the installed app.

Under More, Security you can add a passkey. A second parent joins from More, Parents, through an invite link.

### 3. Add a computer

Build the installers with `scripts/build.sh`, then put the files from `dist/downloads` in the folder you set as `HARBOR_DOWNLOADS`. In the app choose More, Computers, Add a computer. It shows a one-time code and a download button for the computer you are on. Open the installer, approve the prompt, and it installs and pairs by itself. You can also run the setup tool by hand:

- Windows (as administrator): `.\harbor-setup.exe install --server https://your-server --code XXXX-XXXX`
- Mac: `sudo ./harbor-setup install --server https://your-server --code XXXX-XXXX`

On a Mac, grant Screen Recording to the agent once and set Lock Screen to require a password immediately.

**Important:** the child must use a standard (non-administrator) account. An administrator can remove any parental control.

### Building from source

Go 1.27 and Node 22 are required.

```
scripts/build.sh      # web app, server, and agent + setup for Windows and macOS
go test ./...         # server and agent tests
cd web && npm run build && npx eslint .
```

For local development, `HARBOR_DEV=1 HARBOR_DATA_DIR=/tmp/harbor harbor-agent service` runs the agent without changing any system setting, and `cd web && npm run dev:mock` runs the phone app against demo data.

## Security

- Parent passwords use argon2id. Passkeys (WebAuthn) are supported, with sign-in by email first and no way to learn from the login screen whether an address has an account.
- Sign-in attempts are rate limited with progressive back-off that survives restarts, and repeated failures notify the parents.
- Sensitive actions (adding a way into an account, removing a parent, signing out everywhere) ask for a fresh password or passkey.
- Sessions use `__Host-` cookies, expire when idle, and can be listed and revoked.
- Locks and daily limits are measured by the service from the operating system, not trusted from the child's own session.
- The installers are verified with a SHA-256 check and an optional Ed25519 signature, and run from an administrator-only folder.
- A security review of the code is part of the development process. Please report vulnerabilities privately to the repository owner instead of opening a public issue.

## Honest limits

Harbor is a filter and a set of house rules, not a force field.

- It works through the system proxy and the DNS filter. Programs that ignore both, such as a VPN, Tor, a browser started with "no proxy", or an app with its own encrypted DNS, can get around it. A standard account stops a child installing most of these.
- Apps that pin their certificates are passed through uninspected after they refuse Harbor's certificate. Harbor tells you when this happens.
- A second administrator account, or knowing an administrator password, defeats any software control.
- Booting into Safe Mode on a machine without disk encryption and a firmware password can bypass the agent.
- Windows and macOS are supported. Linux is not.
- The protections that act without the helper (locking from the service, session sign-out) are covered by unit tests but have only been exercised on a small number of real computers. Check them on yours before you rely on them.
- On a Mac, set Lock Screen to require a password immediately. Harbor checks with the operating system that a lock really happened and signs the child out if it did not.
- Block lists and word lists are judgement calls. Review them for your family.

## Acknowledgements

Block lists are imported from the [Block List Project](https://github.com/blocklistproject/Lists) (MIT licence). Harbor was inspired by the self-hosted parental control projects K9 Web Protection, kid-pc-monitor and ScreenGuard, and is built on open libraries including miekg/dns, go-webauthn, modernc SQLite, React and Vite.

## A note to parents

No tool replaces talking with your children. Use Harbor to buy time and set boundaries while they learn judgement, explain what it does, and loosen the rules as they earn trust.

## License

Copyright (c) 2026 WCWS Internet.

Harbor is licensed under the **PolyForm Strict License 1.0.0**, a licence written for software. In plain terms:

- **You may** use Harbor for yourself and your family, and run it on your own server, for any non-commercial purpose.
- **You may not** sell it, use it commercially, or offer it as a paid service.
- **You may not** modify it, build new works from it, or distribute copies or modified versions.

The full legal text is in the `LICENSE` file. This is a source-available licence rather than an open source one. If you want to do something it does not allow, ask the copyright holder first.
