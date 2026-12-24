# Masamong 2 위키

**한국어** | [English](https://github.com/kim0040/masamong2/wiki/English)

![Masamong](https://github.com/kim0040/masamong2/raw/main/assets/brand/deploy/readme-banner-ko.png)

제품 소개와 설치 안내: [English](https://github.com/kim0040/masamong2/blob/main/README.md) · [한국어](https://github.com/kim0040/masamong2/blob/main/README.ko.md) · [日本語](https://github.com/kim0040/masamong2/blob/main/README.ja.md) · [简体中文](https://github.com/kim0040/masamong2/blob/main/README.zh-Hans.md) · [Español](https://github.com/kim0040/masamong2/blob/main/README.es.md) · [언어별 스크린샷 모음](https://github.com/kim0040/masamong2/blob/main/docs/images/readme/README.md)

**Masamong 2**는 내 컴퓨터에서 돌리는 Discord 봇입니다. 방에서 나눈 대화(가져온 카카오톡 대화 CSV 포함)를 기억하고, 그 방 사람들과 친구처럼 이야기합니다. 설정은 내 컴퓨터에서만 열리는 **관리 화면**에서 합니다. 방마다의 규칙, 기억, AI 모델, 비용, 백업, 로그를 여기서 봅니다.

현재 버전: `1.13.0` · 라이선스: MIT · 저장소: [kim0040/masamong2](https://github.com/kim0040/masamong2)

## 하고 싶은 일

| 하고 싶은 일 | 볼 곳 |
|---|---|
| 처음 설치하기 | [설치](https://github.com/kim0040/masamong2/wiki/설치), 그다음 [빠른 시작](https://github.com/kim0040/masamong2/wiki/빠른-시작) |
| 서버나 Raspberry Pi에서 돌리기 | [화면이 없는 서버나 Raspberry Pi](https://github.com/kim0040/masamong2/wiki/설치#화면이-없는-서버나-raspberry-pi) |
| 다른 컴퓨터로 옮기기 | [새 서버나 컴퓨터로 옮기기](https://github.com/kim0040/masamong2/wiki/저장소와-백업#새-서버나-컴퓨터로-옮기기) |
| 업데이트하기 | [업데이트](https://github.com/kim0040/masamong2/wiki/설치#업데이트) |
| 모두 지우기 | [완전히 지우기](https://github.com/kim0040/masamong2/wiki/설치#완전히-지우기) |
| 봇이 답하지 않을 때 | [봇이 메시지에 응답하지 않을 때](https://github.com/kim0040/masamong2/wiki/문제-해결#봇이-메시지에-응답하지-않을-때) |
| 관리 화면이 열리지 않을 때 | [관리 콘솔 접속이 되지 않을 때](https://github.com/kim0040/masamong2/wiki/문제-해결#관리-콘솔-접속이-되지-않을-때) |
| 비용이 생각보다 많이 나올 때 | [모델 사용 비용이 예상보다 많이 발생할 때](https://github.com/kim0040/masamong2/wiki/문제-해결#모델-사용-비용이-예상보다-많이-발생할-때) |
| 도움 요청하기 | [그래도 안 되면](https://github.com/kim0040/masamong2/wiki/문제-해결#그래도-안-되면) |

## 할 수 있는 것

| 영역 | 설명 |
|---|---|
| 대화와 말투 | 방마다 언제 답할지(모든 메시지 / 부를 때만 / 명령만 / 응답 안 함)와 말투, 언어 규칙을 정합니다. 한국어·영어·일본어·중국어(간체)·스페인어가 들어 있습니다 |
| 기억과 검색 | 대화를 저장하고 카카오톡 CSV를 색인합니다. 방마다 **그 방에 붙여 둔 기억 블록만** 찾아봅니다 |
| 도구 | 날씨, 지진·기상 특보 알림(국내), 주가, 환율, 웹 검색, 국내 장소 찾기(카카오맵), 링크 읽기, 투표, 그림, 대화 요약, 수다왕 순위를 말로 부탁하거나 슬래시(`/`)·느낌표(`!`) 명령으로 씁니다. 도구가 답을 못 주면 오류 카드 대신 대화로 이어 갑니다. 설정으로 HTTP 도구를 직접 추가할 수도 있습니다 |
| 개인 기능 | 알림 예약("내일 3시에 알려줘"), 아침 운세 DM, 대학 공지 구독(국내 대학). 기능마다 따로 동의를 받고, **사람·권한**에서 철회·삭제·차단합니다 |
| 동시 처리 | 여러 방에는 **동시에** 답하고, 한 방 안에서는 **온 순서대로** 답합니다 |
| 비용 | 월 예산, 도구별·사람별 하루 한도, 토큰 단가로 계산한 비용 장부 |
| 운영 | 실시간 로그, 상태 점검(`doctor`), 백업과 복원, 이전 봇의 개인 설정 가져오기, 컴퓨터와 함께 시작, 연습 모드 |

## 처음 시작하기

1. [설치](https://github.com/kim0040/masamong2/wiki/설치) — 운영체제별 설치 방법
2. [빠른 시작](https://github.com/kim0040/masamong2/wiki/빠른-시작) — 관리 화면 열기부터 첫 답까지
3. [Discord 연결](https://github.com/kim0040/masamong2/wiki/Discord-연결) — 봇 만들기, 권한, 서버에 초대하기
4. [기억 블록](https://github.com/kim0040/masamong2/wiki/기억-블록) — 카카오톡 대화를 색인해 방에 붙이기

## 운영과 관리

- [관리 콘솔](https://github.com/kim0040/masamong2/wiki/관리-콘솔) — 메뉴 설명과 SSH로 원격 접속하기
- [도구와 한도](https://github.com/kim0040/masamong2/wiki/도구와-한도) — 기본 도구, 키 만들기, 사용량 한도, 직접 만드는 HTTP 도구
- [설정 레퍼런스](https://github.com/kim0040/masamong2/wiki/설정-레퍼런스) — `config.yaml`의 모든 설정
- [동시 처리와 성능](https://github.com/kim0040/masamong2/wiki/동시-처리와-성능) — 동시에 답하는 수, 방 안의 순서, 규모별 조정
- [부하 테스트와 장기 운영](https://github.com/kim0040/masamong2/wiki/부하-테스트와-장기-운영) — 측정 결과, 필요한 사양, 대화 기록 보관
- [저장소와 백업](https://github.com/kim0040/masamong2/wiki/저장소와-백업) — SQLite, 백업과 복원, 이렇게 만든 이유
- [CLI 명령어](https://github.com/kim0040/masamong2/wiki/CLI-명령어) — 모든 명령과 스크립트용 JSON 출력
- [언어 설정](https://github.com/kim0040/masamong2/wiki/언어-설정) — 답과 기억의 언어팩, 언어 추가하기
- [통계](https://github.com/kim0040/masamong2/wiki/통계) — 이 설치가 모으는 통계, 끄는 법, 내보내기 파일에 들어가는 것과 보내는 방법
- [보안과 개인정보](https://github.com/kim0040/masamong2/wiki/보안과-개인정보) — 키 보관 위치(Keychain·자격 증명 관리자·내 계정만 읽는 파일), 내 컴퓨터에서만 열리는 화면, 대화 데이터
- [문제 해결](https://github.com/kim0040/masamong2/wiki/문제-해결) — 봇이 답하지 않을 때와 자주 묻는 질문

## 개발

- [개발 가이드](https://github.com/kim0040/masamong2/wiki/개발-가이드) — 빌드, 테스트, CI, 구조, 기여하기
- [보류 중인 결정](https://github.com/kim0040/masamong2/wiki/보류-중인-결정) · [릴리스 체크리스트](https://github.com/kim0040/masamong2/wiki/릴리스-체크리스트)

## 참고

마사몽은 대학생이 개인적으로 만들고 돌보는 프로젝트입니다. 보증·지원 없이 있는 그대로 제공되며, 외부 API 비용과 대화 기록 관리는 설치한 사람의 책임입니다. 자세한 내용은 README의 [면책 조항](https://github.com/kim0040/masamong2/blob/main/README.ko.md#면책-조항)을 보세요.

> [!NOTE]
> 이 위키는 저장소의 `docs/wiki/` 폴더에서 게시됩니다. 내용을 고치려면 그 폴더의 파일을 고쳐 Pull Request를 보내 주세요. 위키 웹 편집기에서 고친 내용은 다음 동기화 때 덮어써집니다.
