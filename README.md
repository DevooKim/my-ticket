# my-ticket

이슈와 봇 실행을 관리하는 도구. 제품과 기술 기준은 [SPEC](docs/SPEC.md)에 있다.

## 로컬 개발

Go 1.26, Node 24, pnpm이 필요하다. Docker는 이미지 빌드에만 필요하다.

```sh
(cd web && pnpm install --frozen-lockfile)
make dev
```

첫 계정의 비밀번호 해시는 `stty -echo; ./bin/mt password-hash; stty echo`로 만들고 `MT_PASSWORD_HASH`에 설정한다. 서버는 처음 뜰 때 이 해시를 DB로 옮기고 그 뒤로는 읽지 않는다(남아 있으면 경고만 한다). 비밀번호를 가진 계정이 없고 이 값도 없으면 서버는 시작하지 않는다. 첫 로그인은 아이디 칸을 비우고 비밀번호만 넣으며, 그다음 "아이디 정하기"가 뜬다. `MT_SESSION_KEY`에는 별도로 생성한 32바이트 이상의 비밀값을 설정한다.

웹 푸시 키는 `./bin/mt vapid-keys`로 만들어 나온 두 줄(`MT_VAPID_PUBLIC`, `MT_VAPID_PRIVATE`)을 `.env`에 넣는다. 두 값이 없으면 푸시만 꺼지고 서버는 그대로 동작한다. 푸시 서비스에 알리는 연락처는 `MT_VAPID_SUBJECT`(`mailto:` 주소 또는 https 주소)로 바꿀 수 있다.

웹은 <http://localhost:5173>, API는 <http://localhost:8080/api/health>에서 확인한다. Vite가 `/api` 요청을 Go로 보낸다. 병렬로 개발할 때는 `PORT=18023 WEB_PORT=15023 make dev`처럼 포트를 지정한다. Go를 수정했으면 `make dev`를 다시 실행한다.

```sh
make check  # lint + test + build
make gen    # sqlc Go 쿼리와 OpenAPI 웹 타입 생성
./bin/my-ticket
```

빌드 결과는 `bin/my-ticket`(API + 내장 웹), `bin/mt`(CLI 뼈대)다. 서버의 기본 포트는 8080이며 `MT_ADDR`로 수신 주소를, `PORT`로 기본 주소의 포트만 바꿀 수 있다. `make dev`는 두 서버를 로컬에서만 열며 `MT_ADDR` 대신 `PORT`를 쓴다. 서버는 시작할 때 `MT_DATA_DIR`(기본 `./data`)에 `my-ticket.db`를 만들고 마이그레이션을 적용한다. 환경 변수 목록은 [`.env.example`](.env.example)에 있다. `.env`는 자동으로 읽지 않는다.

## 버전과 릴리즈

서버, `mt`, 웹, Mac 앱은 `VERSION`의 번호 하나를 쓴다. 릴리즈 노트는 [`CHANGELOG.md`](CHANGELOG.md)이고, 쓰는 사람에게 보이는 변화는 맨 위 "다음 버전" 칸에 한 줄 적는다. `./bin/my-ticket --version`, `./bin/mt --version`으로 확인한다. 릴리즈 때는 `VERSION`, `CHANGELOG.md`, `mac/`의 버전을 고쳐 커밋한 뒤 `make release`로 검사하고 태그를 단다. 태그 push와 GitHub 릴리즈는 `make release PUBLISH=1`일 때만 한다(SPEC §19).

## 에이전트 스킬

Claude Code, pi, codex 같은 에이전트가 `mt`로 my-ticket을 다루게 하는 스킬이다(SPEC §8.7). 사용자가 다른 저장소에서 "이거 티켓으로 올려 줘"라고 하면 에이전트가 스킬을 읽고 `mt`를 부른다. 먼저 `mt login`으로 서버에 연결해 둔다.

```sh
mt skill install   # ~/.agents/skills/mt/SKILL.md를 쓰고, ~/.claude/skills가 있으면 거기에 링크
mt skill           # 설명서 출력. 에이전트가 읽는다. mt를 올려도 스킬을 다시 깔지 않는다
```

`--dir DIR`로 `DIR/mt/SKILL.md`만 쓸 수도 있다.

## mt 워크스페이스

서버 주소와 계정을 이름으로 저장해 두고 골라 쓴다. `mt login --workspace work --url … --token …`(또는 토큰 대신 `--login <아이디>`를 주고 비밀번호를 입력)으로 저장하고, `mt workspace list|use NAME|dir PATH NAME|remove NAME`으로 관리한다. `--workspace` 없이 `mt login`을 하면 지금의 기본 워크스페이스를 그 로그인으로 바꾼다. 어느 워크스페이스를 쓸지는 `--workspace NAME`, `MT_WORKSPACE`, 폴더 규칙(`mt workspace dir ~/Dev/work work`), 기본 워크스페이스 순으로 정한다. 봇 실행의 워크트리 안에서는 그 실행의 토큰을 쓴다. 폴더 규칙은 `mt`가 어느 워크스페이스로 요청을 보낼지 고르는 데만 쓰고, 프로젝트의 저장소 경로나 봇이 일하는 폴더와는 상관없다. 워크스페이스 없이 쓰던 설정 파일은 `default` 워크스페이스로 읽는다.

## 러너

봇이 일하는 기기에서 `mt runner register --url … --token …`(또는 `mt login` 뒤 `mt runner register`)로 등록하고 `mt runner start`로 띄운다. `mt runner install`은 macOS에서 launchd 항목을, Linux에서 systemd 사용자 유닛을 만든다.

**워크스페이스별 러너.** 업무용과 개인용처럼 봇이 쓰는 계정까지 나누려면 한 기기에 워크스페이스마다 러너를 하나씩 둔다. `mt runner register|start|status|install --workspace work`는 따로 된 파일을 쓰고, `register --workspace work`는 mt 워크스페이스 `work`의 로그인으로 러너 토큰을 만든다. 워크스페이스를 주지 않으면 예전과 같은 이름을 쓴다(`--workspace default`도 같다).

| | 워크스페이스 없음 | `--workspace work` |
|---|---|---|
| 설정 | `~/.config/my-ticket/runner.toml` | `~/.config/my-ticket/runners/work.toml` |
| 상태 폴더(워크트리, 실행 파일, 로그) | `~/.local/state/my-ticket/` | `~/.local/state/my-ticket/runners/work/` |
| launchd | `my-ticket.runner` | `my-ticket.runner.work` |
| systemd | `my-ticket-runner.service` | `my-ticket-runner-work.service` |

업무용 러너를 더하는 순서:

```sh
mt login --workspace work --login <업무 계정 아이디> --url https://<서버>   # 비밀번호를 묻는다
mt runner register --workspace work                                     # 러너 이름은 <호스트>-work
$EDITOR ~/.config/my-ticket/runners/work.toml                         # 아래 [env]를 넣는다
CLAUDE_CONFIG_DIR=~/.claude-work claude                                # 그 폴더로 ADE에 한 번 로그인
mt runner install --workspace work                                      # 또는 mt runner start --workspace work
```

`mt runner status`는 등록된 러너를 모두 보이고, `--workspace`를 주면 그것만 보인다. 자동 시작 항목을 지우는 명령은 `mt runner install`이 출력한다. macOS는 `launchctl bootout gui/$(id -u)/my-ticket.runner.work && rm ~/Library/LaunchAgents/my-ticket.runner.work.plist`, Linux는 `systemctl --user disable --now my-ticket-runner-work.service` 뒤 유닛 파일을 지운다.

**ADE 계정 `[env]`.** 러너 설정 끝에 `[env]` 표를 두면 그 러너의 에이전트, 모델 감지, 폴더 신뢰 등록, `git`과 `gh`, 테스트·배포 명령이 이 환경으로 돈다. 러너가 물려받은 환경보다 이 값이 이긴다.

```toml
[env]
CLAUDE_CONFIG_DIR = "~/.claude-work"
CODEX_HOME = "~/.codex-work"
GH_CONFIG_DIR = "~/.config/gh-work"
```

- 맨 앞 `~`는 홈으로 푼다. 빈 값(`""`)은 러너가 물려받은 그 변수를 지운다.
- 키는 영문 대문자, 숫자, `_`만 쓴다. `PATH`, `HOME`, `MT_*`, `HC_*`는 러너가 쓰는 값이라 받지 않는다.
- 값은 서버로 보내지 않고 러너 로그에도 남기지 않는다. 다만 에이전트를 띄우는 명령줄(`ps`, `hc get`)에는 보인다. **토큰 같은 비밀 값은 넣지 않는다.**
- 각 계정은 그 폴더로 미리 로그인해 둔다(예: `CLAUDE_CONFIG_DIR=~/.claude-work claude`, `GH_CONFIG_DIR=~/.config/gh-work gh auth login`).

한 기기의 러너들은 같은 Herdr 코어를 쓴다. 터미널에 `runner=<러너 id>` 레이블이 붙어 한 러너의 정리가 다른 러너의 터미널을 지우지 않고, 워크스페이스 러너의 터미널 이름에는 워크스페이스가 들어간다(`mt-work-lib-22`). 서버가 다른 두 워크스페이스가 같은 저장소를 쓰다가 `mt/<이슈 번호>` 브랜치가 겹치면 나중 실행은 남의 브랜치를 쓰지 않고 실패로 올라온다. 같은 서버의 이슈를 다른 러너가 이어받을 때는 그 브랜치를 이어 쓴다.

## MCP

다른 AI 도구에서 my-ticket을 MCP 서버로 연결한다(SPEC §18). 엔드포인트는 `/mcp`(읽기와 쓰기)와 `/mcp/readonly`(읽기만)다. OAuth를 지원하는 클라이언트는 주소만 넣으면 동의 화면에서 아이디와 비밀번호로 로그인하고, 그 계정의 것만 다룬다. 아니면 설정에서 만든 API 토큰을 `Authorization: Bearer` 헤더로 넘긴다.

```sh
claude mcp add --transport http my-ticket https://<tailnet 이름>/mcp   # Claude Code. 뒤이어 /mcp에서 로그인
```

claude.ai 커넥터처럼 클라우드에서 호출하는 서비스는 tailnet 안 주소에 닿지 못한다. 밖에 여는 일은 SPEC §18.4를 먼저 읽고 정한다.

## Mac 앱

메뉴 막대에 상주하는 GPUI 앱이다(`mac/`, SPEC §12). 확인함, 이슈 목록과 상세, 빠른 등록을 보여 주고, 확인할 것 수를 메뉴 막대에 띄우며, `mt runner start`를 자식 프로세스로 띄운다. Rust와 Xcode Command Line Tools가 필요하다.

```sh
make mac-app          # bin/my-ticket.app (안에 mt가 함께 들어 있다)
open bin/my-ticket.app
```

- 첫 실행: 서버 주소(`https://…`)와 API 토큰을 넣는다. 토큰은 웹의 설정 > API 토큰에서 사람 계정으로 만든다. 토큰은 macOS 키체인(서비스 `my-ticket`)에, 서버 주소와 동기화한 데이터는 `~/Library/Application Support/my-ticket-mac/`에 둔다.
- 워크스페이스: 사이드바 맨 아래의 워크스페이스 전환에서 "워크스페이스 추가"로 다른 서버나 같은 서버의 다른 계정에 로그인한다. 모든 워크스페이스가 동기화되어 메뉴 막대 숫자는 합이고 알림에는 워크스페이스 이름이 붙는다. 이름과 색은 목록 줄 끝의 ⋯ 에서 바꾸고, 로그아웃은 지금 워크스페이스 하나만 한다. 빠른 등록 창에서는 ⌘1–⌘9로 워크스페이스를 고른다. 전에 쓰던 로그인은 그대로 첫 워크스페이스가 된다.
- 전역 단축키 ⌃⌥⌘J로 어디서든 빠른 등록 창이 열린다. 제목을 쓰고 Enter로 등록, Esc로 닫는다. 앱 안에서는 ⌘N.
- 러너: 앱은 `mt runner register`로 등록된 러너 설정을 모두 띄운다(`~/.config/my-ticket/runner.toml`과 워크스페이스 러너 `runners/NAME.toml`). 러너마다 죽으면 다시 띄우고, 앱을 끄면 끝낸다. 터미널은 실행 도구(Herdr)에 남는다. `mt runner install`로 만든 launchd 항목(`my-ticket.runner`, 워크스페이스 러너는 `my-ticket.runner.NAME`)이 켜져 있으면 앱은 그 러너를 띄우지 않는다. 앱으로 옮기려면 `launchctl bootout gui/$(id -u)/<항목>`으로 끄고, 되돌리려면 `mt runner install`(`--workspace NAME`)을 다시 실행한다. 러너 출력은 앱 데이터 폴더의 `runner.log`(워크스페이스 러너는 `runner-NAME.log`)에 쌓인다.
- 시스템 알림은 `.app`(번들 ID `local.my-ticket.mac`)으로 띄웠을 때만 보낸다. 처음 한 번 macOS가 알림 허용을 묻는다.
- 검사: `make mac-check`(포맷, clippy, 단위 테스트). 서버와 함께 돌리는 시험은 `make build` 뒤 `python3 mac/scripts/server_test.py`(동기화)와 `(cd mac && cargo build) && python3 mac/scripts/app_e2e.py`(앱, 러너, 빠른 등록). 둘 다 `127.0.0.1:18048`과 `127.0.0.1:18049`(`MT_TEST_ADDR`, `MT_TEST_ADDR2`)에 임시 서버를 띄우고, 러너는 임시 폴더와 `tool = "fake"`로 돌리며, 키체인과 알림은 쓰지 않는다.
- 시험용 환경 변수: `MT_MAC_DIR`(데이터 폴더), `MT_SERVER`와 `MT_TOKEN`(키체인 대신), `MT_SECRETS=memory`, `MT_BIN`(mt 경로), `MT_NO_RUNNER`, `MT_LAUNCHD_LABEL`, `MT_NO_NOTIFY`, 그리고 화면 없이 확인하는 `MT_DEBUG_DRAW`, `MT_DEBUG_QUICK`, `MT_DEBUG_SIGN_IN`, `MT_DEBUG_STEPS`, `MT_DEBUG_QUIT_FILE`, `MT_DEBUG_EXIT_SECS`(설명은 `mac/src/main.rs`).

## Docker

```sh
make docker
docker run --rm -p 8080:8080 my-ticket:local
```

기본은 빌드 머신의 아키텍처다. `make docker PLATFORM=linux/amd64` 또는 `PLATFORM=linux/arm64`로 지정할 수 있다. 영속 데이터 경로는 `/data`다.

## 홈 서버 배포

rootless podman과 `podman compose`, systemd 사용자 유닛으로 돌린다. 구성은 `Tailscale(:443, tailnet 안에서만) → Caddy(:8080) → app(:8080)`이다. Funnel은 쓰지 않고, Caddy는 서버의 `127.0.0.1`에만 포트를 연다. 데이터는 저장소 아래 `data/`(git 제외)에 둔다. `data/app`은 컨테이너의 `/data`(DB, 백업)이고 `data/tailscale`은 Tailscale 로그인 상태다.

```sh
git clone <저장소> && cd my-ticket
scripts/manage.sh build      # 서버에서 이미지를 빌드한다 (localhost/my-ticket:latest)
scripts/manage.sh password   # 첫 계정의 비밀번호를 표준 입력으로 받아 해시만 .env(0600)에 쓴다. 처음이면 MT_SESSION_KEY도 만든다
scripts/manage.sh install    # systemd 사용자 유닛 my-ticket.service를 만들고 켠다
systemctl --user start my-ticket
```

`.env`의 `TS_AUTHKEY`가 비어 있고 저장된 Tailscale 로그인이 없으면 `up`은 app과 Caddy만 띄운다. 이때는 서버 안에서 `http://127.0.0.1:18035`(`MT_LOCAL_PORT`)으로만 열린다. Tailscale에 붙일 때는 Tailscale 관리 화면에서 임시(ephemeral)가 아닌 인증 키를 만들어 `.env`의 `TS_AUTHKEY=`에 넣고 `systemctl --user restart my-ticket`을 실행한다. 기기 이름은 `TS_HOSTNAME`(기본 `my-ticket`)이고, 태그가 필요하면 `TS_EXTRA_ARGS=--advertise-tags=tag:<이름>`을 넣는다. 그다음 `https://<기기 이름>.<tailnet>.ts.net`으로 연다. tailnet에서 HTTPS 인증서가 켜져 있어야 한다. 로그인 상태는 `data/tailscale`에 남으므로 키는 처음 한 번만 쓰인다.

| 명령 | 하는 일 |
|---|---|
| `scripts/manage.sh password <아이디>` | 돌고 있는 서버의 DB에서 그 계정의 비밀번호를 바꾸고 세션을 모두 끝낸다. 관리자가 자기 비밀번호를 잊었을 때 쓴다. 다른 계정은 설정 > 계정 관리의 비밀번호 재설정 링크로 한다 |
| `scripts/manage.sh up` / `down` | 올리기, 내리기 (유닛이 부팅 때 `up`을 부른다) |
| `scripts/manage.sh deploy` | `git pull --ff-only`, 이미지 빌드, 다시 띄우기 |
| `scripts/manage.sh ps` / `logs [서비스]` | 상태와 로그 |
| `scripts/manage.sh backup` | 지금 백업을 하나 만든다 |
| `scripts/manage.sh restore <파일>` | app을 멈추고 백업 파일로 DB를 바꾼 뒤 다시 띄운다. 이전 DB는 `data/app/before-restore-<시각>/`에 남는다 |

### 계정

첫 계정이 관리자다. 서버가 처음 뜰 때 `.env`의 `MT_PASSWORD_HASH`가 첫 계정의 비밀번호가 되고, 그 뒤로는 DB에 있다. 첫 로그인은 아이디 칸을 비우고 비밀번호만 넣는다. 그다음 "아이디 정하기"에서 아이디(영문 소문자, 숫자, `-`로 2~31자)와 이름을 정하고, 그 뒤로는 아이디와 비밀번호로 로그인한다. `MT_PASSWORD_HASH`는 그 뒤 `.env`에서 지워도 된다.

다른 계정은 관리자가 설정 > 계정 관리의 "초대 링크 만들기"로 만든 링크(7일, 한 번만)로 만든다. 링크는 만들 때 한 번만 보인다. 비밀번호를 잊은 계정에는 같은 화면에서 비밀번호 재설정 링크(1일, 한 번만)를 만들어 보낸다. 사용 중지한 계정은 로그인, API 토큰, 러너가 모두 막히고 데이터는 남는다. 이미 돌던 실행은 그 상태로 남고(그 사람 기기의 터미널도 그대로) 다시 사용하게 하면 이어진다.

웹은 서버마다 주소를 따로 연다(로그인, 기기 안 데이터, 알림이 주소마다 따로다). 서버를 넘나들며 한 화면에서 바꾸는 것은 Mac 앱과 `mt`의 워크스페이스다. 한 브라우저에서 같은 서버의 계정 여럿을 쓰려면 사이드바 왼쪽 아래(폰은 머리줄)의 워크스페이스 전환에서 "워크스페이스 추가"로 다른 계정에 로그인한다. 탭마다 다른 워크스페이스를 쓸 수 있고, 로그아웃은 그 탭의 워크스페이스 하나만 한다. `mt`는 위의 "mt 워크스페이스", 봇이 쓸 계정까지 나누려면 "러너"의 워크스페이스별 러너를 본다.

관리자는 재설정 링크를 만들어 직접 쓰면 그 계정으로 로그인할 수 있다(그 계정의 세션은 모두 끝나 본인이 알게 된다). 서버를 가진 사람은 DB도 볼 수 있으므로(아래) 관리자를 믿을 수 있는 서버에만 다른 사람을 초대한다.

0.1.0에서 올릴 때는 지금처럼 `scripts/manage.sh deploy`만 하면 된다. 새 버전이 처음 뜰 때 마이그레이션이 지금의 사람을 첫 계정(관리자)으로 만들고, `MT_PASSWORD_HASH`를 그 비밀번호로 옮긴다. 브라우저의 로그인, API 토큰(MCP 포함), 러너 토큰은 그대로 동작한다. 되돌려야 할 때를 위해 올리기 전에(옛 서버가 돌고 있을 때) `scripts/manage.sh backup`으로 백업을 하나 만들고, 그 파일을 `data/app/backups/` 밖으로 복사해 둔다(그 폴더는 7개만 남긴다). 되돌릴 때는 옛 이미지로 바꾼 뒤 `scripts/manage.sh restore <파일>`로 그 백업을 되살린다(새 버전의 DB를 옛 서버가 읽게 마이그레이션을 거꾸로 돌리지 않는다). 그 사이 새 버전에서 한 일은 없어진다. 백업에는 첨부 파일(`data/app/files/`)이 들어 있지 않아, 그 사이 지운 첨부는 되살린 뒤에도 열리지 않는다. 브라우저와 Mac 앱은 새 버전에서 받은 행을 그대로 들고 있으므로, 되돌린 뒤 브라우저는 로그아웃했다가 다시 로그인하고, Mac 앱은 데이터 폴더(`~/Library/Application Support/my-ticket-mac/`)를 지우고 다시 연다.

`mt`와 러너는 서버와 따로 올려도 된다. 0.1.0의 러너와 `mt`는 새 서버에서 그대로 돌고, 새 `mt`와 러너도 0.1.0 서버에서 돈다. 다만 새 서버에서 아이디를 정한 뒤에는 `mt login`을 비밀번호로 할 때 `--login <아이디>`가 있어야 하고, 이것은 새 `mt`에만 있다.

0.3.0으로 올리기 전에 브라우저와 폰을 연결해 전송 대기 중인 변경을 보낸다. 기존 프로젝트의 완료 시, 테스트·배포 명령, 머지 후 push는 소유자의 ‘내 실행 설정’으로 옮겨진다. 올린 뒤 기기에서 앱을 다시 열면 데이터를 한 번 처음부터 받는다. 이전 웹에서 보내지 못한 완료 설정은 새 서버가 거절하므로 ‘내 실행 설정’에서 다시 저장한다.

0.4.0으로 올리면 '완료 시'가 완료 단계로 바뀌면서 쓰이지 않던 배포 명령이 지워진다(되돌릴 수 없다). 지워지는 것은 '리뷰 요청'이나 '자동 머지'이면서 배포 명령이 있던 내 실행 설정이다('리뷰 요청'이고 로컬 머지이고 그 사람에게 켜진 '배포까지' 봇이 있으면 남는다). 올리기 전에 적어 둔다. 웹은 데이터를 한 번 처음부터 받는다. 러너도 함께 올린다. 0.3.0 러너는 새 서버에서 예전처럼 돌지만 승인 뒤 배포, 로컬 스쿼시, 기본 브랜치 확인, 다른 기기의 브랜치 이어받기, 닫힌 이슈의 워크트리 정리를 하지 않는다.

### 팀으로 쓰기

1. **접속**: 서버는 인터넷에 열지 않는다. Tailscale 관리 화면의 Machines에서 서버 기기의 Share로 공유 링크를 보낸다. 팀원은 공유를 수락하고 그 기기의 Tailscale HTTPS 주소로 접속한다. Funnel은 켜지 않는다.
2. **계정**: 관리자는 my-ticket의 설정 > 계정 관리에서 “초대 링크 만들기”를 누르고 링크를 보낸다. 팀원은 그 링크에서 아이디, 이름, 비밀번호를 정한다. Tailscale 공유 링크와 my-ticket 초대 링크는 별개다.
3. **프로젝트**: 소유자는 프로젝트 설정 > 멤버 > 멤버 추가에서 팀원의 아이디를 입력한다. 로컬 머지와 GitHub PR 프로젝트 모두 멤버를 추가할 수 있다.
4. **러너**: 팀원은 봇이 일할 기기에서 자기 계정으로 로그인하고 러너를 등록해 띄운다(위의 [러너](#러너) 참고). 프로젝트 설정 > 내 실행 설정에서 그 러너의 저장소 경로를 연결하고 완료 단계(테스트 명령, 확인함에서 승인할지, 머지 후 push, 배포 명령)를 저장한다. 명령 칸을 비우면 그 단계는 건너뛴다. 이 값은 자기 러너에만 적용된다. 이슈를 할당받으면 자기 봇에게 맡겨 시작한다.
5. **머지**: 머지 방식(머지 커밋, 스쿼시)은 공통 설정이고 로컬 머지에도 쓴다. 로컬 머지는 봇을 실행한 사람의 저장소에 합쳐진다. 다른 팀원의 저장소에는 자동으로 합쳐지지 않는다. GitHub PR은 프로젝트의 공통 설정에 지정한 GitHub 저장소의 기본 브랜치에 합쳐진다. 그 러너 기기의 `gh` 계정에 PR을 올리고 머지할 권한이 있어야 한다.

서버를 가진 사람은 DB 파일(`data/app/my-ticket.db`)과 백업으로 모든 계정의 이슈, 댓글, 실행 기록, 확인함, 봇의 지시문을 볼 수 있다. 비밀번호와 토큰은 해시만 있다. 회사 일을 남의 서버에 두어도 되는지는 그 회사의 규정을 따른다.

서버는 하루에 한 번 `VACUUM INTO`로 `data/app/backups/my-ticket-<UTC 시각>.db`를 만들고 최근 7개만 남긴다. 시작할 때 가장 최근 백업이 하루보다 오래됐으면 바로 하나 만든다. 백업 파일은 그대로 SQLite DB라서 새 데이터 폴더에 `my-ticket.db`라는 이름으로 두고 띄우면 그 시점의 데이터로 시작한다.

Solid Glass는 [DeepLethe의 MIT 테마](web/public/licenses/solid-glass.txt)다.
