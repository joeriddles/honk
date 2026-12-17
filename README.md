<div align="center">

# 🪿 honk

**A goose in your menubar that honks when a pull request waits on you.**

![macOS](https://img.shields.io/badge/macOS-menubar-000?logo=apple&logoColor=white)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![MCP](https://img.shields.io/badge/MCP-Claude_Code-D97757?logo=anthropic&logoColor=white)

https://github.com/user-attachments/assets/a00eff36-ebc2-4ee6-a85a-a2f29b8b9e29

</div>

## Why

- 🔔 **It honks when you block someone:** a review request, a re-review or an @mention.
- 🐣 **It peeps like a gosling when your own PR needs you:** a conflict, red CI, requested changes, or ready to merge.
- 🕸️ **It draws which PRs wait on which,** from `go.mod`, submodules, PR text and stacks.
- 🤖 **Claude Code can ask it** what waits on you.
- 🔒 **An unpaired honk talks only to GitHub,** with your `gh` login. A paired honk also talks to Synadia Cloud, Apple's push service and Google's FCM. Every payload is end-to-end encrypted.

## Start

```bash
brew install go-task git-lfs && git lfs install
git clone https://github.com/joeriddles/honk && cd honk
task install && open ~/Applications/honk.app
```

The sounds are in Git LFS, so `go install` does not work.

Apple does not notarize the [release](https://github.com/joeriddles/honk/releases/latest) app, so clear its quarantine flag before you open it:

```bash
xattr -dr com.apple.quarantine /Applications/honk.app
```

After that, honk updates itself. It downloads each new release in the background and checks its SHA-256. Click **Restart to update** in the menu, or quit honk to install it at the next start. Turn it off in **Settings → Update automatically**.

## The graph

Click **Open Graph** in the menu.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/graph-dark.png">
  <img alt="The honk graph: PRs in repo boxes, with arrows from each dependency to the PR that waits on it" src="docs/graph-light.png">
</picture>

## The phone link

The phone link runs over a shared NATS account on Synadia Cloud. Each user has their own NATS user, and a user can publish and subscribe only under `honk.u.<name>.>`. Ask whoever runs your honk NATS account for a user. They send you a creds file. A user name uses lowercase letters, digits and `-`.

Import the file in **Settings → NATS…**. Pick the file or paste its content. honk keeps the creds in the macOS Keychain, and not in `config.json`. The server defaults to `tls://connect.ngs.global`. Change it on the same page. honk gives the phone the `wss://` address of that server.

**Remove creds** closes the link. A new import reconnects it. A phone that paired under another user must pair again.

Unpairing removes the phone from honk. It does not revoke the NATS user. For a lost phone, ask for the user to be revoked, then import the new creds.

The pairing code holds your NATS user, so keep it private. It works for 2 minutes. honk opens a NATS connection only while you pair a phone or when a phone is paired.

## Claude Code

Run `task mcp`, then ask Claude Code *"check on my open PRs"*.

---

<sub>The honk is a real Canada goose, from a public-domain US National Park Service [recording](https://commons.wikimedia.org/wiki/File:Branta_canadensis.ogg). The peep is a real gosling, from a CC0 Freesound [recording](https://freesound.org/people/ChunaawChika09/sounds/581153/) by ChunaawChika09.</sub>
