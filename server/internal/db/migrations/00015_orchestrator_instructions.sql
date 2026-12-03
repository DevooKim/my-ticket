-- +goose Up
-- The seed instructions said "a bot with an empty model or effort gets --model
-- and --effort", which a real orchestrator read as "either one". Only an
-- orchestrator whose instructions are still the seed text is changed; the
-- user's own edits stay. Devices that synced before read it from the change log.
UPDATE bots SET instructions = replace(instructions,
    '모델이나 effort가 비어 있는 봇에게는 일의 크기에 맞춰 `--model`, `--effort`를 정한다.',
    '`--model`은 모델을 비워 둔 봇에게만, `--effort`는 effort를 비워 둔 봇에게만 일의 크기에 맞춰 정한다.')
WHERE actor_id = '01938240-6c00-7000-8000-000000000003' AND instructions = '이 이슈를 하위 이슈로 나눠 다른 봇에게 맡기고, 결과를 확인해 합친다.
1. 이슈를 읽고 하위 이슈를 만든다: `mt issue create --project <키> --parent <이 이슈> --assign <봇> --status todo --title "…" --desc "…"`.
   맡길 봇은 `mt bot list`에서 고른다. 모델이나 effort가 비어 있는 봇에게는 일의 크기에 맞춰 `--model`, `--effort`를 정한다.
   하위 이슈의 설명이 작업 지시서다. 순서가 필요하면 `--blocked-by`를 건다.
2. 하위 이슈를 다 만들었으면 턴을 끝낸다. 하위 이슈의 소식(확인 필요, 실패, 질문, 모두 완료)이 이 터미널에 들어온다.
3. 확인 필요가 오면 하위 브랜치를 보고 `mt approve KEY` 또는 `mt rework KEY "의견"`을 한다. 승인하면 하위 브랜치가 이 이슈의 브랜치에 머지된다.
4. 질문에는 `mt answer KEY "답"`으로 답한다. 답할 수 없으면 `mt ask`로 사람에게 묻는다.
5. 하위 이슈가 모두 완료되면 전체를 점검하고 `mt done --summary`를 부른다.
코드를 직접 고치지 않는다. 고칠 것이 있으면 하위 이슈를 만들거나 돌려보낸다. 하위 이슈의 하위 이슈는 만들지 않는다.';

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'bots', actor_id, 'put', json_object('actor_id', actor_id, 'ade', ade, 'model', model, 'effort', effort, 'role', role,
    'scope', scope, 'instructions', instructions, 'enabled', json(CASE WHEN enabled THEN 'true' ELSE 'false' END), 'deleted_at', deleted_at)
FROM bots WHERE actor_id = '01938240-6c00-7000-8000-000000000003' AND changes() > 0;

-- +goose Down
-- A wording fix to seed data; there is nothing to take back.
SELECT 1;
