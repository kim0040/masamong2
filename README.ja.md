# Masamong 2

[English](README.md) | [한국어](README.ko.md) | **日本語** | [简体中文](README.zh-Hans.md) | [Español](README.es.md)

![ライセンス: MIT](https://img.shields.io/badge/%E3%83%A9%E3%82%A4%E3%82%BB%E3%83%B3%E3%82%B9-MIT-blue) ![対応OS: macOS · Windows · Linux · FreeBSD](https://img.shields.io/badge/%E5%AF%BE%E5%BF%9COS-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20FreeBSD-lightgrey) ![Discordボット](https://img.shields.io/badge/Discord-%E3%83%9C%E3%83%83%E3%83%88-5865F2)

![Masamong](assets/brand/deploy/readme-banner-ja.png)

**Masamongは、友だちのDiscordサーバーで一緒に過ごすAIボットです。** ルームで交わされた会話を覚えていて、「キャンプはどこに行くって決めたっけ？」のような質問に友だちのように答えます。会話の途中で天気・株価・為替・おいしいお店・ニュースを調べることもできます。設定は、自分のパソコンでだけ開くWebコンソール（設定画面）で行います。

要点:

- **友だちのように話す** — ルームごとのペルソナと応答ルール
- **ルームのことを覚えている** — Discordのリアルタイムメッセージと取り込んだKakaoTalkチャット。各ルームは自分の記憶だけを検索します
- **調べものをしてくれる** — 天気、警報・地震（韓国）、株価、為替、ウェブ検索、場所、画像、投票、要約
- **個人向けのヘルパー** — リマインダー、朝の運勢DM、学校のお知らせ購読（韓国の大学）
- **費用を抑える** — 月間予算と、ツールごと・人ごとの上限
- **自分のマシンで動く** — 自分のコピーをインストールし、自分のAPIキー（AIサービスを使うための長いパスワード）を使います。コンソールは`127.0.0.1`でだけ開き、練習モードなら無料で試せます

![ホーム: サービス、Discord、データベース、モデルと記憶の状態、今月の支出](docs/images/readme/ja/home.png)

バージョン: `1.12.2`

**目次**: [必要なもの](#必要なもの) · [はじめかた](#はじめかた) · [うまく動かないとき](#うまく動かないとき) · [できること](#できること) · [スクリーンショット](#スクリーンショット) · [Discordで使う](#discordで使う) · [費用と外部サービス](#費用と外部サービス) · [更新とアンインストール](#更新とアンインストール) · [ドキュメント](#ドキュメント) · [開発者向け](#開発者向け) · [AIでインストール](#aiコーディングエージェントでインストールする) · [ライセンス](#ライセンス) · [免責事項](#免責事項)

## 必要なもの

- **つけっぱなしにできるコンピューター。** ボットは、このコンピューターの電源が入っていてスリープしていない間だけ応答します。自宅のPC、Mac、小さなLinuxサーバー、Raspberry Pi（2以降かZero 2 W）で足ります（1コア、メモリ512MB、ディスク1GB）。
- **ボットを追加できるDiscordサーバー。** 自分が作ったサーバーか、サーバー管理の権限があるサーバーです。
- **数ドルをチャージしたAIキー。** OpenRouterがいちばん簡単で、キー1つですべて使えます。前払いで、最小のチャージは5ドルです（カードでは税抜きで約5.80ドル）。応答1回はふつう1セント未満で、月間予算（変えなければ10ドル）に達するとボットは止まります。

Masamong本体は無料です。まず見てみたいときは、キーもDiscordもいらない練習モードがあります。

## はじめかた

### クイックインストール

ボットを動かすコンピューターに合わせて進んでください。GitもGoも管理者権限もいりません。

#### Windows 10 または 11

1. Windowsキーを押して`powershell`と入力し、Enterを押します。（コマンドプロンプトでは次の行は動きません。）
2. 次の行をコピーし、その画面で右クリックして貼り付け、Enterを押します。

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. 1～2分待つと、ブラウザに初回セットアップの画面が開きます。開かないときは、同じ画面で`masamong open`と入力します。

入力したくないときは、[masamong_windows_amd64.zip](https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip)をダウンロードします（ARMプロセッサーのパソコンは[Releases](https://github.com/kim0040/masamong2/releases/latest)ページの`masamong_windows_arm64.zip`）。ファイルを右クリックして**すべて展開**を選び、できたフォルダと、その中のフォルダを順に開いて**Install Masamong**をダブルクリックします。インターネットから入手したファイルなので、Windowsが先に確認することがあります。「セキュリティの警告」では**実行**を、「Windows によって PC が保護されました」では**詳細情報**、続いて**実行**を押します。

Windowsやウイルス対策ソフトに止められて何もインストールされなかったときは、[Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong)（英語）を見てください。

#### Mac（macOS 13 以降）

1. Command+スペースを押して`ターミナル`（または`terminal`）と入力し、Returnを押します。コマンドを入力する画面が開きます。
2. 次の行をコピーし、Command+Vで貼り付けてReturnを押します。

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. ブラウザに初回セットアップの画面が開きます。開かないときは`~/.local/bin/masamong open`と入力します（新しいウィンドウなら`masamong open`だけで動きます）。

#### デスクトップのあるLinux、FreeBSD

1. ターミナルを開きます。
2. 次の行を貼り付けてEnterを押します。前に`sudo`を付けないでください。

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. ブラウザに初回セットアップの画面が開きます。開かないときは`~/.local/bin/masamong open`と入力します（新しいウィンドウなら`masamong open`だけで動きます）。

Debian、Ubuntu、Raspberry Pi OSで`curl`がないときは、先に`sudo apt install curl`を実行します（FreeBSDではrootで`pkg install curl`）。

#### 画面のないサーバーやRaspberry Pi

1. ボットを動かすユーザーでサーバーに直接ログインします（`ssh user@server`）。`su`や`sudo -i`で切り替えないでください。
2. サーバーで次の3行を実行します。

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

   順に、インストールし、ボットのサービスを起動し、サーバーと一緒に起動してログアウト後も動き続けるようにします。最後の行が別のコマンドを表示したら、それも実行してください。システムによってはこの設定に管理者権限が必要です。systemdのないシステムでは`crontab -e`に1行追加する必要があります。

3. 自分のパソコンにもMasamongを入れます。このとき初回セットアップの画面は開かないようにします。macOSかLinuxでは:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
   ```

   WindowsのPowerShellでは:

   ```powershell
   $env:MASAMONG_NO_BROWSER = '1'
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

4. その画面を閉じて新しい画面を開き、`user@server`の部分を`ssh`の後に書くアドレスに置き換えて入力します。

   ```bash
   masamong connect user@server
   ```

   サーバーのコンソールが、ログイン済みの状態で自分のブラウザに開きます。SSHからパスワードを2回求められることがあります。初回セットアップはここで行います。

5. 終わったらCtrl+Cを押します。ボットはサーバーで動き続けます。ポートを開ける必要はありません。

SSH鍵ファイルを使う場合、`ssh`だけで開く方法、エラーメッセージは[wiki › Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console)（英語）にあります。

---

上の行でダウンロードできないネットワーク（GitHubのスクリプトファイルが遮断されている場所）では、[Releases](https://github.com/kim0040/masamong2/releases/latest)ページから自分のコンピューター向けのファイルを取得し、中のインストーラーを実行します。手順は[wiki › Installation](https://github.com/kim0040/masamong2/wiki/Installation)（英語）にあります。

インストールの行は、お使いのOSとプロセッサー向けのリリースをダウンロードし、リリースの`SHA256SUMS`で確認してから、ユーザーフォルダに入れます。macOS・Linux・FreeBSDでは、プログラムのフォルダがPATH（コマンドを探すフォルダの一覧）にないと、シェルの設定ファイルに1行追加します。同じ行をもう一度実行すると更新されます。バージョン指定などのオプションは[wiki › Installation](https://github.com/kim0040/masamong2/wiki/Installation#install-options)（英語）にあります。

### 初回セットアップ

初回セットアップはコンソールの一部で、パスワードもアカウントも作らずに開きます。手順は5つです。

1. **基本設定**: ボットが応答する言語を選びます。ほかはそのままでかまいません。
2. **AI キー**: [キーを作ってクレジットを追加し](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key)（英語）、画面に貼り付けます。OpenRouter以外の会社のキーでは、**… のおすすめモデルを使う**と**このモデルを使う**も押します。
3. **Discord**: [ボットを作り](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot)（英語）、**Message Content Intent**をオンにして、ボットのトークン（ボットの長いパスワード）を貼り付け、サーバーに招待します。
4. **最初のルーム**: ボットが応答するチャンネル、応答するタイミング、反応する名前を決めます。
5. **呼んでみる**: Discordでボットを呼びます。応答したか、できなかった場合はその理由がこの画面に出ます。

まず試したいときは、最初の画面で**練習モードを試す**を押します。サンプルデータを使い、キーもDiscordも費用もいりません。

### 呼んでみる

選んだチャンネルで`@`を入力し、一覧からボットを選んであいさつします。

ボットは、コンピューターの電源が入っていてスリープしていない間だけ応答します。再起動後もボットが起動するようにするには、初回セットアップの最後の画面で**ログイン時に起動する**（サーバーでは**サーバーの起動時に開始する**）をオンにするか、`masamong autostart on`を実行します。

コンソールをもう一度開くには、スタートメニュー（Windows）、アプリメニュー（Linux）、ホームフォルダの「アプリケーション」フォルダ（Mac）にあるMasamong、時計の横やメニューバーのアイコン、または`masamong open`を使います。サーバーの場合は自分のパソコンで`masamong connect user@server`と入力します。

### うまく動かないとき

- **`masamong`が見つからないと出る:** 新しいターミナルを開くか、フルパスを使います: `~/.local/bin/masamong open`（Windows: `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open`）。
- **ボットが何も言わない:** コンソールの**サーバーとルーム**でそのルームを開き、**応答がない理由**を押します。
- **コンソールが開かない:** `masamong open`をもう一度実行します（サーバーは`masamong connect user@server`）。
- **そのほか:** `masamong doctor`（状態の点検）を実行し、[Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting)（英語）を見て、それでも解決しないときは[issueを作ってください](https://github.com/kim0040/masamong2/issues/new/choose)。issueにキーやトークンを書かないでください。

> Claude CodeやCodexなどのコーディングエージェントを使っていますか？[Masamongのインストールを任せる](#aiコーディングエージェントでインストールする)こともできます。

## できること

- **友だちのように話す**: ルームごとにペルソナ（カジュアル、丁寧、または自作）と応答ルール（すべてのメッセージ / 呼ばれたとき / コマンドのみ / オフ）を設定できます。韓国語・英語・日本語・簡体字中国語・スペイン語に対応しています。
- **ルームのことを覚える**: Discordのリアルタイムメッセージと取り込んだKakaoTalkチャット（CSV）が記憶になります。各ルームは**自分に紐づいた記憶だけ**を検索し、他のルーム・サーバー・DMが混ざることはありません。記憶にないことは作り話をしません。
- **ツール**: 天気（韓国はKMA、それ以外の地域はOpen-Meteo）、地震・気象警報の自動投稿（韓国）、株価、為替、ウェブ検索、韓国の場所（Kakao Map）、リンクの読み取り、画像、投票、チャンネル要約、発言数ランキング。会話の中でボットが自分で呼び出すか、`!天気 東京`や`/天気`のようなコマンドで使います。ツールが答えを出せないときは、エラーカードを出す代わりに会話を続けます。
- **個人向けヘルパー**: リマインダー（「明日の3時に知らせて」、予約前に確認）、朝の運勢DM、学校のお知らせ購読（韓国の大学）。運勢とお知らせはそれぞれ本人の同意が必要で、いつでも撤回・削除できます。
- **韓国向けの機能**: 警報・地震（KMA）、場所検索（Kakao Map）、学校のお知らせは韓国だけが対象です。韓国以外の言語とタイムゾーンでセットアップした場合は、警報と学校のお知らせが最初はオフです。**ツール → 機能スイッチ**でオンにできます。天気、株価、為替、ウェブ検索はどこでも使えます。
- **割り込み**（任意）: 誰も答えていない質問や予定の話にボットが加わることができます。オフ / 判断の記録のみ / 実際に話す。
- **費用管理**: 月間予算、ツールごと・人ごとの1日上限、モデルごとの費用台帳。予算に達すると止まります。
- **コンソール**: 状態確認、会話履歴（ボットがなぜそう答えたかを順を追って確認）、ログ、バックアップと復元、診断。`127.0.0.1`でだけ開き、リモートサーバーへはSSHトンネル経由で接続します。
- **練習モード**: サンプルデータで、キーも費用もなしに試せます。

## スクリーンショット

| 初回セットアップ | ホーム |
|---|---|
| ![初回セットアップ: 基本設定、AI キー、Discord、最初のルーム、呼んでみる](docs/images/readme/ja/setup.png) | ![ホーム: サービス、Discord、データベース、モデルと記憶の状態、今月の支出](docs/images/readme/ja/home.png) |
| **回答ラボ** — ルームの設定で質問し、根拠・費用・時間を確認 | **記憶エクスプローラー** — ボットが覚えている内容を検索し、修正・除外 |
| ![回答ラボ](docs/images/readme/ja/lab.png) | ![記憶エクスプローラー](docs/images/readme/ja/memory.png) |
| **ルームの設定** — 応答するタイミング、ペルソナ、追加ルール、保存前のテスト | **ツール** — 天気、警報、株価、為替、検索、場所: オン/オフと上限 |
| ![ルームの設定](docs/images/readme/ja/room.png) | ![ツール](docs/images/readme/ja/tools.png) |

スクリーンショットはすべて**練習モード**（架空の4人のサンプルチャット、オフラインの模擬モデル）で撮影したものです。実在の人物の会話は表示されていません。他の言語の画面は[言語別スクリーンショット一覧](docs/images/readme/README.md)をご覧ください。

## 記憶を追加する（任意）

**記憶ブロック → KakaoTalk チャットをインポート**で、エクスポートしたチャット（CSV）をアップロードします。プレビューと所要時間・費用の見積もりを確認すると、裏でインデックスを作成し、終わったらブロックをルームに紐づけます。Discordのメッセージはボットが参加したときから記憶され、オフの間に取りこぼした最大7日分も補われます。ルームの会話を取り込む前に、そのルームの人たちに伝えてください。

## Discordで使う

話しかけるだけです。「今週末、ソウルは雨が降る？」「前にテントを持ってくるって言ったの誰だっけ？」のように聞けます（ルームの応答ルールによっては`@`で呼ぶ必要があります）。

コマンドも使えます。プレフィックスコマンドにはMessage Content Intentが必要です。プレフィックスの言葉はボットの言語に合わせて変わります（ここでは日本語）。

| プレフィックス | スラッシュ | できること |
|---|---|---|
| `!天気 大阪` | `/天気` | 現在の天気と最大14日間の予報（1週間を超えると大まか） |
| `!警報` | `/警報` | 気象警報・地震 |
| `!株価 AAPL` | `/株価` | 株価 |
| `!為替 円 50000` | `/為替` | 為替レート: オプションなしでは主要通貨を自分の地域の通貨で表示します。`通貨`（コードか名前）を指定すると、その通貨の価値を自分の地域の通貨と主要通貨で表示します。`基準通貨`を指定すると主要通貨をその通貨で表示し、`通貨`も一緒に指定すると2つを両方向で比較します（`!為替 ドル ユーロ`）。`金額`も指定すると、その金額を換算して表示します |
| `!検索 …` | `/検索` | ウェブ検索 |
| `!場所 聖水 カフェ` | `/場所` | 韓国の場所を探す（Kakao Map） |
| `!画像 …` | `/画像` | 絵を描く |
| `!投票 質問 \| A, B` | `/投票` | Discord投票 |
| `!要約` | `/要約` | 最近の会話を要約 |
| `!ランキング` | `/ランキング` | このルームで一番話した人 |
| `!リマインド 明日の3時 …` | `/リマインド` | リマインダーを設定 |
| `!運勢` | `/運勢` | 今日の運勢 |
| `!ヘルプ` | `/ヘルプ` | 今使えるコマンド |

全リストと名前の変更: [wiki › ツールと上限](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)。

## 費用と外部サービス

Masamong本体、データベース（SQLite）、コンソール、バックアップ、キーワード検索、練習モードは**無料**で、サブスクリプションはありません。費用がかかるのは**自分が接続した外部API**だけで、各社に直接支払います。

| 用途 | サービス | キー | 補足 |
|---|---|---|---|
| チャット、記憶のインデックス作成、画像 | OpenRouter、Gemini、OpenAI、Anthropic、CometAPI、NanoGPT、その他のOpenAI互換サービス | 必要 | 従量課金。Geminiには1日の上限がある無料キーがありますが、無料枠の会話はGoogleが製品の改善に使います。Anthropicは、意味で記憶を探す機能と画像に別の会社のキーがもう1つ必要です |
| 韓国の天気・警報・地震 | KMA（韓国気象庁） | 必要（無料） | キーがない場合、韓国の天気はOpen-Meteoから取得します。警報と地震にはキーが必要です |
| 韓国以外の天気 | Open-Meteo | 不要 | 無料APIは**非商用のみ**。クレジット表記が必要（CC BY 4.0） |
| 場所、検索 | Kakao | 必要（無料枠） | |
| ウェブ検索 | Linkup、Tavily、Exa、Serper、Brave、TinyFish、Kakao | 必要（1つで足ります） | サービスごとに価格が異なります。無料で始められるものもあります（[Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)） |
| 株価 | Finnhub | 必要 | **個人利用**。データを他人と共有するにはFinnhubの承認が必要です |
| 為替レート | ExchangeRate-API | 任意 | キーがなくても使えます。データの**再配布は禁止** |
| リンクの読み取り | Jina Reader | 不要 | 既定ではオフ。リンクを外部サービスに送信します |

応答1回はふつう1セント未満です。月にいくらになるかは、会話の量とウェブ検索の回数で変わります。コンソールの**コストと制限**で日ごとに確認でき、月間予算（変えなければ10ドル）に達するとボットは止まります。

キーのないツールはオフと同じように動作し、ボットはその機能が使えないとだけ伝えます。データ共有の条件があるサービス（株価、為替）は、共有のルームにそのデータを投稿してよいか確認してください（[backlog › 外部サービスの規約](docs/BACKLOG.md#2-외부-서비스-약관)、韓国語）。

## 対応プラットフォーム

| OS | アーキテクチャ |
|---|---|
| macOS 13 以降 | arm64、amd64（メニューバーアイコン） |
| Linux | amd64、arm64、armv7（32ビットのRaspberry Pi）、riscv64 |
| Windows 10 以降 | amd64、arm64（通知領域アイコン） |
| FreeBSD | amd64、arm64（サービスとコンソール、アイコンなし） |

Raspberry Piは2以降かZero 2 Wが必要です（Pi 1、Zero、Zero Wは使えません）。

コンソールで入力したキーとトークンは、macOSではキーチェーン、Windowsでは**資格情報マネージャー**、LinuxとFreeBSDではデータフォルダ内の所有者専用ファイル（`0600`）に保存されます。ファイルは権限で守られているだけで、暗号化はされません。Windowsでは`--data-root`で指定したデータフォルダも、自分のアカウント・SYSTEM・Administratorsだけがアクセスできるように制限されます。`MASAMONG_SECRET_STORE=file`を設定すると、どのOSでもファイルに保存します。設定ファイル・ログ・バックアップに含まれるのはキーそのものではなく参照だけです。

## 更新とアンインストール

**更新:** コンソールの**メンテナンス → 今すぐ更新**を押すか、インストールの行をもう一度実行します。起動中のボットは新しいバージョンで再起動します。

**一時的に止める:** `masamong stop`と`masamong autostart off`。

**アンインストール**（macOS、Linux、FreeBSD）:

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
```

WindowsのPowerShellでは:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
```

ボットを止め、プログラムを削除します。データフォルダは残り、バックアップもその中にあります: macOS `~/Library/Application Support/Masamong`、LinuxとFreeBSD `~/.local/share/masamong`、Windows `%APPDATA%\Masamong`。`-RemoveKeys`は、MasamongがWindowsに保存したAPIキーとボットトークンも削除します。残したいときは外してください。すべて削除するには[Remove Masamong completely](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely)（英語）に従ってください。

## ドキュメント

wikiは英語と韓国語で、その他のドキュメントは韓国語です。

- [Wiki（英語）](https://github.com/kim0040/masamong2/wiki/English) — インストール、クイックスタート、Discord、記憶ブロック、ツールと上限、設定リファレンス、トラブルシューティング（ソース: [docs/wiki](docs/wiki/English.md)）
- [言語別スクリーンショット](docs/images/readme/README.md) · [ドキュメント索引](docs/README.md) · [バックログ](docs/BACKLOG.md) · [リポジトリマップ](docs/REPO_MAP.md)
- [記憶の運用](docs/memory-operations.md) · [ツールと言語](docs/tools-and-languages.md) · [生データポリシー](docs/RAW_DATA_POLICY.md)

## 開発者向け

### AIコーディングエージェントでインストールする

Claude Code、Codex、Cursor、Gemini CLIなどのコーディングエージェントを使っているなら、次のプロンプトを貼り付けてください。エージェントが[INSTALL.md](INSTALL.md)に沿ってそのコンピューターにインストールします。標準はGitもGoも不要なリリースのダウンロードです。コマンドは実行前に表示し、ソースビルド用のGitやGoなど追加で必要なものがあれば先に確認します。

```text
Masamongをインストールしてください。まず https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md を最後まで読んでから、このコンピューターでその手順を順番に進めてください。DiscordのトークンやAPIキーをこのチャットに貼るよう頼まないでください。キーは自分でMasamongのコンソールに入力します。
```

ターミナルから1行でも実行できます（bashかzsh）。PowerShellでは`$(curl …)`が使えないため、上のプロンプトを引用符で囲んで`claude`や`codex`の後に書きます。

```bash
claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"     # Codex: codex "$(curl -fsSL …)"
```

Gemini CLI、Cursorなど他のエージェントでは、プロンプトをエージェントのチャットに貼り付けてください。

INSTALL.mdは渡す前に自分で読めるふつうの手順書です。キーはチャットではなく、必ずコンソールに入力します。コンソールはキーをmacOSのキーチェーンかWindowsの資格情報マネージャーに、LinuxとFreeBSDでは所有者だけが読めるファイルに保管します。

### ソースからビルドする

コードを変える場合だけ必要です。GitとGo 1.27以降が必要です（macOS: `brew install git go`、メニューバーアイコンも作るなら`xcode-select --install`。Windows: `winget install Git.Git GoLang.Go`の後、PowerShellを開き直す。Linux: ディストリビューションのGoは古いことが多いため、https://go.dev/doc/install から入手）。

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh      # macOS、Linux、FreeBSD。macOSでは --app を付けると ~/Applications/Masamong.app もビルド
```

Windowsでは`./install.sh`の代わりに`powershell -ExecutionPolicy Bypass -File .\install.ps1`を実行します。

更新は`git pull`の後、インストールスクリプトをもう一度実行します。起動中のサービスは新しいバージョンで再起動します。アンインストールは`./install.sh --uninstall`（Windows: `install.ps1 -Uninstall`）で、データは残ります。別のインスタンスを動かすには`masamong --data-root <folder> open`。

### 開発

```bash
go test ./... && go vet ./...
python3 scripts/license_audit.py
make ui        # コンソールを変更したら ui/dist を再ビルド（コミットもする）
make try       # 本番とは別のテストインスタンスを起動（~/.masamong-try）
               # Windows: powershell -ExecutionPolicy Bypass -File .\start-test.ps1（フラグ -Reset -Check -Stop）
```

コードの構成とルール: [CONTRIBUTING.md](CONTRIBUTING.md)と[wiki › 開発ガイド](https://github.com/kim0040/masamong2/wiki/Development-Guide)。実際の会話・ユーザーID・キー・本番データベースをコミットしたり投稿したりしないでください。セキュリティの問題は[SECURITY.md](SECURITY.md)の連絡先へ報告してください。

## 貢献者

- **Hyeonmin Kim (김현민)** — 作者 · [mini0227kim@gmail.com](mailto:mini0227kim@gmail.com)

Masamongは大学生が空き時間に作っているプロジェクトで、授業と日常生活の合間に開発・保守しています。毎日友だちと使っていて、時間があるときに改善していますが、企業製品のような磨き込みはされていません。粗削りなところ、不便なところ、遅い応答などに遭遇するかもしれません。それでも役に立てばと思い、公開しています。

バグ報告やアイデアはissueで歓迎します。返信は遅いかもしれませんが、すべて目を通しています。

> Masamong 2は[Masamong](https://github.com/kim0040/masamong)（Python、2025–2026、アーカイブ済み）の後継です。旧版の機能と運用の経験を引き継ぎ、Goで作り直しました。旧Masamongは2026-10-13にサポートと更新を終了し、その個人設定は取り込めます（[方法](docs/STORAGE.md#이전-봇-개인-설정-가져오기-migrationapply)）。

## ライセンス

Masamongのコードとドキュメントは[MIT License](LICENSE)で公開されています。著作権とライセンス表示を保持すれば、誰でも無料で使用・変更・再配布できます。

- 同梱されているすべてのサードパーティライブラリ・フォント・アイコンセットは、自由に再配布できるライセンス（MIT、BSD、Apache-2.0、ISC、MPL-2.0、SIL OFL 1.1）です。有償・非商用・GPL・AGPLのものはありません。MPL-2.0のMySQLドライバは未改変で使用しており、ソースの場所を記載しています。[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)、[THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt)、[ライセンス監査](docs/license-audit.md)をご覧ください。
- マスコットとバナーのアートはAI画像生成（Grok、OpenAI）で作成し、その後編集しました。クレジットは[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#brand-artwork)にあります。
- MIT Licenseが対象とするのは**コード**です。外部APIのデータとそのサービスの利用は、各社の規約に従います（[費用と外部サービス](#費用と外部サービス)参照）。

## 免責事項

- **これは個人プロジェクトです。** Masamongは企業や組織ではなく、1人が空き時間に作って保守しています。サポート・更新・セキュリティ修正は約束されていません。
- **現状のまま提供されます。** MIT Licenseにあるとおり、いかなる保証もなく、使用によって生じた損害（データの損失、予期しないAPI請求、アカウント停止など）について作者は責任を負いません。
- **AIの回答は間違っていることがあります。** 株価・為替・ニュース・運勢を含め、ボットの回答を投資・健康・法律・安全などの重要な判断に使わないでください。運勢は楽しむためのものです。
- **災害の投稿は公式の警報の代わりにはなりません。** 地震や気象警報の投稿は遅れたり欠けたりすることがあります。安全に関する情報は公式の情報源（緊急警報、国の気象機関）から入手してください。
- **費用は自分で支払います。** すべての外部APIはインストールした人のキーで呼び出され、その人に請求されます。予算上限は助けになりますが、プロバイダーがそれ以上請求しないことを保証するものではありません。キーの管理は自分の責任です。
- **会話の記録と個人データは運用者の責任です。** Masamongはルームの会話を保存し、記憶として使います。インストールした人は、ルームの人たちに伝えて同意を得る必要があり、適用される法律（個人情報保護法など）とDiscord・KakaoTalkなどの規約を守らなければなりません。同意の撤回・削除機能は助けになりますが、法的な義務の代わりにはなりません。
- **各外部サービスの規約は自分で守ってください。** 一部の無料APIは非商用利用に限られているか、データの共有を禁止しています。公開ボットや商用利用の場合は、各サービスの規約を確認してください。
- **商標**: Discord、KakaoTalk、Kakao Map、およびAI・データサービスの名称は、それぞれの所有者に帰属します。Masamongはこれらのいずれとも提携しておらず、後援や推奨も受けていません。
