# my-ticket 제품·기술 명세 (SPEC)

이 문서가 기준이다. 구현 티켓은 이 문서의 절 번호를 가리킨다. 문서와 티켓이 다르면 이 문서를 먼저 고치고 티켓을 맞춘다.

- 출발점: Linear MY-21 "티켓 관리 서비스 개발"
- 컨셉 검토 1차와 봇 2차 확인: 2026-12-02 확정 (§2)
- 확장 기획(계정, 프로필, 프로젝트 멤버): 2026-12-03 확정 (§2.6). 0.2.0과 0.3.0에 나눠 넣는다(§19.4)
- 상태: 0.1.0 출시. 확장 기획 구현 전

## 1. 제품

**던지면 봇이 하고, 나는 확인만 하는 티켓 보드. 혼자 쓰거나 몇 명이 같이 쓴다.**

Jira, Linear, Plane 같은 티켓 관리를 혼자 쓰거나 몇 명이 같이 쓰는 용도로 만든다. 다른 트래커와 다른 점은 봇이 담당자라는 것이다. 이슈에 봇을 할당하면 봇 주인의 Mac에서 실행 도구가 에이전트를 띄워 구현하고, 봇 주인이 결과를 확인함에서 승인한다.

세 기둥:

1. **손에 붙는 트래커.** 데이터를 기기에 두고 읽어서 화면이 바로 뜬다. 폰에서도 앱처럼 조작한다.
2. **봇이 담당자.** 봇은 ADE(에이전트 도구)와 모델, 역할을 묶어 이름 붙인 틀이다. 맡길 때마다 이 틀로 에이전트를 띄운다. 오케스트레이터 봇은 일을 하위 이슈로 나눠 다른 봇에 맡긴다. 봇은 계정마다 따로이고 주인만 쓴다.
3. **내 서버.** 홈 서버에서 컨테이너 하나로 돌린다. 데이터는 `/data` 한곳에 있다. 같이 쓰는 사람은 이 서버에 계정을 받는다. 업무용과 개인용처럼 계정을 여럿 두고 프로필로 바꿔 가며 쓴다.

하지 않는 것: 공개 가입, SSO, 이메일 발송, 조직이나 팀 단위의 권한, 외부 공개, 과금. 같이 쓰는 단위는 프로젝트 멤버 하나뿐이다(§2.6).

## 2. 확정 결정

### 2.1 컨셉 검토 1차 (사용자 답)

| 항목 | 결정 |
|---|---|
| 이름 | **my-ticket** |
| 첫 화면 | **확인함.** 봇의 리뷰 요청, 질문, 실패만 쌓인다 |
| 폰에서 주로 할 일 | 빠른 등록, 봇 결과 확인과 승인 |
| 이슈 번호 | 프로젝트별 번호 (LIB-22, WTH-8) |
| v1에 더 넣는 것 | 하위 이슈, 이슈 관계(막힘·관련), 이미지 첨부 |
| 봇 시작 | 봇이 할당돼 있고 상태가 '할 일'이 되면 |
| 봇이 끝낸 뒤 | 프로젝트마다 정한다. 기본은 '확인 필요'에서 나를 기다린다 |
| 실행 도구 | Herdr부터 시작한다. 하나로 고정하지 않는다 (§2.3) |
| 봇이 일하는 기기 | Mac만 |
| 첫 봇 | `claude-opus` |
| 분배 | 보드에서 나눈다. 오케스트레이터가 하위 이슈를 만들고 봇을 할당한다 |
| 안전장치 | 동시에 도는 봇 수 제한만 |
| 동기화 | 직접 만든다 (Linear 방식) |
| 햅틱 | 넣지 않는다 |
| Mac 앱 | 웹을 먼저 완성하고 나중에 만든다. Tauri가 아니라 **GPUI**로 만든다 |
| Mac 앱에서 바라는 것 | 메뉴 막대 표시, 전역 단축키 빠른 등록, 시스템 알림, 러너 내장 |
| 연동 (Discord, Hermes) | 보류 |
| 화면 분위기 | 조용한 다크 |
| 만드는 순서 | 얇은 트래커 → 봇 실행 → 다듬기 |
| 기존 Linear 티켓 | 쓸 만해지면 그때 옮긴다 |
| 저장소 | 공개 (MIT) |

### 2.2 답이 없어서 기획에서 정한 것

사용자가 바꾸면 이 표와 해당 절을 함께 고친다.

| 항목 | 정한 내용 | 이유 |
|---|---|---|
| 알림 | 웹 푸시로 리뷰 요청, 질문, 실패를 알린다 | Discord가 보류라서 폰에 알릴 길이 필요하다 |
| 실패 처리 | 자동으로 다시 돌리지 않는다. 확인함에 실패로 올린다 | 재시도 규칙을 만들지 않아도 된다 |
| 실행 시간 제한 | 없다 | 안전장치에서 고르지 않았다 |
| 동시 실행 수 | 기본 2, 설정에서 바꾼다 | |
| 오케스트레이터 봇 | `claude-opus`와 같은 ADE와 모델에 역할만 다른 봇 `orchestrator`를 둔다 | 등록한 봇이 `claude-opus` 하나다 |
| 모델을 비워 둔 봇 | 할당할 때 고른다. 고르지 않으면 ADE의 기본 모델로 뜬다 | |
| 범위와 완료 단계 | 봇의 범위는 누가 하느냐를, 프로젝트의 완료 단계는 어디서 멈추느냐를 정한다 (§8.6) | 둘이 부딪치지 않게 역할을 나눴다 |
| 하위 이슈 리뷰 | 하위 이슈는 오케스트레이터가 확인한다. 나는 상위 이슈만 확인한다 | 하위 이슈마다 승인하면 분배의 의미가 없다 |
| 합치기 | 기본은 로컬 저장소에서만 합친다. push는 프로젝트 설정으로 켠다(기본 꺼짐). GitHub로 합치는 프로젝트는 PR로 간다(§8.8) | 공개 저장소에 실수로 올라가는 일을 막는다 |
| 테마 | 다크 고정 | 조용한 다크를 골랐다 |

### 2.3 봇 2차 확인 (사용자 답)

| 항목 | 결정 |
|---|---|
| ADE | **에이전트 도구**를 가리킨다. Claude Code, pi, Antigravity, Codex. Herdr는 ADE가 아니다 |
| 봇 | Herdr의 에이전트 템플릿, Paseo의 에이전트 같은 것. ADE, 모델, effort, 지시문을 묶은 틀 |
| 단위 | 봇 하나는 에이전트 한 개. 오케스트레이터도 워커도 각각 등록된 봇 |
| 모델과 effort | 봇에 고정할 수도 있고 비워 둘(자율) 수도 있다 |
| 범위 | 구현까지 하는 봇과 배포까지 하는 봇, 둘 다 둘 수 있다 |
| 등록 | my-ticket 설정에서 한다 |
| 실행 도구 | Herdr부터 시작한다. 하나로 고정하지 않는다. 봇마다 정하지 않는다 |
| 실행 도구를 정하는 곳 | 러너마다 하나. v1은 러너가 Mac 한 대라 my-ticket 전체에 하나인 것과 같다 |
| 봇의 수명 | 봇은 틀이다. 맡길 때마다 그 틀로 에이전트를 새로 띄우고, 끝나면 정리한다 |

### 2.4 화면의 바탕 (사용자 지시, 2026-12-03)

| 항목 | 결정 |
|---|---|
| 재질 | [Solid Glass](https://github.com/deeplethe/solid-glass) (MIT). shadcn/ui 위에 얹는 테마다. 다크 토큰, 유리판, 잉크 버튼을 쓴다 |
| 규율 | [unslop](https://github.com/heydamir/unslop) (CC BY 4.0, Damir Sokolovsky). 간격, 글자, 색 절제, 아이콘, 문구, 움직임의 규칙을 따른다 |
| 둘이 부딪칠 때 | 재질은 Solid Glass를 따른다. 유리는 떠 있는 것(사이드바, 탭 막대, 시트, 카드)에만 쓴다 |
| 우리 규칙이 먼저인 것 | 13px 미만 글자 금지, UI 문구는 한국어로 짧게 |

목업은 2026-12-03에 승인됐다. 토큰은 §10.5에 있다.

### 2.5 목업 1차 검토와 추가 요청 (사용자 답, 2026-12-03)

| 항목 | 결정 |
|---|---|
| 강조색 | 초록 (Solid Glass 기본) |
| 글꼴 | Geist, Geist Mono. 한글은 SUIT |
| 문구 | AI가 쓴 느낌의 문구를 없앤다. 제목은 "목록 이미지 늦게 뜸"처럼 티켓에 직접 쓰는 말투로 (§10.1) |
| 프로젝트 | 프로젝트가 눈에 잘 들어와야 한다. 프로젝트 단위로 보는 화면을 둔다 (§10.2) |
| GitHub | GitHub와 연동한다 (§8.8, 마일스톤 M2b) |

### 2.6 확장 기획 (사용자 답, 2026-12-03)

사용자의 요청(MY-79, MY-80):

> 1. 멀티 프로필? 개념 추가. 업무용 개인용 처럼 구분할 수 있는 구조. 서로 다른 계정을 사용함
> 2. 팀 기능 추가. 특정 프로젝트에 여러명이 참여할 수 있는 구조. 봇은 각자 개인의 봇만 사용할 수 있음

| 항목 | 결정 | 절 |
|---|---|---|
| "서로 다른 계정" | my-ticket 로그인 계정도, 봇이 쓰는 Claude·Codex·GitHub 계정도 프로필마다 다르다 | §3, §8.4 |
| 프로필을 나누는 방식 | **프로필마다 계정을 따로 둔다.** 워크스페이스는 두지 않는다 | §3, §6.1 |
| 서버 | 프로필은 "서버 주소 + 계정"이다. 서버가 달라도 된다(`mt`, Mac 앱). 웹은 서버마다 주소가 다르므로 같은 서버의 계정끼리 전환한다 | §3, §7.4, §8.7 |
| 웹 전환 | 탭마다 따로. 새 탭은 마지막에 쓴 프로필 | §7.4, §10.4 |
| 확인함과 알림 | 프로필마다 따로. 다른 프로필은 숫자만. 푸시는 프로필 이름을 붙여 모두 온다 | §10.2, §11 |
| 러너와 ADE 계정 | 프로필마다 러너를 따로 띄우고, 러너마다 ADE 계정 환경을 정한다 | §8.4 |
| 로그인 | 아이디와 비밀번호. 메일을 쓰지 않는다 | §6.2, §13.1 |
| 팀원 접속 | Tailscale 기기 공유. 인터넷에 열지 않는다(문서로 안내) | §14 |
| 프로젝트 역할 | 소유자와 멤버 | §6.2, §13.3 |
| 팀이라는 묶음 | 두지 않는다. 프로젝트마다 멤버를 추가한다 | §16 |
| 라벨 | 프로젝트마다 따로. 지금의 라벨은 쓰고 있는 프로젝트로 복사 | §6.1, §6.4 |
| 다른 멤버가 내 봇이 담당인 이슈를 '할 일'로 옮기면 | 실행하지 않는다. 봇 주인이 옮기거나 재실행해야 시작한다 | §8.2 |
| 다른 멤버의 봇 실행에서 보이는 것 | 상태, 요약, PR 링크. 실행 기록과 터미널은 봇 주인만 | §7.6 |
| 멤버가 둘 이상인 프로젝트의 머지 | GitHub PR로만 | §8.8 |
| 사람에게 가는 알림 | 할당됨, 멘션, 프로젝트에 추가됨 | §11 |
| 순서 | 계정과 프로필(0.2.0) 먼저, 그다음 팀(0.3.0) | §15, §19.4 |
| Mac 앱 | 뒤로. 그동안 프로필 하나로 동작한다 | §12 |
| 사용자 메모 | "데스크톱에서 왼쪽 아래에 프로필 전환 UI 추가": 데스크톱의 프로필 전환은 **사이드바 왼쪽 아래**에 둔다(시안은 맨 위였다). 폰은 머리줄 | §10.3, §10.4 |

화면 시안은 예시다. 시안과 이 문서가 다르면 이 문서를 따른다.

## 3. 용어

| 말 | 뜻 |
|---|---|
| 이슈 | 일 하나. 번호는 `LIB-22`처럼 프로젝트 키와 숫자 |
| 프로젝트 | 이슈를 묶는 단위. 저장소 하나에 연결한다 |
| ADE | 에이전트 도구. Claude Code(`claude`), pi(`pi`), Antigravity(`agy`), Codex(`codex`) |
| 봇 | 러너, ADE, 모델, effort, 역할, 범위, 지시문을 묶어 이름 붙인 틀. 사람과 똑같이 이슈에 할당한다. 맡길 때마다 이 틀로 에이전트 하나를 띄운다. 봇은 계정의 것이다(봇 주인). 봇은 주인의 러너 하나에 속하고 그 러너에서만 실행된다. 봇을 고르는 것이 곧 기기를 고르는 것이다. 이름은 주인 안에서 하나뿐이라 같은 ADE의 봇을 러너마다 두려면 이름을 다르게 짓는다(`claude-opus`, `server-opus`). 다른 계정은 같은 이름의 봇을 가질 수 있다 |
| 실행 도구 | 에이전트의 터미널을 띄우고 살려 두는 도구. Herdr부터 시작한다 |
| 실행 | 봇이 이슈 하나를 맡아 일한 한 번의 시도. 이슈 하나에 여러 번 있을 수 있다 |
| 실행 기록 | 실행 중에 남는 줄. 종류는 생각, 실행, 질문, 답, 결과, 오류 |
| 러너 | 봇이 일하는 기기에서 도는 작은 프로그램. 서버에서 일을 받아 실행 도구를 부른다. 러너도 계정의 것이다(주인). 계정은 기기마다 러너를 하나씩 두고, 한 기기에서 프로필마다 러너를 따로 띄울 수 있다(§8.4) |
| 어댑터 | 러너가 실행 도구를 부르는 부분. 실행 도구마다 하나씩 둔다 |
| 확인함 | 내가 봐야 할 것만 모이는 화면. 계정마다 있다. 내 봇의 리뷰 요청, 질문, 실패와 사람에게 가는 알림(할당됨, 멘션, 프로젝트에 추가됨, 0.3.0) |
| 완료 단계 | 봇이 끝냈다고 한 뒤 어디까지 자동으로 갈지. 0.2.0은 프로젝트 설정, 0.3.0부터 멤버마다의 실행 설정(§8.6) |
| 계정 | 아이디와 비밀번호로 로그인하는 사람 하나. `actors`의 `human` 행과 `accounts` 행이다. 프로젝트, 봇, 러너, 확인함, 설정, 토큰을 가진다 |
| 관리자 | 서버의 계정을 관리하는 계정. 첫 계정이 관리자이고 하나뿐이다. 관리자도 다른 계정의 데이터는 볼 수 없다 |
| 프로필 | 기기에 저장한 "서버 주소 + 계정". 기기에서 이름(업무용, 개인용)과 색을 붙인다. 서버는 프로필을 모른다 |
| 소유자 | 프로젝트를 만든 계정. 넘길 수 있다(0.3.0) |
| 멤버 | 프로젝트에 참여하는 계정. 소유자도 멤버 표에 있다 |
| 봇 주인 | 봇을 가진 계정. 그 봇의 러너도 같은 계정의 것이다 |
| 실행 설정 | 멤버마다 프로젝트에 정하는 값: 완료 시, 테스트 명령, 배포 명령, 머지 후 push(0.3.0). 저장소 경로는 러너마다 이미 따로다 |

## 4. 기술 스택

my-library와 같게 간다. 다른 부분만 굵게 적었다.

| 영역 | 선택 | 비고 |
|---|---|---|
| 언어 | Go 1.26 | 서버, `mt` CLI, 러너가 한 모듈 |
| HTTP | chi + Huma v2 | OpenAPI 3.1 자동 생성 |
| 실시간 | **WebSocket** (`github.com/coder/websocket`) | 동기화 밀어주기, 러너 연결 |
| DB | SQLite (WAL), `modernc.org/sqlite` | CGO 없음 |
| 쿼리, 마이그레이션 | sqlc, goose | 도구 버전은 `go.mod`의 `tool` 지시어로 고정 |
| 프론트 | React 19, Vite, TypeScript(strict), TanStack Router | |
| 클라이언트 데이터 | **직접 만든 로컬 저장소** (IndexedDB + 메모리, §7.4) | 화면은 서버를 직접 조회하지 않는다. TanStack Query는 쓰지 않는다 |
| UI | Tailwind CSS v4, shadcn/ui(Base UI), **Solid Glass 테마**, cmdk, lucide, Motion | 테마는 `npx shadcn@latest add deeplethe/solid-glass/solid-glass`로 넣는다. 색과 반경은 §10.5 토큰만 쓴다 |
| 폰트 | Geist, 한글은 SUIT, 고정폭은 Geist Mono | 13px 미만 금지 |
| API 타입 | Huma OpenAPI → `openapi-typescript` | `make gen` |
| PWA | vite-plugin-pwa, 웹 푸시 | |
| 패키지 | pnpm, Node 24 | |
| 배포 | Docker 멀티스테이지 → 이미지 1개 + `/data` 볼륨 | linux/amd64, linux/arm64 |
| Mac 앱 | **Rust + GPUI** (§12) | 별도 폴더, 나중 마일스톤 |

Go 바이너리 `my-ticket` 하나가 API와 빌드된 SPA(`embed`)를 함께 서빙한다. `mt`는 CLI와 러너를 겸하는 두 번째 바이너리다.

## 5. 저장소 구조와 개발 명령

```
my-ticket/
├── AGENTS.md              모든 에이전트가 읽는 공통 규칙
├── VERSION                버전 한 곳 (§19)
├── CHANGELOG.md           릴리즈 노트 (§19)
├── Makefile               dev / test / lint / build / gen / docker / release
├── .env.example           키 이름 목록 (.env는 git 제외)
├── server/
│   ├── go.mod
│   ├── cmd/my-ticket/     서버 main
│   ├── cmd/mt/            CLI와 러너 main
│   ├── internal/
│   │   ├── api/           Huma 핸들러 (REST)
│   │   ├── sync/          변경 기록, 처음 받기, 이어 받기, WebSocket
│   │   ├── mutate/        변경 요청 처리기 (웹과 REST가 같이 쓴다)
│   │   ├── db/            migrations/, queries/, sqlc 생성 코드
│   │   ├── dispatch/      실행 시작 규칙, 대기열, 완료 단계
│   │   ├── runner/        러너 본체, 서버 쪽 러너 연결
│   │   ├── adapter/herdr/ Herdr 어댑터 (다른 실행 도구는 옆에 추가)
│   │   ├── ade/           ADE별 띄우는 방법
│   │   ├── auth/
│   │   └── push/          웹 푸시
│   └── web/               빌드된 SPA를 embed
├── web/                   React 앱
├── mac/                   GPUI 앱 (M5)
├── scripts/               version.sh, release.sh(와 시험), manage.sh, dev.mjs
├── docs/                  SPEC, DECISIONS, design/
└── data/                  로컬 DB와 첨부 (git 제외)
```

- 개발: Go 서버 `:8080`, Vite `:5173`, `/api`는 Go로 프록시. `make dev`로 둘 다 띄운다.
- 필수 Make 타깃: `dev`, `test`, `lint`(go vet + tsc + eslint), `build`, `gen`, `docker`, `release`(§19).
- 공개 저장소다. 개인 경로, tailnet 주소, 실제 티켓 내용을 커밋하지 않는다.

## 6. 데이터 모델

모든 행의 `id`는 클라이언트가 만드는 UUIDv7이다. 시간은 UTC ISO 8601. 지운 행은 `deleted_at`을 채워 남긴다.

### 6.1 표

칸 뒤의 (0.2.0), (0.3.0)은 그 버전에 생기는 칸이다. "누구에게"는 동기화로 그 행을 받는 계정이다(§7.6).

| 표 | 주요 칸 | 동기화 |
|---|---|---|
| `actors` | id, kind(`human`\|`bot`), name(표시 이름), login(사람의 아이디. 봇은 비어 있다, 0.2.0), owner_id(봇의 주인 계정. 사람은 비어 있다, 0.2.0) | 예 |
| `accounts` (0.2.0) | actor_id(사람), password_hash(bcrypt), admin, disabled_at(사용 중지), resync_seq(이 계정이 다시 받아야 하는 순번, §7.7), created_at | 아니오. 비밀번호 해시가 있어 변경 기록에 남기지 않는다 |
| `account_links` (0.2.0) | id, kind(`invite`\|`reset`), hash(링크 비밀값의 해시), account_id(재설정할 계정. 초대는 쓰인 뒤 만든 계정), created_by(관리자), created_at, expires_at, used_at, deleted_at(취소) | 아니오 |
| `bots` | actor_id, runner_id(봇이 도는 러너, §8.4. 주인의 러너), ade, model, effort, role(`worker`\|`orchestrator`), scope(`commit`\|`deploy`), instructions, enabled | 예 (주인만) |
| `projects` | id, name, key, color, default_branch, finish(`review`\|`merge`\|`deploy`), test_cmd, deploy_cmd, push_after_merge, github_repo, merge_via(`local`\|`github`), merge_method(`merge`\|`squash`), next_number, archived_at, owner_id(소유자, 0.2.0). finish, test_cmd, deploy_cmd, push_after_merge는 0.3.0에서 `run_settings`로 옮기고 이 표에서 지운다 | 예 |
| `project_members` (0.2.0) | id, project_id, actor_id(계정), role(`owner`\|`member`), created_at, deleted_at. (project_id, actor_id)는 하나뿐이다. 내보냈다가 다시 넣으면 같은 행을 살린다 | 예 |
| `run_settings` (0.3.0) | id, project_id, account_id, finish, test_cmd, deploy_cmd, push_after_merge. (project_id, account_id)는 하나뿐이다. 행이 없으면 기본값(`review`, 명령 없음, push 안 함) | 예 (그 계정만) |
| `project_repos` | project_id, runner_id, path, trust_request(답을 기다리는 신뢰 등록 요청), trust(러너가 알려 준 ADE별 결과 JSON), trust_at | 예 (러너 주인만) |
| `issues` | id, project_id, number, title, description, status, priority, assignee_id, assign_model, assign_effort, reviewer_id, parent_id, created_by, completed_at, run_by(실행을 허락한 계정, §8.2, 0.3.0) | 예 |
| `labels`, `issue_labels` | project_id(0.2.0), name, color / issue_id, label_id | 예 |
| `relations` | id, issue_id, other_id, type(`blocks`\|`related`) | 예 |
| `comments` | id, issue_id, author_id, body, edited_at | 예 |
| `attachments` | id, issue_id, comment_id, filename, mime, size, width, height | 예 (파일은 따로 받는다) |
| `activities` | id, issue_id, actor_id, type, from_value, to_value | 예 |
| `runs` | id, issue_id, bot_id, runner_id, attempt, state, tool, ade, model, effort, branch, base_branch, terminal, pr_number, pr_url, pr_state, checks, summary, error, feedback(이 시도를 만든 수정 요청 의견), started_at, ended_at | 예 (봇 주인이 아니면 칸을 줄여서, §7.6) |
| `run_events` | id, run_id, n, type, body | 아니오 (실행을 열 때 받는다. 봇 주인만) |
| `notices` | id, type(`review`\|`question`\|`failed`, 0.3.0부터 `assigned`\|`mention`\|`added`), issue_id, run_id, body(요약, 질문, 실패 이유, 멘션한 댓글), in_terminal(터미널 창의 질문이라 터미널에서만 답할 수 있음), created_at, read_at, resolved_at, account_id(받는 계정, 0.2.0), actor_id(알림을 만든 사람, 0.3.0), project_id(0.3.0. `added`는 이슈가 없어 issue_id가 비고 이 칸만 있다) | 예 (받는 계정만) |
| `runners` | id, name, tool, ades, models(ADE별로 쓸 수 있는 모델과 effort, JSON), models_at(감지한 시각), version, last_seen_at, owner_id(주인 계정, 0.2.0) | 예 (토큰 제외, 주인만) |
| `settings` | id(0.2.0), account_id(0.2.0), key, value. (account_id, key)는 하나뿐이다 | 예 (그 계정만) |
| `api_tokens`, `sessions` | 해시만 저장. `api_tokens.actor_id`는 그 토큰으로 행동하는 사람이나 봇이다(봇이면 그 주인의 계정 범위). `sessions.account_id`(0.2.0) | 아니오 |
| `push_subscriptions` | id, hash(endpoint의 SHA-256), endpoint, p256dh, auth, created_at, account_id(0.2.0). 푸시를 보내려면 endpoint와 키가 있어야 하므로 그대로 저장한다. 동기화하지 않고 API 응답에도 싣지 않는다. 만료되면 지운다. 브라우저 하나는 구독(endpoint)이 하나뿐이라 그 브라우저에 로그인한 계정마다 같은 endpoint로 한 줄씩 둔다. 0.2.0부터 (account_id, hash)가 하나뿐이다 | 아니오 |
| `changes`, `mutations` | §7. `changes`에 범위 칸 project_id, account_id(0.2.0) | 아니오 |

동기화하는 표의 행은 `id` 하나로 찾는다. 변경 기록(§7.1)이 표와 `id`로 행을 다시 읽기 때문이다. 그래서 `settings`는 0.2.0에서 `id`를 받는다(웹도 `key` 대신 `id`로 행을 둔다). `bots`는 지금처럼 `actor_id`로 찾는다.

비밀번호 해시와 링크의 해시는 동기화하는 표에 두지 않는다. 변경 기록은 행 전체를 담고 지우지 않기 때문이다(§7.1).

### 6.2 고정 값

- **상태** (바꿀 수 없다): `backlog` 백로그, `todo` 할 일, `in_progress` 진행 중, `in_review` 확인 필요, `done` 완료, `canceled` 취소.
- **우선순위**: 0 없음, 1 긴급, 2 높음, 3 보통, 4 낮음.
- **이슈 번호**: 서버가 프로젝트의 `next_number`로 매긴다. 오프라인에서 만든 이슈는 서버에 닿을 때까지 번호가 없고 화면에는 `LIB-…`로 보인다.
- **프로젝트 키**: 영문 대문자 2~5자. 서버 전체에서 하나뿐이다(계정이 달라도 겹치면 안 된다). 다른 계정이 쓰는 키도 "이미 있는 키"로 거절한다. 키가 있는지는 드러나지만 어느 계정의 것인지는 드러나지 않는다(§13.4).
- **봇의 모델과 effort**: 값이 있으면 고정이고, 비어 있으면 자율이다. 자율인 봇은 할당할 때 `assign_model`, `assign_effort`로 고른다. 고정인 봇에는 이 값을 줄 수 없다.
- **봇의 범위**: `commit`은 구현과 커밋까지, `deploy`는 테스트, 합치기, 배포까지 봇이 직접 한다(§8.6).
- **담당자와 확인자**: 둘 다 `actors`를 가리킨다. 확인자의 기본값은 이슈를 만든 계정이다(봇이 만든 최상위 이슈는 그 봇의 주인). 봇이 만든 하위 이슈의 확인자는 그 봇이다. 0.3.0부터 담당자가 봇이면 서버가 확인자를 그 봇의 주인으로 정하고, 담당이 봇인 동안에는 확인자를 바꿀 수 없다(확인자가 봇인 하위 이슈는 그대로 그 봇). 확인자는 프로젝트 멤버이거나 멤버의 봇이어야 한다.
- **아이디**(`actors.login`): 영문 소문자, 숫자, `-`로 2~31자(`^[a-z0-9-]{2,31}$`). 서버 전체에서 하나뿐이다(사용 중지한 계정의 아이디도 다시 쓸 수 없다). 정한 뒤 바꾸지 않는다. 멘션(`@아이디`), 멤버 추가, `mt`와 MCP의 담당자 지정에 쓴다.
- **표시 이름**(`actors.name`): 사람은 1~40자이고 언제든 바꾼다. 봇은 지금처럼 봇 이름이다.
- **비밀번호**: 8자 이상, 72바이트 이하(bcrypt의 한계). 서버는 bcrypt 해시만 둔다.
- **관리자**: 첫 계정 하나(`accounts.admin`). 넘기지 않는다. 관리자는 자기를 사용 중지할 수 없다.
- **프로젝트 역할**: `owner` 소유자, `member` 멤버. 프로젝트마다 소유자는 하나이고 `projects.owner_id`와 멤버 표의 `owner` 줄은 늘 같은 계정이다. 0.2.0에서는 멤버가 소유자 한 줄뿐이다.
- **봇 이름**: 주인 안에서 하나뿐이다. `mt`와 MCP에서 봇을 이름으로 가리키면 요청한 계정의 봇 가운데서 찾는다.
- **링크의 수명**: 초대 링크는 7일, 비밀번호 재설정 링크는 1일. 둘 다 한 번만 쓸 수 있다.

### 6.3 처음 넣어 두는 값

`actors`에 첫 계정(이름 "나", 아이디 없음, 관리자), 봇 `claude-opus`(ADE `claude`, 모델 `opus`, effort 자율, worker, 범위 `commit`), 봇 `orchestrator`(`claude-opus`와 같고 역할 orchestrator, 지시문은 §9의 절차). 두 봇의 주인은 첫 계정이다. 첫 계정의 설정 `max_running = 2`. 프로젝트는 없다. 이미 동기화한 기기도 받도록 마이그레이션이 넣은 봇은 변경 기록에도 적는다.

처음 넣는 두 봇은 러너가 없는 채로 있다가 그 주인의 첫 러너가 등록될 때(설정의 "러너 만들기") 그 러너에 붙는다. 봇에 러너가 생기기 전의 DB를 올리면 지금 있는 봇은 가장 먼저 등록한 러너(지워지지 않은 것)로 옮긴다(마이그레이션 `00017`, 변경 기록에도 적는다). 다른 러너에는 봇이 없는 상태로 시작한다.

새 서버에서 첫 계정의 비밀번호는 `MT_PASSWORD_HASH`에서 한 번 가져온다(§6.4, §14). 아이디는 첫 로그인 때 정한다(§13.1).

**초대로 만든 계정** (0.2.0): 첫 계정과 같은 두 봇(`claude-opus`, `orchestrator`, 주인은 새 계정, 러너 없음)과 설정 `max_running = 2`를 같은 트랜잭션에서 만든다. 두 봇은 그 계정의 첫 러너에 붙는다. 프로젝트와 라벨은 없다.

### 6.4 기존 DB 올리기

0.1.0의 DB에는 사람이 하나("나")뿐이다. 그 사람이 첫 계정이 되고 지금의 데이터는 모두 첫 계정의 것이 된다. 마이그레이션은 버전마다 여러 파일로 나뉘어도 되지만 차례는 아래와 같다. 행을 바꾸는 단계는 지금까지처럼 변경 기록에도 적는다(이미 동기화한 기기가 받도록).

**0.2.0 (서버를 새 버전으로 처음 띄울 때)**

1. 첫 계정: `mutate.SeedActorID`인 사람 행에 `accounts` 행을 만든다(관리자, 비밀번호 없음, 아이디 없음). 이름은 "나" 그대로다.
2. 봇: `actors.owner_id`를 첫 계정으로 채운다.
3. 프로젝트: `projects.owner_id`를 첫 계정으로 채우고, 프로젝트마다(보관한 것과 지운 것 포함) `project_members`에 첫 계정의 `owner` 줄을 만든다.
4. 러너: `runners.owner_id`를 첫 계정으로 채운다. 러너 토큰은 그대로 동작한다.
5. 확인함: `notices.account_id`를 첫 계정으로 채운다.
6. 설정: `settings`를 `id`, `account_id`를 가진 표로 다시 만들고 지금의 값(`max_running`, `push_*`)을 첫 계정의 것으로 옮긴다. 각 행에 새 UUIDv7을 준다. 기기가 키로 두었던 옛 행은 변경 기록에 `delete`(행의 `id`가 옛 키)로 적어 지운다. 초대로 이미 만든 계정에는 `max_running = 2` 행을 더한다. 웹은 IndexedDB 버전을 올려 표의 행과 `lastSeq`를 비우고(보낼 요청은 남긴다) 처음 받기를 한다.
7. 세션과 푸시: `sessions.account_id`, `push_subscriptions.account_id`를 첫 계정으로 채운다(MY-82 뒤에 계정 없이 생긴 구독도 첫 계정의 것으로 본다). 그래서 올린 뒤에도 브라우저의 로그인과 알림 구독이 그대로다.
8. API 토큰: 바꾸지 않는다. `actor_id`가 첫 계정이거나 첫 계정의 봇이므로 그 범위로 동작한다(MCP 토큰 포함).
9. 라벨: 라벨마다 그것을 붙인 이슈가 있는 프로젝트를 모두 찾아, 프로젝트마다 같은 이름과 색의 라벨을 새로 만들고(`project_id`) 그 프로젝트 이슈의 `issue_labels`를 새 라벨로 옮긴다. 어디에도 붙지 않은 라벨은 첫 계정의 모든 프로젝트(보관한 것 포함, 지운 것 제외)에 복사한다. 프로젝트가 하나도 없으면 라벨을 지운다(`deleted_at`). 옛 라벨 행은 지운다(`deleted_at`).
10. 변경 기록: 지금까지의 `changes` 행은 모두 `account_id`를 첫 계정으로 적는다(§7.1). 그래서 옛 변경은 첫 계정에게만 간다. 다른 계정은 처음 받기로 시작하므로 옛 변경이 필요 없다.
11. 비밀번호: 서버가 시작할 때 첫 계정에 비밀번호가 없고 `MT_PASSWORD_HASH`가 있으면 그 해시를 `accounts.password_hash`로 옮기고 로그에 한 줄 남긴다. 그 뒤로는 환경 변수를 읽지 않는다(남아 있으면 "MT_PASSWORD_HASH is no longer read; remove it" 경고). 비밀번호를 가진 계정이 하나도 없고 환경 변수도 없으면 서버는 시작하지 않는다("set MT_PASSWORD_HASH or run scripts/manage.sh password").
12. 첫 로그인: 아이디가 없는 첫 계정은 아이디 칸을 비우고 비밀번호만으로 로그인한다. 웹은 다른 화면보다 먼저 "아이디 정하기"(아이디, 이름)를 보인다(§13.1). 그 뒤로는 아이디와 비밀번호로 로그인한다. 아이디를 정하기 전에도 API 토큰과 러너 토큰은 동작한다.
13. 기기: 웹은 계정마다 IndexedDB를 따로 두므로 한 번 처음 받기를 한다. 옛 데이터베이스의 보낼 요청은 첫 계정으로 옮긴다(§7.4). `mt`의 지금 설정은 프로필 `default`로 읽힌다(§8.7). Mac 앱은 지금처럼 변경을 이어 받는다.

**0.3.0**

1. 실행 설정: 프로젝트마다 `projects`의 finish, test_cmd, deploy_cmd, push_after_merge를 소유자의 `run_settings` 행으로 옮기고 `projects`에서 그 칸을 지운다.
2. 확인함: `notices`를 다시 만든다(`issue_id`가 비어도 되고 종류가 늘어난다). `actor_id`, `project_id` 칸을 더한다. 있던 행은 그대로 옮긴다.
3. 이슈: `issues.run_by`를 더한다. 담당자가 봇이고 상태가 `todo`인 이슈는 그 봇의 주인으로 채운다(올리기 전에 이미 시작 조건을 만족하던 이슈가 그대로 시작하도록). 나머지는 비운다.

## 7. 동기화

목표: 화면은 기기 안의 데이터만 읽는다. 바꾼 내용은 화면에 먼저 반영하고 서버로 보낸다. 다른 기기에는 1초 안에 닿는다. 오프라인에서도 등록하고 고칠 수 있다.

웹과 Mac 앱(GPUI)이 같은 규약을 쓴다. 그래서 규약은 JSON과 HTTP, WebSocket만으로 정의한다.

### 7.1 변경 기록

서버는 동기화하는 표의 모든 변경에 순번(`seq`)을 매겨 `changes`에 적는다.

```
changes(seq INTEGER PRIMARY KEY AUTOINCREMENT, entity, entity_id, op, row JSON, mutation_id, actor_id, at,
        project_id, account_id)   -- 범위, 0.2.0
```

- `op`은 `put` 또는 `delete`. `row`는 변경 뒤의 행 전체다.
- 변경과 `changes` 기록은 같은 트랜잭션에서 한다.
- 변경 기록은 지우지 않는다(v1).
- **범위**(0.2.0): 기록할 때 행마다 범위 하나를 적는다. 누가 받는지는 보낼 때 지금의 멤버 표로 정한다(§7.6).
  - 프로젝트 범위(`project_id`): `projects`, `project_members`, `issues`, `labels`, `issue_labels`, `relations`, `comments`, `attachments`, `activities`, `runs`. 이슈에 딸린 행은 그 이슈의 프로젝트다.
  - 계정 범위(`account_id`): `actors`(사람은 자기, 봇은 주인), `bots`(주인), `runners`(주인), `project_repos`(러너의 주인), `run_settings`, `notices`(받는 계정), `settings`.
  - 두 이슈의 프로젝트가 다른 `relations` 행은 프로젝트마다 한 줄씩 적는다. 기기는 같은 행을 두 번 받아도 같다(`put`).
  - 0.2.0으로 올리기 전의 행은 모두 첫 계정의 계정 범위다(§6.4).
- `actor_id`는 지금처럼 그 변경을 한 사람이나 봇이다. 범위와 상관없다.

### 7.2 받기

| 요청 | 응답 |
|---|---|
| `GET /api/sync/bootstrap` | `{seq, rows: {issues: [...], comments: [...], ...}}` 이 계정에게 보이는 행 전체(§7.6) |
| `GET /api/sync/changes?since=N&limit=M` | `{changes: [...], seq}` N 뒤의 변경 가운데 이 계정에게 보이는 것. 다시 받아야 하면 `{changes: [], seq: N, resync: true}`(§7.7) |
| `WS /api/sync/ws?since=N` | 먼저 N 뒤의 변경을 보내고, 그 뒤로 새 변경을 바로 보낸다. 이 계정에게 보이는 것만 |

세 요청 모두 요청한 계정(세션, 토큰)의 범위로 거른다. 웹의 세션은 어느 계정인지 밝혀야 하고(§7.4), WebSocket은 헤더를 붙일 수 없어 `?account=<계정 id>`로 밝힌다. 거르는 쪽에서 `seq`는 건너뛴 변경까지 포함한 마지막 순번이다. 그래야 보이지 않는 변경 뒤로 커서가 나아간다.

WebSocket 메시지(서버 → 기기):

```json
{"t":"change","seq":1042,"entity":"issues","id":"...","op":"put","row":{},"mid":"..."}
{"t":"run_event","run":"...","n":7,"type":"action","body":"make test 통과"}
```

```json
{"t":"ping"}
{"t":"resync"}
```

`resync`(0.2.0)는 이 계정의 보이는 범위가 바뀌었다는 뜻이다. 서버는 보낸 뒤 연결을 닫는다. 기기는 §7.7대로 처음 받기를 다시 한다.

서버는 연결이 조용해도 20초마다 `ping`을 보낸다. 브라우저는 프로토콜 ping을 볼 수 없으므로 이 메시지가 웹이 듣는 신호다. 기기는 모르는 `t`를 무시한다. 웹은 45초 동안 아무 메시지도 못 받으면 끊긴 것으로 보고 닫은 뒤 §7.4처럼 다시 붙는다.

실행 기록은 기기가 `{"t":"watch","run":"..."}`를 보낸 실행만 받는다. 지난 기록은 `GET /api/runs/{id}/events?after=n`으로 받는다.

### 7.3 보내기

기기는 변경을 이름 붙은 요청으로 보낸다. 표를 직접 고치지 않는다.

```
POST /api/mutations
{"mutations":[{"id":"<UUID>","name":"issue.update","args":{"id":"...","patch":{"status":"todo"}}}]}
→ {"results":[{"id":"<UUID>","ok":true,"seq":1043}]}
```

- 서버는 요청마다 검증하고, 한 트랜잭션에서 적용하고, `mutations(id)`에 결과를 남긴다. 같은 `id`가 다시 오면 저장한 결과를 돌려준다.
- 같은 칸을 여러 기기가 고치면 서버에 나중에 닿은 것이 이긴다. 요청은 바뀐 칸만 담는다.
- 댓글, 활동 기록, 실행 기록은 덧붙이기만 하므로 충돌하지 않는다.
- 요청 이름(v1): `issue.create|update|delete`, `comment.create|update|delete`, `label.*`, `relation.create|delete`, `project.*`, `bot.*`, `notice.read|resolve`, `issue.approve`, `issue.rework`, `run.answer`, `run.retry`(재실행), `run.cancel`, `setting.set`.
  - 지금 있는 것을 풀어 쓰면: `project.create|update|delete|archive|unarchive|repo.set|repo.remove|repo.trust`, `label.create|update|delete|attach|detach`, `bot.create|update|delete`.
  - 0.2.0: `account.update`(`{patch: {name}}`, 자기 표시 이름). `label.create`는 `project_id`를 받는다(필수).
  - 0.3.0: `project.member.add`(`{id, project_id, login}`. `id`는 새 멤버 줄의 id), `project.member.remove`(`{project_id, actor_id}`), `project.leave`(`{id}`), `project.transfer`(`{id, actor_id}`), `run_setting.set`(`{project_id, patch}`. patch는 finish, test_cmd, deploy_cmd, push_after_merge).
  - 누가 어느 요청을 할 수 있는지는 §13.3이다. 계정, 초대, 비밀번호처럼 동기화하는 표를 바꾸지 않거나 비밀값을 다루는 일은 요청이 아니라 REST다(§13.1).
- `issue.create`와 `issue.update`는 `blocked_by`(막는 이슈 ID 목록)를 받아 같은 요청 안에서 `blocks` 관계를 만든다. 요청의 다른 칸이 거절되면 관계도 남지 않는다.
- `project.repo.set`은 `trust`를 받는다. true면 그 요청의 `id`로 러너에 ADE 신뢰 등록을 요청한다(§8.4). 경로가 바뀌면 지난 결과를 지운다. 이미 연결된 저장소는 `project.repo.trust`로 다시 요청한다. 둘 다 사람만 할 수 있다(§13).
- REST API(`/api/v1/...`)와 `mt` CLI도 같은 처리기를 거친다. 그래서 봇이 바꾼 것도 같은 변경 기록으로 흐른다.

### 7.4 웹 쪽 저장소

- IndexedDB에 표별 행, `lastSeq`, 보낼 요청(outbox)을 둔다. 메모리에 같은 데이터를 올리고 화면은 메모리만 읽는다(`useSyncExternalStore`).
- 시작: IndexedDB에서 읽어 바로 그린다 → WebSocket을 `since=lastSeq`로 연다 → 변경을 적용한다. IndexedDB가 비어 있으면 bootstrap부터 한다.
- 화면에 보이는 값 = 서버에서 받은 행 + outbox의 요청을 차례로 다시 적용한 결과. 서버가 요청을 거절하면 그 요청을 outbox에서 빼고 화면이 서버 값으로 돌아간다. 거절 사유는 토스트로 알린다.
- 끊기면 1초, 2초, 4초… 최대 30초 간격으로 다시 붙는다. 붙으면 outbox를 먼저 보낸다.
- 첨부 파일 올리기는 온라인에서만 된다.
- 편집 중인 글(제목, 설명, 댓글, 하위 이슈 제목, 수정 요청 의견, 답변)은 기기 저장소가 그 변경을 받은 뒤에만 입력창을 닫거나 비운다. 저장소가 거절하면 쓴 글은 그대로 남고 토스트로 알린다. 이미지를 올리는 동안에는 댓글 편집을 저장하거나 취소할 수 없다.
- 로그아웃: 같은 브라우저의 다른 탭이 outbox에 넣어 둔 요청까지 IndexedDB에서 세어 보고, 전송 대기가 하나라도 있으면 로그아웃하지 않고 "전송 대기 N개"로 알린다. 로그아웃하면 이 기기의 푸시 구독(서버와 브라우저)을 먼저 해제하고(서버에 알리지 못하면 로그아웃하지 않는다), 세션을 끝낸 뒤 IndexedDB와 최근 연 이슈 목록(localStorage)을 지운다. 서비스 워커의 캐시에는 앱 파일만 있어 따로 지우지 않는다.
- 실행 기록은 열 때 받아 메모리에 두고, 닫은 기록은 최근 3개만 다시 열기 위해 남긴다.

**계정마다 따로** (0.2.0)

- 한 브라우저가 같은 서버의 계정 여럿에 로그인해 둔다. 기기 안 데이터는 계정마다 따로다. 한 계정의 outbox가 다른 계정으로 가면 안 된다.
  - IndexedDB 이름은 `my-ticket:<계정 id>`이고 그 안에 표별 행, `lastSeq`, outbox를 둔다.
  - 로그아웃 표시(`my-ticket:logged-out:<계정 id>`)와 최근 연 이슈(`my-ticket:recent-issues:<계정 id>`)도 계정마다 둔다.
  - 프로필 목록은 IndexedDB `my-ticket-profiles`의 `profiles`(계정 id, 아이디, 표시 이름, 프로필 이름, 색, last_used_at)에 둔다. 서비스 워커가 푸시 알림에 프로필 이름을 붙일 때 읽어야 해서 `localStorage`가 아니라 IndexedDB다. 프로필 이름의 기본값은 계정의 표시 이름이고 색은 고르지 않으면 차례로 정한다.
- 탭의 지금 프로필은 `sessionStorage`의 `mt.account`(계정 id)다. 탭마다 다를 수 있다. 새 탭은 `last_used_at`이 가장 최근인 프로필로 연다. 프로필을 고르거나 그 탭을 쓰면 `last_used_at`을 고친다.
- 세션 쿠키는 계정마다 따로다(`mt_session_<계정 id>`, §13.1). 웹은 모든 `fetch`에 `X-MT-Account: <계정 id>`를 붙이고, 헤더를 붙일 수 없는 WebSocket과 첨부 파일 주소(`<img src>`)에는 `?account=<계정 id>`를 붙인다.
- 주소에 `?account=<계정 id>`가 있으면(푸시 알림을 눌러 연 탭) 그 탭을 그 프로필로 바꾸고 주소에서 뺀다. 그 계정에 로그인해 있지 않으면 로그인 화면에 그 아이디를 채워 보인다.
- 로그아웃은 그 탭의 프로필 하나만 한다(전송 대기 확인, 푸시 구독 해제, 세션 끝, 그 계정의 IndexedDB와 최근 연 이슈 지우기는 지금과 같다). 남은 프로필이 있으면 가장 최근에 쓴 프로필로 바꾸고, 없으면 로그인 화면이다.
- 다른 프로필의 확인할 것 수는 `GET /api/me`(§13.1)를 그 계정으로 불러 얻는다. 탭을 열 때, 앞으로 올 때, 열려 있는 동안 60초마다 읽는다. 다른 프로필은 동기화 연결을 열지 않는다.
- **0.1.0에서 올린 브라우저**: 옛 IndexedDB `my-ticket`이 있으면 관리자(첫 계정)로 이 브라우저에서 처음 로그인했을 때 그 데이터베이스의 outbox를 첫 계정의 데이터베이스로 옮기고 옛 것을 지운다. 0.1.0에는 사람이 하나뿐이었으므로 옛 데이터는 첫 계정의 것이다. 옛 쿠키(`mt_session`)가 살아 있으면 다시 로그인하지 않아도 그 세션을 첫 계정의 세션으로 쓴다(§13.1). 표의 행은 옮기지 않고 처음 받기를 한다.

### 7.5 완료 기준

- 이슈 2,000개, 댓글 10,000개에서 앱을 다시 열었을 때 목록이 300ms 안에 보인다(기기 안 데이터 기준).
- 탭 두 개에서 한쪽이 상태를 바꾸면 다른 쪽에 1초 안에 보인다.
- 비행기 모드에서 이슈를 만들고 고친 뒤 다시 연결하면 서버에 그대로 반영된다.
- 같은 요청을 두 번 보내도 한 번만 적용된다.

### 7.6 보이는 범위 (0.2.0)

처음 받기, 변경 받기, WebSocket, REST(`/api/v1`), `mt`, MCP가 모두 같은 범위를 쓴다. 범위 밖의 행은 없는 것처럼 다룬다(`… not found`). 0.2.0에서는 프로젝트의 멤버가 소유자뿐이므로 범위는 "내 것"과 같다. 그래도 거르는 규칙은 처음부터 멤버 표로 만든다. 그래야 0.3.0에서 규칙을 다시 만들지 않는다.

"내 프로젝트"는 내가 멤버인(멤버 줄이 지워지지 않은) 프로젝트다. 봇이나 실행 토큰으로 부르면 그 봇의 주인이 "나"다.

| 표 | 누구에게 보이는가 |
|---|---|
| `actors` | 나, 내 봇, 내 프로젝트의 멤버와 멤버였던 계정(쓴 글에 이름이 보여야 한다), 그 계정들의 봇. 다른 계정의 봇은 `actors` 행(이름, 종류, 주인)만 보인다 |
| `bots` | 봇 주인만. 지시문, 러너, 모델은 주인만 본다 |
| `projects`, `project_members` | 내 프로젝트 |
| `run_settings` | 그 계정만 (0.3.0) |
| `project_repos` | 그 러너의 주인만. 경로는 그 사람 기기의 것이다 |
| `issues`, `labels`, `issue_labels`, `comments`, `attachments`, `activities` | 내 프로젝트 |
| `relations` | 두 이슈 가운데 하나라도 내 프로젝트에 있으면. 보이지 않는 이슈와의 관계는 화면에서 빠진다 |
| `runs` | 내 프로젝트. 봇 주인이 아니면 id, issue_id, bot_id, attempt, state, summary, pr_number, pr_url, pr_state, checks, created_at, started_at, ended_at, deleted_at만 싣고 나머지(runner_id, tool, ade, model, effort, branch, base_branch, terminal, error, feedback)는 `null`로 보낸다(0.3.0에서 생기는 경우) |
| `run_events` | 봇 주인만. `GET /api/runs/{id}/events`와 WebSocket의 `watch`도 같다. 기록에 그 사람 기기의 경로와 출력이 들어 있다 |
| `notices` | 받는 계정만 |
| `runners` | 주인만 |
| `settings` | 그 계정만 |
| 첨부 파일(`/api/attachments/{id}/file`) | 그 이슈가 내 프로젝트에 있을 때 |

- `runs`의 칸을 줄이는 일은 보낼 때 한다. 변경 기록의 `row`에는 행 전체가 있기 때문이다.
- 관리자도 이 규칙을 따른다. 관리자가 더 보는 것은 계정 목록뿐이다(§13.1).

### 7.7 다시 받기 (0.2.0)

보이는 범위가 바뀌면 그 계정의 기기는 처음 받기를 다시 한다. 이 규모에서는 무엇이 보이고 안 보이게 됐는지 골라 보내는 것보다 단순하다.

- 서버는 범위가 바뀐 계정마다 `accounts.resync_seq`를 그 쓰기의 순번으로 적고, 그 계정의 WebSocket에 `{"t":"resync"}`를 보낸 뒤 닫는다. 끊겨 있던 기기는 다음 `since`가 `resync_seq`보다 작으므로 `resync: true`를 받는다(WebSocket이면 `resync`를 보내고 닫는다).
- 기기는 outbox는 두고 표의 행과 `lastSeq`를 지운 뒤 처음 받기를 하고 다시 붙는다. 그다음 outbox를 보낸다. 더 볼 수 없게 된 이슈에 대한 요청은 서버가 거절한다.
- 범위가 바뀌는 일:
  - 멤버 추가(0.3.0): 그 프로젝트의 모든 멤버(새 멤버는 프로젝트를, 기존 멤버는 새 멤버의 이름과 봇을 받아야 한다).
  - 멤버를 내보내거나 나감(0.3.0): 나간 계정. 남은 멤버는 바뀌지 않는다(나간 사람도 "멤버였던 계정"으로 보인다).
  - 프로젝트 삭제(`project.delete`): 그 프로젝트의 모든 멤버.
  - 이슈를 다른 프로젝트로 옮김: 두 프로젝트의 멤버가 다르면, 한쪽에만 있는 계정.
- Mac 앱도 `resync`와 `resync: true`를 같은 뜻으로 처리한다(기기 안 SQLite의 행을 비우고 처음 받기).

## 8. 봇 실행

### 8.1 흐름

```
이슈에 봇 할당 + 상태 '할 일' (봇 주인이 하거나 허락한 것)
  → 서버가 실행을 만든다 (대기)
  → 러너가 받아 간다 → 워크트리와 브랜치 준비 → 실행 도구(Herdr)의 터미널에서 봇의 ADE를 띄운다
  → 이슈 '진행 중'. 에이전트가 mt로 기록을 남긴다
  → 질문이 있으면 봇 주인의 확인함으로. 봇 주인이 답하면 터미널로 전달된다
  → mt done → 완료 단계(§8.6)
```

### 8.2 시작 규칙

서버는 다음을 모두 만족하는 이슈에 실행을 만든다.

1. 담당자가 봇이고 그 봇이 켜져 있다. 실행은 그 봇의 러너에서만 시작한다(§8.4).
2. 상태가 `todo`다.
3. 이 이슈를 막는(`blocks`) 이슈 가운데 `done`이 아닌 것이 없다.
4. 이 이슈에 끝나지 않은 실행이 없다.
5. 이 이슈의 마지막 실행이 `failed`가 아니다. 실패한 이슈는 재실행(`run.retry`)을 누르기 전까지 새 실행을 만들지 않는다.
6. (0.3.0) 봇 주인이 시작을 허락했다: `issues.run_by`가 담당 봇의 주인이다(아래 "봇 주인의 행동으로만").

실행을 만들 때 ADE, 모델, effort를 정해 `runs`에 적는다. 봇에 값이 있으면 그 값, 없으면 이슈의 `assign_model`과 `assign_effort`, 그것도 없으면 비워 둔다(ADE의 기본값으로 뜬다).

이슈나 관계가 바뀔 때, 막던 이슈가 끝날 때, 러너가 연결되거나 끊길 때 다시 검사한다. `starting`, `running`, `finishing` 상태의 실행 수가 `max_running`에 닿으면 새 실행은 `queued`로 기다린다. 먼저 만든 것부터 시작한다.

**동시 실행 수는 계정마다** (0.2.0): `max_running`은 계정의 설정이고, 그 계정의 봇이 가진 실행만 센다. 대기열도 계정마다 만든 순서를 따른다. 한 계정의 실행이 다른 계정의 자리를 쓰지 않는다.

봇의 러너가 연결돼 있지 않으면 그 실행은 `queued`에서 기다리고 자리를 세지 않는다. 그동안 연결된 러너의 실행이 먼저 시작한다. 러너가 다시 연결되면 자리가 나는 대로 만든 순서에 따라 시작한다. 러너 연결 상태는 서버의 러너 연결(허브)만 알고, 실행을 고르는 쪽에 그대로 넘긴다.

- 그 러너에 프로젝트의 저장소 경로가 없으면 연결과 상관없이 자리를 받아 바로 실패로 끝난다(§8.4).
- `starting`으로 올라간 뒤 러너가 가져가기 전에 끊기면 `queued`로 돌아가 자리를 내놓는다.
- 러너가 가져간 실행(`runner_id`가 있음)은 `starting`이어도 자리를 센다. 러너가 다시 붙으면 `hello`가 맞춘다(§8.4).
- `running`, `finishing`인 실행은 러너가 끊겨도 자리를 센다. 에이전트는 그 기기에서 돌고 있다.
- 화면의 실행 줄은 이런 대기 실행에 "러너 연결 끊김"을 보인다.

러너가 받아 가기 전의 `starting` 실행은 러너에 넘길 때 1~3번과 6번(0.3.0)을 다시 검사한다. 그사이 봇을 껐거나 막는 이슈가 생겼으면 실행은 `queued`로 돌아가 자리를 내놓고, 조건이 다시 맞으면 시작한다.

실행 중에 담당자를 바꾸거나 상태를 `backlog`, `canceled`로 옮기면 실행을 취소한다. 끝나지 않은 실행이 있는 이슈는 다른 프로젝트로 옮기지 못한다. 러너는 실행을 시작한 저장소와 브랜치에서 마무리하는데, 둘 다 프로젝트에서 오기 때문이다. 0.3.0부터 끝나지 않은 실행이 있는 이슈의 담당자를 바꾸거나 상태를 `backlog`, `canceled`로 옮기는 일, `run.cancel`은 봇 주인과 프로젝트 소유자만 한다(§13.3).

**봇 주인의 행동으로만** (0.3.0)

이슈의 글은 봇에게 주는 지시이고, 봇은 봇 주인의 기기에서 넓은 권한으로 돈다. 그래서 실행은 봇 주인의 행동으로만 시작한다. 다른 멤버가 '할 일'로 옮기거나, 담당 봇을 그대로 둔 채 이슈를 고쳐도 실행이 생기지 않는다.

- 이 사실은 `issues.run_by`(계정 id)에 남는다. 막던 이슈가 끝나거나 러너가 다시 붙어 나중에 검사할 때도 이 값으로 정한다.
- 봇 주인의 행동: 그 계정의 세션이나 사람 토큰(MCP 포함)으로 한 요청, 그리고 그 계정의 봇이 API 토큰이나 실행 토큰으로 한 요청(오케스트레이터가 만든 하위 이슈).
- `run_by`를 봇 주인으로 적는 요청: 봇 주인이 자기 봇을 담당자로 둔 채 상태를 `todo`로 두는 `issue.create`·`issue.update`, 자기 봇을 `todo` 이슈의 담당자로 정하는 `issue.update`, `run.retry`, `issue.rework`, 승인.
- `run_by`를 비우는 요청: 봇 주인이 아닌 계정이 그 이슈의 제목, 설명, 상태, 담당자를 바꾸는 `issue.update`. 아직 러너가 받아 가지 않은(`queued`, 러너가 없는 `starting`) 실행은 취소한다. 러너가 받아 간 실행은 그대로 둔다. 댓글은 `run_by`를 바꾸지 않는다(첫 메시지에 쓴 사람이 붙는다).
- 담당이 봇이고 `todo`인데 `run_by`가 봇 주인이 아니면 이슈 상세와 목록의 실행 자리에 "봇 주인이 시작해야 함"이 보인다. 봇 주인에게는 '할 일'로 옮기는 것과 같은 단추 "실행"이 보인다(`issue.update`로 `status: todo`를 다시 보낸다).
- 0.2.0에서는 프로젝트에 소유자뿐이고 다른 계정의 봇은 할당할 수 없으므로(§13.3) 모든 실행이 봇 주인의 행동으로 시작한다. 칸은 0.3.0에서 생긴다.

### 8.3 실행 상태

```
queued → starting → running ⇄ waiting(질문 대기)
                      ⇅ waiting_children(하위 이슈 대기)
                    → reviewing(확인 대기) → finishing(테스트, 합치기, 배포) → succeeded
                    → failed | canceled
```

- `waiting`, `waiting_children`, `reviewing`은 동시 실행 수에 넣지 않는다.
- 역할이 `orchestrator`인 봇이 턴을 끝내고 멈췄을 때 끝나지 않은(`done`, `canceled`가 아닌) 하위 이슈가 있으면 알림 없이 `waiting_children`이 된다. 하위 이슈 소식이 터미널에 전달되면 `running`으로 돌아간다. 실행 수 제한을 기다리지 않는다. `waiting_children`에서 에이전트가 `mt ask`나 `mt done`을 부르면 일하는 중이므로 먼저 `running`으로 돌린다. 기다리는 하위 이슈가 하나도 스스로 진행되지 않으면 서버가 그 사실을 소식으로 보내고, 그래도 그대로 멈추면 확인함에 질문으로 올린다(§9).
- 완료 단계가 `review`가 아니면 `reviewing`을 건너뛴다.
- 범위가 `deploy`인 봇의 실행은 승인되면 `reviewing → running`으로 돌아가 봇이 머지한다. 그 실행의 다음 `mt done`은 `finishing`으로 간다(§8.6).
- 터미널이 `mt done` 없이 끝나면 `failed`다.
- 에이전트가 `mt done`도 질문도 없이 멈추면 러너가 한 번 알려 준다("끝났으면 `mt done`, 막혔으면 `mt ask`"). 그래도 멈춰 있으면 `failed`다. 멈춤은 일을 마친 에이전트가 30초 동안 그대로인 것이다. 이 시간은 러너 설정(`runner.toml`)의 `idle_after = "30s"`로 바꾼다(1초 이상).

### 8.4 러너

`mt runner`는 봇이 일하는 기기에서 도는 프로그램이다. 기기마다 하나를 두고, 여럿 둘 수 있다(예: Mac과 홈 서버). 러너는 계정의 것이다(`runners.owner_id`). 한 기기에서 프로필(계정)마다 러너를 따로 띄울 수 있다(아래 "프로필별 러너").

- 등록: 웹 설정에서 러너 토큰을 만든다(만든 계정이 주인) → `mt runner register --url … --token …`. 러너 토큰은 그 러너 하나로만 행동하고, 주인이 사용 중지되면 막힌다(§13.1).
- 연결: 러너가 서버로 WebSocket(`/api/runner/ws`)을 연다. 서버는 밖에서 러너로 들어가지 않는다.
- 서버 → 러너: `start`(실행 시작), `deliver`(터미널에 글 전달), `terminal_input`(사람이 누른 터미널 키나 짧은 글 전달), `cancel`, `finish`(테스트·합치기·배포), `trust`(저장소 신뢰 등록), `remove`(끝난 실행의 터미널 지우기, §8.6), `cleanup`(머지 뒤 실패한 워크트리·브랜치 정리를 다시, §8.6).
- 러너 → 서버: 상태 변화, 터미널 주소, 오류, 30초마다 생존 신호, `trusted`(신뢰 등록 결과), `removed`(터미널을 지움), `cleaned`(워크트리와 브랜치를 정리함).
- 러너가 90초 넘게 조용하면 화면에 "러너 연결 끊김"을 보인다. 실행은 그대로 둔다. 다시 붙으면 러너가 살아 있는 터미널을 보고 상태를 맞춘다.
- 프로젝트 설정에서 러너별 저장소 경로를 직접 입력하거나 폴더 목록에서 고른다. 사람만 `GET /api/runners/{id}/directories`를 쓸 수 있다. 연결된 러너가 `directories` 요청에 홈 폴더 또는 그 안의 폴더 목록을 돌려준다. 숨김 폴더와 심볼릭 링크 항목은 보이지 않고, 한 번에 최대 200개 폴더 이름과 Git 저장소 최상위 여부만 돌려준다. 홈 밖은 열지 않는다. 홈 목록에서는 하위 폴더의 Git 여부를 검사하지 않고, macOS의 기본 보호 폴더는 표시하지 않는다. 저장소 경로가 있으면 상위 폴더에서, 없으면 홈에서 시작한다. 러너가 폴더를 읽을 권한이 없거나 2초 안에 읽지 못하면 접근 권한 안내를 표시한다. 목록에서는 Git 저장소 최상위만 선택할 수 있다.
- 상태 폴더(`~/.local/state/my-ticket/`): 워크트리, 실행별 토큰과 맥락 파일(권한 0600).
- **실행 도구는 러너마다 하나**를 쓴다. 러너 설정(`~/.config/my-ticket/runner.toml`)의 `tool = "herdr"`로 정하고, 서버에 알린다. 봇에는 실행 도구를 적지 않는다.
- **봇은 러너 하나에 속한다**(`bots.runner_id`). 봇의 러너는 봇 주인의 러너여야 한다(서버가 `bot.create|update`에서 검사한다). 서버는 실행을 그 봇의 러너에만 보낸다. 러너는 토큰으로 알아보므로 프로토콜은 그대로이고, 봇에 러너가 생기기 전의 `mt`가 붙어도 같다.
  - 그 러너가 꺼져 있으면 돌아올 때까지 `queued`에서 자리를 세지 않고 기다린다(§8.2). 다른 러너로 넘기지 않는다.
  - 그 러너에 프로젝트의 저장소 경로가 없으면 러너가 꺼져 있어도 바로 실패로 올린다("저장소 경로 없음: <러너 이름>").
  - 러너가 알린 ADE 목록에 그 봇의 ADE가 없으면(지웠거나 감지 실패) 실패로 올린다("러너에 ADE 없음: pi").
  - 봇을 만들거나 고칠 때 서버가 검사한다: 러너는 지워지지 않은 것이어야 하고, 러너가 ADE를 알린 적이 있으면 봇의 ADE가 그 안에 있어야 한다. 러너를 주지 않고 만들면 그 주인이 가장 먼저 등록한 러너에 붙고, 주인의 러너가 하나도 없으면 러너 없이 남는다. 러너는 만든 뒤에도 바꿀 수 있지만 열린 실행이 있으면 거절한다(실행은 시작한 기기의 워크트리에서 끝난다).
  - 러너를 새로 등록하면 같은 주인의 러너가 없던 봇이 그 러너에 붙는다. 러너를 지우면 그 러너의 봇도 지운다. 봇 삭제와 같이 열린 실행은 취소된다. 남은 실행은 "러너 삭제됨"으로 실패한다.
- 러너는 자기 기기에 깔린 ADE 목록을 서버에 알린다.
- 러너는 `hello`에 자기 `mt`의 버전(§19)을 실어 보내고 서버가 `runners.version`에 적는다. 서버 버전과 다르면 설정의 러너 줄에 "업데이트 필요"가 보인다.
- 러너는 ADE마다 쓸 수 있는 모델과 effort도 감지해 알린다(§8.5). 연결한 직후와 다시 붙을 때 `models`로 알리고(`hello`를 늦추지 않도록 따로 보낸다), 서버가 `detect`를 보내면 다시 감지한다. 서버는 `runners.models`에 적어 동기화한다. 러너가 꺼져 있어도 마지막 목록이 남고 `models_at`이 감지한 시각이다.
- 자동 시작: `mt runner install`이 macOS에서는 launchd 항목을, Linux에서는 systemd 사용자 유닛(`~/.config/systemd/user/my-ticket-runner.service`)을 만든다. 둘 다 죽으면 다시 띄운다. 실행 도구의 어댑터가 없으면 거절한다.
  - Linux는 `systemctl --user daemon-reload`와 `enable --now my-ticket-runner.service`를 부른다. 기기를 켠 뒤 로그인 없이 시작하려면 `loginctl enable-linger`가 필요하다. 출력은 journal에 남는다.
  - 항목과 유닛에는 `PATH`와 설정·상태 폴더(`MT_CONFIG_DIR`, `MT_STATE_DIR`)만 넘긴다. `XDG_*`는 넘기지 않는다. 실행 도구(`hc`)도 이 값을 읽어 다른 Herdr 코어를 찾을 수 있다.

**프로필별 러너** (0.2.0)

업무용과 개인용은 봇이 쓰는 Claude, Codex, GitHub 계정도 다르다. 그래서 프로필마다 러너를 따로 띄우고, 러너마다 ADE 계정 환경을 정한다.

- `mt runner register|start|status|install --profile NAME`. 이름 규칙은 `mt` 프로필과 같다(영문 소문자, 숫자, `-`). `--profile`이 없거나 `--profile default`면 `default`다.
  - `register --profile NAME`은 `--token`이 없으면 `mt` 프로필 `NAME`의 로그인으로 러너 토큰을 만든다(`MT_PROFILE`과 폴더 규칙은 보지 않는다). `--profile` 없는 `register`는 기본 프로필의 로그인을 쓴다. 이름을 주지 않으면 러너 이름은 `<호스트>-NAME`이다. 다시 등록해도 `ades`, `command.*`, `idle_after`, `[env]`는 남는다.
- 프로필마다 따로인 것:

  | | `default` (지금과 같다) | 프로필 `NAME` |
  |---|---|---|
  | 러너 설정 | `~/.config/my-ticket/runner.toml` | `~/.config/my-ticket/runners/NAME.toml` |
  | 상태 폴더 | `~/.local/state/my-ticket/` | `~/.local/state/my-ticket/runners/NAME/` |
  | 로그 | 상태 폴더의 `runner.log` | 상태 폴더의 `runner.log` |
  | launchd | `my-ticket.runner` | `my-ticket.runner.NAME` |
  | systemd | `my-ticket-runner.service` | `my-ticket-runner-NAME.service` |

  `MT_CONFIG_DIR`, `MT_STATE_DIR`을 주면 `~/.config/my-ticket`, `~/.local/state/my-ticket` 자리를 바꾼다. 자동 시작 항목은 이 바탕 폴더 둘을 넘기고 `--profile NAME`을 붙여 `mt runner start`를 부른다. `default`의 상태 폴더에서 실행 파일을 읽을 때 `runners/` 아래는 보지 않는다(`runs/`만 읽는다).
- `mt runner status`는 `--profile`이 없으면 등록된 러너를 모두(`default` 먼저) 보이고, 둘 이상이면 블록마다 `Profile: NAME` 줄이 있다. `--json`은 지금처럼 `default` 러너 하나의 객체에 `profile`, `config`, `env`(키 이름), 그리고 러너가 둘 이상이면 `profiles`(이름 목록)를 더한다. `default`가 없으면 `--json`은 `--profile`을 달라고 실패한다. `--profile NAME`이면 그 러너만 보인다.
- 지우는 명령은 없다. `mt runner install`이 끝에 지우는 법을 출력한다(macOS `launchctl bootout gui/<uid>/<label> && rm <plist>`, Linux `systemctl --user disable --now <유닛> && rm <유닛 파일>`, `--json`은 `remove`).
- 러너 설정의 `[env]`: 에이전트를 띄울 때, 모델을 감지할 때, 폴더 신뢰를 등록할 때, `git`과 `gh`, 프로젝트의 테스트·배포 명령을 부를 때 이 환경을 더한다. 러너 프로세스가 물려받은 환경보다 `[env]`가 이긴다. 맨 앞 `~`는 홈으로 풀고, 빈 문자열은 그 변수를 지운다.

  ```toml
  tool = "herdr"

  [env]
  CLAUDE_CONFIG_DIR = "~/.claude-work"
  CODEX_HOME = "~/.codex-work"
  GH_CONFIG_DIR = "~/.config/gh-work"
  ```

  - 표는 파일 끝에 둔다(TOML처럼 표 뒤의 줄은 모두 표 안이다). 모르는 표, 같은 키 두 번, 따옴표 없는 값은 오류다.
  - 키는 영문 대문자, 숫자, `_`(숫자로 시작하지 않는다). 러너가 쓰는 `PATH`(에이전트 PATH 맨 앞에 `mt` 폴더를 넣는다), `HOME`(모든 기본 폴더의 바탕), `MT_*`(`mt`의 폴더와 프로필), `HC_*`(Herdr 코어)는 받지 않는다.
  - 에이전트: Herdr의 `hc run`에는 환경을 넘기는 옵션이 없고 터미널은 Herdr 코어의 환경을 받으므로, ADE 명령을 `env [-u 키] 키=값 … <ADE 명령>`으로 감싼다(`mt` 폴더를 PATH에 넣는 `sh -c` 감싸기 안쪽). 값은 터미널 이름과 레이블, `hc ls`에 나오지 않지만 명령줄이라 `ps`와 `hc get`에는 보인다. 값은 경로라 받아들인다. 토큰 같은 비밀 값은 넣지 않는다(README에 적는다).
  - 모델 감지는 같은 `env` 감싸기로 ADE에 묻는다. `git`, `gh`, 테스트·배포 명령은 프로세스 환경에 더한다(`git push`의 자격 증명 도우미도 받는다).
  - 값은 서버로 보내지 않고 로그에도 남기지 않는다. `mt runner status`는 키 이름만 보인다. 도구의 오류나 출력에 값이 섞이면 러너가 서버로 보내는 글(오류, 출력, 모델 감지 오류)과 러너 로그에서 `$키`로 바꾼다.
  - 신뢰 등록(아래)은 `[env]`의 `CLAUDE_CONFIG_DIR`, `CODEX_HOME`을 따라 그 계정의 설정 파일을 고친다. `[env]`에 없는 키는 러너 프로세스의 값을, 빈 값이면 기본 위치(`~/.claude.json`, `~/.codex/config.toml`)를 쓴다.
- 한 기기에 러너가 둘이면 같은 실행 도구(Herdr 코어)를 같이 쓴다. 터미널에 레이블 `runner=<러너 id>`를 더 단다. 이슈의 끝난 터미널을 지울 때(`remove`, 성공 뒤 정리) `hc ls --label runner=<id>`로 자기 것만 고른다. 한 러너의 정리가 다른 러너의 터미널을 지우지 않게 하려는 것이다.
  - 레이블이 없는 터미널(0.2.0 전에 띄운 것)은 `default` 러너의 것으로 본다. `hc ls`는 레이블을 보이지 않으므로 `default` 러너는 나머지 터미널을 `hc get`으로 하나씩 보고 `runner` 레이블이 없는 것만 지운다. 프로필 러너는 레이블이 맞는 것만 지운다. 수정 요청으로 넘겨받는 터미널(`Adopt`)에는 `runner` 레이블을 단다.
  - `hc`의 터미널 이름은 살아 있는 터미널 사이에서 하나뿐이어야 하고, 서버가 다르면 같은 이슈 번호가 동시에 돌 수 있다. 그래서 프로필 러너의 터미널 이름에는 프로필(앞 16자)을 넣는다(`mt-work-lib-22`). `default`는 지금처럼 `mt-lib-22`다.
- 워크트리는 상태 폴더가 달라 겹치지 않는다. 같은 저장소를 두 프로필의 러너가 쓰면 브랜치 이름(`mt/<이슈 번호>`)이 겹칠 수 있다. 한 서버 안에서는 프로젝트 키가 하나뿐이라 겹치지 않고, 서버가 다른 두 프로필이 같은 키의 프로젝트에 같은 저장소를 연결했을 때만 겹친다.
  - 러너는 브랜치를 만들 때 저장소의 git 설정 `branch.<브랜치>.my-ticket-worktree`에 자기 워크트리 경로를 적는다(브랜치를 지우면 git이 같이 지운다).
  - 만들 브랜치가 이미 있으면: 다른 워크트리에 체크아웃돼 있거나, 적힌 워크트리가 자기 것이 아니거나, 적힌 것이 없는데 자기가 프로필 러너이면 그 실행을 실패로 올린다("브랜치가 이미 있음: mt/lib-22 (…)"). 적힌 것이 없는 브랜치는 0.2.0 전에 `default` 러너가 만든 것으로 보고 `default` 러너만 이어 쓴다. 다른 러너의 브랜치를 쓰거나 지우지 않는다.
- 실행의 워크트리 안에서 `mt`는 모든 러너 프로필의 상태 폴더(`default`와 `runners/*`)에서 그 워크트리를 찾는다(§8.7).
- Mac 앱의 내장 러너는 `default`만 띄운다(§12).

**ADE 신뢰 등록**

Claude Code와 Codex는 처음 보는 저장소에서 "이 폴더를 신뢰합니까" 창을 띄운다. 프로젝트에 저장소 경로를 넣는 것은 봇이 그 저장소에서 일해도 된다는 결정이므로, 그때 러너가 그 저장소를 기기의 ADE에 신뢰함으로 등록한다.

- 설정에서 저장소 경로를 저장하면 서버가 그 경로의 러너에 `trust`를 보낸다(묻지 않고 늘 등록한다). 러너가 연결돼 있지 않으면 연결될 때 보낸다. 러너가 여러 대면 러너마다 자기 기기에서 등록한다. 등록에 실패한 저장소는 결과 줄의 "다시 등록"으로 다시 요청한다.
- 등록하는 경로는 저장소의 주 작업 폴더(`git rev-parse --git-common-dir`의 부모, 링크를 푼 경로)다. 봇의 워크트리는 연결된 워크트리라 두 ADE 모두 주 작업 폴더의 신뢰를 본다.
- 공식 명령이 없어서 ADE가 창에서 승인할 때 쓰는 항목을 설정 파일에 더한다.
  - `claude`: `$CLAUDE_CONFIG_DIR/.claude.json`(없으면 `~/.claude.json`)의 `projects["<경로>"].hasTrustDialogAccepted = true`. 항목이 없으면 Claude Code가 만드는 기본 항목을 더한다. Claude Code와 같은 잠금(`<파일>.lock` 폴더)을 잡고 고친다.
  - `codex`: `$CODEX_HOME/config.toml`(없으면 `~/.codex/config.toml`)에 `[projects."<경로>"]` `trust_level = "trusted"`. 다른 꼴로 `projects`를 정의한 파일이나 `trust_level`이 다른 값인 항목은 건드리지 않는다.
  - `agy`: 신뢰를 어디에 어떻게 맞춰 보는지 확인하지 못해 등록하지 않는다("지원 안 함"). `pi`는 창이 없다.
- 고칠 때: 그 저장소 항목만 바꾸고, 바꾸기 전 파일을 `<파일>.my-ticket-backup` 하나로 남기고, 임시 파일에 쓴 뒤 이름을 바꾼다. 쓰기 직전에 파일이 바뀌었으면 다시 읽어서 한다. 파일이 없거나 깨졌거나 예상한 모양이 아니면 건드리지 않고 실패로 알린다. 이미 신뢰된 저장소는 파일을 바꾸지 않는다.
- 러너는 ADE별 결과(등록됨, 이미 신뢰됨, 실패와 이유, 지원 안 함)를 `trusted`로 알리고, 서버는 `project_repos.trust`에 적는다. 실패한 ADE는 첫 실행에서 창이 뜨고, 확인함의 "터미널에서 확인 필요"로 넘긴다.
- 경로를 지워도 신뢰는 되돌리지 않는다(다른 용도로 쓰고 있을 수 있다).

**워크트리와 브랜치**

- 브랜치 이름은 `mt/<이슈 번호 소문자>` (예: `mt/lib-22`).
- 기준 브랜치: 최상위 이슈는 프로젝트의 `default_branch`, 하위 이슈는 부모의 브랜치.
- 워크트리는 러너 상태 폴더 아래에 만든다. 저장소 폴더를 더럽히지 않는다.
- 수정 요청을 받으면 같은 브랜치와 워크트리를 쓴다.

### 8.5 실행 도구와 ADE

실행 도구와 ADE는 따로 논다. 실행 도구는 터미널을 띄우고 살려 두는 쪽이고, ADE는 그 안에서 도는 에이전트다. 봇은 자기 러너와 ADE만 안다. 그래서 실행 도구를 바꿔도 봇은 그대로 쓴다. 봇의 ADE, 모델, effort는 그 봇의 러너가 알린 목록에서 고른다(러너가 없는 봇은 모든 러너의 목록).

**어댑터.** 실행 도구마다 하나씩 두고 같은 모양으로 만든다: `Start`(터미널에 ADE를 띄운다), `Deliver`(글을 전달한다), `SendInput`(답변 대기 중인 터미널 창에 사람의 입력을 전달하고 화면을 다시 읽는다), `Cancel`, `Remove`(끝난 터미널을 지운다), `Watch`(상태를 따라간다). v1은 Herdr 어댑터 하나다. Paseo, Hermes는 나중에 같은 모양으로 추가한다.

**Herdr 어댑터.**

```
hc run --bg --no-parent --name mt-lib-22 --cwd <워크트리> \
  --label app=my-ticket --label issue=LIB-22 --label run=<실행 id> --label runner=<러너 id> \
  <ADE를 띄우는 명령> "<첫 메시지>"
```

- 에이전트는 대화형으로 띄운다. 한 번 출력하고 끝나는 방식은 쓰지 않는다. 그래야 `hc attach`로 들여다보고 이어서 시킬 수 있다.
- 시작 결과의 `first_message.sent`가 false면 `hc read`로 화면을 보고 준비된 뒤 다시 보낸다. 무작정 다시 보내지 않는다. 다시 보내기가 실패하면 다음 대기 때 또 하고, 3번 안에 못 보내면 실행을 실패로 올린다("첫 메시지를 전달하지 못함").
- 상태 추적: `hc events --label run=<id>`를 따라간다. 상태가 멈춤으로 바뀌면 §8.3 규칙을 적용한다.
- 글 전달: `hc send <터미널> "<글>"`. 질문의 답, 다시 시킬 때의 의견, 하위 이슈 소식에 쓴다.
- 터미널 창 입력: 사람의 로그인 세션으로만, 열린 터미널 질문의 `waiting` 실행에 위·아래·Enter·Esc 또는 짧은 한 줄(최대 200자)을 보낸다. 러너가 실행의 터미널이 아직 `blocked`인지 확인하고 `hc keys` 또는 `hc send --force`로 한 번만 보내며, 보낸 사람과 입력을 실행 기록에 적고 화면을 갱신한다. 다시 일하면 터미널 질문만 닫고, 안 끝난 `mt ask`가 없으면 `running`으로 돌아간다. 입력은 오프라인에 쌓거나 재시도하지 않는다.
- 취소: `hc interrupt` 뒤 `hc kill`. kill이 실패하면 러너가 실행 파일을 지우지 않고 남겨, 다시 연결될 때 서버의 `cancel`로 다시 닫는다.
- 터미널 주소를 `runs.terminal`에 적는다. 화면에 "터미널 열기" 명령(`hc attach …`)을 복사할 수 있게 보인다.

**ADE를 띄우는 명령.** ADE마다 모델과 effort를 넣는 방법이 다르다. 그 차이는 `internal/ade`에 모아 둔다. 모델이나 effort가 비어 있으면 그 옵션을 빼고 띄운다.

| ADE | Herdr에서 띄우는 명령 | 비고 |
|---|---|---|
| `claude` | `claude --model <모델> --effort <effort> "<첫 메시지>"` | 첫 봇 `claude-opus`가 쓴다 |
| `pi` | `pi --model <모델>:<effort> "<첫 메시지>"` | 모델은 `공급자/이름` 꼴 |
| `agy` | `agy --model <모델> --mode auto -i "<첫 메시지>"` | effort가 모델 이름에 들어 있다 |
| `codex` | `codex --approve-for-me --model <모델> -c model_reasoning_effort="<effort>" "<첫 메시지>"` | hc 문서는 `--no-daemon`을 요구하지만 codex 0.154.0은 이 옵션을 거절한다 |

- 실행 파일 경로와 환경은 기기마다 다르다. 러너 설정에서 ADE별로 명령 앞부분을 바꿀 수 있다(예: `pi`의 PATH). 모델 감지 명령도 같은 앞부분을 쓴다.

**모델 감지.** 사용량을 쓰지 않는 조회 명령만 쓴다. 명령마다 30초 안에 끝나야 하고, 실패하면 그 ADE만 `error`와 함께 모델 없이 알리며 나머지는 그대로다.

| ADE | 감지 | 모델 이름 | effort |
|---|---|---|---|
| `claude` | 목록 명령이 없어 알려진 별칭(`fable`, `opus`, `sonnet`, `haiku`) | 별칭 | low, medium, high, xhigh, max |
| `pi` | `pi --list-models`의 표(첫 두 칸) | `공급자/이름` | minimal, low, medium, high, xhigh, max |
| `agy` | `agy models`의 `<이름>⇥<표시 이름>` 줄 | 이름 그대로. effort가 이름에 들어 있다 | 없음. effort 칸을 숨긴다 |
| `codex` | `codex debug models`의 JSON에서 `visibility`가 `list`인 것 | `slug` | 모델마다 `supported_reasoning_levels` |
- ADE는 권한 확인 없이 돌 수 있는 모드로 띄운다. 사람이 터미널에서 눌러 줘야 하는 상태가 되면 실행 도구가 `blocked`로 알려 주고, 러너는 확인함에 질문으로 올린다.

### 8.6 완료 단계와 봇의 범위

두 가지가 따로 정해진다.

0.3.0부터 이 절의 프로젝트 값(`finish`, `test_cmd`, `deploy_cmd`, `push_after_merge`)은 **봇 주인의 실행 설정**(`run_settings`, 그 프로젝트와 봇 주인의 행)에서 온다. 러너가 셸로 돌리는 명령은 그 기기의 주인만 정하기 때문이다(§13.3). 저장소 경로는 지금처럼 그 러너의 `project_repos`다. 기본 브랜치, GitHub 저장소, 머지 경로(`merge_via`), 머지 방식은 프로젝트의 공통 설정에서 온다.

- **어디서 멈추느냐**는 프로젝트의 완료 단계(`finish`)가 정한다. `review`(기본)는 '확인 필요'에서 나를 기다리고, `merge`는 합치기까지, `deploy`는 배포까지 간다.
- **누가 하느냐**는 봇의 범위(`scope`)가 정한다. `commit`인 봇은 구현과 커밋까지 하고 나머지는 러너가 프로젝트의 명령으로 한다. `deploy`인 봇은 테스트, 합치기, 배포를 직접 한다.

| 완료 단계 | 범위 `commit` (러너가 한다) | 범위 `deploy` (봇이 한다) |
|---|---|---|
| `review` | `mt done` → 이슈 `in_review` → 승인 → 러너가 합친다 → `done` | `mt done` → 이슈 `in_review` → 승인 → 같은 터미널에 "승인됨"을 전달 → 봇이 합친다 → `mt done` → `done` |
| `merge` | `mt done` → 러너가 `test_cmd` → 통과하면 합친다 → `done` | 봇이 테스트하고 합친 뒤 `mt done` → `done` |
| `deploy` | `merge`와 같고, 합친 뒤 러너가 `deploy_cmd` | 봇이 배포까지 한 뒤 `mt done` → `done` |

- 첫 메시지가 봇에게 어디까지 하라고 알려 준다. 범위가 `deploy`여도 완료 단계가 `merge`면 배포하지 않는다. 완료 단계가 `review`인 프로젝트에서 실제로 배포할지는 프로젝트의 `deploy_cmd`가 있느냐로 정한다.
  - 범위가 `deploy`인 봇의 첫 메시지에는 `## 머지와 명령`이 붙는다: 기준 브랜치가 체크아웃된 곳에서 `git merge --no-ff mt/lib-22`(저장소 경로), `test_cmd`, 배포할 때의 `deploy_cmd`, push 여부, 워크트리와 브랜치는 러너가 지운다는 것. 규칙의 "이 워크트리 안에서만 작업한다. push하지 않는다."는 "구현은 이 워크트리 안에서 한다."로 바뀐다.
  - 승인되면 러너가 그 터미널에 "승인됨. 테스트하고 머지한 뒤 `mt done --summary`를 다시 부른다."(push, 배포가 있으면 그 단계도)를 넣는다. 터미널이 없으면 같은 워크트리에서 "확인자가 승인했다"를 담은 첫 메시지로 새로 띄운다. 전달이 확인될 때까지(`run_approvals`, 동기화 안 함) 러너가 다시 붙으면 다시 보낸다. 터미널이 거절하면(질문, 답, 하위 소식도 같다) 30초 뒤 다시 보내고, 한 연결에서 5번까지 한다.
- **러너가 하는 순서**(범위 `commit`): `merge`, `deploy`는 워크트리에서 `test_cmd` → 머지 → `push_after_merge`면 push → `deploy`면 `deploy_cmd`. `review`는 승인 뒤 머지 → push. 명령은 `sh -c`로 30분 제한을 두고 돌린다. 배포 명령은 머지가 들어간 체크아웃(기준 브랜치가 체크아웃된 곳, 없으면 임시 워크트리)에서 돌린다. push는 기준 브랜치의 upstream 원격(없으면 `origin`)으로 기준 브랜치만 보낸다.
  - `test_cmd`가 비어 있으면 테스트 없이 머지하고, `deploy_cmd`가 비어 있으면 배포하지 않는다. 실행 기록에 "테스트 명령 없음", "배포 명령 없음"이 남는다. 설정은 범위 `commit`인 켜진 봇이 있을 때 이것을 경고한다.
- **러너가 합칠 때**: 기준 브랜치에서 `git merge --no-ff mt/lib-22`. 충돌하면 합치지 않고 확인함에 실패로 올린다. 성공하면 워크트리와 브랜치를 지운다. 머지 뒤의 push나 배포가 실패해도 브랜치는 이미 들어갔으므로 워크트리와 브랜치를 지우고 실패로 올린다.
  - 완료 단계의 결과(실패와 성공)는 서버가 받았다고 알릴 때(`cancel`)까지 실행 파일에 남긴다. 연결이 끊겨 `finish`가 다시 오면 단계를 다시 돌리지 않고 같은 결과를 다시 알린다. 성공 보고를 잃어도 머지, push, 배포를 두 번 하지 않는다.
  - **머지 뒤 정리 실패**: 머지(범위 `deploy` 봇이면 머지 확인, PR이면 GitHub 머지)가 끝난 뒤 워크트리나 브랜치를 지우지 못하면 실행은 그대로 성공이고 이슈는 `done`이다. 러너가 성공 보고에 이유를 붙이고, 서버는 실행 기록에 오류 줄("워크트리 정리 실패: … · 다시 시도합니다")을 남기고 `run_leftovers`(동기화 안 함)에 적는다. 러너가 다시 붙을 때마다 `cleanup`으로 다시 요청하고, 러너가 `cleaned`로 알리면 지우고 기록에 "워크트리와 브랜치 정리됨"을 남긴다. push나 배포 실패와 함께 오면 전처럼 실패다.
    - 다시 정리할 때 러너는 그 저장소의 완료 단계와 차례를 지킨다. 같은 이슈의 다른 실행이 그 워크트리를 쓰고 있으면 건드리지 않는다. 커밋하지 않은 변경이 있으면 둘 다 남기고 그 사실을 기록에 적는다.
    - 그 이슈에 다음 시도가 생기면(다시 열어 할 일로) 그 시도가 워크트리와 브랜치를 이어 쓰므로 정리 요청을 버린다.
  - 같은 저장소의 완료 단계는 한 번에 하나씩 한다. 워크트리가 실행을 시작한 저장소의 것이 아니면(그사이 저장소 설정이 바뀜) 합치지도 지우지도 않고 실패로 올린다.
- **봇이 합쳤을 때**: 러너는 브랜치가 기준 브랜치에 들어갔는지(`git merge-base --is-ancestor`) 확인한 뒤 워크트리와 브랜치를 지운다. 워크트리에 커밋하지 않은 변경이 있으면 둘 다 남기고 실행 기록에 적는다. 들어가지 않았으면 확인함에 실패("mt/lib-22이 main에 머지되지 않음")로 올리고 워크트리를 남긴다. 러너는 이 봇의 프로젝트 명령을 돌리지 않는다.
- 러너가 하는 단계에서 테스트나 배포가 실패하면 확인함에 실패로 올리고 출력의 끝부분(20줄)을 붙인다. 테스트, push, 배포의 출력(끝 100줄)은 실행 기록에 "실행" 줄로 남는다.
- **끝난 터미널**: 실행이 성공해 이슈가 완료되면 러너가 그 이슈의 끝난 터미널(레이블 `app=my-ticket`, `issue=<번호>`, 자기 `runner`, §8.4)을 모두 지운다(`hc rm`).
  - 취소한 실행의 터미널은 바로 지운다. 수정 요청으로 다음 시도가 넘겨받은 터미널은 지우지 않는다.
  - 실패한 실행의 터미널은 화면을 볼 수 있게 kill만 하고 남긴다. 그 이슈가 완료·취소·삭제되거나 다음 시도(재실행)가 생기면 지운다.
  - 서버가 러너에 `remove{run, issue}`를 보내고, 러너는 그 실행의 끝난 터미널(레이블 `run=<실행 id>`까지 맞는 것)만 지운 뒤 `removed{run}`으로 알린다. 서버는 `run_cleanups`(동기화 안 함)에 적고, 알림을 받을 때까지 러너가 다시 붙으면 다시 보낸다. 아직 살아 있는 터미널이면 먼저 닫고, 닫지 못하면 지우지 않고 다음 연결 때 다시 한다.
- **승인**(`issue.approve`): 확인자만 할 수 있다. 확인자가 봇인 하위 이슈는 사람도 할 수 있다(§9). 수정 요청, 재실행, 답변도 같다.
- **수정 요청**(`issue.rework`): 의견이 필수다. 이슈는 `in_progress`로 돌아가고 새 실행(시도 번호 +1)이 생긴다. 터미널이 살아 있으면 의견을 그 터미널로 전달하고, 없으면 지난 요약과 의견을 담아 새로 띄운다.
  - 지난 실행은 `canceled`로 끝나고, 새 실행이 그 터미널을 넘겨받는다(레이블 `run=`을 바꾼다). 새 실행도 대기열을 거친다.
- **승인한 실행의 머지**는 에이전트가 아니므로 동시 실행 수를 기다리지 않는다. 러너는 터미널을 닫고 머지한다. 기준 브랜치가 체크아웃된 곳에서 머지하고, 없으면 상태 폴더에 임시 워크트리를 만든다. 체크아웃에 커밋하지 않은 변경이 있으면 머지하지 않고 실패로 올린다. 추적하지 않는 새 파일은 보지 않는다(같은 이름의 파일이 들어오면 git이 머지를 거절한다).
- **재실행**(`run.retry`): 이슈의 마지막 실행이 `failed`일 때만 된다. 확인함의 실패 항목을 닫고 새 실행(시도 번호 +1)을 만든다. 첫 메시지에 지난 시도의 실패 이유를 넣는다.
- push는 `push_after_merge`가 켜진 프로젝트에서만 한다. 범위가 `deploy`인 봇에게도 첫 메시지로 같은 규칙을 알린다.

### 8.7 mt CLI

설정은 `~/.config/my-ticket/config.toml`(`MT_CONFIG_DIR`). 프로필을 이름으로 둔다(아래 "mt 프로필"). 출력은 사람이 읽는 글이고 `--json`을 붙이면 JSON이다. 모든 명령은 고른 프로필의 계정 범위(§7.6)에서 동작한다.

| 명령 | 하는 일 |
|---|---|
| `mt --version` | 버전(§19). 설정 없이 된다 |
| `mt login [--profile NAME] --url … --token …` | 서버와 토큰을 그 프로필에 저장. 토큰 없이 비밀번호로 로그인하면 `--login ID`로 계정을 고른다(0.2.0. 아이디를 정하기 전의 첫 계정은 생략) |
| `mt profile list\|use\|dir\|remove` | 프로필 (아래) |
| `mt issue list [--project K] [--status s] [--assignee a] [--parent KEY]` | 목록 |
| `mt issue show KEY` | 이슈, 댓글, 하위 이슈, 관계 |
| `mt issue create --project K --title … [--desc …] [--parent KEY] [--assign 봇] [--model m] [--effort e] [--status todo] [--blocked-by KEY]` | 등록. `--model`, `--effort`는 자율인 봇에만 쓴다 |
| `mt issue update KEY [--status …] [--assign …] [--model m] [--effort e] [--title …] [--desc …] [--priority n]` | 수정. `--desc -`는 표준 입력에서 읽는다(create도 같다). `--assign ""`는 담당자를 비운다 |
| `mt comment KEY "글"` | 댓글 |
| `mt project list` | 프로젝트 키, 이름, 보관 여부(`--json`은 `key`, `name`, `archived`). 보관한 프로젝트에는 `[보관됨]`이 붙는다 |
| `mt inbox` | 확인함의 열린 항목(리뷰 요청 `review`, 질문 `question`, 실패 `failed`)과 이슈 키, 본문, `in_terminal`(`--json`은 `type`, `issue`, `title`, `body`, `in_terminal`, `created_at`. 최신이 먼저). 비어 있으면 "확인함이 비었다". 확인함은 사람의 것이므로 실행의 워크트리 안에서는 거절한다(봇은 `mt context`로 할 일을 본다) |
| `mt bot list` | 봇 목록. 각 봇의 ADE, 모델, effort, 자율 여부, 역할, 범위, 러너(`runner: mac`, `--json`은 `runner`와 `runner_id`), 켜짐 여부(`enabled: false`면 꺼진 봇이고 `--json`에도 `enabled`가 있다). 비어 있는 값은 `-`. 모델이나 effort를 비워 둔 봇은 그 봇의 러너가 감지한 고를 수 있는 값(`models`, `efforts`, `--json`에서는 `available_models`, `available_efforts`)도 보인다. 감지에 실패한 ADE는 `models: not detected (…)`. 실행의 워크트리 안에서 부르면(오케스트레이터) 그 실행과 같은 러너의 봇만 보인다 |
| `mt context` | 지금 실행의 이슈, 댓글, 부모와 형제 이슈, 규칙 |
| `mt log thought\|action "글"` | 실행 기록 남기기 |
| `mt ask "질문"` | 질문을 남기고 바로 돌아온다. 답은 터미널로 전달된다 |
| `mt done --summary "요약"` | 내 몫이 끝났다. 커밋돼 있지 않은 변경이 있으면 거절한다 |
| `mt fail "이유"` | 실패로 끝 |
| `mt approve KEY` / `mt rework KEY "의견"` | 확인자인 봇이 하위 이슈를 승인하거나 돌려보낸다 |
| `mt answer KEY "답"` | 확인자인 봇이 하위 이슈의 질문에 답한다 |
| `mt skill` | 에이전트용 사용 설명서를 출력한다. 부른 자리에 따라 다르다(아래). 설정 없이 된다 |
| `mt skill install [--dir DIR]` | 스킬의 입구 파일(`SKILL.md`)을 깐다(아래). 설정 없이 된다 |
| `mt runner register\|start\|install\|status [--profile NAME]` | 러너. `--profile`은 러너의 프로필이다(§8.4) |

- 담당자(`--assign`, MCP의 담당자): 요청한 계정의 봇 이름을 먼저 찾고, 없으면 사람의 아이디로 찾는다. 사람은 그 프로젝트의 멤버여야 한다. 다른 계정의 봇은 이름이 같아도 고를 수 없다(§13.3).
- `mt bot list`, MCP `list_bots`는 요청한 계정의 봇만 보인다. `mt project list`는 내 프로젝트, `mt inbox`는 내 확인함이다. `mt issue list --assignee`는 봇 이름이나 아이디를 받는다.

`mt approve|rework|answer`는 `POST /api/v1/issues/{key}/approve|rework|answer`를 부른다. `answer`는 그 이슈의 마지막 실행에 답한다. `mt project list`와 `mt inbox`는 MCP의 `list_projects`, `list_inbox`처럼 `GET /api/sync/bootstrap`을 읽는다.

**`mt skill`** 은 에이전트(Claude Code, pi, codex 등)가 읽는 설명서다. 출력은 부른 자리로 정한다.

- 봇 실행의 워크트리 안(실행 파일이 없어진 워크트리도 포함): 봇용 설명서(`brief.Skill`). 실행 안의 명령(`mt context`, `log`, `ask`, `done`, `fail`)과 하위 이슈를 확인하는 오케스트레이터의 명령.
- 그 밖: 사용자 쪽 설명서. 사용자 곁에서 일하는 에이전트가 다른 저장소에서 `mt`로 이슈를 올리고, 보고, 봇에게 맡기고, 확인함을 처리하는 법이다. 준비 확인(`mt --version`, `mt login`이 안 돼 있으면 멈추고 사용자에게 알린다), 가리키는 법, 명령별 사용법, 봇에게 맡기기(봇을 맡기고 `todo`로 두면 바로 실행이 시작되므로 사용자가 시켰을 때만), 승인은 머지이므로 사용자가 시켰을 때만, 하지 않는 것(`mt runner`, `mt login`, 설정 파일), 좋은 티켓 쓰는 법을 담는다.

설명서의 글은 Go 패키지 `server/internal/skill`(사용자 쪽, `go:embed`)과 `server/internal/brief`(봇용)에 하나씩만 있다.

**`mt skill install`** 은 hc 스킬처럼 짧은 입구 파일만 깐다. 입구 파일은 `mt skill`을 읽고 따르라고만 적으므로 `mt`를 올려도 다시 깔지 않는다. 원본은 `server/internal/skill/SKILL.md`이고 바이너리에 들어 있다.

- 기본: `~/.agents/skills/mt/SKILL.md`를 쓴다. `~/.claude/skills` 폴더가 있으면 `~/.claude/skills/mt`를 `~/.agents/skills/mt`를 가리키는 상대 심볼릭 링크로 만든다. 그 자리에 이미 다른 것(폴더, 다른 곳을 가리키는 링크)이 있으면 건드리지 않고 알린다(종료 코드는 0).
- `--dir DIR`: `DIR/mt/SKILL.md`만 쓴다. 링크는 만들지 않는다.
- 다시 실행하면 같은 결과다(덮어쓴다). 쓴 경로를 한 줄씩 출력한다.

- `mt`는 **현재 폴더가 속한 워크트리**로 실행을 찾는다. 러너가 상태 폴더에 워크트리와 실행의 짝을 적어 둔다. 그래서 에이전트에게 환경 변수를 넘기지 않는다. 0.2.0부터 모든 러너 프로필의 상태 폴더에서 찾는다(§8.4). 실행 파일에 그 서버 주소와 실행 토큰이 있으므로 `mt` 프로필과 상관없다.
- 실행 안에서 쓰는 토큰은 그 봇의 이름으로, 봇 주인의 계정 범위에서 행동한다. 실행의 워크트리 안에서는 `mt issue`, `mt comment`, `mt bot list`, `mt project list`, `mt approve|rework|answer`도 `mt login` 대신 그 실행의 토큰을 쓴다. 그래서 봇이 만든 하위 이슈의 작성자와 확인자가 그 봇이 된다. 실행이 끝나 실행 파일이 없으면 `mt login` 설정으로 대신하지 않고 거절한다.

**mt 프로필** (0.2.0)

- 설정 파일(`~/.config/my-ticket/config.toml`, `MT_CONFIG_DIR`)에 프로필을 이름으로 둔다. 프로필은 서버 주소와 계정(토큰)이다. 서버는 프로필을 모른다.

  ```toml
  default = "personal"

  [profiles.personal]
  url = "https://ticket.example.ts.net"
  token = "…"

  [profiles.work]
  url = "https://work.example.ts.net"
  token = "…"

  [[dirs]]
  path = "~/Dev/work"
  profile = "work"
  ```

  프로필 이름은 영문 소문자, 숫자, `-`. 맨 위에 `url`, `token`만 있던 옛 모양은 프로필 `default`로 읽는다. 파일을 고쳐 쓰지 않아도 동작하고, `mt`가 파일을 쓸 때(`login`, `profile use|dir|remove`) 새 모양으로 옮긴다. 옛 맨 위 `url`, `token`과 `[profiles.default]`가 같이 있으면 `[profiles.default]`가 이긴다. 모르는 값(맨 위 줄, 표, 표 안의 줄)은 지우지 않는다. 파일 권한은 0600이고 임시 파일에 써서 이름을 바꾼다. 읽을 수 없는 파일에 써야 하면 `config.toml.bak`으로 옮겨 두고 새로 쓴다.
- `mt login [--profile NAME] --url … --token …`: 그 프로필을 저장한다. `--profile`이 없으면 기본 프로필(없으면 `default`)에 저장한다. 첫 프로필은 기본이 된다.
- `mt profile list [--json]`: 이름, 서버 주소(호스트와 포트), 기본 표시, 폴더 규칙. 토큰은 나오지 않는다. `--json`의 행은 `name`, `host`, `default`, `dirs`이고, 계정 아이디(`account`)는 서버가 알려 줄 수 있게 되면 더한다(`GET /api/me`, §13.1).
- `mt profile use NAME`: 기본 프로필을 바꾼다.
- `mt profile dir PATH NAME`: 폴더 규칙을 더한다(같은 폴더면 바꾼다). `mt profile dir PATH --remove`로 지운다. 경로는 `~`를 풀고 링크를 푼 절대 경로로 저장하고 비교한다. 비교는 경로 경계로 한다(`~/Dev/work-other`는 `~/Dev/work` 규칙 밖이다).
- `mt profile remove NAME`: 프로필과 그 폴더 규칙을 지운다. 기본 프로필이면 거절한다.
- 전역 `--profile NAME`(명령 앞이나 뒤 어디든, `--profile=NAME`도), 환경 변수 `MT_PROFILE`. `mt login`, `mt profile`, `mt runner`는 전역 `--profile`을 쓰지 않는다(`login`과 `runner`는 자기 `--profile`이 있고 `profile`은 이름을 인자로 받는다).
- 고르는 순서: ① 실행의 워크트리 안이면 그 실행의 토큰(`--profile`을 줘도, 없는 이름이어도 같다) → ② `--profile` → ③ `MT_PROFILE` → ④ 폴더 규칙(현재 폴더가 규칙의 경로 아래면 그 프로필, 여럿이면 가장 긴 경로) → ⑤ 기본 프로필. 없는 이름이면 고를 수 있는 이름을 알려 주며 실패한다("없는 프로필: nope. 고를 수 있는 이름: personal, work").
- **폴더 규칙은 `mt`가 어느 프로필로 요청을 보낼지 고르는 데만 쓴다.** 프로젝트의 저장소 경로(프로젝트 설정)나 봇이 일하는 폴더와는 상관없다. 없어도 된다. 도움말, 설명서, README에 이 말을 적는다.
- 에이전트 스킬: `mt skill`(실행 밖)은 프로필이 둘 이상이면 맨 위에 `프로필: work (폴더 규칙 ~/Dev/work)`처럼 지금 프로필과 고른 이유(`--profile`, `MT_PROFILE`, `폴더 규칙 <경로>`, `기본`)를 적는다. 하나뿐이거나 설정이 없으면 그 줄이 없다. 설명서는 사용자가 "업무용에"처럼 프로필을 말하면 `--profile`을 쓰고, 말이 없으면 고르지 않으며(폴더 규칙과 기본을 따른다), 프로필 목록은 `mt profile list`이고, `mt profile use|dir|remove`와 `mt login`은 에이전트가 하지 않는다고 알린다.
- `mt runner …`의 `--profile`은 러너 설정과 상태 폴더를 고르는 이름이다(§8.4). 전역 `--profile`처럼 서버를 고르지 않고, `MT_PROFILE`과 폴더 규칙은 보지 않는다. `mt runner register --profile NAME`이 토큰을 만들 때만 `mt` 프로필 `NAME`의 로그인을 쓰고, `--profile`이 없으면 기본 프로필의 로그인을 쓴다.

**첫 메시지**(러너가 조립한다): 이슈 번호와 제목, 설명, 댓글, 부모 이슈 요약, 봇의 `instructions`, 어디까지 할지(§8.6), 그리고 고정 규칙.

- **쓴 사람 표시** (0.3.0): 이슈의 글은 봇에게 주는 지시이므로 글마다 쓴 사람을 적는다. 첫 줄은 지금처럼 `<KEY> <제목>`이고(Herdr 어댑터가 화면에서 찾는다) 그다음 줄에 `작성: 민지 (@minji)`를 두고, 설명을 고친 다른 사람이 있으면 `· 설명 고침: 준호 (@junho)`를 붙인다(설명을 바꾼 `issue.update`가 활동 `description`을 남긴다. 값은 적지 않는다). 댓글은 `- 이름 (@아이디): 글`이고(지금은 이름만), 봇이 쓴 글은 `- 봇 이름 (봇):`. 부모 이슈 요약에도 작성자를 붙인다.
- 봇 주인은 맡기기 전에 이슈를 읽고 정한다. 시작이 봇 주인의 행동으로만 되는 것(§8.2)과 쓴 사람 표시가 함께 이 일을 돕는다. 봇에게 글쓴이별로 따르지 말라는 규칙은 두지 않는다(멤버가 쓴 이슈를 맡기는 것이 팀에서의 보통 흐름이다).

```
- 이 워크트리 안에서만 작업한다. push하지 않는다. (범위 `commit`)
- 먼저 `mt skill`을 읽는다. 진행은 `mt log`로 남긴다.
- 정해야 할 것이 있으면 추측하지 말고 `mt ask`로 묻고 턴을 끝낸다.
- 끝나면 커밋하고 `mt done --summary`를 부른다.
- 요약, 질문, 기록은 짧게 쓴다. "썸네일 320px로 변경. 테스트 통과"처럼 쓰고 설명조 문장을 늘어놓지 않는다.
- 범위가 `deploy`면: 여기까지 하라고 적힌 단계(합치기 또는 배포)까지 직접 하고 `mt done`을 부른다. 승인이 필요한 프로젝트에서는 구현을 끝내고 `mt done`을 부른 뒤, "승인됨" 전달을 기다렸다가 이어서 한다.
- 다른 에이전트를 띄우지 않는다. (worker만)
```

### 8.8 GitHub 연동

프로젝트마다 켠다. 켜면 합치기가 로컬 병합 대신 PR로 간다.

- **인증은 러너 기기의 `gh`를 쓴다.** 서버에는 GitHub 토큰을 두지 않는다.
- **서버는 인터넷에서 닿지 않으므로 GitHub 웹훅을 받지 못한다.** 러너가 열린 PR을 60초마다 확인해 서버에 알린다.
- 프로젝트 설정: `github_repo`(예: `acme/web-app`. 러너가 저장소의 origin에서 읽어 제안한다), `merge_via`(`local` 기본, `github`), `merge_method`(`merge`, `squash`).

`merge_via = github`일 때의 흐름:

1. `mt done` → 러너가 브랜치를 push하고 PR을 연다. 제목은 `WEB-41 목록 이미지 늦게 뜸`, 본문은 봇의 요약이다. 수정 요청을 받은 실행은 같은 PR에 커밋을 더한다.
2. PR 번호, 주소, 상태, 검사 결과를 `runs`에 적는다. 확인함의 리뷰 항목, 이슈 상세, 프로젝트 화면에 보인다.
3. 승인 → 러너가 `gh pr merge`로 합친다(프로젝트의 `merge_method`). 로컬 브랜치가 있으면 그 끝 커밋을 `--match-head-commit`으로 넘겨, 그사이 PR에 다른 커밋이 올라왔으면 GitHub가 거절한다. PR 주소의 저장소가 프로젝트의 `github_repo`와 다르면 합치지 않고 실패로 올린다. 워크트리에 커밋하지 않은 변경이 있으면 합치지 않고 실패로 올리고, 이미 GitHub에서 합쳐졌으면 워크트리와 브랜치를 남기고 실행 기록에 적는다. 성공하면 워크트리와 브랜치(로컬)를 지우고 이슈는 `done`. 검사가 도는 중이거나 실패했으면 승인 버튼 옆에 알린다. 그래도 합칠지는 내가 정한다. 합칠 수 없으면(충돌 등) 확인함에 실패로 올리고 GitHub가 알려 준 이유를 붙인다.
4. GitHub에서 직접 합치면 이슈가 `done`이 되고 확인함의 항목이 닫힌다. PR을 합치지 않고 닫으면 확인함에 실패로 올린다.

규칙:

- 완료 단계가 `merge`나 `deploy`인 프로젝트는 검사가 모두 통과하면 러너가 합친다. `test_cmd`가 있으면 워크트리에서 먼저 돌리고 통과해야 합친다. `deploy`는 합친 뒤 기준 브랜치를 원격에서 받아(`git fetch`, `merge --ff-only`) 그 체크아웃에서 `deploy_cmd`를 돌린다. 합치기 전에 배포할 일이 남았다고 실행 파일에 적어, 합친 직후 러너가 멈춰도 다시 온 `finish`에서 배포한다. GitHub에서 사람이 합친 PR은 배포하지 않는다. 합쳐질 때까지 실행은 `reviewing`에서 기다리지만 확인함 항목은 만들지 않는다. 검사가 실패했거나(`failing`) 검사가 하나도 없으면(`none`) 사람이 정하도록 리뷰 요청이 올라온다. 승인하면 그대로 합친다.
- **PR 따라가기**: 러너가 `reviewing`에서 기다리는 열린 PR을 60초마다 `gh pr view`로 읽어 서버에 알린다(`pr_status`: 상태 `open`/`merged`/`closed`, 검사 `pending`/`passing`/`failing`/`none`). 저장소는 PR 주소에서 읽으므로 프로젝트의 `github_repo`가 바뀌어도 그 PR을 따라간다. 서버가 점검할 PR 목록(`watch_prs`)을 목록이 바뀔 때만 보낸다. 열린 PR이 없으면 `gh`를 부르지 않는다. 러너가 연결되면 바로 한 번 읽으므로 꺼져 있던 동안 합쳐진 PR도 반영된다. 호출 한도에 걸리면 간격을 두 배씩 늘려 15분까지 가고, 성공하면 60초로 돌아온다. 검사가 아직 등록되지 않은 PR은 비어 보여도 곧바로 `none`으로 알리지 않고, 처음 비어 보인 때부터 한 간격(60초)이 지나도 비어 있을 때만 알린다. 합쳐졌으면 실행이 `finishing`으로 가서 러너가 정리하고 이슈는 `done`, 닫혔으면 실행이 실패한다. 범위가 `deploy`인 봇의 PR도 같다. 승인하면 봇이 아니라 러너가 합친다.
- PR은 실행이 `reviewing`에 들어간 뒤에 연다. 서버가 `open_pr`을 보내면 러너가 `gh` 로그인을 확인하고, 브랜치를 push하고(`github_repo`를 가리키는 원격, 없으면 `origin`. 강제 push 없음), 그 브랜치가 head인 열린 PR(같은 저장소에서 기준 브랜치로 연 것. 포크의 PR은 빼고)을 찾는다. 없으면 열고 있으면 커밋만 더한다. 결과는 `pr` 메시지로 서버에 알려 `runs`에 적는다. 범위가 `deploy`인 봇은 push와 PR 열기를 직접 하므로 러너는 찾기만 하고, 없으면 실행을 실패로 올린다.
- 제목과 본문에서 서버 주소, 러너의 경로(저장소, 워크트리, 상태 폴더, 홈), 사용자 폴더 경로, tailnet 이름, IP 주소(IPv6는 Tailscale 대역만), 러너·실행 토큰, GitHub 토큰 꼴은 `…`로 바꾼다. 범위가 `deploy`인 봇이 직접 연 PR은 러너가 쓰지 않으므로 첫 메시지의 지시에 맡긴다.
- 설정 화면의 저장소 제안은 서버가 러너에게 `remote`로 그 프로젝트 저장소 경로의 origin을 물어 얻는다(`GET /api/projects/{id}/github-origin`). 저장하지 않고, 러너가 연결돼 있지 않으면 제안이 없다. GitHub 주소(`github.com`)만 읽는다.
- 하위 이슈는 PR을 열지 않는다. 상위 이슈의 브랜치에 로컬로 합치고, 상위 이슈만 PR을 연다.
- 범위가 `deploy`인 봇은 push와 PR 열기를 직접 한다. 러너는 그 PR을 찾아 상태를 따라가고, 합치기는 승인(또는 검사 통과) 뒤 러너가 한다. 이 봇의 첫 메시지는 머지와 배포를 하지 말라고 알린다.
- `gh`가 없거나 로그인돼 있지 않으면 실행을 실패로 올리고 이유를 알린다.
- PR 본문과 제목에 개인 정보나 서버 주소를 넣지 않는다.
- **멤버가 둘 이상인 프로젝트는 GitHub PR로만 머지한다** (0.3.0). 각자 자기 기기의 저장소에서 일하므로 로컬 머지는 봇 주인의 기기에만 들어가 다른 멤버가 받지 못한다. 멤버가 둘 이상이면 `merge_via`는 `github`만 된다(`project.update`가 `local`을 거절한다). `local`인 프로젝트에 멤버를 추가하면 `project.member.add`가 거절하고 화면은 먼저 GitHub 저장소를 연결하라고 알린다(§10.6). 그래서 `push_after_merge`는 멤버가 하나인 프로젝트에서만 뜻이 있다.
- GitHub 이슈와의 동기화는 하지 않는다(§16).

## 9. 분배

오케스트레이터도 봇이다. 역할이 `orchestrator`이고, 같은 `mt` 명령으로 보드를 다룬다. 분배 과정은 전부 이슈로 남는다.

1. 상위 이슈에 `orchestrator`를 할당하고 '할 일'로 옮긴다.
2. 오케스트레이터가 이슈를 읽고 하위 이슈를 만든다(`mt issue create --parent … --assign claude-opus --status todo`). 맡길 상대는 같은 러너의 봇 가운데서 고른다(`mt bot list`가 그 봇들만 보인다). 같은 러너의 봇은 모두 오케스트레이터의 주인의 봇이다. 오케스트레이터는 자기 주인의 봇에게만 하위 이슈를 맡긴다(서버가 담당자를 검사한다, §13.3). 모델이나 effort를 비워 둔 봇에게 맡길 때는 일의 크기에 맞춰 정한다. `--model`은 모델을 비워 둔 봇에게만, `--effort`는 effort를 비워 둔 봇에게만 쓴다. 봇에 정해진 값을 넘기면 서버가 거절한다. 순서가 필요하면 `--blocked-by`를 건다. 하위 이슈의 설명이 작업 지시서다.
3. 오케스트레이터가 턴을 끝내면 실행은 `waiting_children`이 된다.
4. 하위 이슈는 §8.2 규칙대로 시작한다. 각자의 브랜치는 상위 이슈의 브랜치(`mt/lib-16`)에서 갈라진다.
5. 하위 이슈가 `mt done`을 부르면 `in_review`가 되고, 확인자가 오케스트레이터이므로 서버가 그 소식을 오케스트레이터 터미널로 전달한다. 실패와 질문도 전달한다.
   - 확인자가 봇인 하위 이슈는 프로젝트의 완료 단계와 상관없이 `reviewing`에서 그 봇을 기다린다.
   - 소식은 확인함 항목(`notices`) 대신 `run_news`(동기화 안 함)에 쌓이고, 러너가 터미널에 넣었다고 알려야 전달된 것으로 본다. 받는 쪽은 확인자 봇의 상위 이슈 실행(끝나지 않은 것)이다. `running`이나 `waiting_children`일 때만 보내고, 나에게 질문하고 기다리는 동안(`waiting`)에는 답을 받은 뒤에 보낸다.
   - 문구: "하위 이슈 LIB-17 확인 필요: <요약>"(브랜치, `mt approve`/`mt rework` 안내), "… 질문: <질문>"(`mt answer` 안내), "… 실패: <이유>"(닫고 새 하위 이슈를 만들거나 `mt ask`), "… 터미널에서 확인 필요"(사람이 그 터미널에서 답해야 하므로 `mt ask`로 알린다).
   - 마지막으로 열려 있던 하위 이슈가 `done`이나 `canceled`가 되거나 지워지면 "하위 이슈가 모두 끝났다. 전체를 점검하고 `mt done --summary`를 부른다."를 보낸다. 승인 뒤의 머지는 오케스트레이터가 턴을 끝낸 뒤에 끝나기 때문이다.
   - **기다릴 소식이 없을 때**: `waiting_children`인 실행이 기다리는 하위 이슈 가운데 스스로 진행되는 것이 하나도 없으면 소식이 오지 않는다. 서버는 쓰기가 있을 때마다(러너 허브가 돌 때) 이것을 본다. 전달되지 않은 소식이 있으면 보지 않는다.
     - 스스로 진행된다: 실행이 대기 중·시작 중·실행 중·마무리 중이거나, 아직 실행이 없고 지금 시작할 수 있는 '할 일'. 실행이 취소된 '할 일'은 이슈가 바뀔 때까지 다시 시작하지 않으므로 '실행 취소됨'이다. 확인자가 사람인 하위 이슈가 확인 대기·답변 대기·실패면 그 사람의 확인함에 있으므로 진행되는 것으로 본다.
     - 그 밖의 하위 이슈는 이유와 함께 적는다: 확인 대기(`mt approve`/`mt rework`), 답변 대기(`mt answer`), 터미널에서 확인 필요, 실패, 백로그, 담당자 없음, 담당자가 사람, 담당 봇 꺼짐, 실행 취소됨, 선행 이슈 LIB-18.
     - 오케스트레이터에게 "하위 이슈가 스스로 진행되지 않는다. 이대로는 소식이 오지 않는다."와 그 목록, 처리 방법(봇에게 맡기기 `mt issue update KEY --assign 봇 --status todo`, 사람이 할 일이면 `mt ask`)을 보낸다. 같은 목록은 한 번만 보낸다(`run_stalls`, 동기화 안 함).
     - 그 소식을 받고도 목록이 그대로인 채 다시 `waiting_children`이 되면 서버가 그 실행으로 질문한다. 확인함에 "진행할 수 없는 하위 이슈:"와 목록이 질문으로 올라오고, 실행은 답변 대기가 된다. 같은 목록으로는 한 번만 묻는다. 하위 이슈가 하나라도 다시 진행되면 기록을 지우고, 다음에 멈추면 다시 소식부터 보낸다.
     - 열린 하위 이슈가 없는데 `waiting_children`이면(사람이 확인하던 하위 이슈가 닫힌 경우 등) "하위 이슈가 모두 끝났다…"를 보낸다.
6. 오케스트레이터가 결과를 보고 `mt approve` 또는 `mt rework`를 한다. 승인하면 하위 브랜치가 상위 브랜치로 합쳐진다.
   - 상위 브랜치에서 갈라진 하위 이슈는 러너가 상위 이슈의 워크트리에서 머지만 한다. 테스트 명령, push, 배포는 하지 않고 봇의 범위가 `deploy`여도 러너가 머지한다. 그 일은 상위 이슈의 완료 단계가 한다.
7. 하위 이슈가 모두 `done`이면 오케스트레이터가 전체를 점검하고 `mt done`을 부른다. 상위 이슈는 프로젝트의 완료 단계를 따른다. 기본이면 내 확인함으로 온다.

규칙:

- 하위 이슈의 질문은 먼저 오케스트레이터에게 간다. 오케스트레이터가 `mt answer`로 답하고, 답하지 못하면 자기 실행에서 `mt ask`로 나에게 묻는다.
- 상위 실행을 취소하면 돌고 있는 하위 실행도 취소한다(끝나지 않은 하위 실행 모두). 아직 시작하지 않은(`todo`) 하위 이슈는 백로그로 옮긴다. 그대로 두면 확인할 실행이 없는데도 이슈를 고치거나 막던 이슈가 끝날 때 실행이 생긴다. 다시 맡기려면 사람이 '할 일'로 옮긴다. 수정 요청으로 끝나는 실행은 다음 시도가 이어받으므로 옮기지 않는다.
- 오케스트레이터의 `mt done`은 끝나지 않은 하위 이슈가 있으면 거절한다.
- 오케스트레이터의 첫 메시지와 `mt context`의 `## 하위 이슈`에는 하위 이슈마다 마지막 실행의 상태와 요약(실패면 이유, 답변 대기면 질문)을 붙이고, 확인 대기면 `mt approve`/`mt rework`, 질문이면 `mt answer`를 적는다. 오케스트레이터 실행이 실패해 있던 동안의 소식은 받을 실행이 없어 만들어지지 않으므로, 재실행한 오케스트레이터는 이것으로 이어서 한다. 재실행이면 "지난 시도 뒤의 하위 이슈 소식은 이 터미널에 오지 않았다"를 앞에 적는다.
- 오케스트레이터는 코드를 직접 고치지 않는다. 고칠 것이 있으면 하위 이슈를 만들거나 돌려보낸다.
- 하위 이슈의 하위 이슈는 만들지 않는다(깊이 1).
- **하위 이슈의 봇은 상위 이슈 담당 봇과 같은 러너의 봇이다.** 하위 브랜치를 상위 브랜치에 합치는 일이 한 기기의 저장소 안에서 일어나기 때문이다. 담당자가 둘 다 봇이고 러너가 다르면 서버가 거절한다: 하위 이슈를 만들 때, 하위 이슈의 담당자나 상위 이슈를 바꿀 때, 끝나지 않은 하위 이슈가 있는 상위 이슈의 담당자를 바꿀 때, 끝나지 않은 상위·하위 이슈를 맡은 봇의 러너를 바꿀 때. 오케스트레이터든 사람이든 같다. 사유는 "sub-issue bot runs on another runner: server-opus is on home, the parent issue's orchestrator is on mac"이고 화면에는 "하위 이슈는 상위 이슈 담당 봇과 같은 러너의 봇에게만 맡길 수 있습니다". 사람이 담당자이거나 러너가 없는 봇은 따지지 않는다.
- 봇의 승인은 하위 이슈를 상위 이슈의 브랜치로 합칠 때만 된다. 상위 이슈가 실행된 적이 없어 하위 이슈가 기준 브랜치에서 갈라졌으면 승인하면 기준 브랜치로 들어가므로 사람이 승인한다.
- **사람도 끼어들 수 있다.** 확인자가 봇인 하위 이슈는 확인자가 아닌 사람도 승인, 수정 요청, 재실행(`run.retry`), 답변(`run.answer`), 실행 취소를 할 수 있고 담당 봇을 바꿀 수 있다. 다른 봇은 여전히 안 된다. 그 사람은 **확인자 봇의 주인**이다(0.2.0부터 검사한다). 승인은 그 주인의 기기에서 머지하는 일이기 때문이다. 0.3.0에서 프로젝트 소유자는 실행 취소만 더 할 수 있다(§8.2).
  - 사람이 했으면 확인자 봇의 상위 실행에 그 소식이 전달된다(`run_news`): "하위 이슈 LIB-17: 사람이 승인했다. …", "… 사람이 수정 요청을 했다. 의견: <의견>", "… 사람이 재실행했다", "… 사람이 질문에 답했다. 답: <답>", "… 사람이 실행을 취소했다", "… 사람이 담당을 <봇>(으)로 바꿨다". 소식이 닿으면 `waiting_children`이던 상위 실행은 `running`으로 돌아가 이어서 진행한다. 같은 일을 봇이 다시 하지 않도록 문구에 적는다.
  - 담당 봇을 바꾸면 하위 이슈의 실행이 취소되고, 이슈가 `in_progress`나 `in_review`였으면 웹이 상태를 `todo`로 함께 보내 새 실행이 시작된다(실행은 `todo`인 이슈에만 만들어지기 때문이다).
- **상위 이슈의 활동**: 하위 이슈를 승인하거나 수정 요청하면 누가 했든 상위 이슈의 `activities`에 `child_approve`, `child_rework`로 남는다(`to_value` 하위 이슈 ID, 수정 요청이면 `from_value`에 의견). 상위 이슈의 타임라인에 "하위 이슈 LIB-17 승인", "하위 이슈 LIB-17 수정 요청: <의견>"으로 보인다.
- `orchestrator` 봇의 `instructions`에 위 절차를 적어 둔다. 시드 문장 그대로인 지시문만 마이그레이션이 문장을 고친다. 사용자가 고친 지시문은 건드리지 않는다.

## 10. 화면

### 10.1 공통

- 다크 고정, 조용한 분위기. 얇은 선과 촘촘한 목록. 색은 상태와 봇을 구분하는 데만 쓴다.
- 사람은 둥근 이름표, 봇은 네모 이름표로 그린다.
- UI 문구는 한국어로 짧게. 13px 미만 글자는 쓰지 않는다.
- 화면의 말은 제품에서 흔히 쓰는 용어로 쓴다(§10.6). 뜻을 풀어 지어낸 말을 쓰지 않는다. "도는 것", "합치기", "거르기", "다시 시키기", "동시 2개"는 쓰지 않고 "실행 중", "머지", "필터", "수정 요청", "동시 실행 2"로 쓴다.
- 예시 이슈 제목은 사람이 티켓에 직접 쓰는 말투로 쓴다. "목록 이미지 늦게 뜸", "알림 시간 설정". "늦게 뜬다", "정한다" 같은 문장형을 쓰지 않는다.
- 안내 문장은 꼭 필요한 곳에만 한 줄로 쓴다.
- 속성을 고르는 곳은 Linear의 방식을 따른다. 아이콘과 값만 있는 작은 배지(높이 28px)를 한 줄로 놓는다. 이름표를 앞에 붙이지 않고 화살표도 그리지 않는다. 누르면 검색할 수 있는 목록이 열린다. 폰에서는 목록이 시트로 열린다.
- 배지나 칸 안에 이름표를 또 넣지 않는다. 배지 안의 봇은 아이콘과 고정폭 이름으로만 쓴다.
- 한 줄에 놓인 컨트롤은 높이를 맞춘다. 묶기 버튼, 필터, 머리줄 버튼은 32px.
- 프로젝트마다 색을 하나 둔다. 작은 네모 점과 이름을 함께 보여서 확인함, 목록, 사이드바 어디서든 어느 프로젝트인지 보이게 한다.
- 재질과 규율은 §2.4를 따른다.
- 모든 화면은 폰 폭(390px)과 데스크톱 폭에서 다 쓸 수 있어야 한다.

### 10.2 화면 목록

| 화면 | 내용 |
|---|---|
| 확인함 (첫 화면) | 리뷰 요청, 질문, 실패. 항목에서 바로 승인, 수정 요청, 답변. 터미널 질문은 화면의 끝부분을 고정폭으로 보여 주고, 확인함과 이슈 상세의 실행 덩어리에서 키를 보낼 수 있다. 리뷰 요청은 요청과 결과를 나란히 보인다. 바뀐 파일 목록은 보이지 않는다. 하위 이슈가 있는 상위 이슈의 리뷰 요청에는 하위 이슈 요약(`n/m`과 하위 이슈마다 한 줄)이 붙는다. 비어 있으면 "확인할 것이 없습니다" |
| 프로젝트 | 폰은 프로젝트 목록(프로젝트마다 상태별 개수 막대, 실행 중인 봇, 질문·실패 수). 프로젝트를 열면 그 프로젝트의 이슈 목록, 정보(저장소, 브랜치, 머지, 완료 시), PR, 실행 중인 봇이 보인다 |
| 이슈 | 상태별 또는 프로젝트별로 묶은 목록. 프로젝트, 담당자, 라벨, 우선순위로 필터한다. 프로젝트 선택지에는 보관한 프로젝트가 이슈를 가진 동안만 있다. 라벨은 프로젝트마다 따로라 필터는 라벨 이름으로 고르고(같은 이름이면 모든 프로젝트에서 맞는다), 프로젝트를 고르면 그 프로젝트의 라벨 이름만 보인다. 목록 줄의 라벨 선택은 그 이슈의 프로젝트 라벨만 |
| 이슈 상세 | 제목, 설명(마크다운), 속성, 하위 이슈, 관계, 그리고 댓글·활동·실행이 시간순으로 섞인 타임라인. 실행은 접었다 펴는 덩어리로 보인다. 하위 이슈는 나무로 보인다: 상태, 번호, 제목, 담당 봇, 선행 이슈, 실행 중 표시, 마지막 실행의 한 줄(실행 중이면 마지막 기록). 줄을 누르면 그 이슈가 열린다. 사람은 줄에서 승인, 수정 요청, 재실행, 담당자 바꾸기를 하고, 상위 실행을 취소할 때는 하위 이슈 실행도 함께 취소되고 시작 전인 하위 이슈는 백로그로 옮겨진다고 확인 창에 보인다 |
| 빠른 등록 | 제목, 설명(비워 둬도 된다), 프로젝트, 담당(봇 포함), 상태. 모델이나 effort를 비워 둔 봇을 고르면 그 자리에서 고를 수 있다(안 골라도 된다). 설명은 이슈 상세와 같은 마크다운이고 이미지 붙여넣기, 끌어다 놓기, 이미지 첨부 단추도 같다. 제목에서 Enter, 설명에서 ⌘Enter(Ctrl+Enter)가 등록이고 설명에서 Enter는 줄바꿈이다. 닫았다 다시 열면 쓰던 제목과 설명이 남아 있고 등록하면 비운다. 이미지는 등록한 뒤에 올라가므로 이미지가 든 설명은 온라인에서만 등록한다. 폰은 아래에서 올라오는 시트, 데스크톱은 가운데 창 |
| 봇 | 실행 중, 대기 중, 봇 목록(켜고 끄는 스위치, 이름, ADE와 모델, 역할. 러너가 둘 이상이면 러너 이름과 상태 아래에 그 러너의 봇을 묶는다), 러너 상태. 봇 목록 머리의 "새 봇" 버튼으로 봇을 만들고, 봇 줄을 누르면 그 봇의 설정(`/settings/bots/<id>`)이 열린다. 상위 이슈의 실행 아래에 그 하위 이슈의 실행을 들여 써서 상태와 마지막 줄을 보인다 |
| 검색 | 기기 안 데이터에서 번호, 제목, 설명, 댓글을 찾는다 |
| 로그인 (0.2.0) | 아이디, 비밀번호, "로그인". 아이디가 없는 첫 계정은 아이디 칸을 비우고 들어온다. 프로필 추가로 열었으면 "취소"가 있다 |
| 아이디 정하기 (0.2.0) | 아이디가 없는 첫 계정이 로그인하면 다른 화면보다 먼저 뜬다. 아이디, 이름, "저장". 건너뛸 수 없다 |
| 계정 만들기 (0.2.0, `/join#<비밀값>`) | 초대 링크로 연다. "<이름> 님이 초대했습니다.", 아이디, 이름, 비밀번호, "계정 만들기". 만들면 그 계정으로 로그인되고 프로필이 더해진다. 비밀값은 주소의 `#` 뒤에 있어 서버 로그와 Referer에 남지 않는다 |
| 비밀번호 재설정 (0.2.0, `/reset#<비밀값>`) | 재설정 링크로 연다. 아이디(바꿀 수 없음), 새 비밀번호, "비밀번호 변경". 바꾸면 그 계정의 다른 세션은 모두 끝난다 |
| 설정 | 영역마다 화면과 주소가 따로다: 프로젝트(`/settings/projects`, `/settings/projects/<id>`), 봇(`/settings/bots`), 라벨(`/settings/labels`), 러너(`/settings/runners`), API 토큰(`/settings/tokens`), 알림(`/settings/notifications`), 계정(`/settings/account`). 영역은 작업 공간(프로젝트, 봇, 라벨), 실행(러너, API 토큰), 이 기기(알림, 계정) 세 묶음이다. 데스크톱은 설정 왼쪽에 영역 목록과 개수가 늘 있고 `/settings`는 프로젝트로 넘어간다. 폰은 `/settings`가 영역 목록(지금 값과 함께: 프로젝트 3, 내 Mac 연결됨, 알림 꺼짐)이고 눌러 들어가 "‹ 설정"으로 돌아온다. 예전 주소 `/settings/<프로젝트 id>`, `/settings#bots`·`#runners`·`#tokens`·`#notifications`는 새 주소로 넘긴다. 저장은 묶음마다 저장 버튼 하나이고 바꾼 것이 있을 때만 켜진다. 폰에서는 묶음이 화면보다 길면 저장 버튼이 하단 탭 막대 바로 위에 붙어 따라오고, 그 자리를 쓰는 새 이슈 단추(+)는 설정 화면에서 숨긴다. 목록의 스위치(알림 종류, 이 기기에서 알림 받기, 봇 켜고 끄기)와 동시 실행의 − / + 는 누르면 바로 저장한다. 드물게 쓰는 동작과 삭제는 줄 끝의 ⋯ 안에 두고, 삭제·보관·로그아웃은 확인을 묻는다. 처음 쓸 때는 설정 첫 화면(폰은 영역 목록, 데스크톱은 프로젝트) 위에 "시작하기" 목록(러너 연결 → 프로젝트 만들기 → 저장소 연결 → 알림 켜기)이 보이고, 끝난 것은 체크되고 다 끝나면 사라진다. 알림을 켤 수 없는 기기(지원 안 함, 서버에 키 없음)에서는 알림 켜기를 빼고 센다. 프로젝트: 목록 한 줄에 색 점, 이름, 키, 한 줄 요약(완료 시, GitHub PR), 저장소 경로 또는 "저장소 연결 필요". "새 프로젝트"는 이름, 키, 색만 묻는 창(폰은 시트)이고 만들면 그 프로젝트의 설정으로 간다. 프로젝트 설정은 일반(이름, 키, 색) → 저장소(러너마다 한 줄. 폴더 선택과 직접 입력, 폴더 신뢰 결과 한 줄, 경로 삭제는 ⋯) → 완료 시(세 선택지와 풀이, 고른 것에 필요한 명령 칸만. 이미 값이 있는 칸은 늘 보인다) → 머지(로컬 / GitHub PR, 머지 방식, GitHub 저장소, 로컬일 때 머지 후 push) 순서이고 맨 아래 "프로젝트 보관"(`project.archive`). 보관한 프로젝트는 사이드바와 프로젝트 탭에서 빠지고 설정 목록의 "보관한 프로젝트"에서 열어 "복원"(`project.unarchive`)한다. 러너: "러너 추가"를 누르면 그 자리에 이름 → 연결 순서(mt 설치, 등록 명령 복사, `mt runner install` 복사)가 보이고 연결되면 같은 자리에서 "연결됨"으로 바뀐다. 러너 줄에 상태, 실행 도구, ADE 수, 모델 수, 그 러너의 봇(누르면 봇 설정, 없으면 "봇 없음"), "모델 다시 감지", ⋯ 의 삭제. 삭제 확인 창은 그 러너의 봇 수를 알린다. 맨 아래 동시 실행. API 토큰: 대상, 용도(사람은 mt login 용, 봇은 봇으로 동작), 만든 날짜. "토큰 만들기" 창에서 만들고 토큰과 명령을 한 번 보인다. 알림: "이 기기"와 "받을 알림 · 모든 기기에 적용" 두 묶음. 라벨: 맨 위 새 라벨 입력 줄(Enter로 만든다), 이름을 누르면 그 자리에서 고친다(Enter 저장, Esc 취소), 색과 삭제는 ⋯. 계정: 로그아웃(무엇이 지워지는지 적고 확인), 그 아래 "버전 0.1.0"(줄 이름 "버전", 오른쪽에 값)과 "변경 내용"(`/settings/account/changelog`. 릴리즈 노트를 버전마다 묶어 최신부터 보이고, 폰에서는 "‹ 계정"으로 돌아온다). 러너 줄에는 러너의 버전이 보이고 서버와 다르면 "업데이트 필요"가 붙는다. 봇(목록은 다른 영역처럼 제목 줄 아래 카드에 줄로 놓이고, 스위치로 켜고 끄면 바로 저장된다. 러너마다 카드 하나이고 러너가 둘 이상이면 카드 머리에 러너 이름과 상태를 보인다. 그 러너에 있는데 그 러너의 봇이 쓰지 않는 ADE는 카드 안에 "<ADE> 봇 없음"과 "봇 만들기"로 제안한다(자동으로 만들지 않는다). 줄을 누르면 그 봇의 설정 화면이 열리고 이름, 러너(러너가 둘 이상일 때만 보이고, 열린 실행이 있으면 바꿀 수 없다), ADE, 모델, effort, 역할, 범위, 지시문을 고쳐 저장 버튼 하나로 저장한다. ADE 목록과 모델·effort 목록은 고른 러너가 알린 것이고, 러너를 바꾸면 그 러너에 없는 ADE는 첫 ADE로 바뀐다. 바꾼 것이 있을 때만 켜진다. 새 봇은 `/settings/bots/new` 화면이고 같은 칸에 이름만 채우면 만들어진다(러너는 가장 먼저 등록한 러너가 골라져 있다). 봇 설정의 ⋯ 에서 "복제"하면 같은 값으로 새 봇 화면이 열린다. 삭제는 설정 맨 아래의 "봇 삭제"이고 확인을 묻는다) |

**계정과 프로필** (0.2.0)

- **프로필 전환**: 데스크톱은 사이드바 왼쪽 아래(§10.4), 폰은 머리줄 오른쪽 끝(§10.3). 지금 프로필의 색 점과 프로필 이름이 보인다. 누르면 목록(데스크톱은 위로 열리는 팝오버, 폰은 시트)이 열린다: 프로필마다 한 줄(색 점, 프로필 이름, 아래에 아이디, 지금 프로필은 체크, 다른 프로필은 확인할 것 수), 구분선, "프로필 추가", "로그아웃". 다른 프로필을 누르면 그 탭이 그 프로필로 바뀐다(기기 안 데이터를 바꿔 읽고 동기화 연결을 다시 연다). 프로필이 하나뿐이어도 보인다.
- **프로필 추가**: 같은 탭에 로그인 화면을 "취소"와 함께 연다. 로그인하면 프로필이 더해지고 그 탭이 그 프로필로 바뀐다. 이미 있는 계정이면 그 프로필로 바꾸기만 한다.
- **설정 > 계정**: 묶음 "프로필 · 이 기기"(프로필 이름, 색), 묶음 "계정"(아이디는 값만, 이름, "비밀번호 변경" 창: 지금 비밀번호, 새 비밀번호), 그 아래 로그아웃, 버전, 변경 내용(지금과 같다). 폰의 설정 목록 "계정" 칸의 값은 아이디다.
- **설정 > 계정 관리** (관리자만, `/settings/accounts`): 머리에 "초대 링크 만들기". 카드에 계정마다 한 줄(이름표, 이름, 아이디, 오른쪽에 "관리자" 또는 "사용 중지됨", 나에게는 "(나)"), 그 아래 초대 대기 줄(초대 대기, "6일 뒤 만료 · 한 번만 쓸 수 있습니다", ⋯ 의 "초대 취소"). 계정 줄의 ⋯ 에 "비밀번호 재설정 링크", "사용 중지"(사용 중지된 계정은 "사용 재개"). 관리자 자신의 줄에는 ⋯ 가 없다. 링크는 만들 때 한 번만 창에 보이고 "링크 복사", "완료"가 있다(서버에는 해시만 있어 나중에 다시 보일 수 없다. 그래서 시안의 초대 대기 줄의 "링크 복사"는 두지 않는다). 다른 계정의 프로젝트, 이슈, 봇 수는 보이지 않는다.
- **설정의 다른 영역**: 프로젝트, 봇, 러너, API 토큰, 알림은 모두 지금 프로필 계정의 것이다. API 토큰을 만들 때 대상은 나와 내 봇뿐이다. 라벨은 프로젝트의 것이므로 라벨 영역은 프로젝트마다 카드 하나(카드 머리에 색 점과 프로젝트 이름, 보관한 프로젝트는 빠진다)이고 카드마다 새 라벨 줄이 있다. 이슈에서 라벨을 고르는 목록은 그 이슈의 프로젝트 라벨만 보인다.
- 설정의 영역 묶음은 작업 공간(프로젝트, 봇, 라벨), 실행(러너, API 토큰), 이 기기(알림, 계정)에 관리자에게만 "관리"(계정 관리)가 더해진다.

**프로젝트 멤버** (0.3.0)

- **프로젝트 설정**의 묶음이 멤버 → 내 실행 설정 → 공통 순서가 된다(승인한 시안 "프로젝트 멤버" 단계).
  - 멤버: 멤버마다 한 줄(이름표, 이름, 나에게는 "(나)", 아래에 아이디, 오른쪽에 "소유자" 또는 "멤버"). 소유자에게만 멤버 줄의 ⋯("소유자 넘기기", "내보내기")와 단추 "멤버 추가"가 보인다. "멤버 추가"는 그 자리에 아이디 입력 칸과 "추가"를 연다. 아이디를 정확히 넣어야 한다(계정 목록을 훑을 수 없다). 멤버에게는 맨 아래에 "프로젝트 나가기".
  - 내 실행 설정 · 내 러너에만 적용됩니다: 내 러너마다 저장소 경로 줄(지금의 저장소 묶음), 완료 시, 테스트 명령, 배포 명령, 머지 후 push(머지가 로컬일 때). 멤버마다 자기 값을 저장한다(`run_setting.set`).
  - 공통 · 소유자만 바꿀 수 있습니다: 이름, 키, 색, 기본 브랜치, 머지(로컬 / GitHub PR, 머지 방식, GitHub 저장소). 멤버에게는 잠긴 칸으로 보인다(§10.5의 잠긴 칸). 프로젝트 보관은 소유자에게만 보인다.
- **담당자를 고르는 목록**: 묶음 "멤버"(나를 맨 위에 "(나)"와 함께)와 "내 봇". 다른 멤버의 봇은 목록에 없다.
- **다른 멤버의 봇**: 이슈 목록, 상세, 프로젝트 화면의 담당자 자리에 "봇 이름 · 주인 이름"(예: "sonnet · 민지")으로 보인다. 그 봇의 실행 덩어리는 상태, 요약, PR만 보이고 실행 기록, 터미널 명령 복사, 실행 취소(프로젝트 소유자가 아니면)는 없다. 봇 탭과 사이드바의 실행 수는 내 봇만 센다. 프로젝트 화면의 "실행 중"은 모든 멤버의 봇을 보인다.
- **봇 주인이 시작해야 함**: 담당이 봇이고 할 일인데 시작이 허락되지 않은 이슈(§8.2). 봇 주인에게는 단추 "실행".
- **확인함의 새 종류**: 할당됨(아이콘 user-round-check, "민지 님이 나에게 할당"), 멘션(at-sign, "준호: @seoyeon-work 배포 전에 확인 부탁"처럼 이름과 댓글 한 줄), 프로젝트에 추가됨(folder-plus, 제목 자리에 프로젝트 이름, "민지 님이 프로젝트에 추가"). 항목을 누르면 그 이슈(프로젝트에 추가됨은 그 프로젝트)가 열리고 항목이 처리된다(`notice.resolve`). 폰에서는 어느 쪽으로 밀어도 처리된다. 승인과 수정 요청은 리뷰 요청에만 있다.
- **내 이슈**: 나와 내 봇이 담당인 이슈.

### 10.3 폰

- 하단 탭 네 개: 확인함, 프로젝트, 이슈, 봇. 검색은 머리줄의 버튼이다. 빠른 등록 버튼은 탭 위에 떠 있다.
- 프로필 전환(0.2.0)은 머리줄 오른쪽 끝의 버튼(색 점과 프로필 이름, 높이 32px)이다. 검색 버튼은 그 왼쪽에 둔다. 누르면 아래에서 시트가 올라온다. 하단 탭이 있는 첫 화면들(확인함, 프로젝트, 이슈, 봇)의 머리줄에만 있고, 들어간 화면("‹ 설정" 같은)에는 없다.
- 속성 바꾸기와 빠른 등록은 끌어내릴 수 있는 시트로 한다.
- 이슈 목록 항목은 폰에서 번호와 담당자 이름표만 보인다. 우선순위와 라벨은 이슈를 열어 바꾼다.
- 폰의 버튼과 입력 칸은 높이 36px이고 폭은 글자에 맞춘다. 화면 폭을 채우는 큰 버튼을 쓰지 않는다. 누르는 영역은 주변 여백을 포함해 44px 이상이 되게 한다.
- 터치 기기(`pointer: coarse`)에서는 입력 칸, 글상자, 선택 칸의 글자를 16px로 한다(이미 20px인 제목 칸은 그대로). iOS는 16px보다 작은 칸에 포커스가 가면 화면을 확대한다. 칸의 높이(36px)와 배치는 그대로 두고, 마우스를 쓰는 데스크톱은 달라지지 않는다. 폰 배치는 폭(768px 미만)으로, 글자 크기는 포인터 종류로 가르므로 좁은 데스크톱 창은 폰 배치에 14px을 쓴다.
- 화면 배율은 바뀌지 않는다. 뷰포트에서 확대를 막고(`maximum-scale=1, user-scalable=no`), 누르는 요소에는 `touch-action: manipulation`을 주어 두 번 눌러 확대가 걸리지 않게 한다. 이미지를 크게 보는 화면만 그 안에서 두 손가락으로 모으고 펴기, 두 번 누르기, 확대한 뒤 끌기로 확대해 본다.
- 확인함 항목은 밀어서 처리한다. 오른쪽으로 밀면 승인, 왼쪽으로 밀면 수정 요청(의견 시트가 열린다).
- 이슈 목록 항목은 밀어서 상태를 바꾼다.
- 화면 전환은 View Transitions로 이어 붙인다. 햅틱은 넣지 않는다.

### 10.4 데스크톱

- 왼쪽 사이드바(확인함, 내 이슈, 봇, 검색, 그 아래 프로젝트 목록, 아래쪽에 러너 상태, 맨 아래 프로필 전환), 가운데 목록, 오른쪽 상세. 프로젝트를 누르면 프로젝트 화면이 열린다.
- 프로필 전환(0.2.0)은 사이드바 왼쪽 아래, 러너 상태 줄 아래의 맨 끝 줄이다(사용자 메모, §2.6). 줄 높이는 36px, 색 점, 프로필 이름, 오른쪽에 위아래 화살표(chevrons-up-down). 목록은 위로 열린다. 사이드바의 러너 상태와 프로젝트 목록은 지금 프로필 계정의 것이다.
- 단축키: `C` 새 이슈, `⌘K` 명령 팔레트, `S` 상태, `A` 담당, `P` 우선순위, `J`/`K` 위아래, `Enter` 열기, `Esc` 닫기.

### 10.5 디자인 토큰

승인된 목업은 `docs/design/index.html`이다(2026-12-03 승인). 브라우저로 열어 화면과 기기를 바꿔 가며 본다. 화면이 목업과 다르면 목업을 따른다.

색은 설치한 Solid Glass 테마의 다크 값을 그대로 쓴다. 아래는 자주 쓰는 것과 우리가 더한 것이다. 목업의 `--popover-edge`, `--glass-state`는 비슷하게 넣은 값이므로 테마 원본을 따른다.

| 토큰 | 값 | 쓰는 곳 |
|---|---|---|
| `--background` | `oklch(0.16 0 0)` | 화면 바탕 |
| `--foreground` | `oklch(0.985 0 0)` | 본문 글자 |
| `--muted-foreground` | `oklch(0.72 0 0)` | 보조 글자 |
| `--faint` (더함) | `oklch(0.6 0 0)` | 이슈 번호, 시간, 칸 이름 |
| `--panel` | `oklch(1 0 0 / 4.5%)` | 얇은 유리판: 카드, 목록 |
| `--popover` | `oklch(0.22 0 0 / 96%)` | 두꺼운 판: 시트, 창, 목록 팝오버 |
| `--sidebar` | `oklch(0.11 0 0 / 50%)` | 사이드바 |
| `--primary`, `--primary-foreground` | `oklch(0.94 0 0)`, `oklch(0.18 0 0)` | 잉크 버튼: 승인, 등록, 새 이슈 |
| `--border`, 가는 선 | 흰색 11%, 8% | 테두리, 줄 사이 |
| `--brand` | `oklch(0.78 0.13 166)` | 강조색. 확인 필요 표시, 실행 중 세 점, 확인함 숫자에만 쓴다 |
| `--status-done` | `oklch(0.68 0.15 250)` | 완료 |
| `--status-ask` (더함) | `oklch(0.77 0.15 62)` | 질문, 답변 대기 |
| `--destructive` | `oklch(0.704 0.191 22.216)` | 실패 |
| 프로젝트 색 (더함) | `oklch(0.74 0.1 H)`, H는 프로젝트마다 | 프로젝트 점 (8px 네모) |

| 종류 | 값 |
|---|---|
| 글꼴 | Geist, 한글은 SUIT. 고정폭은 Geist Mono (이슈 번호, 시간, 봇 이름, 명령) |
| 글자 크기 / 줄 높이 | 13/16 메타와 배지, 14/20 본문, 16/24 카드 제목, 20/28 화면과 이슈 제목, 28/36 폰의 큰 제목 |
| 굵기 | 400, 500 |
| 반경 | 6 키캡과 봇 이름표, 8 배지, 10 버튼과 입력 칸, 14 카드와 판, 20 시트와 폰 탭 막대 |
| 높이 | 28 배지, 32 한 줄에 놓인 컨트롤, 36 버튼과 입력 칸, 36 데스크톱 목록 줄, 52 폰 목록 줄, 56 머리줄, 60 폰 탭 막대 |
| 폭 | 사이드바 248 |
| 간격 | 4px의 배수. 카드 안 16, 화면 가장자리는 데스크톱 24와 폰 16, 카드 사이 12 |
| 아이콘 | lucide, 16px, 선 굵기 1.5. 배지 안 14px, 폰 탭 20px |
| 움직임 | 곡선 하나 `cubic-bezier(0.22, 1, 0.36, 1)`, 150ms. 되풀이되는 움직임은 실행 중 세 점뿐 |

잠긴 칸(`disabled`의 선택 칸과 입력 칸)은 모양을 그대로 두고 글자만 `--faint`로 흐리게 한다. 고르는 목록은 선택한 줄이 아니어도 체크 표시 자리를 비워 두어 줄 끝이 한 줄로 맞는다.

상태 표시(16px): 백로그는 점선 원, 할 일은 빈 원, 진행 중은 반을 채운 원, 확인 필요는 가운데 점(강조색), 완료는 채운 원에 체크(파랑), 실패는 X(빨강), 질문은 세로 두 줄(호박색).

사람은 둥근 이름표, 봇은 네모 이름표(고정폭)다. 배지 안에서는 이름표를 쓰지 않고 아이콘과 이름만 쓴다.

### 10.6 화면에 쓰는 말

티켓 본문의 표현과 다르면 이 표를 따른다. 사용자가 목업 2차 검토에서 "자연스럽지 않은 AI 느낌의 문구 전면 개선"을 요청했다.

| 뜻 | 화면에 쓰는 말 |
|---|---|
| 상태 | 백로그, 할 일, 진행 중, 확인 필요, 완료, 취소 |
| 내가 볼 것이 모이는 화면 | 확인함 |
| 확인함 항목의 종류 | 리뷰 요청, 질문, 실패 |
| 봇이 일하고 있음 | 실행 중 |
| 순서를 기다림 | 대기 중. 막는 이슈가 있으면 "선행 이슈 WEB-43" |
| 내 답을 기다림 | 답변 대기 |
| `issue.approve` | 승인 |
| `issue.rework` | 수정 요청 |
| 실패한 실행을 다시 | 재실행 |
| 질문에 답하는 칸 | 답변 입력 |
| 터미널 창이 사람을 기다림 (`mt ask` 답변과 별개) | 터미널에서 확인 필요 |
| 터미널 화면과 키 입력 | 터미널 화면, 위, 아래, Enter, Esc, 터미널 입력, 보내기 |
| 터미널 입력의 전달을 확인하지 못함 | 터미널 입력 전송을 확인하지 못했습니다 |
| 목록 좁히기 | 필터 |
| 합치기 | 머지 |
| 프로젝트의 `merge_via` | 머지: 로컬 / GitHub PR |
| 프로젝트의 `github_repo` | GitHub 저장소 (`acme/web-app`). 러너가 origin에서 읽은 값은 그 이름 그대로 단추로 보인다 |
| 프로젝트의 `merge_method` | 머지 방식: 머지 커밋 / 스쿼시 |
| 실행 기록의 PR 줄 | PR #12 열림: 주소, PR #12에 커밋 추가: 주소, PR #12 찾음: 주소 (범위 deploy 봇), PR #12 CI 실행 중 / CI 통과 / CI 실패, PR #12 머지됨(GitHub에서 합침), PR #12 머지: 머지 커밋 / 스쿼시(러너가 합침) |
| 프로젝트의 `finish` | 완료 시: 리뷰 요청 / 자동 머지 / 자동 배포. 설정의 풀이: "봇이 끝내면 확인함에 올라옵니다. 승인하면 머지합니다.", "테스트 명령이 통과하면 바로 머지합니다.", "머지한 뒤 배포 명령까지 실행합니다." |
| GitHub 검사 | CI 통과, CI 실패, CI 실행 중. 확인함·이슈 상세·프로젝트 화면에는 PR 번호 옆에 "PR #12 · CI 통과"로 보인다. 승인 옆에는 통과하지 않은 것만(CI 실행 중, CI 실패) |
| 봇의 역할 | 워커, 오케스트레이터 |
| 봇의 범위 `commit` / `deploy` | 범위: 커밋까지 / 배포까지. 풀이: 커밋까지는 "구현과 커밋까지 합니다. 나머지는 러너가 합니다.", 배포까지는 "머지와 배포를 봇이 직접 합니다." |
| 봇의 역할 풀이 | 워커는 "맡은 이슈를 직접 작업합니다.", 오케스트레이터는 "이슈를 하위 이슈로 나눠 다른 봇에 맡깁니다." |
| 봇의 켜짐 | 목록의 스위치(이름표 "<봇 이름> 켜짐"). 설정 칸에는 "켜고 끄기는 봇 목록의 스위치로 합니다." |
| 봇 화면의 단추 | 새 봇, 봇 만들기, 저장(바꾼 것이 있을 때만 켜짐), 저장됨, 더 보기(⋯)의 복제, 봇 삭제(확인 창 "봇을 삭제할까요?", 단추 "삭제"). 같은 이름이 있으면 "이미 있는 이름", 봇이 없으면 "대상을 찾을 수 없습니다" |
| 모델을 비워 둔 봇 | "맡길 때 선택". 봇 목록과 봇 설정의 모델·Effort 칸에서 같은 말을 쓴다(이슈에서 담당 봇을 고르는 칸의 빈 선택은 아래 "감지한 모델·effort 목록"의 말 그대로) |
| 감지한 모델·effort 목록 | 검색 목록에 "모델은 실행할 때 선택"(비움. 봇 설정에서는 "맡길 때 선택"), 감지한 값, 검색어를 그대로 쓰는 "직접 입력: <값>". 목록에 없는 값에는 "목록에 없음". 목록은 그 봇의 러너가 감지한 것이다. 러너가 없는 봇은 모든 러너의 목록을 합치고, 그때 러너가 둘 이상이면 값 옆에 러너 이름 |
| 감지 상태 | 목록 아래에 "5분 전 감지", 러너가 꺼져 있으면 "5분 전 감지 · 러너 연결 끊김", 러너가 둘 이상이면 앞에 러너 이름. 감지에 실패하면 "감지 실패"(모델은 입력 칸이 되고 이유가 그 아래에 보인다). 러너 설정 줄에는 "연결됨 · Herdr · ADE 4개 · 모델 40개 · pi 감지 실패", 단추는 "모델 다시 감지"(진행 중에는 "감지 중", 실패하면 토스트 "실패: 모델 감지") |
| 러너에 있는데 봇이 없는 ADE | 설정 > 봇의 그 러너 카드 안에 "Antigravity 봇 없음"과 단추 "봇 만들기". 누르면 ADE 이름으로 그 러너의 워커 봇을 만든다. 그 러너의 봇만 센다 |
| 봇의 러너 | 봇 설정과 새 봇의 칸 "러너"(러너가 둘 이상일 때만). 열린 실행이 있으면 칸이 잠기고 "실행이 끝나지 않은 봇은 러너를 바꿀 수 없습니다". 설정 > 봇과 봇 탭은 러너가 둘 이상이면 러너 이름과 상태("mac 연결됨")를 머리로 봇을 묶는다. 러너 줄에는 그 러너의 봇 이름, 없으면 "봇 없음" |
| 담당자를 고르는 목록 | 러너가 둘 이상이면 봇 이름 옆에 러너 이름(웹은 줄 오른쪽에 흐리게, Mac 앱은 "claude-opus · mac"). 러너가 하나면 이름만 |
| 러너 삭제 확인 | "러너를 삭제할까요?"와 봇이 있으면 "<이름> · 이 러너의 봇 2개도 삭제되고 그 봇의 실행은 취소됩니다", 없으면 "<이름> · 이 러너에서 진행 중인 실행은 실패로 끝납니다", 단추 "삭제" |
| `max_running` | 동시 실행. 설정에서는 "동시 실행 · 한 번에 실행하는 봇 수"(러너 영역, − / +) |
| 담당자가 없음 | 담당자 없음 |
| 빠른 등록의 설명 칸 | 빈 칸에 "설명 추가", 이미지 단추 "이미지 첨부", 등록 단추 "등록"(데스크톱은 옆에 ⌘↵). 담당 봇과 "할 일"을 골랐을 때만 단추 옆에 "할 일로 등록하면 바로 실행됩니다"(승인된 목업의 말) |
| 속성 이름 | 프로젝트, 담당자, 상태, 우선순위, 라벨, 모델, Effort |
| 설정의 알림 켜기 | 묶음 "이 기기": 이 기기에서 알림 받기. 묶음 "받을 알림 · 모든 기기에 적용": 리뷰 요청, 질문, 실패 |
| 알림을 쓸 수 없는 기기 | 이 기기에서는 알림을 쓸 수 없습니다. iPhone은 홈 화면에 추가한 앱에서 켤 수 있습니다. |
| 권한을 거절한 경우 | 알림이 차단되어 있습니다. 브라우저 설정에서 허용해 주세요. |
| 서버에 VAPID 키가 없는 경우 | 서버에 알림이 설정되어 있지 않습니다. |
| 실행 상태 | 대기 중, 시작 중, 실행 중, 답변 대기, 하위 이슈 대기, 확인 대기, 마무리 중(`finishing`), 완료, 실패, 취소 |
| 오케스트레이터가 기다리는 하위 이슈가 진행되지 않을 때 확인함 질문(서버가 씀, §9) | 진행할 수 없는 하위 이슈: 다음 줄부터 "- WEB-43 담당자가 사람". 이유는 확인 대기, 답변 대기, 터미널에서 확인 필요, 실패, 백로그, 담당자 없음, 담당자가 사람, 담당 봇 꺼짐, 실행 취소됨, 선행 이슈 WEB-42 |
| 하위 이슈 나무 | 하위 이슈 2/5, 담당자(하위 이슈의 담당 봇), 실행 중, 선행 이슈 WEB-43, 승인, 수정 요청, 재실행. 상위 실행의 취소 확인에는 "하위 이슈 실행 2개도 함께 취소됩니다"와, 시작 전(할 일)인 하위 이슈가 있으면 "시작 전인 하위 이슈 1개는 백로그로 옮겨집니다". 수정 요청으로 다시 시작한 실행은 "수정 요청 · <의견>" |
| 상위 이슈 타임라인 | 하위 이슈 WEB-43 승인, 하위 이슈 WEB-43 수정 요청: <의견> |
| 실행 기록의 종류 | 시작, 생각, 실행, 질문, 답, 결과, 오류 |
| 머지 뒤 정리 실패(실행 기록, §8.6) | 오류 줄 "워크트리 정리 실패: <이유> · 다시 시도합니다", "브랜치 정리 실패: <이유> · 다시 시도합니다". 다시 정리하면 실행 줄 "워크트리와 브랜치 정리됨" |
| 관계 종류 | 선행(막는 이슈), 후행(막히는 이슈), 관련. 목록과 상세에는 "선행 이슈 WEB-43" |
| 이슈 속성 | 확인자(`reviewer`) |
| 프로젝트 화면의 묶음 | PR, 실행 중 |
| 실행 막대의 단추 | 터미널 명령 복사(누르면 복사됨), 실행 취소 |
| 러너 상태 | 연결됨, 연결 대기(한 번도 붙은 적 없음), 연결 끊김(붙었다가 90초 넘게 조용함), 설치된 ADE 없음, 마지막 연결 5분 전. 설정, 봇 탭, 사이드바가 같은 말을 쓴다. 모델 감지 목록 아래의 "러너 연결 끊김"은 그대로. 사이드바 아래는 러너 하나면 "mac · Herdr 연결됨", 둘에서 셋이면 러너마다 한 줄("mac 연결됨", "server 연결 끊김"), 넷 이상이면 한 줄로 묶어 모두 붙어 있을 때 "러너 4개 연결됨". 하나라도 아니면 가장 나쁜 상태를 센다("러너 4개 연결 끊김 1개", 연결 대기뿐이면 "연결 대기 1개"). 폰의 설정 목록 러너 칸도 둘 이상이면 같은 묶음 말 |
| 러너의 저장소 경로 | 저장소 경로, 폴더 선택, 폴더 검색, 홈 폴더, 상위 폴더, Git, 이 폴더 선택, 경로 직접 입력, 연결 대기 · 경로 직접 입력, 연결 끊김 · 경로 직접 입력, 러너 연결 끊김 · 경로 직접 입력(폴더 목록을 여는 중 끊겼을 때), 불러오는 중, 폴더 목록을 불러올 수 없습니다, 이 폴더는 macOS에서 접근을 허용해야 열 수 있습니다, 검색 결과 없음, 하위 폴더 없음, 일부 폴더만 표시됩니다 |
| 기기 연결 상태 | 다시 연결 중, 오프라인, 전송 대기 3개. 온라인일 때는 아무것도 보이지 않는다. 전송 대기가 있을 때 로그아웃을 누르면 토스트로 "전송 대기 3개", 푸시 구독을 해제하지 못하면 "로그아웃 실패" |
| 취소와 삭제 | 창의 취소는 "취소", 지우는 단추는 "삭제". "지우기", "닫기"(창을 닫는 뜻)는 쓰지 않는다. 항목 만들기는 "프로젝트 만들기", "봇 만들기", "러너 만들기", "토큰 만들기", "라벨 만들기". 만드는 창을 여는 단추는 "새 프로젝트", "새 봇", "러너 추가", "토큰 만들기". 한 번만 보이는 토큰을 다 본 뒤의 단추는 "완료" |
| 설정의 안내 | 이미 있는 이름, 이미 있는 키, 키는 영문 2~5자, 지금만 볼 수 있습니다. 복사해 두세요. 키 칸의 이름은 "키 · 영문 대문자 2~5자". 저장소가 없는 프로젝트: 저장소 연결 필요. 러너가 없을 때: 러너 없음과 단추 "러너 추가". 라벨 영역에 프로젝트가 없을 때: 프로젝트 없음. 새 라벨 칸: 새 라벨 이름을 쓰고 Enter |
| 저장소 경로의 ADE 신뢰 등록(§8.4) | 체크 칸 없이 경로를 저장하면 등록한다. 결과 한 줄: "Claude Code, Codex 폴더 신뢰 등록됨"(등록됨과 이미 신뢰됨을 합친다), "Codex 폴더 신뢰 실패: <이유>"와 단추 "다시 등록", "Antigravity 지원 안 함". 답을 기다릴 때: 폴더 신뢰 등록 중. 경로 삭제는 ⋯ 의 "경로 삭제"이고 확인 창 "저장소 경로를 삭제할까요?"에 "경로를 삭제해도 ADE의 신뢰는 그대로 남습니다."를 보인다 |
| 설정의 영역과 묶음 | 작업 공간, 실행, 이 기기, 관리(관리자만, 0.2.0) / 프로젝트, 봇, 라벨, 러너, API 토큰, 알림, 계정, 계정 관리. 프로젝트 설정의 묶음: 일반, 저장소, 완료 시, 머지. 0.3.0부터: 멤버, 내 실행 설정, 공통. 처음 쓸 때의 목록: 시작하기(러너 연결, 프로젝트 만들기, 저장소 연결, 알림 켜기) |
| 프로젝트 화면에서 그 프로젝트의 설정으로 가는 단추 | 프로젝트 설정 (전체 설정의 "설정"과 구분한다) |
| 프로젝트 보관(`archived_at`) | 프로젝트 보관 · 목록에서 숨깁니다. 이슈는 남습니다. 단추 "보관", 확인 "프로젝트를 보관할까요?". 보관한 것: 보관한 프로젝트 · 목록에서 숨겨져 있습니다. 단추 "복원" |
| 러너 연결 순서 | <이름> 연결: 1 그 기기에 mt 설치(이미 있으면 건너뜁니다.), 2 등록 명령 복사, 3 `mt runner install` 복사. 기다리는 동안 "연결을 기다리는 중입니다. 연결되면 이 줄이 바뀝니다. 토큰은 이 창을 닫으면 다시 볼 수 없습니다.", 연결되면 "연결됨" |
| API 토큰의 용도 | mt login 용, 봇으로 동작. MCP 토큰은 "MCP · <클라이언트 이름>", 읽기 전용이면 뒤에 "읽기 전용". 이름이 없는 기존 토큰은 "MCP"만. 만든 날짜는 "12월 3일 만듦" |
| MCP 읽기 전용 동의 | 이슈를 볼 수 있습니다. (읽기 전용) |
| 로그아웃 | 계정 영역: 로그아웃 · 이 기기에 받아 둔 데이터를 지웁니다. 확인 "로그아웃할까요?"와 "이 기기의 알림 구독, 받아 둔 데이터, 최근 연 이슈 목록을 지웁니다." |
| 버전 | 설정 > 계정: 줄 "버전"과 오른쪽 값 "0.1.0", 그 아래 줄 "변경 내용"(릴리즈 노트 화면의 제목도 같다), 릴리즈마다 "0.1.0"과 날짜("2026년 12월 3일"), 릴리즈가 없으면 "변경 내용 없음". 러너 줄에는 "연결됨 · Herdr · 0.1.0 · 업데이트 필요 · ADE 4개"처럼 러너 버전 뒤에 "업데이트 필요"(서버 버전과 다를 때) |
| 새 버전 안내 | 새 서비스 워커가 기다리거나 서버가 이 화면과 다른 버전이면 하나로 "새 버전이 있습니다."와 단추 "다시 열기". 새 버전을 알 수 있으면 아래에 "0.1.0 → 0.2.0". 버전을 문장에 넣지 않는다(조사가 숫자에 따라 달라진다) |
| 업데이트한 뒤 첫 실행 | 조용한 안내 하나: "업데이트되었습니다." 아래에 "버전 0.2.0", 단추 "변경 내용"과 닫기(12초 뒤 저절로 닫힌다). 그 버전이 처음이 아닌 기기에서만, 한 번만 보인다 |
| 신뢰 등록 실패 이유(러너가 적는 말) | 저장소가 아님, 설정 파일 없음, 설정 파일을 읽지 못함, 설정 파일 형식이 다름, 설정 파일이 잠겨 있음, 설정 파일이 계속 바뀜, 설정 파일 쓰기 실패, 신뢰 안 함으로 설정됨, 경로에 따옴표나 역슬래시가 있음 |
| 거절 사유(서버 영어 문장의 화면 표시) | 확인자만 할 수 있습니다, 값이 올바르지 않습니다, 이미 사용 중인 값입니다, 대상을 찾을 수 없습니다, 저장소 경로는 /로 시작해야 합니다, 동시 실행은 1 이상이어야 합니다, GitHub 저장소를 입력하세요, PR을 여는 중입니다, 하위 이슈는 상위 이슈 담당 봇과 같은 러너의 봇에게만 맡길 수 있습니다, 러너에 ADE 없음: codex, 실행이 끝나지 않은 봇은 러너를 바꿀 수 없습니다. 서버의 `… not found`는 모두 "대상을 찾을 수 없습니다". 표에 없는 사유는 영어 원문을 보이지 않고 "서버가 거절했습니다" (나머지는 `store/model.ts`의 `rejectionText`) |
| 실패 이유(서버가 적는 말) | 완료 보고 없이 터미널이 끝남, 완료 보고 없이 멈춤, 러너가 이 실행을 찾지 못함, 러너에 ADE 없음: pi, 저장소 경로 없음: mac(그 봇의 러너 이름), 러너 삭제됨, 터미널에서 확인 필요(터미널 창 질문), gh 없음: 러너 기기에 gh를 설치하세요 (brew install gh), gh 로그인 필요: 러너 기기에서 gh auth login을 실행하세요, PR을 찾지 못함: mt/lib-22 (push하고 gh pr create를 실행한 뒤 mt done), push 실패: …, PR 열기 실패: …, PR 찾기 실패: …, PR 목록 읽기 실패: …, PR 주소가 올바르지 않음: …, PR 주소를 읽지 못함: …, GitHub 저장소 설정 없음, PR을 머지하지 않고 닫음, 완료 단계 실패: PR 머지 실패: GitHub가 알려 준 이유, 완료 단계 실패: PR #12이 머지되지 않고 닫힘, 배포 준비 실패: …, 브랜치가 이미 있음: mt/lib-22(다른 프로필의 러너가 같은 저장소에 만든 브랜치, §8.4) |
| 로그인 (0.2.0) | 제목 "로그인", 칸 "아이디", "비밀번호", 단추 "로그인". 실패하면 "로그인 실패"(아이디가 없는지, 비밀번호가 틀렸는지, 사용 중지인지 나누지 않는다). 시도 제한에 걸리면 "로그인 시도가 너무 많습니다. 잠시 후 다시 시도하세요." 프로필 추가로 열었으면 "취소" |
| 아이디 정하기 (0.2.0) | 제목 "아이디 정하기", 안내 "로그인할 때 쓰는 아이디입니다. 정한 뒤에는 바꿀 수 없습니다.", 칸 "아이디 · 영문 소문자, 숫자, -", "이름", 단추 "저장" |
| 계정 만들기 (0.2.0) | 제목 "계정 만들기", "<이름> 님이 초대했습니다.", 칸 "아이디 · 영문 소문자, 숫자, -", "이름", "비밀번호 · 8자 이상", 단추 "계정 만들기". 쓴 링크, 만료된 링크, 취소한 링크는 모두 "링크가 만료되었거나 이미 사용되었습니다." |
| 비밀번호 (0.2.0) | 재설정 화면 제목 "비밀번호 재설정", 칸 "새 비밀번호 · 8자 이상", 단추 "비밀번호 변경", 바꾼 뒤 토스트 "비밀번호를 변경했습니다." 설정 > 계정의 줄 "비밀번호 변경"과 창의 칸 "지금 비밀번호", "새 비밀번호 · 8자 이상", 단추 "변경". 지금 비밀번호가 틀리면 "비밀번호가 맞지 않습니다" |
| 프로필 (0.2.0) | 전환 목록: 프로필 이름과 아래 아이디, 다른 프로필의 숫자, "프로필 추가", "로그아웃". 설정 > 계정의 묶음 "프로필 · 이 기기"(칸 "프로필 이름", "색"), 묶음 "계정"(줄 "아이디", "이름", "비밀번호 변경"). 로그아웃 확인의 풀이는 "이 프로필의 알림 구독, 받아 둔 데이터, 최근 연 이슈 목록을 지웁니다." 푸시로 연 탭의 프로필에 로그인해 있지 않으면 로그인 화면 위에 "<아이디>로 로그인하세요" |
| 계정 관리 (0.2.0, 관리자) | 영역 묶음 "관리", 영역 "계정 관리". 단추 "초대 링크 만들기". 줄 "관리자", "사용 중지됨", "(나)". 초대 줄 "초대 대기", "6일 뒤 만료 · 한 번만 쓸 수 있습니다"(하루 안이면 "오늘 만료"), ⋯ 의 "초대 취소". 계정 줄 ⋯ 의 "비밀번호 재설정 링크", "사용 중지", "사용 재개". 링크 창 제목 "초대 링크" / "<아이디> 비밀번호 재설정 링크", 풀이 "7일 동안 한 번만 쓸 수 있습니다. 지금만 볼 수 있습니다. 복사해 두세요." / "1일 동안 한 번만 쓸 수 있습니다. 지금만 볼 수 있습니다. 복사해 두세요.", 단추 "링크 복사"(누르면 "복사됨"), "완료". 사용 중지 확인 "계정을 사용 중지할까요?"와 "<이름> · 로그인, API 토큰, 러너가 모두 막힙니다. 데이터는 남습니다.", 단추 "사용 중지". 목록을 읽지 못하면 "계정을 불러오지 못했습니다"(API 토큰의 "토큰을 불러오지 못했습니다"와 같은 꼴) |
| 프로젝트 멤버 (0.3.0) | 묶음 "멤버", "내 실행 설정"과 옆의 "내 러너에만 적용됩니다", "공통"과 옆의 "소유자만 바꿀 수 있습니다". 역할 "소유자", "멤버". 단추 "멤버 추가", 칸 "아이디", 단추 "추가". 멤버 줄 ⋯ 의 "소유자 넘기기", "내보내기". 멤버의 "프로젝트 나가기". 확인 창: "<이름> 님을 내보낼까요?"와 "이 사람의 봇이 하던 실행은 취소되고, 이 사람과 그 봇이 담당인 이슈는 담당자 없음이 됩니다. 쓴 이슈와 댓글은 남습니다.", 단추 "내보내기" / "프로젝트에서 나갈까요?"와 "내 봇의 실행은 취소되고, 나와 내 봇이 담당인 이슈는 담당자 없음이 됩니다.", 단추 "나가기" / "<이름> 님에게 소유자를 넘길까요?"와 "공통 설정과 멤버 관리는 새 소유자만 할 수 있습니다.", 단추 "넘기기" |
| 담당자 목록과 다른 멤버의 봇 (0.3.0) | 담당자 검색 목록의 묶음 "멤버", "내 봇". 나는 "(나)". 다른 멤버의 봇은 "sonnet · 민지". 시작이 허락되지 않은 봇 이슈는 "봇 주인이 시작해야 함", 봇 주인의 단추 "실행" |
| 확인함의 사람 알림 (0.3.0) | 종류 이름 할당됨, 멘션, 프로젝트에 추가됨. 줄의 둘째 줄: "민지 님이 나에게 할당", "준호: <댓글 한 줄>", "민지 님이 프로젝트에 추가". 설정 > 알림의 "받을 알림" 묶음에 리뷰 요청, 질문, 실패, 할당됨, 멘션, 프로젝트에 추가됨 |
| 거절 사유 (0.2.0, 0.3.0) | `login is already in use` → 이미 있는 아이디, `invalid login` → 아이디는 영문 소문자, 숫자, - 2~31자입니다, `password too short` → 비밀번호는 8자 이상입니다, `account not found` → 계정을 찾을 수 없습니다, `only the project owner can …` → 소유자만 할 수 있습니다, `only the bot's owner can …` → 봇 주인만 할 수 있습니다, `assignee must be a member or your bot` → 멤버나 내 봇에게만 할당할 수 있습니다, `already a member` → 이미 멤버입니다, `the owner cannot leave` → 소유자는 나갈 수 없습니다. 먼저 소유자를 넘기세요, `projects with members merge through GitHub` → 멤버가 있는 프로젝트는 GitHub PR로만 머지합니다. 먼저 GitHub 저장소를 연결하세요, `label belongs to another project` → 다른 프로젝트의 라벨입니다, `bot name is already in use` → 이미 있는 이름, `reviewer must be a member or a member's bot` → 멤버나 멤버의 봇만 확인자가 될 수 있습니다, `only the author can …` → 쓴 사람만 할 수 있습니다, `wrong password` → 비밀번호가 맞지 않습니다, `link is invalid or expired` → 링크가 만료되었거나 이미 사용되었습니다., `too many attempts` → 로그인 시도가 너무 많습니다. 잠시 후 다시 시도하세요., `password too long`(72바이트 초과)과 `invalid name` → 값이 올바르지 않습니다. 프로젝트 키는 지금처럼 "이미 있는 키" |

## 11. 알림

- 웹 푸시(VAPID). 설치한 PWA에서 권한을 받는다. 앱을 열자마자 묻지 않고, 설정에서 "이 기기에서 알림 받기"를 켤 때 묻는다. 거절해도 앱은 그대로 쓴다.
- VAPID 키는 환경 변수 `MT_VAPID_PUBLIC`, `MT_VAPID_PRIVATE`로만 받고(`mt vapid-keys`로 만든다), 푸시 서비스에 알리는 연락처는 `MT_VAPID_SUBJECT`다. 키가 없으면 푸시만 꺼지고 서버는 정상 동작한다.
- 보내는 일: 리뷰 요청, 질문, 실패. 0.3.0부터 할당됨, 멘션, 프로젝트에 추가됨. 설정에서 종류별로 끈다. 켜고 끄는 값은 그 계정의 `settings`의 `push_review`, `push_question`, `push_failed`, `push_assigned`, `push_mention`, `push_added`(true/false, 없으면 켜짐)다.
- **계정마다** (0.2.0): 알림은 확인함 항목을 받는 계정(`notices.account_id`)의 구독에만 간다. 개수(앱 아이콘 숫자)도 그 계정의 열린 항목만 센다. 기기는 로그인한 계정마다 구독한다(브라우저의 endpoint는 하나이므로 서버에 계정마다 한 줄, §6.1). "이 기기에서 알림 받기"는 지금 프로필의 구독을 켜고 끈다.
- **프로필 이름** (0.2.0): 푸시 메시지에 `account`(계정 id)와 `account_name`(표시 이름)을 싣는다. 서비스 워커는 IndexedDB의 프로필 목록(§7.4)에서 그 계정의 프로필 이름을 찾아 제목 앞에 붙인다("업무용 · 리뷰 요청 · WEB-31"). 찾지 못하면 `account_name`을 쓴다. 이 기기에 프로필이 하나뿐이면 붙이지 않는다. 알림을 누르면 `?account=<계정 id>`를 붙여 열어 그 프로필로 연다(§7.4). 앱 아이콘 숫자는 서비스 워커가 계정마다 마지막으로 받은 개수를 IndexedDB에 두고 합한다.
- **사람에게 가는 알림** (0.3.0): 확인함에 새 종류가 생기고 푸시도 같은 길로 간다. 자기 행동은 알리지 않는다.
  - 할당됨(`assigned`): 다른 사람이 나를 담당자로 정했을 때(이슈 만들기 포함). 나의 봇에게 할당한 것은 알리지 않는다(봇의 일은 리뷰 요청으로 온다).
  - 멘션(`mention`): 댓글의 `@아이디`가 그 프로젝트의 멤버일 때. 같은 댓글을 고쳐 새 멘션이 생기면 그 사람에게만 보낸다. `body`에 댓글 한 줄을 담는다.
  - 프로젝트에 추가됨(`added`): `project.member.add`로 추가된 사람에게. `issue_id`는 비고 `project_id`가 있다.
  - 알림 글: 제목줄은 "할당됨 · WEB-30", "멘션 · WEB-22", "프로젝트에 추가됨". 본문은 이슈 제목(추가됨은 프로젝트 이름)과 "민지 님이 나에게 할당" 같은 한 줄.
- 알림 글은 종류와 이슈 번호(제목줄), 이슈 제목과 한 줄 요약(본문)이다. 알림을 누르면 그 이슈가 열린다.
- 서버는 확인함 항목(`notices`)이 새로 생기거나 내용이 바뀔 때 보낸다. 변경 기록을 읽어서 보내므로 항목을 만드는 코드는 푸시를 몰라도 된다. 서버를 켜기 전의 항목은 다시 보내지 않는다.
- 오케스트레이터가 확인하는 하위 이슈의 소식은 사람에게 보내지 않는다.
- 로그아웃하면 웹이 그 기기의 구독을 해제한다(`/api/push/unsubscribe`, 세션이 있을 때만 부를 수 있으므로 로그아웃 요청보다 먼저). 푸시 서비스가 404나 410으로 답하면 그 구독을 지운다. 메시지 수명(TTL)은 하루이고 긴급도는 높음이다.
- 앱 아이콘에는 열린 확인함 항목 수를 띄운다(`navigator.setAppBadge`가 되는 기기에서만). 푸시 메시지에 그 수를 실어 앱이 닫혀 있어도 갱신한다.
- iPhone은 홈 화면에 추가한 PWA에서만 웹 푸시가 된다.

## 12. Mac 앱 (GPUI)

웹이 쓸 만해진 뒤에 만든다. Rust와 GPUI로 만드는 별도 클라이언트다. 웹 화면을 감싸지 않으므로 화면을 다시 만들어야 한다. 그래서 범위를 좁게 잡는다.

- 화면: 확인함, 이슈 목록과 상세(읽기, 상태·담당 바꾸기, 댓글), 빠른 등록. 나머지 설정은 웹에서 한다.
- 메뉴 막대: 확인할 것 수. 누르면 확인함 목록.
- 전역 단축키: 어디서든 빠른 등록 창.
- 시스템 알림: 리뷰 요청, 질문, 실패.
- 러너 내장: 앱이 `mt runner`를 자식 프로세스로 띄우고 지켜본다. 앱을 켜 두면 봇이 돈다.
- 동기화: §7 규약을 Rust로 구현하고 기기 안 SQLite에 둔다.
- 버전: `Cargo.toml`, `Info.plist`의 `CFBundleShortVersionString`, 화면(사이드바 아래 "버전 0.1.0")이 `VERSION`(§19)과 같다. `make mac-check`가 어긋남을 잡는다.

위험: 기본 GPUI에는 메뉴 막대 아이콘과 전역 단축키가 없다는 자료가 있다. 그래서 먼저 검증 티켓에서 되는지 확인한다. 안 되면 macOS API(NSStatusItem 등)를 직접 부른다.

Mac 앱이 나오기 전에는 Safari의 "Dock에 추가"와 launchd로 띄운 `mt runner`를 쓴다.

**프로필은 뒤로 미룬다** (§2.6). 0.2.0과 0.3.0의 Mac 앱은 프로필 하나로 동작한다.

- 앱은 토큰 하나(키체인 또는 `MT_TOKEN`)로 붙고, 그 토큰의 계정 범위(§7.6)만 받는다. 메뉴 막대 숫자와 시스템 알림도 그 계정의 것이다.
- 내장 러너는 러너 프로필 `default`만 띄운다(§8.4). 다른 프로필의 러너는 `mt runner install --profile NAME`으로 띄운다.
- 동기화에서 `resync`와 `resync: true`를 받으면 처음 받기를 다시 한다(§7.7). 이 처리는 서버의 계정별 동기화와 함께 넣는다(MY-84).
- 담당자를 고르는 목록은 내 봇과 멤버만 보인다. 다른 멤버의 봇은 "봇 이름 · 주인 이름"으로 그린다(0.3.0, 서버가 주는 행을 그대로 쓰면 된다).
- 나중에 프로필을 넣을 때의 방향(승인한 시안): 메뉴 막대 숫자는 모든 프로필의 합, 빠른 등록 창에 프로필이 보이고 바꿀 수 있다.

## 13. 인증과 보안

0.1.0까지는 "로그인한 사람은 한 명이고 그 사람이 전부를 가진다"였다. 0.2.0부터 한 서버에 계정이 여럿이다. 지킬 것은 넷이다.

1. 한 계정의 어떤 요청(세션, API 토큰, 실행 토큰, 러너 토큰, MCP 토큰)으로도 다른 계정의 데이터를 읽거나 바꿀 수 없다. 함께 쓰는 프로젝트는 권한 표(§13.3)대로만.
2. 다른 계정의 행동으로 내 러너에서 명령이나 에이전트가 실행되지 않는다(§13.5).
3. 아이디, 프로젝트 키처럼 서버에서 하나뿐인 값은 있는지 없는지가 드러난다. 그 이상은 드러나지 않게 한다(§13.4).
4. 서버를 가진 사람은 DB 파일로 모든 데이터를 볼 수 있다(§13.6).

지금 있는 원칙은 그대로다.

- 웹 세션은 마지막으로 쓴 때부터 30일 동안 유지된다. 쓰는 동안에는 하루에 한 번 기간이 이어진다.
- CLI, 러너, Mac 앱은 API 토큰을 쓴다. 서버에는 해시만 둔다. 설정에서 만들고 지운다. 토큰을 지우거나 실행이 끝나 실행 토큰이 폐기되면 그 토큰으로 열어 둔 동기화 연결도 10초 안에 끊긴다(로그아웃한 세션의 연결은 바로 끊긴다).
- 접속은 내부망과 Tailscale 안에서만. 밖으로 열지 않는다. 다른 사람은 Tailscale 기기 공유로 들어온다(§14).
- MCP 클라이언트는 OAuth로 로그인해 MCP 툴에서만 쓰는 그 계정의 API 토큰을 받는다(§18.3). 이 토큰도 설정의 API 토큰 목록에 보이고 거기서 지운다. 실행 토큰은 MCP에서 쓸 수 없다.
- 러너는 봇 주인의 Mac에서 에이전트를 넓은 권한으로 돌린다. 그래서 이슈를 만들 수 있는 길은 로그인한 계정과 토큰을 가진 봇뿐이어야 한다. 밖에서 이슈를 만드는 연동(§16)을 붙일 때 이 점을 다시 검토한다.
- 봇(API 토큰과 실행 토큰)은 프로젝트(완료 단계, 테스트·배포 명령, 저장소 경로와 ADE 신뢰 등록, GitHub 설정, 0.3.0의 실행 설정과 멤버)와 `settings`를 바꾸지 못하고, 이슈의 확인자(`reviewer_id`)를 정하거나 상위 이슈(`parent_id`)를 바꾸지 못한다. 러너가 셸로 돌릴 명령과 기준 브랜치에 들어갈 것을 정하는 일이기 때문이다. 봇이 만든 하위 이슈의 확인자는 서버가 그 봇으로 정한다(§6.2). 지금 코드가 "사람"을 `mutate.SeedActorID` 하나로 보는 곳(봇 관리, 저장소 경로, 실행 취소, 승인, 확인자 기본값, `humanOnly`, 러너 관리)은 모두 "그 일을 할 수 있는 계정"(§13.3)으로 바꾼다.
- 비밀값은 환경 변수로만 읽는다. 코드, 테스트, 문서에 쓰지 않는다. 계정의 비밀번호는 DB에 bcrypt 해시로 둔다(0.2.0, `MT_PASSWORD_HASH`는 처음 한 번만 옮긴다, §6.4).
- GitHub 인증은 러너 기기의 `gh`에만 있다. 서버와 DB에는 GitHub 토큰이 없다.

### 13.1 계정, 로그인, 세션 (0.2.0)

- **로그인**: `POST /api/login {login, password}` → 200 `{id, login, name, admin}`과 쿠키 `mt_session_<계정 id>`(HttpOnly, Secure, SameSite=Strict, Path=/). 아이디가 없는 첫 계정은 `login`을 비워 보낸다. 아이디가 있는 계정은 아이디 없이 들어올 수 없다. 사용 중지한 계정, 없는 아이디, 틀린 비밀번호는 모두 같은 401이다.
- **어느 계정의 요청인가**: 웹은 계정마다 쿠키가 따로라 요청마다 계정을 밝힌다. 서버는 `X-MT-Account` 헤더 → 쿼리 `account` → (둘 다 없고 세션 쿠키가 하나뿐이면) 그 쿠키 차례로 정하고, 정한 계정의 쿠키(`mt_session_<id>`)로 세션을 찾는다. 밝힌 계정의 쿠키가 없거나 세션이 끝났으면 401이다. Bearer 토큰은 토큰이 계정을 정하므로 이 헤더를 보지 않는다.
- **옛 쿠키**: 0.1.0의 `mt_session`은 그 세션 행의 계정(첫 계정)의 쿠키로 받는다. 만료되거나 로그아웃하면 사라진다. 새로 내주는 쿠키는 늘 `mt_session_<id>`다.
- **세션**: `sessions.account_id`로 계정을 찾는다(지금처럼 "사람 아무나"를 고르지 않는다). 사용 중지한 계정의 세션은 막는다.
- **로그아웃**: `POST /api/logout`(밝힌 계정 하나). 그 계정의 세션과 쿠키만 끝낸다.
- **내 정보**: `GET /api/me` → `{id, login, name, admin, inbox}`(`inbox`는 열린 확인함 항목 수, 아이디를 정하지 않았으면 `login`은 `null`). 세션과 API 토큰 모두 받는다(봇과 실행 토큰이면 봇 주인의 계정). 다른 프로필의 숫자(§7.4)와 `mt profile list`의 아이디에 쓴다.
- **아이디 정하기**: `POST /api/me/login {login, name}` → 200 내 정보. 아이디가 없는 계정만, 한 번만 된다(이미 정했으면 409). `actors` 행이 바뀌므로 변경 기록에 적는다.
- **이름 바꾸기**: 요청 `account.update`(§7.3).
- **비밀번호 바꾸기**: `POST /api/me/password {current, password}` → 204. 지금 비밀번호가 틀리면 403 `wrong password`(시도 제한에 센다). 바꾸면 그 계정의 다른 세션은 모두 끝난다(지금 세션은 남는다).
- **초대**(관리자): `POST /api/accounts/invites` → `{id, url, expires_at}`(`url`은 `/join#<비밀값>`, 한 번만 응답에 있다). `DELETE /api/accounts/invites/{id}`로 취소한다. 받은 사람은 `POST /api/join/check {token}` → `{inviter}`(초대한 관리자의 표시 이름)를 보고 `POST /api/join {token, login, name, password}`로 계정을 만든다. 만들면 201 내 정보와 그 계정의 세션 쿠키를 내준다. 쓸 수 없는 링크(쓴 것, 만료된 것, 취소한 것, 없는 것, 다른 종류의 링크)는 `/api/join*`, `/api/reset*` 모두 같은 404 `link is invalid or expired`다. 계정, 두 봇, 설정, 링크의 `used_at`을 한 트랜잭션에서 쓴다(§6.3).
- **비밀번호 재설정**(관리자): `POST /api/accounts/{id}/reset-link` → `{url, expires_at}`(`/reset#<비밀값>`). 같은 계정의 쓰지 않은 재설정 링크는 새로 만들면 취소된다. 받은 사람은 `POST /api/reset/check {token}` → `{login}`, `POST /api/reset {token, password}` → 204. 사용 중지한 계정의 재설정 링크는 쓸 수 없는 링크와 같다. 바꾸면 그 계정의 모든 세션이 끝난다. 관리자 자신의 비밀번호를 잊으면 서버에서 `scripts/manage.sh password <아이디>`(§14).
- **계정 목록**(관리자): `GET /api/accounts` → `{accounts, invites}`. 계정마다 `{id, login, name, admin, disabled, created_at}`, 쓰지 않았고 만료되지 않은 초대마다 `{id, created_at, expires_at}`. 다른 정보는 없다. 관리자의 요청은 관리자의 세션이나 관리자 자신의 API 토큰이어야 한다(봇·실행 토큰은 403).
- **사용 중지**(관리자): `POST /api/accounts/{id}/disable`, `POST /api/accounts/{id}/enable`. 사용 중지하면 로그인, 세션, API 토큰(MCP 포함), 러너 토큰, 그 계정의 봇의 실행 토큰이 모두 막히고 열려 있던 연결은 10초 안에 끊긴다. 데이터와 멤버 줄은 남는다. 러너가 끊기므로 그 봇의 실행은 대기 중에 머문다. 관리자는 자기를 사용 중지할 수 없다(400). 계정 삭제는 없다(§16).
- **링크의 비밀값**: 32바이트 난수, 서버에는 `MT_SESSION_KEY`로 만든 해시만 둔다(세션, 토큰과 같은 방식). 주소의 `#` 뒤에 두어 서버 로그와 Referer에 남지 않게 한다.
- **봇과 러너의 주인**: 사용 중지와 "새 러너는 주인의 봇만 데려간다"를 위해 `actors.owner_id`, `runners.owner_id`는 MY-82(0.2.0)에서 먼저 생겼다(§6.4 2, 4단계의 칸과 채우기). 권한 검사는 MY-83이다.
- **시도 제한**: 비밀번호를 확인하는 곳(로그인, OAuth 동의, 비밀번호 바꾸기)과 링크를 확인하는 곳(`/api/join*`, `/api/reset*`)이 같은 제한을 쓴다. 실패만 센다. 아이디마다 1분에 5회, 서버 전체에서 1분에 20회. 링크는 아이디가 없으므로 서버 전체만 센다. 프록시 뒤라 주소별로는 세지 않는다(지금과 같은 이유). 넘으면 429.
- 웹 화면이 아닌 이 요청들(로그인, 로그아웃, `me`, 초대, 재설정, 계정 관리)은 지금의 `/api/login`처럼 `internal/auth`의 HTTP 핸들러이고, 쓰는 요청은 같은 출처만 받는다.

### 13.2 토큰과 러너

- **API 토큰**(`/api/tokens`): 목록, 만들기, 지우기 모두 요청한 계정의 것만이다. 만들 수 있는 대상은 그 계정 자신과 그 계정의 봇이다. 지금처럼 사람의 세션이나 사람 토큰만 이 요청을 할 수 있다.
- **실행 토큰**: 그 실행의 봇으로, 봇 주인의 범위에서 행동한다(§8.7). 실행이 끝나면 폐기된다.
- **러너 토큰**: 그 러너 하나로만 행동한다. 서버는 그 러너가 주인의 봇의 실행만 받게 한다(`bots.runner_id`가 주인의 러너이므로. 봇과 러너의 주인이 다르면 시작 조건에 맞지 않는 것으로 보고 대기에 둔다). 러너가 자기 것이 아닌 실행에 대해 보내는 보고는 없는 실행과 같은 `run not found`로 거절한다. 러너는 사람이나 봇으로 행동하지 못한다(지금과 같다).
- **러너 관리**(`POST /api/runners`, `DELETE /api/runners/{id}`, `POST /api/runners/{id}/detect-models`, `GET /api/runners/{id}/directories`): 그 러너의 주인만, 사람의 세션이나 사람 토큰으로.

### 13.3 권한 표

소유자와 멤버가 함께 쓰는 프로젝트(0.3.0)의 권한이다. 0.2.0에서도 같은 검사를 하고, 그때는 프로젝트의 멤버가 소유자뿐이다. "나"는 요청한 계정이다(봇과 실행 토큰이면 봇 주인, 봇에게만 있는 제한은 §13 위). 범위 밖(내 프로젝트가 아님)이면 `… not found`다.

| 할 수 있는 일 | 요청 | 소유자 | 멤버 |
|---|---|---|---|
| 이슈 보기, 만들기, 고치기 | `issue.create`, `issue.update`, `GET/POST/PATCH /api/v1/issues…` | 가능 | 가능 |
| 댓글 | `comment.create`. 고치기와 지우기(`comment.update|delete`)는 쓴 사람(나와 내 봇)만 | 가능 | 가능 |
| 멤버에게 할당 | `issue.create|update`의 `assignee_id`가 그 프로젝트의 멤버 | 가능 | 가능 |
| 내 봇에게 할당 | `assignee_id`가 내 봇 | 가능 | 가능 |
| 다른 멤버의 봇에게 할당 | `assignee_id`가 다른 계정의 봇 → 거절 | 불가 | 불가 |
| 실행 중인 이슈의 담당자 바꾸기, `backlog`·`canceled`로 옮기기, 실행 취소(`run.cancel`) | `issue.update`, `run.cancel` | 가능 | 그 봇의 주인일 때만 |
| 승인, 수정 요청, 답변, 재실행, 터미널 입력 | `issue.approve`, `issue.rework`, `run.answer`, `run.retry`, `POST /api/notices/{id}/terminal-input`, `POST /api/v1/issues/{key}/approve|rework|answer` | 확인자(봇 주인)만 | 확인자(봇 주인)만 |
| 이슈 삭제 | `issue.delete` | 가능 | 내가(나나 내 봇이) 만든 것 |
| 이슈를 다른 프로젝트로 옮기기 | `issue.update`의 `project_id` | 두 프로젝트 모두 멤버일 때 | 두 프로젝트 모두 멤버일 때 |
| 관계 | `relation.create|delete` | 두 이슈를 모두 볼 수 있을 때 | 두 이슈를 모두 볼 수 있을 때 |
| 라벨 만들기, 고치기, 지우기, 붙이기 | `label.*`. 붙이는 라벨은 그 이슈의 프로젝트 것 | 가능 | 가능 |
| 첨부 올리기, 받기 | `POST /api/attachments`, `GET /api/attachments/{id}/file` | 가능 | 가능 |
| 실행 기록 보기 | `GET /api/runs/{id}/events`, `watch` | 내 봇의 실행만 | 내 봇의 실행만 |
| 프로젝트 만들기 | `project.create`(만든 계정이 소유자) | 누구나 | 누구나 |
| 이름, 키, 색, 기본 브랜치, GitHub 저장소, 머지 경로, 머지 방식 | `project.update` | 가능 | 불가 |
| 완료 시, 테스트·배포 명령, 머지 후 push | 0.2.0 `project.update`(소유자뿐), 0.3.0 `run_setting.set` | 자기 것 | 자기 것 |
| 저장소 경로와 신뢰 등록 | `project.repo.set|remove|trust` | 자기 러너의 줄 | 자기 러너의 줄 |
| GitHub 저장소 제안 | `GET /api/projects/{id}/github-origin`(내 러너에게만 묻는다) | 가능 | 불가 |
| 멤버 추가와 내보내기, 소유자 넘기기 | `project.member.add|remove`, `project.transfer` | 가능 | 불가 |
| 나가기 | `project.leave` | 불가(먼저 넘긴다) | 가능 |
| 보관, 복원, 삭제 | `project.archive|unarchive|delete` | 가능 | 불가 |
| 봇 | `bot.create|update|delete`(러너는 내 러너) | 내 봇만 | 내 봇만 |
| 확인함 | `notice.read|resolve` | 받는 계정만 | 받는 계정만 |
| 설정, 이름 | `setting.set`, `account.update` | 자기 것 | 자기 것 |

- 멤버를 추가하면(0.3.0) 아이디로 계정을 찾아 바로 넣는다(수락 절차 없음). 사용 중지한 계정은 찾지 못한다. 추가된 사람의 확인함에 알린다(§11).
- 멤버가 나가거나 내보내지면(0.3.0) 같은 트랜잭션에서: 그 사람의 봇의 끝나지 않은 실행을 취소하고, 그 사람이나 그 사람의 봇이 담당인 이슈를 담당자 없음으로 바꾸고, 확인자가 그 사람이나 그 봇인 이슈의 확인자를 프로젝트 소유자로 바꾼다. 쓴 이슈와 댓글은 이름과 함께 남는다. 그 사람의 `project_repos`, `run_settings` 행은 지운다. 그 계정은 다시 받는다(§7.7).
- 이슈를 다른 프로젝트로 옮기면 그 이슈의 라벨 연결(`issue_labels`)을 지운다. 라벨은 프로젝트의 것이기 때문이다(0.2.0). 다른 프로젝트의 라벨은 붙일 수 없다.
- 소유자 넘기기는 멤버에게만 된다. `projects.owner_id`와 두 멤버 줄의 역할을 함께 바꾼다.

### 13.4 계정 사이에서 드러나는 것

- 아이디: 계정 만들기와 멤버 추가에서 "이미 있는 아이디", "계정을 찾을 수 없습니다"로 있는지가 드러난다. 목록이나 앞부분 검색은 없다(아이디를 정확히 넣어야 한다).
- 프로젝트 키: "이미 있는 키"로 있는지가 드러난다. 어느 계정의 것인지, 이름이 무엇인지는 드러나지 않는다.
- 행의 id: 기기가 만드는 UUIDv7이라, 다른 계정의 행과 같은 id로 만들면 "이미 사용 중인 값입니다"(`id or unique field is already in use`, 첨부는 409)로 그 id가 있는지가 드러난다. id를 이미 알아야 하므로 받아들인다. 다른 계정의 행을 가리키는 그 밖의 요청은 모두 없는 행과 같은 답이다.
- 같은 프로젝트의 멤버에게는 서로의 표시 이름, 아이디, 봇의 이름이 보인다(§7.6). 다른 정보(봇의 지시문과 러너, 실행 기록, 터미널, 저장소 경로, 실행 설정, 확인함, 설정, 토큰, 다른 프로젝트)는 보이지 않는다.
- 관리자는 계정 목록(이름, 아이디, 관리자 여부, 사용 중지 여부, 만든 날)과 초대를 본다. 그 밖의 데이터는 화면과 API에서 볼 수 없다.

### 13.5 다른 계정의 행동으로 내 러너에서 실행되지 않게

러너는 서버의 메시지를 받아 명령을 돌린다. 내 러너에 가는 메시지는 아래 요청에서만 생기고, 그 요청은 모두 나(내 세션, 내 토큰, 내 봇의 토큰)만 할 수 있다. 다른 계정의 요청으로는 생기지 않는다.

| 러너 메시지 | 생기게 하는 것 | 누구 |
|---|---|---|
| `start` | 시작 규칙(§8.2). 담당이 내 봇이고 `run_by`가 나(0.3.0) | 내 봇에게 할당은 나만, 시작 허락은 나만 |
| `deliver` | 내 봇의 질문에 한 답(`run.answer`), 수정 요청 의견(`issue.rework`), 내 오케스트레이터의 하위 이슈 소식 | 확인자(나), 내 봇 |
| `terminal_input` | `POST /api/notices/{id}/terminal-input` | 그 알림을 받은 나, 사람 세션으로만 |
| `approve`, `finish`, `open_pr` | 승인(`issue.approve`), 완료 단계(내 실행 설정의 `finish`) | 확인자(나) |
| `trust` | `project.repo.set|trust`(내 러너의 줄) | 나 |
| `detect`, `directories`, `remote` | 모델 다시 감지, 폴더 목록, GitHub 저장소 제안 | 나(러너 주인) |
| `cancel`, `remove`, `cleanup`, `watch_prs` | 실행 취소, 정리, PR 따라가기. 명령을 새로 돌리지 않는다. 취소는 프로젝트 소유자도 할 수 있다 | 나, 프로젝트 소유자(취소만), 서버 |

- 러너가 셸로 돌리는 명령(`test_cmd`, `deploy_cmd`)과 경로(저장소 경로)와 push 여부는 봇 주인의 값에서만 온다(0.2.0은 프로젝트에 소유자뿐이고, 0.3.0부터 `run_settings`, §8.6).
- 공통 설정의 기본 브랜치와 GitHub 저장소는 소유자가 정하지만 셸 명령이 아니다. 러너는 그 기기의 저장소에 이미 있는 원격으로만 push한다(§8.8).
- 이슈의 제목, 설명, 댓글은 다른 멤버가 쓸 수 있다. 첫 메시지에 글마다 쓴 사람을 적고(§8.7), 실행은 봇 주인의 행동으로만 시작한다(§8.2).
- 오케스트레이터(내 봇)는 내 봇에게만 하위 이슈를 맡긴다(§9). 확인자가 봇인 하위 이슈에 끼어드는 사람은 그 봇의 주인뿐이다.

### 13.6 서버를 가진 사람

- 서버의 DB 파일(`/data/my-ticket.db`)과 백업에는 모든 계정의 데이터(이슈, 댓글, 실행 기록, 확인함, 봇의 지시문)가 그대로 있다. 서버를 가진 사람은 볼 수 있다. 비밀번호와 토큰은 해시만 있다. 푸시 구독의 endpoint와 키는 그대로 있다(§6.1).
- 회사 일을 남의 홈 서버에 두어도 되는지는 그 회사의 규정에 달렸다. README의 배포 절에 이 사실을 적는다.

## 14. 배포

- 이미지 하나, `/data` 볼륨 하나(SQLite, 첨부 파일, 백업).
- 홈 서버에서 rootless podman과 systemd 사용자 유닛으로 돌린다. Tailscale HTTPS로 연다(PWA와 웹 푸시에 HTTPS가 필요하다).
- 매일 한 번 `VACUUM INTO`로 `/data/backups`에 백업하고 7개를 남긴다.
- 이미지는 `VERSION` 빌드 인자(`scripts/version.sh`의 값)를 받아 서버와 `mt`에 넣고 `org.opencontainers.image.version` 라벨을 단다. `make docker`와 `scripts/manage.sh build`가 넘기고, 인자 없이 빌드하면 `VERSION` 파일의 번호만 들어간다(라벨은 비어 있다).
- 환경 변수: `MT_SESSION_KEY`, `MT_VAPID_PUBLIC`, `MT_VAPID_PRIVATE`, `MT_DATA_DIR`, `MT_ADDR`, `MT_PUBLIC_URL`(선택, §18.3), `MT_PASSWORD_HASH`(0.2.0부터는 첫 계정의 비밀번호가 DB에 없을 때만 읽는다. `compose.yaml`에서도 선택 값이다).

**비밀번호** (0.2.0)

- 비밀번호는 환경 변수에서 DB로 옮겨진다. 0.1.0에서 올리면 새 버전이 처음 뜰 때 `MT_PASSWORD_HASH`를 첫 계정의 비밀번호로 옮긴다(§6.4). 그 뒤로는 `.env`에서 지워도 된다. 서버는 남아 있으면 경고만 한다.
- 새로 설치할 때는 지금처럼 `scripts/manage.sh password`(아이디 없이)로 `.env`에 `MT_PASSWORD_HASH`를 쓰고 띄운다. 첫 계정이 그 비밀번호를 받는다.
- `scripts/manage.sh password <아이디>`: 표준 입력에서 비밀번호를 읽어 그 계정의 비밀번호를 DB에서 바꾼다. 돌고 있는 컨테이너 안에서 `my-ticket password <아이디>`를 부른다(서버 바이너리의 새 명령, 표준 입력에서 읽고 bcrypt 해시를 DB에 쓰며 그 계정의 세션을 모두 끝낸다). 관리자가 자기 비밀번호를 잊었을 때 쓴다. 다른 계정은 재설정 링크로 한다(§13.1). 사용 중지된 계정이나 없는 아이디면 실패한다.

**다른 사람의 접속** (0.2.0)

- 서버는 인터넷에 열지 않는다(§13). 다른 사람(팀원, 또는 다른 Tailscale 계정을 쓰는 나)은 Tailscale의 기기 공유로 서버 기기 하나만 받는다. 관리 콘솔의 Machines에서 서버 기기의 Share로 초대 링크를 만들어 보낸다. 받은 사람의 tailnet에는 그 기기만 보이고 내 다른 기기는 보이지 않는다.
- 받은 사람은 그 기기의 Tailscale 주소(HTTPS)로 my-ticket을 연다. 그다음 관리자가 보낸 my-ticket 초대 링크(§13.1)로 계정을 만든다. 두 링크는 따로다.
- README의 배포 절에 이 순서와 §13.6을 적는다.

## 15. 마일스톤

순서는 "얇은 트래커 → 봇 실행 → 다듬기"다. M2가 끝나면 남은 티켓을 my-ticket으로 옮겨 이 앱의 봇에게 맡긴다.

| | 이름 | 끝났을 때 되는 것 |
|---|---|---|
| M0 | 기반 | 저장소가 서고, 화면 목업이 승인되고, DB 틀이 있다 |
| M1 | 얇은 트래커 | 폰과 PC에서 이슈를 만들고 고치고 댓글을 단다. 기기 사이에 바로 동기화된다. 홈 서버에 올라가 있다 |
| M2 | 봇 실행 | 이슈에 `claude-opus`를 할당하면 Mac에서 구현하고, 확인함에서 승인하면 합쳐진다 |
| M2b | GitHub 연동 | 프로젝트를 GitHub 저장소에 연결하면 봇의 결과가 PR로 올라가고, 승인하면 PR이 합쳐진다 |
| M3 | 분배 | `orchestrator`를 할당하면 하위 이슈로 나눠 진행한다 |
| M4 | 폰과 다듬기 | PWA 설치, 오프라인, 밀어서 처리, 푸시 알림, 단축키, 검색 |
| M5 | Mac 앱 | GPUI 앱: 메뉴 막대, 전역 단축키, 알림, 러너 내장 |
| M6 | 계정과 프로필 (0.2.0) | 한 서버에 계정이 여럿이고 각자 자기 프로젝트, 봇, 러너, 확인함만 본다. 웹, `mt`, 러너에서 업무용과 개인용 프로필을 바꿔 가며 쓴다 |
| M7 | 팀 (0.3.0) | 프로젝트에 다른 계정을 멤버로 넣어 이슈를 같이 다룬다. 봇은 각자 자기 것만 쓰고, 실행은 봇 주인의 행동으로만 시작한다 |

M6과 M7의 티켓:

| 티켓 | 마일스톤 | 내용 | 주로 보는 절 |
|---|---|---|---|
| MY-81 | M6 | 이 확장을 SPEC에 반영 | 전체 |
| MY-82 | M6 | 계정, 로그인, 아이디 정하기, 초대와 재설정 링크, 계정 관리 화면, 사용 중지, 기존 DB 이전과 비밀번호 옮기기 | §6.1~6.4, §13.1, §14 |
| MY-83 | M6 | 소유: 프로젝트, 멤버 표, 봇, 러너, 토큰, 설정, 확인함을 계정에 묶고 요청과 REST에서 검사. 동시 실행 수를 계정마다. 프로젝트별 라벨과 이전 | §6, §6.4, §8.2, §8.4, §10.2, §13.2~13.5 |
| MY-84 | M6 | 동기화를 계정별로: 변경 기록의 범위, 거르기, `runs` 칸 줄이기, 다시 받기(Mac 앱 포함) | §7.1, §7.2, §7.6, §7.7 |
| MY-85 | M6 | 웹 프로필: 계정별 쿠키와 기기 안 데이터, 프로필 전환, 프로필 추가, 계정 설정, 계정별 푸시 | §7.4, §10.2~10.4, §10.6, §11 |
| MY-86 | M6 | `mt` 프로필과 폴더 규칙, 에이전트 스킬 (끝남) | §8.7 |
| MY-87 | M6 | 프로필별 러너와 `[env]`, 터미널 레이블, 워크트리 찾기 | §8.4, §8.7 |
| MY-88 | M6 | 0.2.0 확인: 계정 둘과 러너 둘로 전체 흐름, 계정 사이 권한 점검, 0.1.0 DB 이전 | §6.4, §7.6, §13 |
| MY-89 | M7 | 프로젝트 멤버와 권한, 멤버 화면, 나가기와 내보내기, 소유자 넘기기 | §7.7, §10.2, §13.3 |
| MY-90 | M7 | 프로젝트 설정 나누기(공통, 내 실행 설정) | §6.4, §8.6, §8.8, §10.2 |
| MY-91 | M7 | 봇 규칙: 내 봇만 할당, 봇 주인의 행동으로만 시작, 확인자, 다른 멤버의 봇 표시, 첫 메시지의 쓴 사람 | §6.2, §7.6, §8.2, §8.7, §9 |
| MY-92 | M7 | 사람에게 가는 알림(할당됨, 멘션, 프로젝트에 추가됨)과 종류별 끄기 | §6.4, §10.2, §11 |
| MY-93 | M7 | 계정 둘과 러너 둘로 전체 흐름 확인, 권한 점검 | §13 |

## 16. 보류한 것

지금은 만들지 않는다. 구조만 막지 않게 둔다.

- Discord 알림과 등록, Hermes 연동, 나가는 웹훅
- GitHub 이슈와의 동기화(가져오기, 양방향), GitHub 리뷰 댓글 가져오기
- Linear 티켓 가져오기
- Paseo, Hermes 어댑터(실행 도구 추가)와 홈 서버에서 도는 러너
- 실행 시간 제한, 자동 재시도, 하루 실행 횟수 제한
- 마감일, 사이클, 프로젝트 문서, 저장한 필터, 이슈 템플릿
- 상태 이름 바꾸기, 밝은 테마, 목록 손으로 순서 바꾸기
- 햅틱
- 팀이라는 묶음(여러 프로젝트에 같은 사람들을 한 번에 넣기). 지금은 프로젝트마다 멤버를 넣는다
- 보기 전용 역할(이슈를 보고 댓글만 다는 멤버)
- 이메일(로그인, 초대, 재설정, 알림 메일). 링크는 직접 전달한다
- Mac 앱의 프로필(여러 계정, 메뉴 막대 숫자 합치기, 빠른 등록의 프로필 고르기). 그동안 프로필 하나로 동작한다(§12)
- 계정 삭제. 사용 중지만 있다
- 공개 가입, SSO, 조직 단위 권한, 게스트 링크

## 17. 비기능 요구

- 화면 전환과 목록 표시는 네트워크를 기다리지 않는다.
- 서버를 다시 띄워도 실행과 대기열이 이어진다. 상태는 전부 DB에 있다.
- 러너와 서버의 연결이 끊겨도 돌던 에이전트는 계속 돈다.
- `make lint`와 `make test`가 통과해야 티켓을 끝낼 수 있다.
- Go: gofmt, 에러는 감싸서 반환, context 전파. TS: strict, any 금지.

## 18. MCP

다른 AI 도구(Claude Code, claude.ai 등)가 my-ticket을 MCP 서버로 연결해 이슈를 보고, 만들고, 확인함을 처리한다. Streamable HTTP 엔드포인트 하나에 OAuth 2.1과 동적 클라이언트 등록으로 로그인하고, 읽기 전용 엔드포인트를 따로 둔다.

### 18.1 엔드포인트

| 경로 | 내용 |
|---|---|
| `/mcp` | 읽기와 쓰기 툴. 읽기 전용 토큰은 403(`WWW-Authenticate: Bearer error="insufficient_scope"`)으로 거절한다 |
| `/mcp/readonly` | 읽기 툴만. 읽기 전용 토큰과 기존 쓰기 가능 토큰 모두 받는다 |

- Streamable HTTP, 상태 없는(stateless) 모드, JSON 응답. 서버를 다시 띄워도 클라이언트 연결이 깨지지 않는다.
- 툴은 DB를 직접 건드리지 않는다. 같은 프로세스 안에서 호출자의 토큰으로 REST API(`/api/v1`, `/api/sync/bootstrap`, `/api/me`)를 부른다. 처음 받기가 계정으로 걸러지기 전(MY-84)에는 `list_projects`, `list_bots`, `list_inbox`가 `/api/me`의 계정으로 직접 거른다. 그래서 검증, 행동 주체, 확인자 규칙이 웹, REST, `mt`와 같다(§7.3).
- 패키지는 `server/internal/mcpserver`, SDK는 `github.com/modelcontextprotocol/go-sdk`.

### 18.2 툴

이슈는 키(`LIB-22`), 프로젝트는 키, 담당자는 이름으로 가리킨다(봇은 요청한 계정의 봇 이름, 사람은 아이디, §8.7). 만들기와 고치기는 `save_issue` 하나다. 툴은 토큰의 계정 범위(§7.6)와 권한 표(§13.3)를 그대로 따른다. 툴이 REST를 부르기 때문이다.

| 툴 | 읽기 전용 | 하는 일 |
|---|---|---|
| `list_issues` | 예 | 목록. 프로젝트, 상태, 담당자, 상위 이슈로 거른다 |
| `get_issue` | 예 | 이슈, 댓글, 하위 이슈, 관계 |
| `list_projects` | 예 | 프로젝트와 키 |
| `list_bots` | 예 | 할당할 수 있는 봇(요청한 계정의 봇)과 각 봇의 러너(`runner`) |
| `list_inbox` | 예 | 그 계정의 확인함의 열린 항목(리뷰 요청, 질문, 실패. 0.3.0부터 할당됨, 멘션, 프로젝트에 추가됨) |
| `save_issue` | | `key`가 없으면 만들고(프로젝트, 제목 필수), 있으면 바뀐 칸만 고친다. 담당자와 상위 이슈는 빈 문자열로 비운다 |
| `create_comment` | | 댓글 |
| `approve_issue` | | 승인. 봇의 브랜치가 머지된다 |
| `request_rework` | | 수정 요청 |
| `answer_question` | | 봇의 질문에 답 |

- 봇을 할당하고 '할 일'로 두면 실행이 시작된다(§8.2). 서버 안내문(instructions)과 툴 설명에 "요청받았을 때만"이라고 적는다.
- 오류는 툴 결과의 오류(`isError`)로 돌려주고, REST의 상태 코드와 사유를 그대로 싣는다.

### 18.3 인증

- **Bearer 토큰**: 설정에서 만든 API 토큰을 `Authorization: Bearer`로 넘긴다. 실행 토큰은 거절한다(실행의 워크트리에서만 쓰는 토큰이다, §8.7).
- **OAuth 2.1**: 토큰 없이 부르면 401과 `WWW-Authenticate: Bearer resource_metadata="…"`로 답한다. 클라이언트는 다음을 차례로 쓴다.
  - `/.well-known/oauth-protected-resource[/mcp[/readonly]]` (RFC 9728)
  - `/.well-known/oauth-authorization-server` (RFC 8414)
  - `/oauth/register` 동적 클라이언트 등록(RFC 7591). 공개 클라이언트(`token_endpoint_auth_method: none`)만 받는다. 리다이렉트 주소는 https, 또는 루프백의 http만 된다.
  - `/oauth/authorize` 동의 화면. 읽기 전용 연결은 "이슈를 볼 수 있습니다. (읽기 전용)"으로 안내한다. 0.2.0부터 아이디와 비밀번호를 넣고 "허용"을 누른다(칸 이름 "아이디", "비밀번호". 아이디가 없는 첫 계정은 아이디 칸을 비운다). 로그인 시도 제한은 웹 로그인과 같이 센다(§13.1). 사용 중지한 계정은 거절한다. 인가 코드에 그 계정을 적는다.
  - `/oauth/token` PKCE(S256) 필수. 동의 화면에서 로그인한 계정의 API 토큰을 돌려준다(지금처럼 "첫 사람"을 고르지 않는다). `resource`(RFC 8707)가 `/mcp/readonly`의 전체 주소면 `scope = 'mcp:read'`, `/mcp`의 전체 주소거나 없으면 `scope = 'mcp'`다. 토큰 요청에서 `resource`를 생략하면 인가 코드에 저장한 값을 쓴다. 토큰 요청에 `resource`가 있으면 인가 요청과 같은 값 하나만 받는다. 빈 값이나 중복, 인가 요청에 없던 값은 거절한다. 토큰은 만료되지 않고, 갱신 토큰은 없다. 설정에서 지우면 끊긴다.
- **MCP 토큰의 계정**: 토큰은 동의한 계정의 것이고, 툴은 그 계정이 웹과 `mt`에서 할 수 있는 것만 한다(§13.3). 그 계정의 설정 > API 토큰에 보이고, 계정을 사용 중지하면 막힌다. 0.1.0에서 받은 MCP 토큰은 첫 계정의 것이다(§6.4).
- **MCP 토큰의 범위**: 두 범위 모두 MCP 툴이 프로세스 안에서 부르는 호출에서만 통한다. `/api`를 직접 부르면 401이다. `mcp:read`는 프로세스 안에서도 GET만 할 수 있다. 연결한 서비스가 툴 밖의 일(프로젝트의 테스트·배포 명령, 설정, 토큰, 러너)을 하지 못하게 하려는 것이다. 러너는 프로젝트의 명령을 셸로 돌리기 때문이다(§13).
- 클라이언트는 저장하지 않는다. 클라이언트 ID에 리다이렉트 주소, 등록 이름과 MAC(`MT_SESSION_KEY`)이 들어 있어 등록이 DB를 늘리지 않는다. 이름은 제어 문자를 빼고 최대 60자로 적는다. 이름이 없으면 선택한 리다이렉트 주소의 호스트를 쓴다. 동의 화면에 이름과 호스트를 함께 보이고 토큰 목록에는 이름과 범위를 보인다. 기존 토큰은 이름 없이 쓰기 가능 범위를 유지한다. 인가 코드는 메모리에 1분 둔다.
- 발급자와 리소스 주소는 요청의 Host와 `X-Forwarded-Proto`로 만든다. Tailscale Serve, Funnel, Caddy 뒤에서 그대로 맞다. 다르게 보일 때만 `MT_PUBLIC_URL`(예: `https://ticket.example.ts.net`)로 고정한다.
- 서버는 프록시 뒤 루프백에서 요청을 받으므로 SDK의 localhost DNS 리바인딩 차단을 끈다. 모든 요청에 Bearer 토큰이 필요해서 브라우저가 대신 보내는 자격으로는 들어올 수 없다.
- 동의 화면은 `Referrer-Policy: same-origin`이다. `no-referrer`면 브라우저가 폼의 Origin을 `null`로 보내 같은 출처 검사에 걸린다. `form-action`에는 등록된 리다이렉트 출처를 더한다. 브라우저가 폼 뒤의 리다이렉트에도 이 규칙을 적용하기 때문이다.

### 18.4 연결

| 클라이언트 | 주소 |
|---|---|
| 같은 기기·tailnet 안 (Claude Code 등) | `https://<tailnet 이름>/mcp` 또는 `http://127.0.0.1:<포트>/mcp` |
| 클라우드에서 호출하는 서비스 (claude.ai 커넥터 등) | 인터넷에서 닿는 주소가 필요하다 |

- 예: `claude mcp add --transport http my-ticket https://<tailnet 이름>/mcp` 뒤 `/mcp`에서 로그인한다.
- claude.ai 커넥터는 Anthropic 서버가 호출하므로 tailnet 안의 주소로는 닿지 않는다. 쓰려면 Tailscale Funnel 등으로 밖에 열어야 한다. 그러면 로그인 화면과 API가 인터넷에 노출되므로 §13의 원칙에서 벗어난다. 기본 배포는 열지 않고, 열지는 쓰는 사람이 정한다. 열 때는 강한 비밀번호를 쓰고, 다 쓰면 닫는다.

## 19. 버전과 릴리즈

서버, `mt`(CLI와 러너), 웹, Mac 앱은 같은 버전 하나를 쓴다.

### 19.1 버전

- 저장소 맨 위 `VERSION`에 `0.1.0` 같은 세 자리 번호를 적는다. 번호를 쓰는 곳은 여기가 하나이고, 나머지(`mac/Cargo.toml`, `mac/Cargo.lock`, `mac/Info.plist`)는 같은 값으로 맞춘다. `scripts/version.sh check`가 어긋남을 잡고 `make mac-check`와 `make release`가 부른다.
- 빌드가 보여 주는 버전은 `scripts/version.sh`가 정한다. HEAD가 그 버전의 태그(`v0.1.0`)가 가리키는 커밋이면 `0.1.0`, 아니면 `0.1.0+abc1234`(커밋 7자리)다. git 정보가 없으면(tarball, Docker 빌드 문맥) 번호만 쓴다.
- 들어가는 곳: Go는 `-ldflags -X`로 `internal/version`에(`make`, Dockerfile. 패키지 전역은 이 변수 하나이고 나머지 코드는 값을 인자로 받는다), 웹은 Vite `define`(`MT_VERSION`, 없으면 스크립트), Mac 앱은 컴파일 때의 `MT_VERSION`이다. Docker는 빌드 인자 `VERSION`이다.
- 보이는 곳:
  - `my-ticket --version`, `mt --version`: `my-ticket 0.1.0+abc1234`.
  - `GET /api/health`: `{"status":"ok","version":"0.1.0","commit":"abc1234"}`(`commit`은 릴리즈 커밋이면 없다). OpenAPI와 MCP `serverInfo`도 같은 버전이다.
  - 러너: `hello`의 `version`이 `runners.version`에 적힌다. 빌드한 `mt`의 버전이다(꺼져 있어도 마지막 값이 남는다).
  - 웹: 설정 > 계정(§10.2). Mac 앱: 사이드바.
- 비교는 문자열 전체로 한다. 러너나 웹이 서버와 같은 번호라도 커밋이 다르면 다른 빌드이고, 새 기능이 조용히 안 되는 일은 이런 차이에서 났다. 러너가 버전을 알리지 않았거나 서버 버전을 아직 모르면 아무것도 보이지 않는다.
- 웹은 `/api/health`를 시작할 때, 동기화 연결이 다시 붙을 때(배포하면 서버가 다시 뜬다), 앱이 다시 앞으로 올 때 읽는다. 서버 버전이 이 화면의 버전과 다르면 서비스 워커 갱신 안내와 겹치지 않게 하나의 안내("새 버전이 있습니다.", §10.6)로 보이고, 다시 열 때 서비스 워커가 새 화면을 아직 못 받았으면 그 워커와 캐시를 지우고 다시 불러온다(저장한 데이터는 그대로).
- 업데이트한 뒤 첫 실행의 안내는 기기에 저장한 "마지막으로 본 버전"(`localStorage` `mt.seenVersion`, 번호만)으로 정한다. 저장한 값이 없으면(새로 쓰는 기기) 알리지 않고 지금 버전을 적어 둔다. 더 높은 번호로 바뀌었고 그 번호의 릴리즈 노트가 있을 때만 알린다. 커밋만 다른 빌드는 알리지 않는다.

### 19.2 릴리즈 노트

- `CHANGELOG.md`가 릴리즈 노트다. 쓰는 사람에게 보이는 변화만 한국어로 짧게 적고 커밋을 나열하지 않는다.
- 형식: 맨 위 `## 다음 버전`(다음 릴리즈에 들어갈 것을 모으는 칸), 그 아래 `## 0.1.0 (2026-12-03)`처럼 버전마다 한 칸이고 안에서 `### 추가`, `### 변경`, `### 수정`으로 나눈다. 비는 소제목은 릴리즈할 때 지운다.
- 쓰는 사람에게 보이는 변화를 만들면 그 티켓이 `다음 버전` 칸에 한 줄을 적는다(`AGENTS.md`).
- 웹은 빌드할 때 `CHANGELOG.md`를 넣고(Vite `define`, Docker는 `COPY`) 설정 > 계정 > 변경 내용에서 버전 칸마다 마크다운으로 보인다. `다음 버전` 칸은 보이지 않는다.

### 19.3 릴리즈 명령

- 릴리즈는 `VERSION`과 `CHANGELOG.md`를 고치고(`다음 버전` 칸 이름을 새 버전으로 바꾸고 빈 `다음 버전` 칸을 새로 둔다. Mac 앱 파일도 같이) 커밋한 뒤 `make release`로 `v<VERSION>` 태그를 다는 일이다.
- `make release`(`scripts/release.sh`)는 다음이 모두 맞을 때만 태그를 단다: `VERSION`과 `CHANGELOG.md`의 맨 위 버전이 같다, 그 버전의 칸에 소제목 말고 내용이 있다, Mac 앱의 버전이 같다, 작업 트리가 깨끗하다(추적하지 않는 파일 포함), 태그가 아직 없다, `make check`가 통과한다(그 뒤에도 트리가 깨끗하다). 하나라도 틀리면 이유를 말하고 아무것도 만들지 않는다. 검사 명령은 `RELEASE_CHECK`로 바꿀 수 있다(시험용).
- 태그 push와 GitHub 릴리즈는 `make release PUBLISH=1`일 때만 한다: 태그를 `origin`(`RELEASE_REMOTE`)에 push하고 `gh release create v<VERSION> --notes-file`로 그 버전 칸을 본문으로 올린다. 원격에 같은 태그가 있으면 태그를 달기 전에 거절한다. `scripts/release.sh notes [버전]`은 그 칸만 출력한다.
- 시험: `scripts/release_test.sh`(`make test`가 부른다)가 임시 저장소, 임시 bare 원격, `gh` 대역으로 위 거절과 PUBLISH를 확인한다. 이 저장소의 태그와 원격은 건드리지 않는다.

### 19.4 0.2.0과 0.3.0에 들어가는 것

확장 기획(§2.6)을 두 번에 나눠 낸다. `VERSION`과 태그는 오케스트레이터가 올리고, 티켓은 `CHANGELOG.md`의 "다음 버전"에만 적는다.

| 버전 | 마일스톤 | 들어가는 것 |
|---|---|---|
| 0.2.0 | M6 계정과 프로필 (MY-81~MY-88) | 계정과 로그인(아이디), 초대와 재설정 링크, 계정 관리, 사용 중지, 비밀번호를 DB로(§13.1, §14). 프로젝트, 봇, 러너, 토큰, 설정, 확인함의 주인과 멤버 표(멤버는 소유자 한 줄), 계정별 동시 실행 수(§6, §8.2). 계정별 동기화와 다시 받기(§7.6, §7.7). 웹 프로필 전환과 계정별 푸시(§7.4, §10, §11). `mt` 프로필(§8.7). 프로필별 러너와 `[env]`(§8.4). 프로젝트별 라벨(§6.4). MCP의 계정(§18.3) |
| 0.3.0 | M7 팀 (MY-89~MY-93) | 프로젝트 멤버 추가, 내보내기, 나가기, 소유자 넘기기와 권한 표(§13.3). 공통과 내 실행 설정(`run_settings`, §8.6). 멤버가 둘 이상이면 GitHub PR로만(§8.8). 내 봇만 할당, 봇 주인의 행동으로만 시작(`run_by`), 확인자는 봇 주인, 다른 멤버의 봇 표시와 `runs`의 줄인 칸(§8.2, §7.6). 첫 메시지의 쓴 사람(§8.7). 사람에게 가는 알림(§11) |

0.2.0만 구현된 서버에서 이 문서를 읽는 법: 버전 표시가 (0.3.0)인 칸, 요청, 화면은 아직 없다. 멤버 표에는 소유자 한 줄만 있으므로 "멤버"는 소유자이고 "다른 멤버"는 없다. 권한 검사(§13.3)와 거르기(§7.6)는 0.2.0에서도 멤버 표로 한다.
