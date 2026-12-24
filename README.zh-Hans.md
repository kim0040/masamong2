# Masamong 2

[English](README.md) | [한국어](README.ko.md) | [日本語](README.ja.md) | **简体中文** | [Español](README.es.md)

![许可证：MIT](https://img.shields.io/badge/%E8%AE%B8%E5%8F%AF%E8%AF%81-MIT-blue) ![支持的平台：macOS · Windows · Linux · FreeBSD](https://img.shields.io/badge/%E6%94%AF%E6%8C%81%E7%9A%84%E5%B9%B3%E5%8F%B0-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20FreeBSD-lightgrey) ![Discord 机器人](https://img.shields.io/badge/Discord-%E6%9C%BA%E5%99%A8%E4%BA%BA-5865F2)

![Masamong](assets/brand/deploy/readme-banner-zh-Hans.png)

**Masamong 是一个常驻在你朋友 Discord 服务器里的 AI 机器人。** 它会记住房间里说过的话，像朋友一样回答“我们上次决定去哪里露营来着？”这样的问题，还能在聊天过程中查询天气、股价、汇率、餐厅和新闻。设置在一个只在你自己电脑上打开的网页控制台（设置页面）里完成。

简单来说：

- **像朋友一样聊天** —— 每个房间可设置人设和回复规则
- **记住房间** —— 实时 Discord 消息和导入的 KakaoTalk 聊天记录；每个房间只搜索自己的记忆
- **查询信息** —— 天气、预警和地震（韩国）、股票、汇率、网络搜索、地点、图片、投票、总结
- **个人助手** —— 提醒、每日早间运势私信、学校通知订阅（韩国大学）
- **控制成本** —— 每月预算以及按工具、按人设置的限额
- **运行在你自己的机器上** —— 你自己安装一份并使用自己的 API 密钥（使用 AI 服务的一长串密码）；控制台只在 `127.0.0.1` 上打开，练习模式可以免费体验

![首页：服务、Discord、数据库、模型和记忆状态、本月支出](docs/images/readme/zh-Hans/home.png)

版本：`1.12.2`

**目录**：[准备工作](#准备工作) · [快速开始](#快速开始) · [如果不能用](#如果不能用) · [功能](#功能) · [截图](#截图) · [在 Discord 中使用](#在-discord-中使用) · [费用与外部服务](#费用与外部服务) · [更新与卸载](#更新与卸载) · [文档](#文档) · [开发者](#开发者) · [用 AI 安装](#用-ai-编程助手安装) · [许可证](#许可证) · [免责声明](#免责声明)

## 准备工作

- **一台一直开着的电脑。** 只有这台电脑开机且未休眠时，机器人才会回复。家里的电脑、Mac、小型 Linux 服务器或 Raspberry Pi（2 代及以上，或 Zero 2 W）都够用：1 核、512 MB 内存、1 GB 磁盘。
- **一个你可以添加机器人的 Discord 服务器。** 是你自己创建的，或你在其中拥有“管理服务器”权限。
- **充了几美元的 AI 密钥。** OpenRouter 最简单，一个密钥就能用全部功能。需要预先充值，最少充 5 美元（用银行卡付款时税前约 5.80 美元）。一次回复通常花费不到 1 美分，达到每月预算（不改的话是 10 美元）后机器人就会停止。

Masamong 本身免费。想先看看的话，练习模式不需要密钥，也不需要 Discord。

## 快速开始

### 快速安装

**中国大陆等一些网络会屏蔽 GitHub 的脚本文件，下面的那一行命令就下载不了。** 这时请从 [Releases](https://github.com/kim0040/masamong2/releases/latest) 页面下载适合你电脑的文件，运行里面的安装程序，步骤见 [wiki › 安装](https://github.com/kim0040/masamong2/wiki/Installation)（英语）。

按运行机器人的那台电脑来操作。不需要 Git、Go，也不需要管理员权限。

#### Windows 10 或 11

1. 按下 Windows 键，输入 `powershell`，然后按 Enter。（命令提示符不行：下面这行命令在那里无法运行。）
2. 复制下面这一行，在窗口里点右键粘贴，然后按 Enter。

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. 等一两分钟，浏览器里会打开首次设置页面。如果没有打开，在同一个窗口里输入 `masamong open`。

不想敲命令的话，下载 [masamong_windows_amd64.zip](https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip)（ARM 处理器的电脑请从 [Releases](https://github.com/kim0040/masamong2/releases/latest) 页面下载 `masamong_windows_arm64.zip`），右键点击它，选择**全部解压缩**，依次打开新生成的文件夹和里面的文件夹，双击 **Install Masamong**。文件来自互联网，Windows 可能会先询问：在“打开文件 - 安全警告”中点击**运行**；在“Windows 已保护你的电脑”中点击**更多信息**，再点击**仍要运行**。

如果因为 Windows 或杀毒软件拦截而没有装上，请看 [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong)（英语）。

#### Mac（macOS 13 或更高版本）

1. 按 Command+空格，输入 `终端`（或 `terminal`），然后按 Return。会打开一个用来输入命令的窗口。
2. 复制下面这一行，用 Command+V 粘贴，然后按 Return。

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. 浏览器里会打开首次设置页面。如果没有打开，输入 `~/.local/bin/masamong open`（在新窗口里只输入 `masamong open` 就可以）。

#### 带桌面的 Linux、FreeBSD

1. 打开终端。
2. 粘贴下面这一行，按 Enter。前面不要加 `sudo`。

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. 浏览器里会打开首次设置页面。如果没有打开，输入 `~/.local/bin/masamong open`（在新窗口里只输入 `masamong open` 就可以）。

如果 Debian、Ubuntu 或 Raspberry Pi OS 提示没有 `curl`，先运行 `sudo apt install curl`（FreeBSD 上以 root 运行 `pkg install curl`）。

#### 没有屏幕的服务器或 Raspberry Pi

1. 用将要运行机器人的账户直接登录服务器（`ssh user@server`）。不要用 `su` 或 `sudo -i` 切换。
2. 在服务器上运行下面三行：

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

   它们依次是：安装、启动机器人服务、让机器人随服务器启动并在你退出登录后继续运行。如果最后一行又显示了一条命令，请把它也运行一次：有些系统只允许管理员更改这项设置，没有 systemd 的系统则需要用 `crontab -e` 添加一行。

3. 在你自己的电脑上也安装 Masamong，但不要打开首次设置页面。macOS 或 Linux：

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
   ```

   Windows（PowerShell）：

   ```powershell
   $env:MASAMONG_NO_BROWSER = '1'
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

4. 关掉那个窗口，打开一个新窗口，把 `user@server` 换成你在 `ssh` 后面写的地址，然后输入：

   ```bash
   masamong connect user@server
   ```

   服务器的控制台会在你的浏览器中打开，并且已经登录。SSH 可能会要求你输入两次密码。首次设置就在这里完成。

5. 完成后按 Ctrl+C。机器人在服务器上继续运行，不需要开放任何端口。

使用 SSH 密钥文件、只用 `ssh` 打开控制台以及各条错误信息，见 [wiki › Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console)（英语）。

---

上面的安装命令会下载适合你系统和处理器的发布版本，用发布版本里的 `SHA256SUMS` 校验，然后安装到你自己的用户文件夹。在 macOS、Linux 和 FreeBSD 上，如果程序文件夹不在 PATH（系统查找命令的文件夹列表）中，它还会在你的 shell 配置文件里加一行。再运行一次同样的命令就是更新。选择版本等选项见 [wiki › 安装](https://github.com/kim0040/masamong2/wiki/Installation#install-options)（英语）。

### 首次设置

首次设置页面是控制台的一部分，打开它不需要创建密码或账号。一共五步：

1. **基本设置**：选择机器人回复用的语言。其他保持原样即可。
2. **AI 密钥**：[创建密钥并充值](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key)（英语），然后把密钥粘贴到页面上。如果用的是 OpenRouter 以外的公司的密钥，还要点击**使用 … 的推荐模型**和**使用这些模型**。
3. **Discord**：[创建机器人](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot)（英语），打开 **Message Content Intent**，粘贴机器人的令牌（它的长密码），把它邀请进你的服务器。
4. **第一个房间**：选择机器人回复的频道、什么时候回复，以及它响应哪些名字。
5. **打个招呼**：在 Discord 里叫机器人。页面会显示它是否回复了，没回复的话也会说明原因。

想先看看的话，在第一个页面点击**试用练习模式**：用示例数据，不需要密钥和 Discord，也没有费用。

### 打个招呼

在你选的频道里输入 `@`，从列表里选中机器人，打个招呼。

只有电脑开机且未休眠时，机器人才会回复。想让它在电脑重启后也启动，请在首次设置最后一页打开**登录时启动**（服务器上是**随服务器启动**），或运行 `masamong autostart on`。

想再次打开控制台，可以打开开始菜单（Windows）、应用菜单（Linux）或个人文件夹里“应用程序”文件夹（Mac）中的 Masamong，点击任务栏时钟旁或菜单栏的图标，或者输入 `masamong open`。服务器的话，在你自己的电脑上输入 `masamong connect user@server`。

### 如果不能用

- **提示找不到 `masamong`：** 打开一个新的终端窗口，或使用完整路径：`~/.local/bin/masamong open`（Windows：`& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open`）。
- **机器人什么都不说：** 在控制台打开**服务器与房间**，进入你的房间，点击**为什么没有回复？**
- **控制台打不开：** 再运行一次 `masamong open`（服务器请用 `masamong connect user@server`）。
- **其他问题：** 运行 `masamong doctor`（状态检查），查看 [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting)（英语），仍然不行就[提交一个 issue](https://github.com/kim0040/masamong2/issues/new/choose)。不要在 issue 里写密钥或令牌。

> 在用 Claude Code、Codex 等编程助手？可以[让它来安装 Masamong](#用-ai-编程助手安装)。

## 功能

- **像朋友一样聊天**：每个房间都可以设置人设（随意、礼貌或自定义）和回复规则（每条消息 / 被叫到时 / 仅命令 / 关闭）。内置韩语、英语、日语、简体中文和西班牙语。
- **记住房间**：实时 Discord 消息和导入的 KakaoTalk 聊天记录（CSV）会成为记忆。每个房间**只搜索属于自己的记忆**；其他房间、服务器和私信绝不会混入。记忆里没有的内容，机器人不会编造。
- **工具**：天气（韩国用韩国气象厅 KMA，其他地区用 Open-Meteo）、地震和天气预警自动推送（韩国）、股票行情、汇率、网络搜索、韩国地点（Kakao Map）、链接阅读、图片、投票、频道总结、发言排行。机器人会在对话中自行调用这些工具，你也可以使用 `!天气 上海` 或 `/天气` 这样的命令。当工具查不到结果时，机器人会继续聊天，而不是显示错误卡片。
- **个人助手**：提醒（“明天 3 点提醒我”，确认后才会创建）、每日早间运势私信、学校通知订阅（韩国大学）。运势和学校通知都需要本人单独同意，随时可以撤回并删除。
- **仅限韩国的功能**：预警和地震（KMA）、地点搜索（Kakao Map）和学校通知只覆盖韩国。如果你设置的是其他语言和时区，预警和学校通知一开始是关闭的，可以在**工具 → 功能开关**中打开。天气、股票、汇率和网络搜索在任何地方都能用。
- **主动发言**（可选）：机器人可以在问题没人回答或大家商量计划时主动插话。关闭 / 仅记录判断 / 实际发言。
- **成本控制**：每月预算、按工具和按人设置的每日限额、按模型记录的费用账本。达到预算就会停止。
- **控制台**：状态检查、对话历史（逐步查看机器人为什么这样回答）、日志、备份与恢复、诊断。只在 `127.0.0.1` 上打开；访问远程服务器请通过 SSH 隧道。
- **练习模式**：用示例数据随便体验，不需要密钥，也不产生费用。

## 截图

| 首次设置 | 首页 |
|---|---|
| ![首次设置：基本设置、AI 密钥、Discord、第一个房间、打个招呼](docs/images/readme/zh-Hans/setup.png) | ![首页：服务、Discord、数据库、模型和记忆状态、本月支出](docs/images/readme/zh-Hans/home.png) |
| **回答实验室** —— 用房间的设置提问，查看依据、费用和耗时 | **记忆浏览器** —— 搜索机器人记住的内容，进行修正或排除 |
| ![回答实验室](docs/images/readme/zh-Hans/lab.png) | ![记忆浏览器](docs/images/readme/zh-Hans/memory.png) |
| **房间设置** —— 何时回复、人设、附加规则，保存前先测试 | **工具** —— 天气、预警、股票、汇率、搜索、地点：开关和限额 |
| ![房间设置](docs/images/readme/zh-Hans/room.png) | ![工具](docs/images/readme/zh-Hans/tools.png) |

所有截图都来自**练习模式**（四个虚构人物之间的示例聊天，使用离线的模拟模型）。不会显示任何真人的对话。其他语言的界面截图请参阅[多语言截图集](docs/images/readme/README.md)。

## 添加记忆（可选）

在**记忆块 → 导入 KakaoTalk 聊天**中上传聊天记录导出文件（CSV）。确认预览以及预计的时间和费用后，它会在后台建立索引，完成后把该记忆块连接到房间。Discord 消息从机器人加入时起就会被记住，机器人离线期间最多 7 天的消息也会补全。导入他人的对话之前，请务必告知该房间的成员。

## 在 Discord 中使用

直接和它说话即可，例如“这周末首尔会下雨吗？”“上次说带帐篷的是谁来着？”（根据房间的回复规则，可能需要用 `@` 叫它）。

也可以使用命令。前缀命令需要开启 Message Content Intent。前缀词跟随机器人的语言（此处显示的是中文）。

| 前缀命令 | 斜杠命令 | 功能 |
|---|---|---|
| `!天气 北京` | `/天气` | 当前天气和最长 14 天的预报（超过一周较粗略） |
| `!预警`, `!灾害` | `/预警` | 天气预警、地震 |
| `!行情 AAPL` | `/行情` | 股票行情 |
| `!汇率 日元 50000` | `/汇率` | 汇率：不带选项时，以你所在地区的货币显示主要货币的汇率；指定`货币`（代码或名称）时，显示它折合你所在地区货币和主要货币的汇率；指定`基准货币`时，以该货币显示主要货币的汇率（与`货币`同时指定时，双向换算这两种货币：`!汇率 美元 欧元`）；再加上`金额`则换算该金额 |
| `!搜索 …` | `/搜索` | 网络搜索 |
| `!地点 Seongsu cafe` | `/地点` | 查找韩国地点（Kakao Map） |
| `!图片 …` | `/图片` | 画图 |
| `!投票 问题 \| 选项1, 选项2` | `/投票` | Discord 投票 |
| `!总结` | `/总结` | 总结最近的对话 |
| `!排名` | `/排名` | 这个房间里谁发言最多 |
| `!提醒 明天下午3点 …` | `/提醒` | 设置提醒 |
| `!运势` | `/运势` | 今日运势 |
| `!帮助` | `/帮助` | 当前可用的命令 |

完整列表和重命名：[wiki › 工具与限额](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)。

## 费用与外部服务

Masamong 本身、数据库（SQLite）、控制台、备份、关键词搜索和练习模式都是**免费的**，无需订阅。你只需为**自己连接的外部 API** 付费，费用直接付给相应的公司。

| 用途 | 服务 | 密钥 | 须知 |
|---|---|---|---|
| 对话、记忆索引、图片 | OpenRouter、Gemini、OpenAI、Anthropic、CometAPI、NanoGPT 以及其他 OpenAI 兼容服务 | 需要 | 按用量计费。Gemini 有带每日限额的免费密钥，但免费档的对话会被 Google 用于改进产品。Anthropic 要实现按含义查找记忆和画图，还需要另一家公司的密钥 |
| 韩国天气、预警、地震 | KMA（韩国气象厅） | 需要（免费） | 没有密钥时，韩国天气改从 Open-Meteo 获取；预警和地震必须有密钥 |
| 其他地区天气 | Open-Meteo | 不需要 | 免费 API **仅限非商业用途**；需要署名（CC BY 4.0） |
| 地点、搜索 | Kakao | 需要（免费额度） | |
| 网络搜索 | Linkup、Tavily、Exa、Serper、Brave、TinyFish、Kakao | 需要（一个就够） | 各服务收费标准不同；有些可以免费起步（[Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)） |
| 股票行情 | Finnhub | 需要 | **个人使用**；与他人共享数据需要 Finnhub 批准 |
| 汇率 | ExchangeRate-API | 可选 | 没有密钥也能用。数据**禁止再分发** |
| 链接阅读 | Jina Reader | 不需要 | 默认关闭；会把链接发送到外部服务 |

一次回复通常花费不到 1 美分。一个月花多少取决于大家聊多少、做多少网络搜索。控制台的**费用与限制**会按天显示花费，达到每月预算（不改的话是 10 美元）后机器人就会停止。

没有密钥的工具相当于已关闭，机器人只会说该功能目前不可用。对于有数据共享条款的服务（股票、汇率），请确认是否可以在多人房间里发布其数据（[backlog › 外部服务条款](docs/BACKLOG.md#2-외부-서비스-약관)，韩语）。

## 支持的平台

| 操作系统 | 架构 |
|---|---|
| macOS 13 或更高版本 | arm64, amd64（菜单栏图标） |
| Linux | amd64, arm64, armv7（32 位 Raspberry Pi）, riscv64 |
| Windows 10 或更高版本 | amd64, arm64（通知区域图标） |
| FreeBSD | amd64, arm64（服务和控制台，无图标） |

Raspberry Pi 需要 2 代及以上，或 Zero 2 W（Pi 1、Zero、Zero W 不行）。

在控制台输入的密钥和令牌，在 macOS 上存入钥匙串，在 Windows 上存入**凭据管理器**，在 Linux 和 FreeBSD 上存入数据文件夹中仅所有者可访问的文件（`0600`）。文件只靠权限保护，并未加密。在 Windows 上，用 `--data-root` 指定的数据文件夹也会被限制为只有你的账户、SYSTEM 和 Administrators 可以访问。设置 `MASAMONG_SECRET_STORE=file` 后，所有系统都改为存入文件。配置文件、日志和备份中只有密钥的引用，绝不会包含密钥本身。

## 更新与卸载

**更新：** 在控制台点击**维护 → 立即更新**，或再运行一次安装命令。正在运行的机器人会以新版本重启。

**暂时停止：** `masamong stop` 和 `masamong autostart off`。

**卸载**（macOS、Linux、FreeBSD）：

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
```

Windows（PowerShell）：

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
```

这会停止机器人并删除程序。数据文件夹会保留，备份也在里面：macOS `~/Library/Application Support/Masamong`，Linux 和 FreeBSD `~/.local/share/masamong`，Windows `%APPDATA%\Masamong`。`-RemoveKeys` 还会删除 Masamong 保存在 Windows 里的 API 密钥和机器人令牌；想保留的话就不要加 `-RemoveKeys`。要全部删除，请按 [Remove Masamong completely](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely)（英语）操作。

## 文档

Wiki 有英语和韩语版本；其他文档为韩语。

- [Wiki（英语）](https://github.com/kim0040/masamong2/wiki/English) — 安装、快速开始、Discord、记忆块、工具和限额、配置参考、疑难解答（源文件：[docs/wiki](docs/wiki/English.md)）
- [多语言截图集](docs/images/readme/README.md) · [文档索引](docs/README.md) · [待办事项](docs/BACKLOG.md) · [仓库地图](docs/REPO_MAP.md)
- [记忆运维](docs/memory-operations.md) · [工具与语言](docs/tools-and-languages.md) · [原始数据政策](docs/RAW_DATA_POLICY.md)

## 开发者

### 用 AI 编程助手安装

如果你在用 Claude Code、Codex、Cursor、Gemini CLI 等编程助手，把下面的提示词粘贴进去即可。它会按照 [INSTALL.md](INSTALL.md) 在那台电脑上安装，默认走不需要 Git 和 Go 的发布包下载。每条命令执行前都会先给你看；需要额外安装其他软件（例如源码构建用的 Git 和 Go）时会先问你。

```text
帮我安装 Masamong。先完整读一遍 https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md ，然后在这台电脑上按步骤依次执行。不要让我把 Discord 令牌或 API 密钥粘贴到这个对话里；令牌和密钥我会自己填进 Masamong 控制台。
```

也可以在终端里一行完成（bash 或 zsh）。PowerShell 里 `$(curl …)` 不能用，请把上面的提示词用引号括起来，写在 `claude` 或 `codex` 后面。

```bash
claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"     # Codex: codex "$(curl -fsSL …)"
```

Gemini CLI、Cursor 等其他助手，请把提示词粘贴到助手的聊天窗口。

INSTALL.md 是普通的说明文本，交给助手前你可以自己先读一遍。密钥永远填在控制台里，不要发到对话里。控制台把密钥存进 macOS 钥匙串或 Windows 凭据管理器，在 Linux 和 FreeBSD 上存进只有所有者能读的文件。

### 从源码构建

只有要改代码时才需要。需要 Git 和 Go 1.27 或更高版本（macOS：`brew install git go`，想要菜单栏图标再运行 `xcode-select --install`；Windows：`winget install Git.Git GoLang.Go` 之后重新打开 PowerShell；Linux：发行版自带的 Go 往往太旧，请从 https://go.dev/doc/install 获取）。

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh      # macOS、Linux、FreeBSD；在 macOS 上加 --app 还会构建 ~/Applications/Masamong.app
```

在 Windows 上，把 `./install.sh` 换成 `powershell -ExecutionPolicy Bypass -File .\install.ps1`。

更新时运行 `git pull`，然后再运行安装脚本；正在运行的服务会以新版本重启。卸载用 `./install.sh --uninstall`（Windows：`install.ps1 -Uninstall`），数据保留。要另开一个独立实例：`masamong --data-root <folder> open`。

### 开发

```bash
go test ./... && go vet ./...
python3 scripts/license_audit.py
make ui        # 修改控制台后：重新构建 ui/dist（一并提交）
make try       # 运行与正式实例分离的测试实例（~/.masamong-try）
               # Windows：powershell -ExecutionPolicy Bypass -File .\start-test.ps1（参数 -Reset -Check -Stop）
```

代码结构与规则见 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [wiki › 开发指南](https://github.com/kim0040/masamong2/wiki/Development-Guide)。切勿提交或发布真实对话、用户 ID、密钥或生产数据库。安全问题的联系方式见 [SECURITY.md](SECURITY.md)。

## 贡献者

- **Hyeonmin Kim (김현민)** — 作者 · [mini0227kim@gmail.com](mailto:mini0227kim@gmail.com)

Masamong 是一名大学生利用课余时间做的项目，在课程和日常生活之间一点点开发和维护。它每天都在朋友之间使用，有空就会改进，但没有经过公司产品那样的打磨——你可能会遇到粗糙的地方、缺少一些便利功能或较慢的回复。分享出来，是希望它对你有所帮助。

欢迎通过 issue 提交 bug 报告和想法；回复可能较慢，但每一条都会被阅读。

> Masamong 2 是 [Masamong](https://github.com/kim0040/masamong)（Python，2025–2026，已归档）的后继版本。它继承了旧版的功能和运营经验，用 Go 重新编写。旧版 Masamong 已于 2026-10-13 停止支持和更新，其个人设置可以导入（[方法](docs/STORAGE.md#이전-봇-개인-설정-가져오기-migrationapply)）。

## 许可证

Masamong 的代码和文档以 [MIT License](LICENSE) 发布：任何人都可以免费使用、修改和再分发，只需保留版权和许可声明。

- 随附的每个第三方库、字体和图标集都采用可免费再分发的许可证（MIT, BSD, Apache-2.0, ISC, MPL-2.0, SIL OFL 1.1）；没有付费、仅限非商业用途、GPL 或 AGPL 的许可条款。MPL-2.0 的 MySQL 驱动未经修改使用，并注明了其源码位置。详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)、[THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) 和[许可证审计](docs/license-audit.md)。
- 吉祥物和横幅图使用 AI 图像生成（Grok, OpenAI）制作后经过编辑。来源标注见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#brand-artwork)。
- MIT 许可证覆盖的是**代码**。来自外部 API 的数据以及这些服务的使用，适用各公司自己的条款（见[费用与外部服务](#费用与外部服务)）。

## 免责声明

- **这是个人项目。** Masamong 由一个人利用业余时间开发和维护，而不是公司或组织。不承诺提供支持、更新或安全修复。
- **按“原样”提供。** 正如 MIT 许可证所述，不提供任何形式的担保，作者对使用它造成的任何损害（数据丢失、意外的 API 账单、账号被封等）不承担责任。
- **AI 的回答可能是错的。** 不要将机器人的回答（包括股价、汇率、新闻和运势）用于投资、健康、法律、安全等重要决定。运势仅供娱乐。
- **灾害推送不能替代官方警报。** 地震和天气预警推送可能延迟或遗漏。安全信息请通过官方渠道（紧急警报、国家气象部门）获取。
- **费用由你自己承担。** 所有外部 API 都使用安装者自己的密钥调用，账单也由其承担。预算限额有帮助，但无法保证服务商不会收取更多费用。妥善保管密钥是你的责任。
- **对话记录和个人数据由运维人员负责。** Masamong 会存储房间对话并将其用作记忆。安装它的人必须告知房间里的成员并取得同意，还必须遵守适用法律（如个人信息保护法）以及 Discord、KakaoTalk 等服务的条款。撤回同意和删除功能有帮助，但不能替代法律义务。
- **请自行遵守每个外部服务的条款。** 一些免费 API 仅限非商业用途或禁止共享其数据。用于公开机器人或商业用途时，请逐一确认各服务的条款。
- **商标**：Discord、KakaoTalk、Kakao Map 以及各 AI 和数据服务的名称属于其各自所有者。Masamong 与这些公司无关联，也未获得其赞助或认可。
