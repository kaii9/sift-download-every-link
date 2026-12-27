#!/usr/bin/env python3
"""Generate or verify Homebrew Cask (Casks/sift.rb) and Scoop manifest (bucket/sift.json)
from a release SHA256SUMS.txt file."""

from __future__ import annotations

import argparse
import json
import re
from pathlib import Path

REPO_OWNER = "kaii9"
REPO_NAME = "sift-download-every-link"
REPO_URL = f"https://github.com/{REPO_OWNER}/{REPO_NAME}"


def parse_sums(text: str) -> dict[str, str]:
    sums: dict[str, str] = {}
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        m = re.match(r"^([0-9a-fA-F]{64})\s+\*?(.+)$", line)
        if m:
            sums[m.group(2).strip()] = m.group(1).lower()
    return sums


def read_app_version(root: Path) -> str:
    settings_go = (root / "pan/internal/sift/settings.go").read_text(encoding="utf8")
    m = re.search(r'AppVersion\s*=\s*"([^"]+)"', settings_go)
    if not m:
        raise SystemExit("Could not locate AppVersion in pan/internal/sift/settings.go")
    return m.group(1)


def render_cask(version: str, arm_sha: str, intel_sha: str) -> str:
    return f'''cask "sift" do
  arch arm: "arm64", intel: "x86_64"

  version "{version}"
  sha256 arm:   "{arm_sha}",
         intel: "{intel_sha}"

  url "{REPO_URL}/releases/download/v#{{version}}/Sift-#{{version}}-macos-#{{arch}}.dmg"
  name "Sift"
  name "析流"
  desc "Cross-platform video, gallery, cloud-drive, BT & Telegram link downloader"
  homepage "{REPO_URL}"

  livecheck do
    url :url
    strategy :github_latest
  end

  depends_on macos: ">= :monterey"

  app "Sift.app"

  caveats <<~EOS
    Sift is ad-hoc signed (not notarized with Apple). If macOS Gatekeeper blocks first launch, run:
      xattr -cr /Applications/Sift.app
  EOS

  zap trash: [
    "~/Library/Application Support/VideoDownloader",
    "~/Library/Caches/app.sift.desktop",
    "~/Library/Preferences/app.sift.desktop.plist",
    "~/Library/Saved Application State/app.sift.desktop.savedState",
    "~/Library/WebKit/app.sift.desktop",
  ]
end
'''


def render_scoop(version: str, x64_sha: str, arm64_sha: str) -> str:
    manifest = {
        "version": version,
        "description": "Sift (析流) — Unified video, photo-post, cloud-drive, BitTorrent & Telegram link downloader",
        "homepage": REPO_URL,
        "license": "GPL-3.0-only",
        "architecture": {
            "64bit": {
                "url": f"{REPO_URL}/releases/download/v{version}/Sift-{version}-windows-x64.zip",
                "hash": x64_sha,
            },
            "arm64": {
                "url": f"{REPO_URL}/releases/download/v{version}/Sift-{version}-windows-arm64.zip",
                "hash": arm64_sha,
            },
        },
        "shortcuts": [["Sift.exe", "Sift"]],
        "checkver": "github",
        "autoupdate": {
            "architecture": {
                "64bit": {
                    "url": f"{REPO_URL}/releases/download/v$version/Sift-$version-windows-x64.zip"
                },
                "arm64": {
                    "url": f"{REPO_URL}/releases/download/v$version/Sift-$version-windows-arm64.zip"
                },
            },
            "hash": {
                "url": "$baseurl/SHA256SUMS.txt",
                "regex": "$sha256\\s+$basename",
            },
        },
    }
    return json.dumps(manifest, indent=2, ensure_ascii=False) + "\n"


def main() -> None:
    root = Path(__file__).resolve().parents[1]
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", default="", help="Release version without leading v (default: AppVersion)")
    parser.add_argument("--sums", required=True, help="Path to SHA256SUMS.txt")
    parser.add_argument("--check", action="store_true", help="Verify existing manifests match expected output")
    args = parser.parse_args()

    version = args.version.lstrip("v") or read_app_version(root)
    sums = parse_sums(Path(args.sums).read_text(encoding="utf8"))

    required = {
        "mac_arm": f"Sift-{version}-macos-arm64.dmg",
        "mac_intel": f"Sift-{version}-macos-x86_64.dmg",
        "win_x64": f"Sift-{version}-windows-x64.zip",
        "win_arm64": f"Sift-{version}-windows-arm64.zip",
    }
    missing = [fname for fname in required.values() if fname not in sums]
    if missing:
        raise SystemExit(f"Missing required checksums in {args.sums}: {', '.join(missing)}")

    cask_content = render_cask(version, sums[required["mac_arm"]], sums[required["mac_intel"]])
    scoop_content = render_scoop(version, sums[required["win_x64"]], sums[required["win_arm64"]])

    cask_path = root / "Casks/sift.rb"
    scoop_path = root / "bucket/sift.json"

    if args.check:
        if not cask_path.exists() or cask_path.read_text(encoding="utf8") != cask_content:
            raise SystemExit(f"{cask_path} is out of sync")
        if not scoop_path.exists() or scoop_path.read_text(encoding="utf8") != scoop_content:
            raise SystemExit(f"{scoop_path} is out of sync")
        print(f"OK package manifests match v{version}")
        return

    cask_path.parent.mkdir(parents=True, exist_ok=True)
    scoop_path.parent.mkdir(parents=True, exist_ok=True)
    cask_path.write_text(cask_content, encoding="utf8")
    scoop_path.write_text(scoop_content, encoding="utf8")
    print(f"Updated {cask_path} and {scoop_path} for v{version}")


if __name__ == "__main__":
    main()
