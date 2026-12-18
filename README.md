<div align="center">
  <img src="docs/assets/hero.jpg" alt="收藏宝库 LookSaver：书籍、影视、音乐与网盘聚合" />
</div>

# 收藏宝库 · LookSaver

**一个自托管的书影音聚合工具。** 把 Legado 书源、影视采集接口、音乐接口、网盘分享、公开频道和盘搜放进同一个搜索框：搜到就能在线读、在线看、在线听，也能导出、下载或转存到自己的网盘。

[![Release](https://img.shields.io/github/v/release/jiyueji/LookSaver?color=2f6b5e)](https://github.com/jiyueji/LookSaver/releases)
[![License](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![Vue](https://img.shields.io/badge/Vue-3-42b883?logo=vue.js&logoColor=white)](web/package.json)
[![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker&logoColor=white)](Dockerfile)

> 仓库只提供引擎，**不附带任何书源、影视站、音乐接口、频道或分享链接**。所有来源都由使用者自行配置，内容版权归各自权利人所有。

---

## 目录

- [它能做什么](#它能做什么)
- [界面速览](#界面速览)
- [5 分钟跑起来](#5-分钟跑起来)
- [第一次启动：从 0 到 1](#第一次启动从-0-到-1)
- [功能详解](#功能详解)
- [工作原理](#工作原理)
- [配置项](#配置项)
- [数据、备份与升级](#数据备份与升级)
- [常用命令](#常用命令)
- [从源码开发](#从源码开发)
- [常见问题](#常见问题)
- [安全边界](#安全边界)
- [参与贡献](#参与贡献)
- [许可](#许可)

---

## 它能做什么

一个搜索框，多个来源同时查；结果按作品归并，而不是按接口刷屏。

| 模块 | 能力 |
| --- | --- |
| **聚合搜索** | 书源、影视源、音乐源、网盘分享、公开频道、盘搜一起搜；同名作品合成一张卡，标注来源与网盘 |
| **在线阅读** | 目录、换源、字号行距、纸张配色、章节进度；导出 TXT / EPUB |
| **影视播放** | HLS / 直链代理播放、线路测速、同源线路归并、广告分片过滤、片头片尾跳过、倍速、连播、断点续看 |
| **影视下载** | 单集下载、整季打包（失败集单独记录，不中断整包）、下载任务后台执行 |
| **音乐** | 在线听、歌词、播放动效、歌单与「全部音乐」、外部歌单清单导入、找音源、下载 |
| **网盘** | 夸克 / 百度 / 115 一键转存；其它网盘展示链接与提取码，可一键复制自行保存 |
| **频道源** | 登记 Telegram 公开频道，定时或手动同步，抓取其中的网盘分享并自动分类 |
| **盘搜** | 内置 PanSou 兼容搜索入口，可在「来源」页随时开关 |
| **直播** | IPTV 频道列表、分组、EPG、频道搜索、台标失败回退 |
| **个人库** | 书架、影库、音仓三套收藏；阅读/观看进度按账号保存在服务端，换设备接着看 |
| **多用户** | 管理员 / 普通用户、邀请码注册、按账号隔离数据、导出/转存/下载次数限制 |
| **部署** | 单文件二进制，前端已嵌入；Windows / Linux / macOS / Docker 均可运行；支持 PWA |

---

## 界面速览

**搜索：一本书、一部剧、一首歌、一组网盘链接，出现在同一页。**

![聚合搜索](docs/screenshots/search.jpg)

**发现：每日热门海报，点一张就带回搜索找源。**

![发现页](docs/screenshots/discover.jpg)

**详情：同源线路自动归并，可测速、可展开重复线路。**

![影音详情](docs/screenshots/detail.jpg)

**阅读器：目录、换源、字号行距、纸张配色与进度记忆。**

![阅读器](docs/screenshots/reader.jpg)

**来源：书源导入、分级、体检、启停；影视源、音乐源、盘搜各占一个页签。**

![来源管理](docs/screenshots/sources.jpg)

**直播与音仓：频道搜索、台标回退、歌词与底部播放条。**

![直播](docs/screenshots/live.jpg)

![音仓](docs/screenshots/music.jpg)

**手机端：顶栏换行不藏入口，音仓表格自动变卡片。**

<p>
  <img src="docs/screenshots/mobile-search.jpg" width="300" alt="手机搜索" />
  <img src="docs/screenshots/mobile-music.jpg" width="300" alt="手机音仓" />
</p>

---

## 5 分钟跑起来

### 方式一：Windows 一键启动（推荐）

1. 打开 [Releases](https://github.com/jiyueji/LookSaver/releases)，下载 `looksaver-windows-amd64.zip`。
2. 解压到任意可写目录，例如 `D:\LookSaver`。**不要只把 exe 拖出来**，`start-windows.bat`、说明文件和 exe 要放在一起。
3. 双击 **`start-windows.bat`**（或直接双击 `looksaver.exe`）。
4. 浏览器会自动打开 `http://127.0.0.1:8080`；没弹出就手动访问。
5. 首次打开按提示设置管理员账号密码，设置完自动登录。

黑色窗口就是服务本身，使用期间不要关；关掉窗口即停止。数据库和密钥都在 exe 旁边的 `data` 目录。

> 想换端口：在该目录打开命令行，先执行 `set LOOKSAVER_ADDR=:9000`，再用 `start-windows.bat` 启动（直接在资源管理器双击不会继承这个变量）。
> 想让局域网其它设备访问：用 `set LOOKSAVER_ADDR=0.0.0.0:8080`，并放行系统防火墙。

### 方式二：Linux / macOS

```bash
tar -xzf looksaver-linux-amd64.tar.gz   # macOS 用 darwin-arm64 / darwin-amd64 包
cd looksaver-linux-amd64
chmod +x looksaver start.sh
./start.sh
```

然后打开 `http://127.0.0.1:8080`。ARM 设备（群晖、树莓派、Oracle 小机）选 `linux-arm64`。

macOS 首次运行若被 Gatekeeper 拦截，可在「系统设置 → 隐私与安全性」里点「仍要打开」，或执行：

```bash
xattr -dr com.apple.quarantine ./looksaver
```

长期运行建议交给 systemd：

```ini
[Unit]
Description=LookSaver
After=network.target

[Service]
WorkingDirectory=/opt/looksaver
ExecStart=/opt/looksaver/looksaver serve
Restart=always
User=looksaver

[Install]
WantedBy=multi-user.target
```

### 方式三：Docker / NAS

用仓库里的 `docker-compose.yml`：

```bash
cp .env.example .env      # 可以不填，密钥会自动生成
docker compose up -d
```

> compose 默认把容器映射到宿主机的 **8081**（和旧项目的 8080 错开），
> 打开 `http://localhost:8081` 初始化管理员；想换端口就在 `.env` 里设 `LOOKSAVER_PORT`。

或者直接从源码构建：

```bash
docker build -t looksaver:local .
docker run -d --name looksaver -p 8080:8080 \
  -v looksaver-data:/data \
  -e LOOKSAVER_ADMIN_PASSWORD='换成你的密码' \
  looksaver:local
```

打开 `http://localhost:8080`（NAS 上换成那台机器的 IP）。

> 数据放在命名卷 `looksaver-data`。容器以非 root 用户运行，直接挂宿主目录时先确认目录可写
> （Linux 上可 `sudo chown -R 65532:65532 ./data`）。Release 构建也会推送
> `ghcr.io/jiyueji/looksaver` 镜像，若包已公开可直接替换镜像名。

### 方式四：从源码运行

需要 **Go 1.26+** 和 **Node 22+**：

```bash
git clone https://github.com/jiyueji/LookSaver.git
cd LookSaver

cd web
npm ci
npm run build        # 产物写入 internal/web/dist，会被 Go embed 进二进制
cd ..

go build -o bin/looksaver ./cmd/looksaver
./bin/looksaver serve
```

Windows PowerShell 也可以直接用现成脚本：

```powershell
.\scripts\run-local.ps1 -Build
```

---

## 第一次启动：从 0 到 1

程序启动后只有「引擎」，还没有任何来源。按下面顺序配置，十分钟内可以完成一套可用的环境。

### 第 1 步：创建管理员

首次访问会进入初始化页面，设置用户名和密码。也可以在启动前指定：

```bash
LOOKSAVER_ADMIN_USER=admin
LOOKSAVER_ADMIN_PASSWORD=一个足够长的密码
```

账号建好后建议从环境变量里删掉密码。之后新增用户走「设置 → 邀请码」，把地址和邀请码发给对方即可。

### 第 2 步：导入书源

进入 **来源 → 书源**，三种导入方式任选：

- 选择一个 Legado 书源 JSON 文件；
- 填一个远程 JSON 地址；
- 直接把 JSON 文本粘进输入框。

导入后会按能力自动分级：

| 等级 | 含义 |
| --- | --- |
| **纯规则** | 只用选择器，速度最快、最稳定 |
| **规则 + 脚本** | 含 `@js` / `<js>`，会执行源里的 JavaScript |
| **依赖动态页** | 需要浏览器环境或额外接口 |
| **配置不全** | 搜索、详情、目录、正文四段规则有缺失 |

点 **开始体检**，用真实关键词跑一遍搜索，只保留能返回结果的源。两千多条源里通常只有几十条长期健康，日常够用。

> 仓库不提供书源清单。书源是抓取规则与站点地址的组合，请自行准备并遵守目标站点的使用条款。

### 第 3 步：配置影视 / 音乐源

进入 **来源 → 影视源 / 音乐源**，或在设置页的影音源面板里编辑。支持：

| 类型 | 填什么 | 说明 |
| --- | --- | --- |
| `cms` | 苹果 CMS 采集接口地址 | 搜索、详情、播放列表、直链/HLS |
| `jellyfin` / `emby` | 服务地址 + API Key | 播放自己的媒体库 |
| `subsonic` | 服务地址 + 账号密码 | Navidrome / Airsonic / Gonic |
| `music` | `https://music.163.com` 或 NeteaseCloudMusicApi 兼容地址 | 网易云公开接口可直接搜、可试听；填兼容服务可获取更多音质 |
| `shares` | 无需填写 | 把已导入的网盘分享挂到作品下 |

推荐源弹窗里，网易云一行后面有 **填 Cookie** 和 **扫码登录**：登录后可以访问该账号本身有权访问的内容；平台会员曲目仍受平台规则限制，本项目不做绕过。

配置示例：

```json
{
  "sources": [
    {
      "name": "我的媒体库",
      "type": "jellyfin",
      "base": "http://192.168.1.10:8096",
      "token": "<API_KEY>",
      "enabled": true
    },
    {
      "name": "我的歌库",
      "type": "subsonic",
      "base": "http://192.168.1.10:4533",
      "user": "<用户名>",
      "password": "<密码>",
      "enabled": true
    },
    { "name": "站内分享库", "type": "shares", "enabled": true }
  ]
}
```

接本机或局域网服务时，需要设置 `LOOKSAVER_ALLOW_PRIVATE_SOURCES=1`，否则会被 SSRF 防护拦下。

### 第 4 步：绑定网盘（可选）

要用「一键转存」，进入 **网盘 → 绑定新账号**：

1. 选择夸克 / 百度 / 115；
2. 在浏览器登录对应网盘网页版；
3. F12 → Network，随便点一个请求，复制 Request Headers 里的整行 `Cookie`；
4. 粘进输入框，点「验证并绑定」。

Cookie 会用服务端密钥加密后存入本地数据库，不会上传到任何第三方。Cookie 会过期，失效后重新复制即可。

> 没有绑定网盘也能用：转存弹窗会按网盘分组列出链接和提取码，支持复制后自行保存。

### 第 5 步：登记频道源（可选）

进入 **频道源**，填 Telegram 公开频道名（例如 `@somechannel`），选择分类（影视 / 书籍 / 音乐 / 综合），保存后同步。

- 只抓 `t.me/s/<频道>` 的公开网页预览，私密群和邀请链接抓不到；
- 国内网络通常需要代理：设置 `LOOKSAVER_TG_PROXY=http://127.0.0.1:7897`，程序也会尝试读取系统代理；
- 支持定时同步：`LOOKSAVER_TG_SYNC_INTERVAL=6h`；
- 综合分类会按标题和链接自动判断资源类型。

### 第 6 步：打开盘搜（可选）

**来源 → 盘搜** 里打开开关，搜索时会额外查询 PanSou 兼容接口。盘搜实例偶有超时，搜索页会在超时后给出提示，不影响其它来源的结果。

### 第 7 步：开始搜索

回到搜索页输入关键词。结果会按作品归并，并在卡片底部标出：

- 可在线看 / 听；
- 可转存，以及具体网盘（夸克、百度、115、UC、阿里…）；
- 来源（书源、影视源、音乐源、频道名、盘搜）。

搜索框支持 `Ctrl/Cmd + K` 快速聚焦；搜索条件会同步到地址栏，刷新和分享链接都能复现。

---

## 功能详解

### 聚合搜索与结果归并

- 多来源并发搜索，结果流式返回，不必等最慢的源。
- 同名、同类型的资源合并成一张卡；书籍与影视即使同名也不合并。
- 「全部 / 影视 / 书籍 / 音乐」四个页签，数字只统计当前真正展示的行。
- 筛选支持「可转存 / 可下载 / 在线看听」，也可以只看标题命中关键词的结果。
- 「源状态」弹窗按书源、影视源、音乐源、频道、盘搜分页展示健康度，可单独重试。
- 无结果、弱结果、超时都有明确提示，不会用空卡片占位。

### 阅读

- 目录搜索、上一章 / 下一章、章节内进度恢复。
- 字号、行距、纸张配色可调，设置记在本机。
- 抓回的是源站防盗提示而不是正文时，会给出「重试这一章 / 换个源读这一章」，不把提示当正文排版。
- 支持导出 TXT / EPUB；导出任务在后台执行，可在任务中心查看进度与下载。

### 影视

- 详情页线路按「来源 + 画质 + 集数」归并，重复镜像站折叠为「同源 ×N」，可展开查看。
- 线路测速，按延迟推荐最快线路。
- HLS 代理播放，自动处理 AES-128 加密分片；过滤常见广告分片，支持片头片尾跳过。
- 播放器支持快捷键、倍速、选集、自动连播、记忆播放位置。
- 单集下载与整季打包；某集失败只记录缺失，不中断整包。

### 音乐

- 搜索、在线听、下载、歌词滚动与播放动效。
- 「全部音乐」是全部曲目的集合，也可以自建歌单；切歌单不会把总数清零。
- 支持导入外部歌单清单（网易云歌单 JSON、B 站收藏夹 JSON、通用数组、一行一首）。
- 缺文件的曲目可以「找音源」，从已配置的音乐源重新解析。
- 推荐源支持网易云 Cookie / 扫码登录，登录态只保存在本机配置。

### 网盘

- 一键转存：夸克、百度、115。
- 目录选择器支持浏览网盘真实目录、面包屑跳转、新建不存在的层级。
- 其它平台（UC、阿里、123、天翼、迅雷、蓝奏等）不静默丢弃：展示链接、提取码和复制按钮。
- 同一作品的多条分享按网盘分组，详情里标注来源与提取码。
- 转存、下载都有后台任务与失败原因，不阻塞页面。

### 频道源

- 支持公开 Telegram 频道，自动抓取网页预览中的网盘链接和提取码。
- 频道可编辑名称、链接、分类；支持单频道同步、全量重抓、删除。
- 综合分类自动判断资源属于影视、书籍还是音乐。
- 同步失败会显示具体原因（代理、超时、频道不存在），并支持一键重试。

### 直播

- IPTV 列表导入、频道分组、频道名搜索。
- 台标加载失败自动回退为首字占位，不再满屏破图。
- EPG 节目单、频道切换、全屏播放。

### 任务中心

- 书籍导出、网盘转存、影视下载统一排队展示。
- 显示进度、耗时、文件大小、缺失集数；完成后可下载到本机或再存一次网盘。
- 任务在服务端执行，关闭页面不中断。

### 多用户与配额

- 管理员可生成邀请码、管理用户、重置密码、停用账号。
- 书架、影库、音仓、播放进度均按账号隔离，换设备登录后继续。
- 可设置每日导出、转存、影音下载次数上限，避免多人使用时打爆源站或带宽。

---

## 工作原理

```mermaid
flowchart LR
    B["浏览器 / PWA<br/>Vue 3"] -->|HTTP + SSE| A["Go HTTP API"]
    A --> S["搜索编排器"]
    S --> L["Legado 书源引擎"]
    S --> M["影视 / 音乐源适配器"]
    S --> P["PanSou 盘搜"]
    S --> T["Telegram 频道索引"]
    S --> D["网盘分享库"]
    L --> N["第三方站点"]
    M --> N
    P --> N
    T --> N
    A --> DB[("SQLite<br/>作品 / 书架 / 任务 / 账号")]
    A --> C["媒体代理<br/>HLS / 直链 / 下载"]
    C --> N
    A --> E["导出<br/>TXT / EPUB"]
    A --> DR["网盘驱动<br/>夸克 / 百度 / 115"]
    DR --> CL["个人网盘"]
```

一次搜索的生命周期：

```mermaid
sequenceDiagram
    participant U as 用户
    participant W as 前端
    participant A as API
    participant O as 搜索编排
    participant R as 各类源

    U->>W: 输入关键词
    W->>A: GET /api/v1/search（SSE）
    A->>O: 并发分发
    O->>R: 书源 / 影视 / 音乐 / 盘搜 / 频道
    R-->>O: 增量结果
    O-->>A: 归一化、去重、归并
    A-->>W: event: item / status / done
    W->>U: 逐条上屏，标注来源与网盘
```

技术栈：

| 层 | 选型 |
| --- | --- |
| 后端 | Go 1.26，标准库 `net/http`，SQLite（纯 Go 驱动，无 CGO） |
| 前端 | Vue 3 + TypeScript + Vite，自绘组件与弹层 |
| 播放 | HLS.js + 服务端代理，AES-128 分片解密 |
| 部署 | 单二进制（前端 `embed`）/ Docker / GHCR |
| 测试 | `go test ./...`、`vue-tsc`、接口冒烟脚本 |

目录结构：

```text
LookSaver/
├── cmd/looksaver/         入口：serve / migrate / user / invite / tgsync / healthcheck
├── internal/
│   ├── api/               HTTP 接口、SSE 搜索、任务、网盘、频道
│   ├── source/legado/     Legado 规则引擎（选择器、JS、分页）
│   ├── media/             影视 / 音乐源适配、播放代理、下载
│   ├── drive/             夸克 / 百度 / 115 驱动
│   ├── sharelink/         分享链接识别、提取码解析
│   ├── tgsrc/ tgsync/     频道抓取与同步
│   ├── export/            TXT / EPUB 导出
│   ├── store/             SQLite 访问与迁移
│   └── web/               内嵌前端产物
├── web/                   Vue 3 前端
├── docs/                  产品、技术、UI 文档与截图
└── scripts/               启停、开机自启、冒烟、发布启动脚本
```

---

## 配置项

全部通过环境变量配置，不写配置文件。

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `LOOKSAVER_ADDR` | `:8080` | 监听地址，如 `:9000`、`127.0.0.1:8080` |
| `LOOKSAVER_DB` | `./data/looksaver.db` | SQLite 路径，首次启动自动创建 |
| `LOOKSAVER_SECRET` | 空 | JWT 与 Cookie 加密主密钥，≥32 字节；留空自动生成到数据目录 `.secret` 并复用 |
| `LOOKSAVER_ADMIN_USER` | `admin` | 初始管理员用户名 |
| `LOOKSAVER_ADMIN_PASSWORD` | 空 | 初始管理员密码，建好后建议移除 |
| `LOOKSAVER_ALLOW_REGISTER` | `false` | 是否允许公开注册；关闭时只能凭邀请码注册 |
| `LOOKSAVER_TG_PROXY` | 空 | 抓 Telegram 的 HTTP 代理，如 `http://127.0.0.1:7897` |
| `LOOKSAVER_TG_BASE` | `https://t.me` | 频道预览页根地址，可换镜像 |
| `LOOKSAVER_TG_SYNC_INTERVAL` | 空 | 自动同步间隔，如 `6h`；不填只手动同步 |
| `LOOKSAVER_DAILY_EXPORT_LIMIT` | `0` | 每账号每日导出次数，`0` 不限 |
| `LOOKSAVER_DAILY_TRANSFER_LIMIT` | `0` | 每账号每日转存次数，`0` 不限 |
| `LOOKSAVER_DAILY_MEDIA_LIMIT` | `0` | 每账号每日影音下载集数，`0` 不限 |
| `LOOKSAVER_ALLOW_PRIVATE_SOURCES` | `false` | 允许源访问内网地址；接自建 Jellyfin / Navidrome 时打开 |
| `LOOKSAVER_TRUSTED_PROXIES` | 空 | 可信反代网段（逗号分隔的 IP / CIDR）。只有直连方落在这些网段里时，登录限流才采信 `X-Forwarded-For`；留空只认 `RemoteAddr`，直连部署无法靠伪造该头绕过限流 |
| `LOOKSAVER_DRIVE_MOCK` | `false` | 网盘转存走本地模拟实现，仅用于演示与测试 |
| `LOOKSAVER_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `LOOKSAVER_WEB_DIR` | 空 | 开发时指向磁盘前端目录；生产使用内嵌资源 |

---

## 数据、备份与升级

| 内容 | 位置 |
| --- | --- |
| 数据库 | `data/looksaver.db` |
| 密钥 | `data/.secret` |
| 封面缓存、导出文件、模拟网盘 | `data/` 下 |

**备份就是复制整个 `data` 目录。** `.secret` 一定要保留：删掉后所有网盘 Cookie 无法解密，登录态也会全部失效。

升级：

1. 停止旧进程；
2. 备份 `data`；
3. 用新版本二进制替换旧文件；
4. 启动。数据库迁移在启动时自动执行。

---

## 常用命令

```bash
looksaver serve          # 启动服务（默认命令）
looksaver version        # 查看版本
looksaver healthcheck    # 健康检查，返回码 0 表示正常
looksaver migrate        # 只执行数据库迁移
looksaver user           # 账号管理：重置密码、改角色、停用
looksaver invite         # 生成邀请码
looksaver tgsync         # 手动同步一次频道
```

---

## 从源码开发

```bash
# 前端热更新（另开终端）
cd web && npm run dev

# 后端指向磁盘前端，改完刷新即可
LOOKSAVER_WEB_DIR=web/dist go run ./cmd/looksaver serve

# 全量测试
go test ./...

# 前端类型检查与构建
cd web && npm run typecheck && npm run build
```

Windows：

```powershell
.\scripts\run-local.ps1 -Build   # 编前端 + 编后端 + 起服务
.\scripts\stop-local.ps1         # 停止
.\scripts\install-autostart.ps1  # 开机自启
```

接口冒烟（服务需已启动）：

```bash
node scripts/smoke.mjs
```

更多设计细节见 [`docs/技术设计.md`](docs/技术设计.md)、[`docs/产品文档.md`](docs/产品文档.md)、[`docs/影音源配置.md`](docs/影音源配置.md)。

---

## 常见问题

**页面打不开？**
确认黑色窗口或容器仍在运行；检查 `8080` 是否被占用，或换 `LOOKSAVER_ADDR=:9000`。

**搜索很慢 / 某些来源没结果？**
顶部毫秒数是本机接口耗时，不代表第三方站点。去「来源 → 源状态」看各源健康度，把长期超时的源停用。

**频道同步提示连不上 t.me？**
这是网络可达性问题。配置 `LOOKSAVER_TG_PROXY` 指向本机代理（Clash 常见端口 `7897`），或确认系统代理已开启后重试。

**转存提示 Cookie 失效？**
重新登录网盘网页版，复制新的整行 Cookie 覆盖旧值。Cookie 过期是正常现象。

**没有绑定网盘，还能用转存吗？**
能。弹窗会按网盘列出链接和提取码，复制后自行保存；绑定账号后才走一键转存。

**导入书源提示地址不安全？**
默认禁止源访问内网地址，防止 SSRF。调试自建源时设置 `LOOKSAVER_ALLOW_PRIVATE_SOURCES=1`。

**手机能用吗？**
能。同一局域网访问 `http://<电脑IP>:8080`，在浏览器里「添加到主屏幕」即可作为 PWA 使用。

**忘记管理员密码？**
用 `looksaver user passwd <用户名>` 重置密码（不需要启动服务）；或删除 `data` 目录重来（数据会一起丢失）。

---

## 安全边界

- **不内置内容源。** 书源、影视源、音乐接口、频道、分享链接都需要自行配置。
- **不绕过付费墙或 DRM。** 只能访问你本人有权访问的内容；网易云登录只恢复账号自身权限。
- **Cookie 加密存储。** 网盘与音乐登录态使用服务端密钥加密后落库，不上传到第三方。
- **SSRF 防护。** 默认禁止源访问内网地址；确需连接自建媒体服务时显式开启。
- **反代感知限流。** `X-Forwarded-For` 只在配置了 `LOOKSAVER_TRUSTED_PROXIES` 且直连方落在可信网段时才采信；公网部署请把反代所在网段配上，直连部署保持留空。
- **权限分级。** 来源、网盘、用户管理仅管理员可改；普通用户的数据相互隔离。
- **配额可调。** 多人使用时建议设置每日导出、转存、下载上限。

---

## 参与贡献

欢迎提交 Issue 和 Pull Request。提交前请确保：

1. `go test ./...` 通过；
2. `cd web && npm run typecheck` 通过；
3. 不把 `data/`、Cookie、书源清单、频道列表或任何个人配置提交进仓库；
4. 新增功能附带必要的测试或说明。

---

## 许可

[AGPL-3.0](LICENSE)。如果修改后对外提供服务，需要按许可证公开你的修改。

本项目仅用于学习与技术研究，不存储、不分发、不索引任何音视频或文字内容。所有第三方内容的版权归各自权利人所有，请支持正版。
