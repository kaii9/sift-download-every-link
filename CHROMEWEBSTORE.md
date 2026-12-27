# Chrome Web Store & Edge Add-ons Listing — Sift Companion Extension

> Last Updated: 2026-12-27  
> Store Package Command: `python3 scripts/package_extension.py` → `dist/installer/Sift-browser-extension-store.zip`

---

## Store Listing (English — Primary)

**Extension Name** `[REQUIRED]`  
`Sift – Send links to desktop`

**Short Description** `[REQUIRED]` *(115 / 132 chars)*  
`Lightweight companion to send the current page, right-clicked links, or selected URLs to Sift on this computer.`

**Detailed Description** `[REQUIRED]`

```text
Send web pages, links, and selected URLs straight to the Sift desktop downloader running on your computer.

Key Features
- One-click page sending: Click the Sift toolbar icon or press Alt+Shift+S to send the current page URL and title to your Sift desktop app.
- Right-click any link: Send a single link directly without copying and pasting.
- Batch-send selected URLs: Highlight text containing multiple links, right-click, and send up to 50 deduplicated HTTP(S) URLs in one batch.
- Safe desktop review: Sent links wait in Sift's review queue so you can select, filter, or dismiss them before anything downloads.
- Separate browser pairing: Pair Chrome and Edge independently with a one-time 8-digit code generated inside Sift, and revoke access anytime.

How to Use
1. Install and open the Sift desktop app on macOS, Windows, or Linux (available at github.com/kaii9/sift-download-every-link).
2. In Sift, open Settings -> Network & Remote -> Browser extension, enable receiving, and generate an 8-digit pairing code.
3. Click the Sift extension icon in your browser, paste the 8-digit code, and click Pair.
4. Use the popup button, Alt+Shift+S, or the right-click menu on any HTTP(S) page to send links to Sift.

Privacy First
- Works strictly on your own computer: links are encrypted and delivered only to Sift listening on your local device.
- Never reads your browsing history, cookies, passwords, or page content.
- Runs with zero background polling, no web page scripts, no analytics, and no remote servers.

Support & Open Source
Source code and issue tracker: https://github.com/kaii9/sift-download-every-link
```

**Category** `[REQUIRED]`  
`Productivity`

**Single Purpose** `[REQUIRED]`  
`Sends user-selected web page URLs and links from the browser to the paired Sift desktop application on the same computer.`

**Primary Language** `[REQUIRED]`  
`English` *(with Simplified Chinese `zh_CN` localization bundled in `_locales/zh_CN/messages.json`)*

---

## Store Listing (简体中文 — Localized Store Copy)

**扩展名称**  
`Sift · 析流`

**简短描述** *(45 / 132 chars)*  
`极简轻量扩展：一键发送当前页面、右键链接或选中网址到本机 Sift 桌面端统一审核解析。`

**详细描述**

```text
将当前浏览的网页、右键超链接或选中的多条网址一键发送到本机 Sift 桌面下载器，无需手动复制粘贴。

主要功能
- 一键发送当前页：点击工具栏图标或按快捷键 Alt+Shift+S，将当前页面网址与标题发送至本机 Sift。
- 右键发送链接：在任意超链接上右键即可直接发送。
- 批量发送选中链接：框选包含多个网址的文本，右键一次提取、去重并发送最多 50 条链接。
- 桌面端统一审核：发送的链接会先进入 Sift 待审队列，支持全选、筛选或忽略，确认后才开始解析下载。
- 独立配对随时撤销：使用桌面端生成的一次性 8 位配对码完成配对，Chrome 与 Edge 互相独立，随时可撤销授权。

使用步骤
1. 在本机安装并运行 Sift 桌面端（支持 macOS / Windows / Linux）。
2. 在 Sift 打开「偏好设置 -> 网络与手机访问 -> 浏览器扩展」，开启接收并生成 8 位配对码。
3. 在浏览器点击扩展图标，输入配对码完成配对。
4. 之后即可通过弹窗按钮、Alt+Shift+S 或右键菜单发送链接。

隐私与轻量承诺
- 所有通信仅在本机完成并加密传输，不连接任何远程服务器。
- 不读取浏览历史、Cookie、密码或网页正文；无全站注入脚本、无后台轮询、无统计埋点。

开源与反馈
项目主页与问题反馈：https://github.com/kaii9/sift-download-every-link
```

---

## Graphics & Assets

| Asset | Dimensions | Status | Filename / Location |
| --- | --- | --- | --- |
| Store Icon `[REQUIRED]` | 128×128 PNG | ✅ Ready | `browser-extension/icons/128.png` |
| Toolbar Icons | 16 / 32 / 48 PNG | ✅ Ready | `browser-extension/icons/{16,32,48}.png` |
| Screenshot 1 `[REQUIRED]` | 1280×800 PNG | ⬜ Capture before upload | Capture Chrome/Edge showing extension popup + Sift desktop inbox review |
| Screenshot 2 `[RECOMMENDED]` | 1280×800 PNG | ⬜ Capture before upload | Capture right-click context menu ("Send link / Send selected links to Sift") |
| Small Promo Tile `[RECOMMENDED]` | 440×280 PNG | ⬜ Optional | Sift icon + title on Qingchuan mist backdrop |

---

## Permissions Justification

Copy each row directly into the Chrome Web Store / Edge Add-ons permission justification fields:

| Permission | Type | Justification |
| --- | --- | --- |
| `activeTab` | `permissions` | Reads the current tab's URL and title only when the user explicitly clicks the extension popup button or triggers the `Alt+Shift+S` keyboard shortcut to send the active page to their local Sift desktop app. No persistent access to other tabs or browsing history is requested. |
| `contextMenus` | `permissions` | Adds two right-click menu items ("Send link to Sift" on links and "Send selected links to Sift" on highlighted text) so users can send links to their local Sift desktop app without opening the popup. |
| `storage` | `permissions` | Stores the local pairing token in `chrome.storage.local` so users stay paired with their local Sift desktop app across restarts, and keeps short-lived duplicate-prevention hashes and last send status in `chrome.storage.session`. Does not use `chrome.storage.sync`. |
| `http://127.0.0.1/*` | `host_permissions` | Required to send encrypted POST requests strictly to the user's local Sift desktop app listening on loopback address `http://127.0.0.1:17879` for pairing, status check, and delivering user-initiated links. Never contacts any remote domain. |

---

## Privacy & Data Use Disclosure

### Data Collection

**Does the extension collect user data?** **No** *(all handling occurs locally on the user's device; zero off-device collection or transmission).*

| Data Type | Collected? | Transmitted Off-Device? | Purpose | Shared with Third Parties? |
| --- | --- | --- | --- | --- |
| Personally identifiable info | No | No | — | No |
| Health info | No | No | — | No |
| Financial info | No | No | — | No |
| Authentication info | No | No | — | No |
| Personal communications | No | No | — | No |
| Location | No | No | — | No |
| Web history | No | No | — | No |
| User activity | No | No | — | No |
| Website content | No | No | — | No |

### Data Use Certification
- [x] Data is NOT sold to third parties
- [x] Data is NOT used for purposes unrelated to the extension's core functionality
- [x] Data is NOT used for creditworthiness or lending purposes
- [x] Extension does NOT execute remote code (100% bundled Manifest V3 ES modules)

---

## Privacy Policy

**Privacy Policy URL** `[REQUIRED]`  
`https://github.com/kaii9/sift-download-every-link/blob/main/docs/extension-privacy.md`

---

## Distribution & Developer Info

- **Visibility**: Public
- **Regions**: All regions
- **Publisher Name** `[REQUIRED]`: *(Fill in your Chrome Web Store / Microsoft Partner Center publisher name)*
- **Contact Email** `[REQUIRED]`: *(Fill in your monitored developer email)*
- **Homepage URL**: `https://github.com/kaii9/sift-download-every-link`
- **Support URL**: `https://github.com/kaii9/sift-download-every-link/issues`

---

## Critical Post-Draft Step: Register Store Extension IDs in Sift Desktop

> [!IMPORTANT]
> `Sift-browser-extension-store.zip` intentionally strips the development `"key"` field from `manifest.json` so the Chrome Web Store and Microsoft Edge Add-ons can sign the package with store keys. Both stores assign their own production Extension IDs once you create a draft item.

Before publishing to users:
1. Run `python3 scripts/package_extension.py` and upload `dist/installer/Sift-browser-extension-store.zip` as a **Draft** in the Chrome Developer Dashboard (and Microsoft Partner Center for Edge Add-ons).
2. Copy the assigned 32-character Extension ID from each store dashboard.
3. Add `"chrome-extension://<CHROME_STORE_ID>": true` and `"chrome-extension://<EDGE_STORE_ID>": true` to `browserOrigins` in `pan/cmd/sift-engine/browser.go` (line 28) and ship a Sift desktop release containing those allowed origins.
4. Submit the store listing for review, noting in **Reviewer Instructions** that Sift Desktop is open-source at `https://github.com/kaii9/sift-download-every-link/releases/latest` and pairing uses a loopback listener on `127.0.0.1:17879`.

---

## Version History

| Version | Date | Changes | Status |
| --- | --- | --- | --- |
| 2.9.0 | 2026-12-27 | Lightweight MV3 link sender: activeTab + contextMenus + storage + 127.0.0.1 only, Alt+Shift+S shortcut, batch deduplication (up to 50 URLs), zero background polling | Ready for Draft |
