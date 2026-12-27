<p align="center">
  <img src="desktop/public/sift-icon.png" width="76" height="76" alt="Sift">
</p>

<h1 align="center">Sift · 析流</h1>

<p align="center">
  Put videos, photo posts, cloud drive shares, and direct file links in one download queue.<br>
  Organize local media on your computer, or send tasks from your phone to your home PC or NAS.
</p>

<p align="center">
  <a href="README.md">中文</a> · <strong>English</strong>
</p>

<p align="center">
  <a href="https://github.com/kaii9/sift-download-every-link/releases/latest"><strong>Download Latest</strong></a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#install-desktop">Installers</a> ·
  <a href="#your-first-download">Quick Start</a> ·
  <a href="#remote-control-from-your-phone">Mobile Access</a> ·
  <a href="docs/headless.md">NAS Setup</a> ·
  <a href="#cli-and-ai-assistants">CLI &amp; AI</a> ·
  <a href="#build-from-source">Build from Source</a>
</p>

https://github.com/user-attachments/assets/ab1c842f-8f92-480a-818c-081cbdd93d57

## Screenshots

> **Capture Workbench (Light · Qingchuan)** — Batch-parse videos, photo posts, cloud shares, magnets, or direct links with quality/subtitle/danmaku toggles, frame-accurate clipping, and inline download progress.

![Sift Capture Workbench](docs/screenshots/en/01-capture.png)

| Unified Transfers (Video + Cloud Drives + BT + Cloud Upload) | Library · Subtitle Search & Cloud-Archived Status |
| :---: | :---: |
| ![Sift Unified Transfers](docs/screenshots/en/02-transfers.png) | ![Sift Library and Subtitle Search](docs/screenshots/en/03-library.png) |
| **Saved Items · Global Search, New Badges & Sync Cache** | **Multi-Target Cloud Sync (Google Drive / Quark / rclone)** |
| ![Sift Saved Items Sync](docs/screenshots/en/04-favorites.png) | ![Sift Multi-Target Cloud Sync](docs/screenshots/en/05-cloud-sync.png) |

> **Dark Mode (Moonlight) · Mobile PWA Remote Access & Browser Extension** — Private Tailscale access, QR pairing, Cloudflare quick tunnels, lightweight Chrome/Edge link sender, and Feishu / Telegram bot control.

![Sift Dark Mode and Mobile Remote Access](docs/screenshots/en/06-remote-dark.png)

## Install Desktop

### One-Command Install (Homebrew / Scoop)

```bash
# macOS (Apple Silicon & Intel)
brew tap kaii9/sift https://github.com/kaii9/sift-download-every-link.git
brew install --cask sift
```

```powershell
# Windows (x64 & ARM64)
scoop bucket add sift https://github.com/kaii9/sift-download-every-link
scoop install sift/sift
```

### Direct Installers

Open [GitHub Releases](https://github.com/kaii9/sift-download-every-link/releases/latest), expand **Assets**, and pick the build for your OS and CPU architecture. Release packages bundle the Go download engine, yt-dlp, FFmpeg, FFprobe, and QuickJS, so no developer toolchain is required for everyday use.

| OS / Architecture | File Suffix | Installation |
| --- | --- | --- |
| macOS · Apple Silicon | `macos-arm64.dmg` | Open the disk image and drag `Sift.app` into **Applications** |
| macOS · Intel | `macos-x86_64.dmg` | Same as above |
| Windows · Intel / AMD | `windows-x64-setup.exe` or `windows-x64.zip` | Run the installer, or extract the full portable folder and launch `Sift.exe` |
| Windows · ARM | `windows-arm64-setup.exe` or `windows-arm64.zip` | Same as above |
| Linux Desktop | `linux-x86_64` or `linux-arm64`, `.deb` or `.AppImage` | Install `.deb` on Debian / Ubuntu, or mark `.AppImage` executable and run |
| Linux Server / NAS / Raspberry Pi | `linux-amd64-headless.tar.gz` or `linux-arm64-headless.tar.gz` | Follow the [Headless Deployment Guide](docs/headless.md) (Chinese) and open the Web UI in your browser |

<details>
<summary>Check CPU architecture, verify checksums, and complete first launch</summary>

- **macOS**: Check **About This Mac** for Apple Silicon vs. Intel. **Windows**: Check **Settings → System → About** for System type. **Linux**: Run `uname -m` (`x86_64` maps to desktop `x86_64` and headless `amd64`; `aarch64` maps to `arm64`).
- Download `SHA256SUMS.txt` from the same release. Run the matching command below in your download folder and compare the output character-for-character against the entry for the **exact filename**. Re-download if it does not match.
- macOS and Windows may warn about an unverified publisher. Verify the release source, checksum, and system prompt before continuing. For portable Windows builds, keep the entire extracted folder intact—moving `Sift.exe` alone separates it from the bundled engine and tools.

```bash
# macOS
shasum -a 256 Sift-*.dmg
# Linux (run in a folder containing only your chosen archive and SHA256SUMS.txt)
sha256sum --check --ignore-missing SHA256SUMS.txt
```

```powershell
# Windows PowerShell
Get-ChildItem -File -Path .\Sift-*.exe, .\Sift-*.zip | Get-FileHash -Algorithm SHA256
```

For Linux desktop builds, run the matching command for the package type you downloaded (keep only one matching package in the current directory):

```bash
# Debian / Ubuntu
sudo apt install ./Sift-*-linux-*.deb

# AppImage
chmod +x Sift-*-linux-*.AppImage
./Sift-*-linux-*.AppImage
```

</details>

## Send Links from Your Browser

Use the extension included with your desktop build or load the `browser-extension/` source directory. Extract it, enable Developer mode in Chrome or Edge, and load the folder containing `manifest.json` as an unpacked extension. Store installation is not yet available.

In Sift on the same computer, open **Settings → Network & Remote → Browser extension**, enable receiving and generate a pairing code. Pair each browser separately. Send the current page (with `Alt+Shift+S` and page title), a right-clicked link, or up to 50 URLs from a selection with zero background polling, then review all queued sends together with select-all / multi-select in Sift.

You can also customize filenames and folders under **Downloads → Naming & folders**, import & hourly-sync saved items via Sift's persistent site sessions (or `cookies.txt` fallback), and click a subtitle search result in **Library** to play from that line. [Detailed guide in Chinese](docs/desktop-workflow.md)

## Your First Download

1. **Choose a download folder.** Open **Settings → Downloads** in the top-right corner and check **Default Download Folder** (defaults to `Downloads/链接解析下载器` inside your home directory on first launch).
2. **Paste a link.** Paste a video page URL into the empty box in **Capture**; auto-parse starts by default. If auto-parse is turned off, press `Enter`. Use `Shift + Enter` for multiple lines, or paste a whole block of shared text to batch-parse links.
3. **Select what to save.** Pick a resolution on the parsed video card, enable **Subtitles** or **Danmaku** if needed, and click **Download**. For cloud drive shares, expand the file tree and select the files you want. If login is required, connect your account in **Accounts** and re-parse.
4. **Track and find files.** Monitor progress, pause, or retry under **Transfers → Active**. Once finished, switch to **Completed** to open the file folder, or use **Library** to search by title, source, or subtitle lines.

### Common Tasks

| Goal | How to do it |
| --- | --- |
| Save only a 30-second clip with subtitles | Enable **Subtitles** in **Capture**, click the scissors icon on the video card, enter `0:30` and `1:00`, and click **Download Clip**. Available subtitles are trimmed and time-shifted to the new start point |
| Cut at exact timestamps | Enable **Frame-accurate Cut** (re-encodes the clip). Leave it unchecked for lossless stream-copy cutting, where the start point may snap to a nearby keyframe |
| Import & search saved items on desktop | While online, Sift silently syncs saved lists from signed-in platforms into a local cache in the background (highlighting newly added items with `+N new` badges without interrupting you on failure). Open **Capture → Import saved** to search across all synced platforms at once or browse folders instantly and click **Parse selected**. |
| Auto-download a saved list | Click **Auto-download list** inside a folder/playlist to queue all loaded items to a chosen local folder (skipping duplicates). Manage rules and optional hourly checks under **Saved Downloads**; removing a rule keeps local files. |
| Batch download from a text file | Click **Import** or drop `.txt`, `.md`, `.csv`, `.urls`, or `.list` files, parse the list, select items, and click **Download selected** |
| Archive photo posts | Paste a photo-post link to save images and Markdown text. Full-page web screenshots additionally require a local browser environment |
| Switch presets for editing or anime | Open **Settings → Downloads → Quick Workflow Presets** and choose **Editing Footage** or **Bilibili Danmaku** (the latter also keeps a clean copy without burned-in danmaku) |
| Control bandwidth | Set concurrent downloads and global speed limit under **Downloads**. Cloud drives, direct links, and native streams apply changes immediately; yt-dlp applies speed limits to new tasks |
| Download while browsing | Switch to **Mini Mode** and enable **Always on top** to inspect copied links and track progress in a compact window |
| Auto-archive downloads to the cloud (multi-target) | Open **Accounts → Cloud Sync**, toggle auto-archiving on, and check one or more destinations: **Google Drive** (built-in OAuth), **Quark Drive** (built-in rapid upload & full-folder archiving reusing your QR sign-in), or **rclone** (70+ clouds, S3/R2, WebDAV, NAS). Upload queues persist and auto-resume across restarts; **Library** tracks cloud-archived status with one-click **Open Cloud** links plus single/batch manual cloud upload. |
| Clean up history | Choose **Remove** to keep local files on disk, or **Delete File** to remove the downloaded file as well |

### Supported Sources

- **Video & Photo Posts** · Bilibili, YouTube, Xiaohongshu, Douyin, Kuaishou, Weibo, X, Instagram, TikTok, Reddit, and more. Depending on the site, you can select audio tracks, save subtitles, download cover art, or export comments.
- **Cloud Drives & Direct Files** · Baidu Netdisk, Quark Drive, 123Pan, MEGA, HTTP(S) direct links, and GitHub Release assets. Supported sources offer multi-connection downloads and resumable transfers.
- **BitTorrent & Telegram** · Paste `magnet:` links or drop `.torrent` files to pick specific files, or sign in to Telegram in **Accounts** to save media from channels and groups you are authorized to access.

## Remote Control from Your Phone

1. Keep Sift running on your computer. Open **Settings → Network & Remote**, choose a connection mode under **Mobile Web Access**, and turn it on.
2. **At home**, connect your phone and computer to the same trusted Wi-Fi and select **Home LAN**. **Away from home**, join both devices to the same Tailscale private network and select **Tailscale Private Network**. Use **Localhost Only** if you only need local access.
3. Scan the pairing QR code from your phone, or open the displayed address and enter the access token. Where supported by your mobile browser, add the web app to your home screen.
4. Paste links, pick quality, and submit tasks from your phone. **Files are saved on the computer running Sift**, while your phone can monitor the queue and preview supported media.

Pairing QR codes, links, and tokens grant access to your Sift instance—never share them publicly. Click **Rotate Token** to revoke existing pairings. Cloudflare quick tunnels create a temporary public URL; turn them off when finished.

<details>
<summary>Send links via Feishu / Lark or Telegram bot</summary>

Open **Settings → Bots** in the desktop app and choose a platform; step-by-step setup guidance is shown inside the panel.

- **Feishu / Lark**: Create a custom app with bot capability, enable long connection, message receive events, and card interaction events, publish it, then enter the App ID and App Secret.
- **Telegram**: Message `@BotFather` with `/newbot` to create a bot and enter the Bot Token. This bot is solely for remote download commands and is configured separately from Telegram media sign-in under **Accounts**.

Save and enable the bot, send `/whoami` to check your user ID, add it to the allowlist, and test by sending a link. Bot settings can only be modified from the desktop app.

</details>

## Run on a NAS or Server

**Option 1: Docker Compose (Recommended for Synology / Unraid / NAS / VPS)**

The official multi-arch image (`linux/amd64` & `linux/arm64`) bundles the Go engine, Web/PWA UI, `yt-dlp`, `FFmpeg`, `QuickJS`, and `rclone`, defaulting downloads to `/downloads`:

```bash
mkdir -p sift && cd sift &&
curl -fsSLO https://raw.githubusercontent.com/kaii9/sift-download-every-link/main/docker-compose.yml &&
printf 'SIFT_WEB_TOKEN=%s\n' "$(openssl rand -hex 32)" > .env &&
chmod 600 .env && cat .env &&
docker compose up -d
```

**Option 2: Standalone Linux Headless Tarball**

The Linux headless bundle packages both the engine and Web UI on one host. After downloading and verifying the matching `headless.tar.gz`, run the following Bash commands in a directory containing only that archive (this example uses OpenSSL to generate a temporary token for first-time testing):

```bash
tar -xzf Sift-*-linux-*-headless.tar.gz &&
cd Sift-*-linux-*-headless &&
token=$(openssl rand -hex 32) &&
printf 'Access token: %s\n' "$token" &&
SIFT_WEB_TOKEN="$token" ./start.sh -http 127.0.0.1:8787 -data "$HOME/.local/share/sift"
```

Open `http://127.0.0.1:8787` in a browser on the host and paste the printed token. For remote access over SSH, run `ssh -N -L 18787:127.0.0.1:8787 user@server` on your computer and open `http://127.0.0.1:18787`. Press `Ctrl + C` to stop the foreground process.

See the **[Full Headless Deployment Guide](docs/headless.md)** *(Chinese)* for architecture selection, checksum verification, persistent tokens, custom download disks, systemd user services, upgrades/rollbacks, and troubleshooting.

## CLI and AI Assistants

In addition to the desktop app, mobile web UI, and bots, you can drive your local Sift engine from the terminal or AI coding assistants (Codex, Claude Code, Antigravity, etc.) using the official CLI and Agent Skill. Parsing, downloading, clipping, and subtitle search all execute locally—no cloud server or extra LLM API key required.

| Project | Description | Download |
| --- | --- | --- |
| **[sift-cli](https://github.com/kaii9/sift-cli)** | Pure-Go, zero-dependency cross-platform CLI client (macOS / Windows / Linux) for link inspection & read-only probing, resolution-capped or audio-only (MP3) downloads, frame-accurate clipping with time-shifted subtitles, task waiting, and local subtitle search | [GitHub Releases](https://github.com/kaii9/sift-cli/releases/latest) |
| **[sift-skill](https://github.com/kaii9/sift-skill)** | Official Agent Skills package enabling AI assistants to operate Sift safely through local `sift-cli`, with artifact verification and duplicate-submission protection | [GitHub Releases](https://github.com/kaii9/sift-skill/releases/latest) |

Requires Sift `>= 2.7.0` (recommended `2.8.0+`). Enable **Settings → Network & Remote** in the desktop app (Localhost, Home LAN, and Tailscale modes all automatically expose a local `127.0.0.1` loopback listener) or run the headless server. Follow each repository's README to install and configure your local token, then verify connectivity with `sift-cli doctor --json`.

## FAQ

**Why aren't higher resolutions or subtitles showing up?**

Verify the resource is available on the source site first, then sign in with an authorized account under **Accounts** and re-parse. Enabling **Subtitles** does not auto-generate subtitles if the platform does not provide them.

**Why can't my phone open the remote page?**

Check that the host computer is awake, Mobile Web Access is enabled, and your phone can reach the selected network. `127.0.0.1` on a phone refers to the phone itself—use the address shown in the desktop app. For Tailscale mode, confirm both devices are connected to Tailscale.

**What should I back up before upgrading?**

Quit Sift, then back up both your download folder and your entire data directory. The data directory holds settings, tasks, library history, and local credentials—keep it secure. For headless deployments, back up the path passed to `-data`.

| Desktop OS | Default Data Directory |
| --- | --- |
| macOS | `~/Library/Application Support/VideoDownloader` |
| Windows | `%APPDATA%\VideoDownloader` |
| Linux | `$XDG_DATA_HOME/VideoDownloader` or `~/.local/share/VideoDownloader` (older installs may continue using `~/VideoDownloader`) |

**How do I report a bug?**

Open an issue on [GitHub Issues](https://github.com/kaii9/sift-download-every-link/issues) with your OS, CPU architecture, Sift version, reproduction steps, and error messages. Redact cookies, access tokens, QR codes, private links, and account details before posting.

## Build from Source

The [desktop & Web UI](desktop/) is built with Tauri 2, React 19, and TypeScript. The [Go engine](pan/cmd/sift-engine/) handles parsing, task queues, the SQLite library, and remote access. Install Go 1.25+, Node.js 22, and npm; building the desktop app also requires Rust stable and platform build tools. The first packaging run fetches dependencies and bundled binaries from the network.

```bash
git clone https://github.com/kaii9/sift-download-every-link.git
cd sift-download-every-link
```

Run the matching command from the repository root on the target platform. Installers are written to `dist/installer/`.

| Target | Command | Notes |
| --- | --- | --- |
| macOS dev | `./scripts/run_mac.sh` | Requires Xcode Command Line Tools; launches Tauri hot reload |
| macOS build | `./scripts/build_mac.sh` | Defaults to host arch; pass `--arch arm64` or `--arch x86_64` |
| Windows build | `.\scripts\build_win.ps1 -Arch x64` | Requires PowerShell and MSVC C++ Build Tools; pass `-Arch arm64` for ARM |
| Linux desktop + headless | `./scripts/build_linux.sh --mode all --arch x86_64` | Supports `--arch arm64`; see [Linux build steps](.github/workflows/release.yml) for GTK / WebKitGTK deps |
| Linux headless only | `./scripts/build_linux.sh --mode headless --arch amd64` | Also supports `arm64`; no Rust, GTK, or WebKitGTK required |

<details>
<summary>Engine internals, local checks, and release workflow</summary>

After a successful parse, the engine briefly caches sanitized yt-dlp metadata so downloads started within 3 minutes reuse it, falling back to a fresh parse if URLs expire. Large native media streams supporting HTTP Range download across multiple connections, and photo-post archiving and video post-processing run concurrently. See the [Go Engine README](pan/README.md) for module details.

Run these checks from the repository root:

```bash
(cd pan && go test -tags nowebtorrent,purego_utp ./...)
(cd desktop && npm ci && npm run build)
(cd desktop/src-tauri && cargo check)
```

- [CI](.github/workflows/ci.yml) verifies code and builds on macOS, Windows, and Linux. [Release](.github/workflows/release.yml) runs on `v*` tags or manual dispatch to produce platform artifacts and `SHA256SUMS.txt`.
- [Update checks](pan/internal/sift/update.go) default to `kaii9/sift-download-every-link`. Override with `SIFT_UPDATE_REPO=owner/repo` for custom forks.
- Telegram users can enter their own API ID and API Hash in **Accounts**. See [Telegram built-in credentials docs](pan/internal/provider/telegram/builtin/README.md) for build-time setup.

</details>

## License & Credits

Sift is licensed under [GNU GPL v3.0](LICENSE). Please only download and save content you are authorized to use.

Built with [yt-dlp](https://github.com/yt-dlp/yt-dlp), [FFmpeg](https://ffmpeg.org/), [QuickJS-NG](https://github.com/quickjs-ng/quickjs), and [Tauri](https://v2.tauri.app/). FFmpeg builds are sourced from [Martin Riedl](https://ffmpeg.martin-riedl.de/), [ffmpeg-ffprobe-static](https://github.com/descriptinc/ffmpeg-ffprobe-static), and [FFmpeg-Builds](https://github.com/yt-dlp/FFmpeg-Builds).
