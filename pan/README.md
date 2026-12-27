# Sift 统一后台引擎 (`sift-engine`)

本目录为 **Sift（析流）** 的纯 Go 1.25（`CGO_ENABLED=0`）统一后台引擎源码，零 Python 常驻进程。单一二进制同时服务 Tauri 2 桌面宿主、远程手机 Web/PWA、[`sift-cli`](https://github.com/kaii9/sift-cli)（Agent 工具链）、浏览器扩展以及飞书 / Telegram 机器人。

> 终端用户使用说明与安装包下载见仓库根目录 [README.md](../README.md)；无头 Linux / NAS 部署见 [docs/headless.md](../docs/headless.md)。

## 架构总览

```mermaid
flowchart LR
  subgraph Clients["多端接入"]
    Tauri["Tauri 2 桌面宿主"]
    Web["手机 PWA / 浏览器扩展"]
    CLI["sift-cli / Agent Skill"]
    Bots["飞书 / Telegram 机器人"]
  end

  subgraph Engine["sift-engine (Go 1.25 · CGO_ENABLED=0)"]
    NDJSON["NDJSON RPC<br/>(stdin / stdout)"]
    HTTP["HTTP RPC / SSE<br/>(/api/rpc · /api/events · /api/files/)"]
    Core["internal/sift<br/>解析 · 队列 · SQLite 资料库 · 云归档"]
    DL["internal/core · engine · queue<br/>多连接分片 · 全局限速 · 断点续传"]
    Providers["internal/provider/*<br/>百度 / 夸克 / 123 / Mega / BT / TG / Direct"]
    Sec["SecretStore<br/>AES-256-GCM (VDS1) / Windows DPAPI"]
  end

  Tauri <-->|"UTF-8 NDJSON"| NDJSON
  Web <-->|"LAN / Tailscale / Tunnel"| HTTP
  CLI <-->|"127.0.0.1 loopback"| HTTP
  Bots --> Core

  NDJSON --> Core
  HTTP --> Core
  Core --> DL
  DL --> Providers
  Core --> Sec
  Core --> SQLite[("modernc.org/sqlite<br/>历史与字幕索引")]
  Core --> CloudJobs[("持久化云上传队列<br/>0600 原子落盘")]
  Core --> Tools["按需子进程<br/>yt-dlp / ffmpeg / ffprobe / qjs"]
```

## 双协议通信层

同一套 RPC 分发与事件中心（`eventHub`）同时驱动两条接入通道，避免桌面端与远程端维护两套业务逻辑：

| 协议层 | 实现入口 | 适用场景 | 关键设计 |
| --- | --- | --- | --- |
| **NDJSON (`stdin/stdout`)** | `cmd/sift-engine/main.go` | Tauri 2 桌面宿主本地通信 | 单一 UTF-8 行分隔 JSON 请求/响应通道，与实时事件推送解耦；配合数据目录文件锁（`lock_other.go` / `lock_windows.go`）防多开抢库 |
| **HTTP RPC + SSE** | `cmd/sift-engine/remote.go` | 手机 PWA、无头 NAS、`sift-cli`、浏览器扩展 | 提供 `/api/auth/{status,login,logout}`、`/api/rpc`、`/api/events`（SSE 实时扇出）、`/api/files/` 与静态资源；支持独立回环监听器（`127.0.0.1`）供本机 CLI/扩展调用，与局域网 / Tailscale / Cloudflare 隧道隔离 |

## 核心包职责

| 包路径 | 核心职责 |
| --- | --- |
| `cmd/sift-engine` | 引擎启动与模式切换（桌面 / `--headless` 无头服务）、NDJSON 与 HTTP/SSE 双协议路由、飞书与 Telegram 机器人接入（`bot_*.go`）、播放流（`playback.go`）、隧道管理（`tunnel.go`） |
| `internal/sift` | 音视频与图文原生解析（B 站、YouTube、抖音、快手、小红书、TikTok、X、微博、Instagram、Reddit 等）、`yt-dlp`/`ffmpeg`/`qjs` 调度、收藏夹静默同步与缓存、精准剪裁与字幕时间轴对齐、SQLite 资料库与字幕索引、多目标云端归档（Google Drive / 夸克 / rclone）、AES-256-GCM/DPAPI 凭据存储与版本更新检查 |
| `internal/core` | 网盘/直链统一门面、账户装配、目录遍历（`walk.go`）、剪贴板与验证码处理 |
| `internal/engine` | 通用 HTTP Range 多连接分片下载引擎（`download.go`）、动态分片、共享令牌桶全局限速（`ratelimit.go`）、断点状态持久化（`persist.go`）、完整性校验（`verify.go`）与稀疏文件支持 |
| `internal/queue` | 统一传输任务队列管理器（`manager.go`）、并发调度、暂停/恢复/重试/清理与归档（`archive.go`） |
| `internal/share` | 分享链接类型识别（`detect.go`）、进度聚合与分享任务协调 |
| `internal/provider/*` | 多协议下载提供方：`baidu`、`quark`、`pan123`、`mega`、`torrent`、`telegram`、`direct` |
| `internal/account` | 账号抽象与平台级秘密保护接口（macOS/Linux 与 Windows DPAPI 实现） |
| `internal/config` / `internal/fsutil` | 配置加载与跨平台原子文件写入（含 `WriteFileAtomicMode` `0600` 落盘） |

## 关键 Go 工程特性

- **零 CGO 纯 Go 构建（`CGO_ENABLED=0`）**：采用 `-tags nowebtorrent,purego_utp` 与纯 Go SQLite 驱动 `modernc.org/sqlite`，免除 C 工具链依赖，支撑 macOS / Windows / Linux（amd64 / arm64）6 目标交叉编译与无头容器部署。
- **多连接分片与全局动态限速**：`internal/engine` 支持 HTTP Range 分片并发下载、断线退避重试、断点 checkpoint 与校验；`RateLimiter`（`internal/engine/ratelimit.go`）以共享令牌桶约束全部活跃连接总带宽，支持 `SetRate` 运行时即时生效。
- **持久化云上传队列与重启恢复（v2.9.0）**：`CloudSyncService`（`internal/sift/cloud_sync.go`）统一编排 Google Drive、夸克网盘与 rclone 多目标归档；队列状态经 `fsutil.WriteFileAtomicMode(..., 0o600)` 原子写入数据目录，保留全部未完成/失败任务与有界终态历史，并在关闭/重启时将进行中的 `running` 任务安全回退为 `queued`，避免重启丢任务或状态悬空。
- **SQLite 资料库与字幕检索**：`internal/sift/history.go` 与 `history_index.go` 基于 `modernc.org/sqlite` 维护下载历史、文件 SHA-256 去重元数据以及 `subtitle_files` / `subtitle_cues` 字幕索引（含 `text_lower` 与 `(history_id, file_path)` 索引），支持跨视频定位台词片段与时间戳。
- **凭据与本机访问隔离**：`SecretStore`（`internal/sift/crypto.go`）兼容 `VDS1` 格式，macOS/Linux 采用 AES-256-GCM（`nonce(12) || tag(16) || ciphertext`、`0600` 文件权限），Windows 使用系统 DPAPI 绑定当前用户；远程服务校验访问令牌与安全中间件，Tailscale 信任撤销时主动断开存活 SSE 连接。

## 本地检查、测试与构建

```bash
cd pan

# 格式、静态分析与竞态测试（与 CI 一致）
gofmt -l .
go vet -tags nowebtorrent,purego_utp ./...
go test -race -count=3 -tags nowebtorrent,purego_utp ./...

# 零 CGO 交叉构建示例
CGO_ENABLED=0 go build -tags nowebtorrent,purego_utp -trimpath -ldflags "-s -w" -o bin/sift-engine ./cmd/sift-engine
```

### 常用启动方式

- **无头模式**：`./bin/sift-engine -headless -http 127.0.0.1:8787 -data /path/to/data`（令牌可通过 `SIFT_WEB_TOKEN` 指定，未指定时自动生成加密持久化令牌）。
- **桌面宿主模式**：不传 `-headless`，由 Tauri 2 宿主通过 `stdin/stdout` NDJSON 管道拉起并托管生命周期。
