# 마사몽 (Masamong 2)

[English](README.md) | **한국어** | [日本語](README.ja.md) | [简体中文](README.zh-Hans.md) | [Español](README.es.md)

![라이선스: MIT](https://img.shields.io/badge/%EB%9D%BC%EC%9D%B4%EC%84%A0%EC%8A%A4-MIT-blue) ![지원 운영체제: macOS · Windows · Linux · FreeBSD](https://img.shields.io/badge/%EC%A7%80%EC%9B%90%20%EC%9A%B4%EC%98%81%EC%B2%B4%EC%A0%9C-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20FreeBSD-lightgrey) ![Discord 봇](https://img.shields.io/badge/Discord-%EB%B4%87-5865F2)

![Masamong](assets/brand/deploy/readme-banner-ko.png)

**마사몽은 친구들 Discord 방에서 같이 수다 떠는 AI 봇입니다.** 방에서 오간 대화를 기억해 두었다가 "저번에 캠핑 어디로 가기로 했더라?" 같은 질문에 친구처럼 답하고, 날씨·주가·환율·맛집·뉴스 검색도 대화하다가 바로 해 줍니다. 봇 설정은 내 컴퓨터에서만 열리는 웹 관리 화면에서 합니다.

한눈에 보기:

- **친구처럼 대화** — 방마다 말투와 답하는 조건을 정합니다
- **방 대화 기억** — 실시간 Discord 대화와 가져온 카카오톡 대화를 기억하고, 방마다 연결한 기억만 찾습니다
- **바로 찾아주는 도구** — 날씨·특보·지진(국내), 주가, 환율, 웹 검색, 장소, 그림, 투표, 요약
- **개인 편의** — 알림, 아침 운세 DM, 학교·편입 공지 구독
- **비용 관리** — 월 예산과 도구별·사람별 한도
- **내 컴퓨터에서** — 내 컴퓨터나 서버에 설치해 내 API 키(AI 서비스를 쓰는 긴 비밀번호)로 돌립니다. 관리 화면은 `127.0.0.1`에만 열리고, 연습 모드로 무료로 둘러볼 수 있습니다

![홈: 서비스·Discord·DB·모델·기억 상태와 이번 달 비용](docs/images/readme/ko/home.png)

현재 버전: `1.15.0`

**목차**: [준비물](#준비물) · [시작하기](#시작하기) · [안 될 때](#안-될-때) · [할 수 있는 것](#할-수-있는-것) · [화면](#화면) · [Discord에서 쓰기](#discord에서-쓰기) · [비용과 외부 서비스](#비용과-외부-서비스) · [업데이트와 삭제](#업데이트와-삭제) · [문서](#문서) · [개발자용](#개발자용) · [AI로 설치](#ai-코딩-에이전트로-설치하기) · [라이선스](#라이선스) · [면책 조항](#면책-조항)

## 준비물

- **계속 켜 둘 컴퓨터.** 봇은 이 컴퓨터가 켜져 있고 절전 상태가 아닐 때만 답합니다. 집 PC, Mac, 작은 리눅스 서버, Raspberry Pi(2 이상 또는 Zero 2 W)면 충분합니다(1코어, 메모리 512MB, 디스크 1GB).
- **봇을 넣을 수 있는 Discord 서버.** 내가 만든 서버이거나 서버 관리하기 권한이 있는 서버여야 합니다.
- **몇 달러를 충전한 AI 키.** OpenRouter가 가장 쉽습니다. 키 하나로 다 됩니다. 미리 충전하는 방식이고 가장 작은 충전은 5달러입니다(카드로는 세금 전 약 5.80달러). 답 하나에 보통 1센트가 안 들고, 월 예산(바꾸지 않으면 10달러)에 닿으면 멈춥니다.

마사몽 자체는 무료입니다. 먼저 둘러보고 싶으면 키도 Discord도 필요 없는 연습 모드를 쓰세요.

## 시작하기

### 빠른 설치

봇을 돌릴 컴퓨터에 맞는 부분을 따라 하세요. Git도 Go도 관리자 권한도 필요 없습니다.

#### Windows 10·11

1. Windows 키를 누르고 `powershell`을 입력한 뒤 Enter를 누릅니다. (명령 프롬프트에서는 아래 줄이 동작하지 않습니다.)
2. 아래 줄을 복사해 그 창에서 마우스 오른쪽 단추를 눌러 붙여 넣고 Enter를 누릅니다.

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. 1~2분 기다리면 브라우저에 첫 설정 화면이 열립니다. 열리지 않으면 같은 창에 `masamong open`을 입력합니다.

글자를 입력하지 않고 설치하려면 [masamong_windows_amd64.zip](https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip)을 내려받습니다(ARM 프로세서를 쓰는 컴퓨터는 [Releases](https://github.com/kim0040/masamong2/releases/latest) 페이지의 `masamong_windows_arm64.zip`). 파일을 마우스 오른쪽 단추로 눌러 **압축 풀기**를 하고, 새로 생긴 폴더와 그 안의 폴더를 차례로 연 뒤 **Install Masamong**을 두 번 클릭합니다. 인터넷에서 받은 파일이라 Windows가 먼저 물을 수 있습니다. "보안 경고" 창에서는 **실행**을, "Windows의 PC 보호" 창에서는 **추가 정보**를 누른 뒤 **실행**을 누릅니다.

Windows나 백신 프로그램이 막아서 설치되지 않았다면 [Windows가 마사몽을 막을 때](https://github.com/kim0040/masamong2/wiki/문제-해결#windows가-마사몽을-막을-때)를 보세요.

#### Mac (macOS 13 이상)

1. Command+스페이스를 누르고 `터미널`을 입력한 뒤 Return을 누릅니다. 명령을 입력하는 창이 열립니다.
2. 아래 줄을 복사해 Command+V로 붙여 넣고 Return을 누릅니다.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. 브라우저에 첫 설정 화면이 열립니다. 열리지 않으면 `~/.local/bin/masamong open`을 입력합니다(새 창에서는 `masamong open`만 써도 됩니다).

#### 화면이 있는 Linux, FreeBSD

1. 터미널을 엽니다.
2. 아래 줄을 붙여 넣고 Enter를 누릅니다. 앞에 `sudo`를 붙이지 마세요.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. 브라우저에 첫 설정 화면이 열립니다. 열리지 않으면 `~/.local/bin/masamong open`을 입력합니다(새 창에서는 `masamong open`만 써도 됩니다).

Debian, Ubuntu, Raspberry Pi OS에서 `curl`이 없다고 나오면 먼저 `sudo apt install curl`을 실행합니다(FreeBSD는 root로 `pkg install curl`).

#### 화면 없는 서버나 Raspberry Pi

1. 봇을 돌릴 사용자로 서버에 직접 로그인합니다(`ssh 사용자@서버`). `su`나 `sudo -i`로 바꿔 들어가지 마세요.
2. 서버에서 아래 세 줄을 실행합니다.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

   차례대로 설치하고, 봇 서비스를 켜고, 서버와 함께 켜져서 로그아웃해도 계속 돌게 합니다. 마지막 줄이 명령을 하나 더 보여 주면 그것도 실행하세요. 이 설정을 관리자에게만 맡기는 시스템이 있고, systemd가 없는 시스템은 `crontab -e`에 넣을 줄이 필요합니다.

3. 내 컴퓨터에도 마사몽을 설치하되, 첫 설정 화면은 열지 않게 합니다. macOS·Linux에서는:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
   ```

   Windows의 PowerShell에서는:

   ```powershell
   $env:MASAMONG_NO_BROWSER = '1'
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

4. 그 창을 닫고 새 창을 연 뒤, `사용자@서버` 자리에 `ssh` 뒤에 쓰는 주소를 넣어 입력합니다.

   ```bash
   masamong connect 사용자@서버
   ```

   서버의 관리 화면(설정 화면)이 내 브라우저에 로그인된 채로 열립니다. SSH가 비밀번호를 두 번 물을 수 있습니다. 첫 설정은 여기에서 합니다.

5. 다 했으면 Ctrl+C를 누릅니다. 봇은 서버에서 계속 돌아가고, 포트를 열 필요는 없습니다.

SSH 키 파일을 쓰는 경우, 마사몽 없이 `ssh`만으로 여는 방법, 오류 메시지는 [위키 › 관리 콘솔](https://github.com/kim0040/masamong2/wiki/관리-콘솔)에 있습니다.

---

위의 줄로 내려받지 못하는 네트워크(GitHub의 스크립트 파일이 막힌 곳)에서는 [Releases](https://github.com/kim0040/masamong2/releases/latest) 페이지에서 내 컴퓨터에 맞는 파일을 받아 그 안의 설치 파일을 실행합니다. 방법은 [위키 › 설치](https://github.com/kim0040/masamong2/wiki/설치)에 있습니다.

설치 줄은 내 운영체제와 프로세서에 맞는 릴리스를 내려받아 릴리스의 `SHA256SUMS`로 확인한 뒤 내 사용자 폴더에 설치합니다. macOS·Linux·FreeBSD에서는 프로그램 폴더가 PATH(명령을 찾는 폴더 목록)에 없으면 셸 설정 파일에 한 줄을 넣습니다. 같은 줄을 다시 실행하면 업데이트됩니다. 버전 고르기 같은 옵션은 [위키 › 설치](https://github.com/kim0040/masamong2/wiki/설치#설치-옵션)에 있습니다.

### 첫 설정

첫 설정 화면은 관리 화면의 일부이고, 비밀번호나 계정 없이 열립니다. 다섯 단계입니다.

1. **기본 설정**: 봇이 답하는 언어를 고릅니다. 나머지는 그대로 두어도 됩니다.
2. **AI 키**: [키를 만들고 크레딧을 충전해](https://github.com/kim0040/masamong2/wiki/빠른-시작#ai-키-만들기) 화면에 붙여 넣습니다. OpenRouter가 아닌 다른 회사 키를 쓰면 **…의 추천 모델 쓰기**, **이 모델 쓰기**도 누릅니다.
3. **Discord**: [봇을 만들고](https://github.com/kim0040/masamong2/wiki/Discord-연결#1-봇-만들기) **Message Content Intent**를 켠 뒤 봇 토큰(봇의 긴 비밀번호)을 붙여 넣고 내 서버에 초대합니다.
4. **첫 방**: 봇이 답할 채널, 답하는 때, 반응할 이름을 정합니다.
5. **불러 보기**: Discord에서 봇을 부릅니다. 답했는지, 답하지 못했다면 왜인지 이 화면에 나옵니다.

먼저 둘러보려면 첫 화면의 **연습 모드 시작**을 누릅니다. 샘플 데이터로 보여 주며, 키도 Discord도 비용도 필요 없습니다.

### 인사해 보기

고른 채널에서 `@`를 입력하고 목록에서 봇을 골라 인사를 보냅니다.

봇은 컴퓨터가 켜져 있고 절전 상태가 아닐 때만 답합니다. 컴퓨터를 다시 켜도 봇이 켜지게 하려면 첫 설정 마지막 화면에서 **로그인 시 자동 실행**(서버는 **서버가 켜질 때 자동 실행**)을 켜거나 `masamong autostart on`을 실행합니다.

관리 화면을 다시 열려면 시작 메뉴(Windows), 앱 메뉴(Linux), 내 홈 폴더의 응용 프로그램 폴더(Mac)에 있는 Masamong을 누르거나, 시계 옆이나 메뉴 막대의 아이콘을 누르거나, `masamong open`을 입력합니다. 서버라면 내 컴퓨터에서 `masamong connect 사용자@서버`를 입력합니다.

### 안 될 때

- **`masamong`을 찾을 수 없다고 나올 때:** 터미널 창을 새로 열거나 전체 경로를 씁니다: `~/.local/bin/masamong open` (Windows: `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open`).
- **봇이 아무 말도 안 할 때:** 관리 화면의 **서버·방**에서 그 방을 열고 **왜 답이 없나요?**를 누릅니다.
- **관리 화면이 안 열릴 때:** `masamong open`을 다시 실행합니다(서버는 `masamong connect 사용자@서버`).
- **그 밖의 문제:** `masamong doctor`(상태 점검)를 실행하고 [문제 해결](https://github.com/kim0040/masamong2/wiki/문제-해결)을 본 뒤, 그래도 안 되면 [이슈를 남겨 주세요](https://github.com/kim0040/masamong2/issues/new/choose). 이슈에 키나 토큰을 적지 마세요.

> Claude Code, Codex 같은 코딩 에이전트를 쓰나요? [마사몽 설치를 맡기세요](#ai-코딩-에이전트로-설치하기).

## 할 수 있는 것

- **친구처럼 대화**: 방마다 말투(반말·존댓말·직접 쓴 페르소나)와 답하는 조건(모든 메시지 / 부를 때만 / 명령만 / 안 함)을 정합니다. 한국어·영어·일본어·중국어(간체)·스페인어를 기본 지원합니다.
- **방 대화 기억**: 실시간 Discord 대화와 가져온 카카오톡 대화(CSV)를 기억해 답에 씁니다. 방마다 **연결해 둔 기억만** 찾고, 다른 방·서버·DM의 대화는 섞지 않습니다. 기억에 없는 일은 지어내지 않고 모른다고 합니다.
- **도구**: 날씨(국내 기상청, 해외 Open-Meteo), 지진·기상특보 자동 알림(국내), 주가, 환율, 웹 검색, 국내 장소·맛집(카카오맵), 링크 읽기, 그림 그리기, 투표, 채널 요약, 수다왕 순위. 대화 중에 알아서 부르거나 `!날씨 서울`, `/날씨`처럼 명령으로 부릅니다. 도구가 답을 못 주면 오류 카드 대신 대화로 이어 갑니다.
- **개인 편의**: "내일 3시에 알려줘" 알림(확인 후 예약), 아침 운세 DM, 학교·편입 공지 구독. 운세와 공지는 기능마다 본인 동의를 따로 받고, 언제든 철회·삭제할 수 있습니다.
- **국내 전용 기능**: 기상특보·지진(기상청), 장소 검색(카카오맵), 학교 공지는 한국만 다룹니다. 한국어가 아닌 언어와 해외 시간대로 새로 설치하면 특보와 학교 공지가 꺼진 채 시작합니다. **도구 → 기능 켜기·끄기**에서 켤 수 있습니다. 날씨·주가·환율·웹 검색은 어디서나 됩니다.
- **먼저 말 걸기**(선택): 아무도 답하지 않은 질문이나 약속을 보면 봇이 끼어듭니다. 끄기 / 판단만 기록 / 실제로 말 걸기 중에서 고릅니다.
- **비용 관리**: 월 예산, 도구별 하루 한도, 사람별 한도, 모델별 비용 장부. 예산을 넘으면 멈춥니다.
- **관리 화면**: 상태 점검, 대화 기록(봇이 왜 그렇게 답했는지 단계별로), 로그, 백업·복원, 진단. 화면은 `127.0.0.1`에만 열리고, 원격 서버는 SSH 터널로 접속합니다.
- **연습 모드**: 키 없이, 돈을 들이지 않고 샘플 데이터로 둘러볼 수 있습니다.

## 화면

| 첫 설정 | 홈 |
|---|---|
| ![첫 설정: 기본 설정, AI 키, Discord, 첫 방, 불러 보기](docs/images/readme/ko/setup.png) | ![홈: 서비스·Discord·DB·모델·기억 상태와 이번 달 비용](docs/images/readme/ko/home.png) |
| **답변 실험실** — 방 설정 그대로 질문해 보고 근거·비용·시간을 확인 | **기억 탐색** — 봇이 기억하는 대화를 직접 찾아보고 정정·제외 |
| ![답변 실험실](docs/images/readme/ko/lab.png) | ![기억 탐색](docs/images/readme/ko/memory.png) |
| **방 설정** — 언제 답할지, 말투, 추가 규칙, 저장 전 답변 테스트 | **도구** — 날씨·특보·주가·환율·검색·장소 등 켜기/끄기와 한도 |
| ![방 설정](docs/images/readme/ko/room.png) | ![도구](docs/images/readme/ko/tools.png) |

화면은 모두 **연습 모드**(가상 인물 4명의 샘플 대화, 지어낸 숫자, 오프라인 모의 모델)에서 찍었습니다. 실제 사람의 대화는 들어 있지 않습니다. 다른 언어 화면은 [언어별 스크린샷 모음](docs/images/readme/README.md)에서 볼 수 있습니다.

## 기억 넣기 (선택)

**기억 블록 → 카카오톡 대화 가져오기**에서 카카오톡 대화 내보내기 파일(CSV)을 올립니다. 미리보기와 예상 시간·비용을 확인하면 뒤에서 검색할 수 있게 정리하고, 끝나면 원하는 방에 연결합니다. Discord 대화는 봇이 들어간 때부터 저절로 쌓이고, 봇이 꺼져 있던 동안의 대화도 최근 7일까지 다시 채웁니다. 다른 사람의 대화를 넣기 전에는 그 방 사람들에게 꼭 알리세요.

## Discord에서 쓰기

그냥 말을 걸면 됩니다. "이번 주말 서울 비 와?", "저번에 텐트 누가 챙기기로 했지?"처럼요(방의 응답 조건에 따라 `@`로 불러야 할 수 있습니다).

명령으로도 부를 수 있습니다. 느낌표 명령은 Message Content Intent가 켜져 있어야 합니다.

| 느낌표 명령 | 슬래시 명령 | 하는 일 |
|---|---|---|
| `!날씨 부산` | `/날씨` | 현재 날씨와 최대 14일 예보(일주일 너머는 대략적) |
| `!특보`, `!지진` | `/특보` | 기상특보·지진 |
| `!시세 삼성전자` | `/시세` | 주가 |
| `!환율 엔화 50000` | `/환율` | 환율: 옵션이 없으면 주요 통화를 내 지역의 통화(한국은 원화)로, `통화`(코드나 이름)를 주면 그 통화의 값을 내 통화와 주요 통화로, `기준통화`를 주면 주요 통화를 그 통화로 보여 주고(`통화`와 함께면 그 둘을 양쪽 방향으로 비교; `!환율 달러 유로`), `금액`을 더하면 그 금액을 바꿔서 보여 줍니다 |
| `!검색 …` | `/검색` | 웹 검색 |
| `!맛집 성수동 카페` | `/장소` | 장소 찾기(카카오맵) |
| `!그림 …` | `/이미지` | 그림 그리기 |
| `!투표 질문 \| 보기1, 보기2` | `/투표` | Discord 투표 |
| `!요약` | `/요약` | 최근 대화 요약 |
| `!수다왕` | `/랭킹` | 이 방에서 말 많이 한 사람 |
| `!알림 내일 3시 …` | `/알림` | 알림 예약 |
| `!운세` | `/운세` | 오늘의 운세 |
| `!도움말` | `/도움말` | 지금 쓸 수 있는 명령 |

전체 목록과 이름 바꾸기는 [위키 › 도구와 한도](https://github.com/kim0040/masamong2/wiki/도구와-한도).

## 비용과 외부 서비스

마사몽 프로그램, 데이터베이스(SQLite), 관리 화면, 백업, 키워드 검색, 연습 모드는 **무료**이고 구독도 없습니다. 돈이 드는 것은 **직접 연결한 외부 API**뿐이고, 요금은 그 회사에 직접 냅니다.

| 쓰는 곳 | 서비스 | 키 | 알아 둘 것 |
|---|---|---|---|
| 대화·기억 색인·그림 | OpenRouter, Gemini, OpenAI, Anthropic, CometAPI, NanoGPT, 그 밖의 OpenAI 호환 서비스 | 필요 | 쓴 만큼 냅니다. Gemini에는 하루 한도가 있는 무료 키가 있지만, 무료 등급의 대화는 Google이 제품 개선에 씁니다. Anthropic은 뜻으로 기억을 찾는 기능과 그림에 다른 회사 키가 하나 더 필요합니다 |
| 국내 날씨·특보·지진 | 기상청 | 필요(무료) | 키가 없으면 국내 날씨는 Open-Meteo에서 가져오고, 특보와 지진은 키가 있어야 합니다 |
| 해외 날씨 | Open-Meteo | 불필요 | 무료 API는 **비상업용만**, 출처 표시(CC BY 4.0) |
| 장소·검색 | 카카오 | 필요(무료 쿼터) | |
| 웹 검색 | Linkup, Tavily, Exa, Serper, Brave, TinyFish, 카카오 | 필요(하나면 됨) | 서비스별 요금. 무료로 시작할 수 있는 곳도 있습니다([도구와 한도](https://github.com/kim0040/masamong2/wiki/도구와-한도)) |
| 주가 | Finnhub | 필요 | **개인용**. 받은 데이터를 다른 사람과 공유하려면 Finnhub 승인이 필요합니다 |
| 환율 | ExchangeRate-API | 선택 | 키 없이도 됩니다. 데이터 **재배포 금지** |
| 링크 읽기 | Jina Reader | 불필요 | 기본 꺼짐. 링크 주소를 외부로 보냅니다 |

답 하나에는 보통 1센트가 안 듭니다. 한 달에 얼마가 드는지는 사람들이 얼마나 말하고 웹 검색을 얼마나 하느냐에 달려 있습니다. 관리 화면의 **비용·한도**에서 날짜별로 볼 수 있고, 월 예산(바꾸지 않으면 10달러)에 닿으면 봇이 멈춥니다.

키를 넣지 않은 도구는 꺼진 것처럼 동작하고, 봇은 그 기능이 지금 안 된다고만 말합니다. 주가·환율처럼 데이터 공유 조건이 있는 서비스는 여럿이 보는 방에서 써도 되는지 각 약관을 확인하세요([추후 작업 › 외부 서비스 약관](docs/BACKLOG.md#2-외부-서비스-약관)).

## 지원 환경

| 운영체제 | 아키텍처 |
|---|---|
| macOS 13 이상 | arm64, amd64 (메뉴 막대 아이콘) |
| Linux | amd64, arm64, armv7(32비트 Raspberry Pi), riscv64 |
| Windows 10 이상 | amd64, arm64 (알림 영역 아이콘) |
| FreeBSD | amd64, arm64 (아이콘 없이 서비스·관리 화면) |

Raspberry Pi는 2 이상이나 Zero 2 W가 필요합니다(Pi 1, Zero, Zero W는 안 됩니다).

관리 화면에 입력한 키·토큰은 macOS에서는 키체인에, Windows에서는 **자격 증명 관리자**에, Linux·FreeBSD에서는 데이터 폴더의 소유자 전용 파일(`0600`)에 저장합니다. 파일은 권한으로만 보호할 뿐 암호화하지 않습니다. Windows에서는 `--data-root`로 지정한 데이터 폴더도 내 계정·SYSTEM·Administrators만 접근하도록 좁힙니다. `MASAMONG_SECRET_STORE=file`을 설정하면 어디서나 파일로 저장합니다. 설정 파일·로그·백업에는 키 원문이 아니라 참조만 들어갑니다.

## 업데이트와 삭제

**업데이트:** 관리 화면의 **유지보수 → 지금 업데이트**를 누르거나 설치 줄을 다시 실행합니다. 돌고 있던 봇은 새 버전으로 다시 켜집니다.

**잠시 멈추기:** `masamong stop`과 `masamong autostart off`.

**삭제**(macOS·Linux·FreeBSD):

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
```

Windows의 PowerShell에서는:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
```

봇을 멈추고 프로그램을 지웁니다. 데이터 폴더는 남고 백업도 그 안에 있습니다: macOS `~/Library/Application Support/Masamong`, Linux·FreeBSD `~/.local/share/masamong`, Windows `%APPDATA%\Masamong`. `-RemoveKeys`는 마사몽이 Windows에 저장한 API 키와 봇 토큰도 지웁니다. 남겨 두려면 빼세요. 모두 지우려면 [완전히 지우기](https://github.com/kim0040/masamong2/wiki/설치#완전히-지우기)를 따라 하세요.

## 문서

- [서비스 위키](https://github.com/kim0040/masamong2/wiki) (한국어 · [English](https://github.com/kim0040/masamong2/wiki/English)) — 설치, 빠른 시작, Discord 연결, 기억 블록, 도구와 한도, 설정 레퍼런스, 문제 해결 (원본: [docs/wiki](docs/wiki/Home.md))
- [언어별 화면 모음](docs/images/readme/README.md) · [문서 목차](docs/README.md) · [추후 작업](docs/BACKLOG.md) · [저장소 지도](docs/REPO_MAP.md)
- [기억 운영](docs/memory-operations.md) · [도구와 언어](docs/tools-and-languages.md) · [원문 데이터 처리 정책](docs/RAW_DATA_POLICY.md)

## 개발자용

### AI 코딩 에이전트로 설치하기

Claude Code, Codex, Cursor, Gemini CLI 같은 코딩 에이전트를 쓴다면 아래 프롬프트를 붙여 넣으세요. 에이전트가 [INSTALL.md](INSTALL.md)를 따라 그 컴퓨터에 설치합니다. 기본은 Git·Go가 필요 없는 릴리스 내려받기입니다. 명령은 실행 전에 보여 주고, 소스 빌드용 Git·Go처럼 더 설치해야 하는 것이 있으면 먼저 묻습니다.

```text
마사몽을 설치해 줘. 먼저 https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md 을 끝까지 읽고, 이 컴퓨터에서 그 단계를 차례대로 진행해 줘. Discord 토큰이나 API 키를 이 대화에 붙여 넣으라고 하지 마. 키는 내가 마사몽 관리 화면에 직접 넣을게.
```

터미널에서 한 줄로도 됩니다(bash, zsh). PowerShell에서는 `$(curl …)`가 동작하지 않으니 위 프롬프트를 따옴표로 묶어 `claude`나 `codex` 뒤에 씁니다.

```bash
claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"     # Codex: codex "$(curl -fsSL …)"
```

Gemini CLI, Cursor 같은 다른 에이전트는 프롬프트를 에이전트 대화창에 붙여 넣으세요.

INSTALL.md는 넘기기 전에 직접 읽어 볼 수 있는 평범한 안내문입니다. 키는 언제나 대화가 아니라 관리 화면에 넣습니다. 관리 화면은 키를 macOS 키체인이나 Windows 자격 증명 관리자에, Linux·FreeBSD에서는 소유자만 읽는 파일에 보관합니다.

### 소스에서 빌드하기

코드를 고칠 때만 필요합니다. Git과 Go 1.27 이상이 있어야 합니다(macOS: `brew install git go`, 메뉴 막대 아이콘까지 만들려면 `xcode-select --install`. Windows: `winget install Git.Git GoLang.Go` 뒤 PowerShell을 새로 열기. Linux: 배포판의 Go는 오래된 경우가 많으니 https://go.dev/doc/install 에서 받기).

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh      # macOS, Linux, FreeBSD. macOS에서 --app을 붙이면 ~/Applications/Masamong.app 도 만듦
```

Windows에서는 `./install.sh` 대신 `powershell -ExecutionPolicy Bypass -File .\install.ps1`을 실행합니다.

업데이트는 `git pull` 뒤 설치 스크립트를 다시 실행합니다. 돌고 있던 서비스는 새 버전으로 다시 켜집니다. 삭제는 `./install.sh --uninstall`(Windows: `install.ps1 -Uninstall`)이고 데이터는 남습니다. 따로 하나 더 띄우려면 `masamong --data-root <폴더> open`.

### 개발

```bash
go test ./... && go vet ./...
python3 scripts/license_audit.py
make ui        # 관리 화면을 고쳤을 때: ui/dist 다시 빌드(함께 커밋)
make try       # 실제 인스턴스와 분리된 테스트 인스턴스(~/.masamong-try)로 실행
               # Windows: powershell -ExecutionPolicy Bypass -File .\start-test.ps1 (플래그 -Reset -Check -Stop)
```

코드 구조와 규칙은 [CONTRIBUTING.md](CONTRIBUTING.md)와 [위키 › 개발 가이드](https://github.com/kim0040/masamong2/wiki/개발-가이드)에 있습니다. 실제 대화, 사용자 ID, 키, 운영 DB는 커밋·이슈에 올리지 마세요. 보안 문제는 [SECURITY.md](SECURITY.md)의 연락처로 알려 주세요.

## 기여자

- **김현민 (Hyeonmin Kim)** — 만든 사람 · [mini0227kim@gmail.com](mailto:mini0227kim@gmail.com)

마사몽은 대학생이 수업과 일상 사이 틈틈이 만들고 돌보는 개인 프로젝트입니다. 친구들과 매일 쓰면서 시간이 되는 만큼 조금씩 다듬고 있지만, 회사 제품처럼 매끈하지는 않아 거친 부분이나 아쉬운 점, 느린 답변이 있을 수 있습니다. 그래도 누군가에게 도움이 되었으면 하는 마음으로 공개했으니, 너그럽게 봐 주시고 편하게 써 주세요.

버그 제보와 제안은 이슈로 남겨 주세요. 답이 늦을 수 있지만 하나씩 읽고 있습니다.

> 마사몽 2는 [마사몽](https://github.com/kim0040/masamong)(Python, 2025–2026, 보관됨)을 잇는 후속 버전입니다. 구 마사몽의 기능과 운영 경험을 이어받아 Go로 새로 만들었습니다. 구 마사몽은 2026-10-13부로 지원과 업데이트를 마쳤고, 구 마사몽의 개인 설정은 가져올 수 있습니다([방법](docs/STORAGE.md#이전-봇-개인-설정-가져오기-migrationapply)).

## 라이선스

마사몽의 코드와 문서는 [MIT License](LICENSE)로 배포합니다. 누구나 무료로 쓰고, 고치고, 다시 배포할 수 있습니다(저작권 표시와 라이선스 문구 유지).

- 함께 배포되는 제3자 라이브러리·글꼴·아이콘은 모두 무료로 재배포할 수 있는 라이선스(MIT, BSD, Apache-2.0, ISC, MPL-2.0, SIL OFL 1.1)이고, 유료·비상업·GPL/AGPL 조건은 없습니다. MPL-2.0인 MySQL 드라이버는 수정 없이 쓰며 원본 위치를 고지합니다. 자세한 내용은 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt), [라이선스 감사](docs/license-audit.md).
- 마스코트·배너 그림은 AI 이미지 생성(Grok, OpenAI)으로 만든 뒤 다듬었습니다. 출처 표기는 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#brand-artwork)에 있습니다.
- MIT 라이선스는 **코드**에 대한 것입니다. 외부 API로 받은 데이터와 서비스 이용에는 각 회사의 약관이 따로 적용됩니다(위 [비용과 외부 서비스](#비용과-외부-서비스)).

## 면책 조항

- **개인 프로젝트입니다.** 마사몽은 한 사람이 여가 시간에 만들고 돌보는 프로젝트로, 회사나 단체가 운영하는 서비스가 아닙니다. 지원·업데이트·보안 패치를 약속하지 않습니다.
- **있는 그대로(AS IS) 제공합니다.** MIT 라이선스 문구대로 어떤 보증도 없고, 이 프로그램을 쓰다가 생긴 손해(데이터 손실, 예상치 못한 API 요금, 계정 정지 등)에 대해 만든 사람은 책임지지 않습니다.
- **AI 답은 틀릴 수 있습니다.** 주가·환율·뉴스·운세를 포함한 봇의 답을 투자, 건강, 법률, 안전 같은 중요한 결정에 쓰지 마세요. 운세는 재미로만 보세요.
- **재난 알림은 공식 알림을 대신하지 않습니다.** 지진·기상특보 알림은 늦거나 빠질 수 있습니다. 안전에 관한 정보는 긴급재난문자, 기상청 등 공식 경로로 확인하세요.
- **비용은 본인 부담입니다.** 모든 외부 API는 설치한 사람의 키로 호출되고 요금도 그 사람에게 청구됩니다. 예산 한도 기능이 있지만 공급자 쪽 과금을 막아 준다는 보장은 없습니다. 키 관리도 본인 책임입니다.
- **대화 기록과 개인정보는 운영자 책임입니다.** 마사몽은 방 대화를 저장하고 기억으로 씁니다. 봇을 설치한 사람은 방 사람들에게 알리고 동의를 받아야 하며, 개인정보 보호법 등 관련 법과 Discord·카카오톡 등 각 서비스의 약관을 지켜야 합니다. 동의 철회·삭제 기능은 돕는 도구일 뿐 법적 의무를 대신하지 않습니다.
- **외부 서비스 약관은 각자 지켜야 합니다.** 일부 무료 API는 비상업용이거나 데이터 공유를 금지합니다. 공개 봇이나 상업 용도로 쓰려면 각 약관을 직접 확인하세요.
- **상표**: Discord, KakaoTalk, 카카오맵 및 각 AI·데이터 서비스의 이름과 상표는 각 소유자의 것입니다. 마사몽은 이 회사들과 관계가 없고, 후원이나 보증을 받지 않았습니다.
