"""Check or zip the unpacked Sift lightweight browser extension. Requires Python 3 and Node."""
import argparse
import hashlib
import json
import re
import subprocess
from base64 import b64decode
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

root = Path(__file__).resolve().parents[1]
src = root / "browser-extension"
files = (
    "manifest.json",
    "_locales/en/messages.json",
    "_locales/zh_CN/messages.json",
    "icons/16.png",
    "icons/32.png",
    "icons/48.png",
    "icons/128.png",
    "links.mjs",
    "messages.js",
    "worker.js",
    "popup.css",
    "popup.js",
    "popup.html",
)
parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--check", action="store_true", help="validate only")
parser.add_argument("--suffix", default="", help="append to the package name")
args = parser.parse_args()

manifest = json.loads((src / "manifest.json").read_text(encoding="utf8"))
digest = hashlib.sha256(b64decode(manifest["key"])).hexdigest()[:32]
origin = "chrome-extension://" + "".join(chr(97 + int(n, 16)) for n in digest)
if origin not in (root / "pan/cmd/sift-engine/browser.go").read_text(encoding="utf8"):
    raise SystemExit("Unexpected extension origin")
settings_go = (root / "pan/internal/sift/settings.go").read_text(encoding="utf8")
ver_match = re.search(r'AppVersion\s*=\s*"([^"]+)"', settings_go)
expected_version = ver_match.group(1) if ver_match else "2.9.0"
if (manifest["manifest_version"] != 3 or manifest["version"] != expected_version
        or {"content_scripts", "externally_connectable", "optional_permissions", "optional_host_permissions"} & manifest.keys()
        or set(manifest["permissions"]) != {"activeTab", "storage", "contextMenus"}
        or manifest["host_permissions"] != ["http://127.0.0.1/*"]):
    raise SystemExit("Check extension version and minimal permissions")
for name in files:
    data = (src / name).read_bytes()
    if name.endswith("messages.json"):
        messages = json.loads(data)
        if not (0 < len(messages["name"]["message"]) <= 45 and 0 < len(messages["description"]["message"]) <= 132):
            raise SystemExit("Invalid store metadata")
    if name.endswith((".js", ".mjs")):
        subprocess.run(["node", "--input-type=module", "--check"], input=data, check=True)
print("OK", src)
if not args.check:
    for suffix in ("", "-store"):
        out = root / ("dist/installer/Sift-browser-extension" + args.suffix + suffix + ".zip")
        out.parent.mkdir(parents=True, exist_ok=True)
        with ZipFile(out, "w", ZIP_DEFLATED) as archive:
            for name in files:
                data = (src / name).read_bytes()
                if suffix and name == "manifest.json":
                    data = json.dumps({k: v for k, v in manifest.items() if k != "key"}, indent=2).encode()
                archive.writestr(ZipInfo(name), data, ZIP_DEFLATED)
        print(out)
