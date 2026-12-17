[![honk — a goose yelling beside a red mailbox](docs/banner.png)](https://honk.codes/)

<div align="center">

**Your teammates hate asking you twice to review a PR. Get honked at by an angry goose instead.**

[Download for macOS](https://github.com/joeriddles/honk/releases/latest) · [Build for Linux](#build-from-source) · [Connect Claude Code](#claude-code) · [Hear the goose](https://honk.codes/#why)

</div>

honk lives in your Mac’s menu bar or Linux system tray and watches your GitHub pull requests. Click the goose to see who’s waiting on you and why.

| Sound | What just happened |
| --- | --- |
| <img src="docs/honk.webp" width="145" alt="A goose honking"><br>**Honk** | Someone asked for a review, requested another look, or @mentioned you on a PR. |
| <img src="docs/peep.webp" width="145" alt="A gosling peeping"><br>**Peep** | One of your PRs has failing checks, a merge conflict, or requested changes. You’ll also get a peep when it’s ready to merge. |

In **Settings…**, pick the days and hours you want reminders. Set **Remind me every** to **Never** if once is enough.

https://github.com/user-attachments/assets/a00eff36-ebc2-4ee6-a85a-a2f29b8b9e29

## Install

honk uses your [GitHub CLI](https://cli.github.com/) login. If you haven’t signed in yet, run `gh auth login`.

### macOS

1. Download [honk.dmg](https://github.com/joeriddles/honk/releases/latest/download/honk.dmg).
2. Open the disk image and drag **honk.app** into **Applications**.
3. Open **honk** and look for the goose in your menu bar.

<details>
<summary>macOS blocked the app?</summary>

The release isn’t notarized. Only remove the quarantine flag if you trust the download.

```bash
xattr -dr com.apple.quarantine /Applications/honk.app
```

</details>

<details>
<summary>When does honk update?</summary>

Choose **Restart to update** or wait until you next launch honk. To opt out, turn off **Update automatically** in **Settings…**.

</details>

### Build from source

You’ll need Go 1.26.2 or later, Node.js with npm, [Task](https://taskfile.dev/), and Git LFS. The sound files live in Git LFS, so a plain `go install` won’t do it.

```bash
git lfs install
git clone https://github.com/joeriddles/honk
cd honk
```

**Linux** — Use a desktop with a system tray and install either `paplay` or `aplay` for sound. The settings window needs GTK 4 and WebKitGTK 6.0, as in Debian 12, Ubuntu 24.04 or Fedora 39 and later. The build does not need a C compiler.

```bash
sudo apt install libgtk-4-1 libwebkitgtk-6.0-4   # Debian and Ubuntu
task build
./honk
```

On an older desktop with GTK 3 and WebKit2GTK 4.1, such as Ubuntu 22.04, build with the `gtk3` tag.

```bash
sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0
task build LINUX_TAGS=purego,gtk3,production
```

`task linux` builds `honk-linux-amd64` and `honk-linux-arm64` from any OS.

**macOS** — With Xcode Command Line Tools installed, build and open the app.

```bash
task install && open ~/Applications/honk.app
```

## What needs to merge first?

Choose **Open UI** to see your PRs in the browser, or **Open Graph** to trace dependencies across repositories. Arrows point from a prerequisite to the PR that needs it. In the example below, merge **sdk-go#41** before **gateway#8**.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/graph-dark.png">
  <img alt="PR dependency graph showing sdk-go #41 pointing to gateway #8 and platform #509" src="docs/graph-light.png">
</picture>

## The phone link

🔒 **An unpaired honk talks only to GitHub,** with your `gh` login. A paired honk also talks to Synadia Cloud, Apple's push service and Google's FCM. Every payload is end-to-end encrypted.

The phone link runs over a shared NATS account on Synadia Cloud. Each user has their own NATS user, and a user can publish and subscribe only under `honk.u.<name>.>`. Ask whoever runs your honk NATS account for a user. They send you a creds file. A user name uses lowercase letters, digits and `-`.

In **Settings…**, click **Set up…** next to **NATS**, then import the file. Pick the file or paste its content. honk keeps the creds in the macOS Keychain, and not in `config.json`. The server defaults to `tls://connect.ngs.global`. Change it on the same page. honk gives the phone the `wss://` address of that server.

**Remove creds** closes the link. A new import reconnects it. A phone that paired under another user must pair again.

Unpairing removes the phone from honk. It does not revoke the NATS user. For a lost phone, ask for the user to be revoked, then import the new creds.

The pairing code holds your NATS user, so keep it private. It works for 2 minutes. honk opens a NATS connection only while you pair a phone or when a phone is paired.

## Claude Code

Ask *“Which PRs have been waiting longest for my review?”* The MCP server checks GitHub on demand, even when the desktop app is closed.

**macOS** — Register the installed app for all your projects. If you built from source, use `~/Applications/honk.app/Contents/MacOS/honk` instead.

```bash
claude mcp add --scope user honk -- /Applications/honk.app/Contents/MacOS/honk -mcp
```

**Linux** — Run this from the folder containing the built executable.

```bash
claude mcp add --scope user honk -- "$PWD/honk" -mcp
```

Check the connection with `/mcp` in Claude Code. Other MCP clients can run the honk executable with `-mcp` over stdio and call `list_prs`.

---

**Voice cast** · [Canada goose](https://commons.wikimedia.org/wiki/File:Branta_canadensis.ogg) recorded by the US National Park Service (public domain) · [Gosling](https://freesound.org/people/ChunaawChika09/sounds/581153/) recorded by ChunaawChika09 (CC0)
