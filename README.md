# my-ticket

이슈와 봇 실행을 관리하는 도구. 제품과 기술 기준은 [SPEC](docs/SPEC.md)에 있다.

## 로컬 개발

Go 1.26, Node 24, pnpm이 필요하다. Docker는 이미지 빌드에만 필요하다.

```sh
(cd web && pnpm install --frozen-lockfile)
make dev
```

비밀번호 해시는 `stty -echo; ./bin/mt password-hash; stty echo`로 만들고 `MT_PASSWORD_HASH`에 설정한다. `MT_SESSION_KEY`에는 별도로 생성한 32바이트 이상의 비밀값을 설정한다.

웹은 <http://localhost:5173>, API는 <http://localhost:8080/api/health>에서 확인한다. Vite가 `/api` 요청을 Go로 보낸다. 병렬로 개발할 때는 `PORT=18023 WEB_PORT=15023 make dev`처럼 포트를 지정한다. Go를 수정했으면 `make dev`를 다시 실행한다.

```sh
make check  # lint + test + build
make gen    # sqlc Go 쿼리와 OpenAPI 웹 타입 생성
./bin/my-ticket
```

빌드 결과는 `bin/my-ticket`(API + 내장 웹), `bin/mt`(CLI 뼈대)다. 서버의 기본 포트는 8080이며 `MT_ADDR`로 수신 주소를, `PORT`로 기본 주소의 포트만 바꿀 수 있다. `make dev`는 두 서버를 로컬에서만 열며 `MT_ADDR` 대신 `PORT`를 쓴다. 서버는 시작할 때 `MT_DATA_DIR`(기본 `./data`)에 `my-ticket.db`를 만들고 마이그레이션을 적용한다. 환경 변수 목록은 [`.env.example`](.env.example)에 있다. `.env`는 자동으로 읽지 않는다.

## Docker

```sh
make docker
docker run --rm -p 8080:8080 my-ticket:local
```

기본은 빌드 머신의 아키텍처다. `make docker PLATFORM=linux/amd64` 또는 `PLATFORM=linux/arm64`로 지정할 수 있다. 영속 데이터 경로는 `/data`다.

Solid Glass는 [DeepLethe의 MIT 테마](web/public/licenses/solid-glass.txt)다.
