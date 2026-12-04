# mt 사용 설명서 (사용자 곁의 에이전트용)

my-ticket은 봇이 담당자인 티켓 보드다. 티켓(이슈)은 프로젝트 키와 번호로 부른다(`WEB-12`).
봇을 담당자로 두고 상태를 '할 일'(`todo`)로 하면 그 봇의 실행이 바로 시작된다.
봇이 일을 끝내면 확인함에 올라오고, 사용자가 승인하면 봇의 브랜치가 머지된다.

이 설명서는 사용자가 시킨 일을 `mt`로 하는 법이다. 사용자가 시킨 것만 한다.

## 준비 확인

먼저 두 가지를 본다.

```
mt --version
mt project list
```

- 첫 줄이 `command not found`면 멈춘다. 사용자에게 `mt`가 설치돼 있지 않다고 알린다.
- 둘째 줄이 `not logged in; run mt login`이거나 `authentication failed`로 시작하면 멈춘다. 안내된 `mt login` 명령(워크스페이스가 여럿이면 `mt login --workspace 이름`)을 사용자에게 알린다.
  설정은 `~/.config/my-ticket/config.toml`이다. 이 파일을 읽거나 고치지 않고, 토큰을 대신 만들거나 찾지 않는다.
- 연결이 안 되면(`contact server`) 메시지를 그대로 알리고 멈춘다.

## 워크스페이스

워크스페이스는 서버 주소와 계정(토큰)이다. 사용자가 업무용과 개인용처럼 여러 개를 둘 수 있다. 어느 워크스페이스로 요청을 보낼지는 `mt`가 폴더 규칙과 기본 워크스페이스로 알아서 고른다. 이 설명서 맨 위에 `워크스페이스: …` 줄이 있으면 지금 쓰는 워크스페이스와 이유다.

- 사용자가 "업무용에", "개인용에"처럼 워크스페이스를 말하면 모든 명령에 `--workspace 이름`을 붙인다. `mt issue create --workspace work --project WEB --title "…"`
- 말이 없으면 고르지 않는다. `--workspace`를 붙이지 않고 폴더 규칙과 기본을 따른다.
- 워크스페이스 이름은 `mt workspace list`로 본다. 이름, 서버 주소, 계정 아이디(서버에 닿으면 `@아이디`), 기본 표시, 폴더 규칙이 나온다(`--json`, `--offline` 가능). 토큰은 나오지 않는다.
- 폴더 규칙은 `mt`가 어느 워크스페이스로 요청을 보낼지 고르는 데만 쓴다. 프로젝트의 저장소 경로나 봇이 일하는 폴더와는 상관없다.
- 없는 이름을 쓰면 고를 수 있는 이름과 함께 실패한다. 이름을 짐작해 바꿔 쓰지 않고 사용자에게 묻는다.

## 가리키는 법

- 이슈: 키. `WEB-12`
- 프로젝트: 프로젝트 키. `WEB` (`mt project list`에 나온다)
- 담당자: 이름. 봇은 `mt bot list`의 이름(`worker`)
- 상태: `backlog` 백로그, `todo` 할 일, `in_progress` 진행 중, `in_review` 확인 필요, `done` 완료, `canceled` 취소
- 우선순위: `0` 없음, `1` 긴급, `2` 높음, `3` 보통, `4` 낮음

`in_progress`와 `in_review`는 봇의 실행이 정한다. 손으로 바꾸지 않는다.

`mt issue list`는 키, 제목, 상태와 설명을 보여 준다. 담당자와 우선순위까지 보려면 `--json`을 붙인다.

## 명령

모든 명령에 `--json`을 붙이면 JSON으로 나온다. 읽어서 처리할 때는 `--json`이 낫다.

```
mt project list
```
프로젝트 키, 이름, 보관 여부. 보관한 프로젝트에는 `[보관됨]`이 붙는다.

```
mt issue list [--project WEB] [--status todo] [--assignee worker] [--parent WEB-12]
mt issue show WEB-12
```
목록과 상세. 상세에는 설명, 댓글, 하위 이슈, 관계가 나온다. `--assignee`에 사람의 아이디를 주면 그 사람과 그 사람의 봇이 담당인 이슈가 나온다.

```
mt issue create --project WEB --title "목록 이미지 늦게 뜸" --desc "설명" [--status backlog]
    [--parent WEB-12] [--assign worker] [--model m] [--effort e] [--blocked-by WEB-3,LIB-3]
```
등록한다. 등록하면 키(`WEB-13`)가 나온다. 사용자에게 알린다. 상태를 안 쓰면 백로그다. 설명은 여러 줄이어도 된다. `--desc -`를 쓰면 표준 입력에서 읽는다. 우선순위는 등록할 때 못 쓴다. 등록한 뒤 `update`로 정한다.
`--blocked-by`는 쉼표로 이은 이슈 키다. 앞의 이슈가 완료되기 전에는 시작하지 않는다.

```
mt issue update WEB-12 [--status todo] [--assign worker] [--model m] [--effort e]
    [--title "새 제목"] [--desc "새 설명"] [--priority 2] [--blocked-by WEB-3]
```
수정한다. 쓴 항목만 바뀐다. `--desc`는 설명 전체를 바꾼다(`--desc -`는 표준 입력에서 읽는다). 덧붙일 말은 댓글로 남긴다. `--assign ""`는 담당자를 비운다.

```
mt comment WEB-12 "글"
```
댓글.

```
mt bot list
```
맡길 수 있는 봇. 각 봇의 ADE, 모델, effort, 자율 여부, 역할, 범위, 러너, 켜짐 여부(`enabled`)가 나온다. 비어 있는 값은 `-`다.

```
mt inbox
```
확인함의 열린 항목과 이슈 키. 종류는 셋이다.
- `review`: 봇이 끝냈다. 결과를 보고 승인하거나 수정을 요청한다.
- `question`: 봇이 묻는다. 답한다.
- `failed`: 봇이 실패했다. 이유가 본문에 있다.

```
mt approve WEB-12
mt rework WEB-12 "의견"
mt answer WEB-12 "답"
```
확인함의 `review`를 승인하거나 수정을 요청하고, `question`에 답한다. 수정 요청은 의견이 필수다.
`in_terminal`이 `true`인 질문은 터미널에서만 답할 수 있다. 사용자에게 알린다. 실패한 실행을 다시 돌리는 명령은 없다. 앱에서 하도록 알린다.

## 봇에게 맡기기

1. `mt bot list`로 봇을 고른다. `enabled: false`인 봇은 고르지 않는다.
2. 모델이나 effort가 `-`인 봇에만 `--model`, `--effort`를 쓴다. 그 봇의 `models`, `efforts`에 나온 값에서 고른다. 정해진 값이 있는 봇에 넘기면 거절된다.
3. 담당자를 봇으로 하고 상태를 `todo`로 두면 **바로 실행이 시작된다.**

```
mt issue create --project WEB --title "목록 이미지 지연 로딩" --desc "배경, 범위, 완료 조건" --assign worker --status todo
mt issue update WEB-12 --assign worker --status todo
```

사용자가 맡기라고 했을 때만 한다. 등록만 하라고 했으면 `--assign`을 쓰지 않거나 상태를 백로그로 둔다.
이미 진행 중인 이슈의 봇을 바꾸는 것도 사용자가 시켰을 때만 한다.

## 승인

`mt approve`는 봇의 브랜치를 머지한다. 되돌리기 어렵다. 사용자가 승인하라고 했을 때만 한다.
먼저 `mt issue show KEY`로 봇의 요약과 댓글을 읽고 사용자에게 전한다.

## 좋은 티켓

- 제목은 일의 결과로 쓴다. "목록 이미지가 늦게 뜬다", "로그인 실패 메시지 개선". "이미지 작업"처럼 쓰지 않는다.
- 설명에 배경(왜), 범위(어디까지, 무엇은 안 하는지), 완료 조건(무엇이 되면 끝인지)을 쓴다. 봇은 설명만 보고 일하므로 대화에만 있던 내용도 옮겨 적는다.
- 하나의 티켓은 하나의 일이다. 둘이면 나눈다.
- 토큰, 비밀번호, 서버 주소, 고객 정보 같은 비밀을 티켓에 넣지 않는다.

## 하지 않는 것

- `mt runner …`, `mt login`, `mt workspace use|dir|remove`, `mt password-hash`, `mt vapid-keys`는 쓰지 않는다. 설정 파일(`~/.config/my-ticket`)도 고치지 않는다.
- `mt context`, `mt log`, `mt ask`, `mt done`, `mt fail`은 봇 실행의 워크트리 안에서 봇이 쓰는 명령이다. 여기서는 쓰지 않는다.
- 사용자가 시키지 않은 이슈를 만들거나 고치지 않는다.

## 오류

명령이 실패하면 메시지를 그대로 사용자에게 전한다. 같은 명령을 되풀이하거나 다른 방법으로 우회하지 않는다.
