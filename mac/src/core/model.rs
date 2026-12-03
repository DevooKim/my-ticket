//! The local data model, ported from `web/src/store/model.ts` so the Mac and the
//! web show the same thing for the same rows and outbox (SPEC §7.4).

use std::collections::HashMap;
use std::sync::Arc;

use serde_json::{json, Map, Value};

pub const TABLES: [&str; 17] = [
    "actors",
    "bots",
    "projects",
    "project_members",
    "run_settings",
    "project_repos",
    "issues",
    "labels",
    "issue_labels",
    "relations",
    "comments",
    "attachments",
    "activities",
    "runs",
    "notices",
    "runners",
    "settings",
];

pub type Row = Arc<Value>;
pub type Table = HashMap<String, Row>;

/// Every synced table, copy-on-write per table so replaying the outbox over
/// thousands of rows only copies the tables a request touches.
#[derive(Clone, Debug, Default)]
pub struct Rows {
    tables: HashMap<&'static str, Arc<Table>>,
}

pub fn table_name(name: &str) -> Option<&'static str> {
    TABLES.iter().copied().find(|t| *t == name)
}

/// Bootstrap rows are keyed by `id`, except bots, keyed by their actor.
/// Settings are keyed by `id` since 0.2.0, one row per account and key.
pub fn row_id(table: &str, row: &Value) -> Option<String> {
    let field = match table {
        "bots" => "actor_id",
        _ => "id",
    };
    row.get(field).and_then(Value::as_str).map(str::to_string)
}

/// The live row of a setting, found by its key.
pub fn setting<'a>(rows: &'a Rows, key: &str) -> Option<&'a Value> {
    rows.live("settings").find(|row| text(row, "key") == key)
}

pub fn live(row: &Value) -> bool {
    row.get("deleted_at").is_none_or(Value::is_null)
}

pub fn text<'a>(row: &'a Value, field: &str) -> &'a str {
    row.get(field).and_then(Value::as_str).unwrap_or("")
}

impl Rows {
    /// Rows from a bootstrap `rows` object; unknown tables are ignored.
    pub fn from_snapshot(rows: &Value) -> Self {
        let mut out = Rows::default();
        for table in TABLES {
            let mut map = Table::new();
            for row in rows
                .get(table)
                .and_then(Value::as_array)
                .into_iter()
                .flatten()
            {
                if let Some(id) = row_id(table, row) {
                    map.insert(id, Arc::new(row.clone()));
                }
            }
            out.tables.insert(table, Arc::new(map));
        }
        out
    }

    pub fn table(&self, name: &str) -> &Table {
        static EMPTY: std::sync::OnceLock<Table> = std::sync::OnceLock::new();
        self.tables
            .get(name)
            .map(Arc::as_ref)
            .unwrap_or_else(|| EMPTY.get_or_init(Table::new))
    }

    pub fn get(&self, table: &str, id: &str) -> Option<&Value> {
        self.table(table).get(id).map(Arc::as_ref)
    }

    /// Rows that are not deleted.
    pub fn live(&self, table: &str) -> impl Iterator<Item = &Value> {
        self.table(table)
            .values()
            .map(Arc::as_ref)
            .filter(|row| live(row))
    }

    pub fn live_get(&self, table: &str, id: &str) -> Option<&Value> {
        self.get(table, id).filter(|row| live(row))
    }

    fn put(&mut self, table: &'static str, id: String, row: Value) {
        let entry = self.tables.entry(table).or_default();
        Arc::make_mut(entry).insert(id, Arc::new(row));
    }
}

#[derive(Clone, Debug, PartialEq)]
pub struct Change {
    pub seq: i64,
    pub entity: &'static str,
    pub id: String,
    pub op: Op,
    pub row: Value,
}

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Op {
    Put,
    Delete,
}

impl Op {
    pub fn as_str(self) -> &'static str {
        match self {
            Op::Put => "put",
            Op::Delete => "delete",
        }
    }
}

/// A delete keeps the row as a tombstone so a later put of an older row cannot revive it.
pub fn change_row(change: &Change) -> Value {
    if change.op == Op::Delete && live(&change.row) {
        let mut row = change.row.clone();
        if let Some(map) = row.as_object_mut() {
            map.insert("deleted_at".into(), Value::Bool(true));
        }
        row
    } else {
        change.row.clone()
    }
}

pub fn apply_changes(rows: &Rows, changes: &[Change]) -> Rows {
    let mut next = rows.clone();
    for change in changes {
        next.put(change.entity, change.id.clone(), change_row(change));
    }
    next
}

/// A request waiting in the outbox (SPEC §7.3).
#[derive(Clone, Debug, PartialEq)]
pub struct Pending {
    pub id: String,
    pub name: String,
    pub args: Value,
    /// When it was made; optimistic rows use it as their time.
    pub at: String,
}

#[derive(Clone, Debug, PartialEq)]
pub enum MutationResult {
    Ok { id: String, seq: Option<i64> },
    Rejected { id: String, error: String },
}

impl MutationResult {
    pub fn id(&self) -> &str {
        match self {
            MutationResult::Ok { id, .. } | MutationResult::Rejected { id, .. } => id,
        }
    }
}

// Inbox items each request settles; the server closes the same ones.
fn settled_notice(name: &str, args: &Value, notice: &Value) -> bool {
    if !notice.get("resolved_at").is_none_or(Value::is_null) {
        return false;
    }
    let arg = |field: &str| args.get(field).and_then(Value::as_str);
    let kind = text(notice, "type");
    match name {
        "notice.resolve" => notice.get("id").and_then(Value::as_str) == arg("id"),
        "issue.approve" | "issue.rework" => {
            kind == "review" && notice.get("issue_id").and_then(Value::as_str) == arg("id")
        }
        "run.answer" => {
            kind == "question"
                && notice.get("run_id").and_then(Value::as_str) == arg("id")
                && notice.get("in_terminal") != Some(&Value::Bool(true))
        }
        "run.retry" => {
            kind == "failed" && notice.get("run_id").and_then(Value::as_str) == arg("id")
        }
        _ => false,
    }
}

fn optimistic_table(kind: &str) -> Option<&'static str> {
    match kind {
        "issue" => Some("issues"),
        "comment" => Some("comments"),
        "project" => Some("projects"),
        "label" => Some("labels"),
        "relation" => Some("relations"),
        _ => None,
    }
}

fn merged(prior: &Value, patch: &Map<String, Value>) -> Value {
    let mut row = prior.clone();
    if let Some(map) = row.as_object_mut() {
        for (k, v) in patch {
            map.insert(k.clone(), v.clone());
        }
    }
    row
}

fn with(row: &Value, field: &str, value: Value) -> Value {
    let mut row = row.clone();
    if let Some(map) = row.as_object_mut() {
        map.insert(field.into(), value);
    }
    row
}

/// What the screen shows: server rows with the outbox applied in order (SPEC §7.4).
pub fn replay(base: &Rows, pending: &[Pending]) -> Rows {
    let mut rows = base.clone();
    for Pending {
        id: request,
        name,
        args,
        at,
        ..
    } in pending
    {
        let name = name.as_str();
        if name == "setting.set" {
            if let Some(key) = args.get("key").and_then(Value::as_str) {
                let value = args.get("value").cloned().unwrap_or(Value::Null);
                // The server names a new setting's row; an existing one is found by key.
                let existing = setting(&rows, key).cloned();
                let id = existing
                    .as_ref()
                    .and_then(|row| row_id("settings", row))
                    .unwrap_or_else(|| request.clone());
                let mut row = existing.unwrap_or_else(|| json!({"id": id, "key": key}));
                if let Some(map) = row.as_object_mut() {
                    map.insert("value".into(), value);
                    map.insert("deleted_at".into(), Value::Null);
                }
                rows.put("settings", id, row);
            }
            continue;
        }
        if name.starts_with("notice.")
            || matches!(
                name,
                "issue.approve" | "issue.rework" | "run.answer" | "run.retry"
            )
        {
            let settled: Vec<(String, Value)> = rows
                .table("notices")
                .iter()
                .filter(|(_, notice)| settled_notice(name, args, notice))
                .map(|(id, notice)| (id.clone(), with(notice, "resolved_at", json!(at))))
                .collect();
            for (id, row) in settled {
                rows.put("notices", id, row);
            }
            continue;
        }
        let (kind, action) = name.split_once('.').unwrap_or((name, ""));
        let (Some(table), Some(id)) = (
            optimistic_table(kind),
            args.get("id").and_then(Value::as_str),
        ) else {
            continue;
        };
        let prior = rows.get(table, id).cloned();
        match (action, prior) {
            ("create", None) => {
                let mut row = if table == "issues" {
                    json!({"status": "backlog", "description": "", "priority": 0, "number": null})
                } else {
                    json!({})
                };
                if let (Some(map), Some(fields)) = (row.as_object_mut(), args.as_object()) {
                    for (k, v) in fields {
                        map.insert(k.clone(), v.clone());
                    }
                    map.insert("created_at".into(), json!(at));
                }
                rows.put(table, id.into(), row);
            }
            ("update", Some(prior)) if live(&prior) => {
                let Some(patch) = args.get("patch").and_then(Value::as_object) else {
                    continue;
                };
                let mut row = merged(&prior, patch);
                let moved = table == "issues"
                    && patch.get("project_id").and_then(Value::as_str).is_some()
                    && patch.get("project_id") != prior.get("project_id");
                if moved {
                    row = with(&row, "number", Value::Null);
                }
                rows.put(table, id.into(), with(&row, "id", json!(id)));
            }
            ("delete", Some(prior)) if live(&prior) => {
                rows.put(table, id.into(), with(&prior, "deleted_at", json!(at)));
                // The server deletes sub-issues with their parent.
                if table == "issues" {
                    let children: Vec<(String, Value)> = rows
                        .table("issues")
                        .iter()
                        .filter(|(_, c)| {
                            c.get("parent_id").and_then(Value::as_str) == Some(id) && live(c)
                        })
                        .map(|(cid, c)| (cid.clone(), with(c, "deleted_at", json!(at))))
                        .collect();
                    for (cid, row) in children {
                        rows.put("issues", cid, row);
                    }
                }
            }
            _ => {}
        }
    }
    rows
}

/// Same as the web: an accepted request stays (so the screen does not flicker
/// back) until the change it caused has arrived; a refused one leaves at once
/// and its reason is returned.
pub fn settle(
    pending: &mut Vec<Pending>,
    accepted: &mut HashMap<String, i64>,
    seq: i64,
    result: Option<&MutationResult>,
) -> Option<String> {
    let mut reason = None;
    if let Some(result) = result {
        if pending.iter().any(|p| p.id == result.id()) {
            match result {
                MutationResult::Rejected { id, error } => {
                    pending.retain(|p| &p.id != id);
                    reason = Some(error.clone());
                }
                MutationResult::Ok { id, seq } => {
                    accepted.insert(id.clone(), seq.unwrap_or(0));
                }
            }
        }
    }
    let done: Vec<String> = accepted
        .iter()
        .filter(|(_, through)| **through <= seq)
        .map(|(id, _)| id.clone())
        .collect();
    for id in done {
        accepted.remove(&id);
        pending.retain(|p| p.id != id);
    }
    reason
}

const REJECTIONS: [(&str, &str); 24] = [
    (
        "blocking relation would create a cycle",
        "서로 막는 관계는 만들 수 없습니다",
    ),
    (
        "an issue cannot be related to itself",
        "자기 자신과는 관계를 만들 수 없습니다",
    ),
    ("relation already exists", "이미 있는 관계입니다"),
    (
        "sub-issues cannot have sub-issues",
        "하위 이슈에는 하위 이슈를 만들 수 없습니다",
    ),
    (
        "a sub-issue must stay in its parent's project",
        "하위 이슈는 상위 이슈와 같은 프로젝트에 있어야 합니다",
    ),
    (
        "an issue with sub-issues cannot change its project",
        "하위 이슈가 있는 이슈는 프로젝트를 바꿀 수 없습니다",
    ),
    (
        "cannot move an issue with an open run",
        "실행이 끝나지 않은 이슈는 프로젝트를 바꿀 수 없습니다",
    ),
    (
        "an issue with sub-issues cannot become a sub-issue",
        "하위 이슈가 있는 이슈는 하위 이슈가 될 수 없습니다",
    ),
    (
        "issue is not waiting for review",
        "확인 대기 중인 실행이 없습니다",
    ),
    ("issue cannot start a run", "실행을 시작할 수 없습니다"),
    (
        "run is not waiting for an answer",
        "답변 대기 중이 아닙니다",
    ),
    (
        "only the latest failed run can be retried",
        "마지막 실패한 실행만 재실행할 수 있습니다",
    ),
    ("issue is not open", "열린 이슈가 아닙니다"),
    ("issue has no run", "실행이 없습니다"),
    ("pull request is not open yet", "PR을 여는 중입니다"),
    ("notice not found", "확인함 항목이 없습니다"),
    ("invalid field value or reference", "값이 올바르지 않습니다"),
    (
        "id or unique field is already in use",
        "이미 사용 중인 값입니다",
    ),
    ("path must be absolute", "저장소 경로는 /로 시작해야 합니다"),
    (
        "max_running must be a positive integer",
        "동시 실행은 1 이상이어야 합니다",
    ),
    (
        "parent would create a cycle",
        "상위 이슈가 서로를 가리킬 수 없습니다",
    ),
    (
        "assignment overrides require a bot",
        "모델과 Effort는 봇에만 지정할 수 있습니다",
    ),
    (
        "cannot override a fixed bot model or effort",
        "봇에 정해진 모델과 Effort는 바꿀 수 없습니다",
    ),
    (
        "github_repo is required to merge on GitHub",
        "GitHub 저장소를 입력하세요",
    ),
];

/// The server's English reason as the screen shows it (SPEC §10.6).
pub fn rejection_text(error: &str) -> String {
    if error.starts_with("only the reviewer can") {
        return "확인자만 할 수 있습니다".into();
    }
    if error.starts_with("row not found") {
        return "대상을 찾을 수 없습니다".into();
    }
    if error.starts_with("invalid ") {
        return "값이 올바르지 않습니다".into();
    }
    if let Some((_, text)) = REJECTIONS.iter().find(|(en, _)| *en == error) {
        return (*text).into();
    }
    // Unknown reasons are server text that was never meant for the screen.
    if error.ends_with(" not found") {
        "대상을 찾을 수 없습니다".into()
    } else {
        "서버가 거절했습니다".into()
    }
}

/// Request ids and new row ids are UUIDv7, which the server's routes require.
pub fn uuid7() -> String {
    uuid::Uuid::now_v7().to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn pending(name: &str, args: Value) -> Pending {
        Pending {
            id: uuid7(),
            name: name.into(),
            args,
            at: "2026-01-02T00:00:00.000Z".into(),
        }
    }

    fn base() -> Rows {
        Rows::from_snapshot(&json!({
            "issues": [
                {"id": "i1", "project_id": "p1", "number": 1, "title": "first", "status": "todo", "deleted_at": null},
                {"id": "c1", "project_id": "p1", "number": 2, "title": "child", "status": "todo", "parent_id": "i1", "deleted_at": null}
            ],
            "notices": [
                {"id": "n1", "type": "review", "issue_id": "i1", "run_id": "r1", "resolved_at": null},
                {"id": "n2", "type": "question", "issue_id": "i1", "run_id": "r1", "in_terminal": true, "resolved_at": null},
                {"id": "n3", "type": "question", "issue_id": "i1", "run_id": "r1", "in_terminal": false, "resolved_at": null},
                {"id": "n4", "type": "failed", "issue_id": "i1", "run_id": "r0", "resolved_at": null}
            ],
            "settings": [{"id": "s1", "key": "max_running", "value": "2"}]
        }))
    }

    #[test]
    fn row_ids_follow_the_table_key() {
        assert_eq!(
            row_id("bots", &json!({"actor_id": "a"})).as_deref(),
            Some("a")
        );
        assert_eq!(
            row_id("settings", &json!({"id": "s", "key": "k"})).as_deref(),
            Some("s")
        );
        assert_eq!(row_id("issues", &json!({"id": "i"})).as_deref(), Some("i"));
        assert_eq!(row_id("issues", &json!({})), None);
    }

    #[test]
    fn deletes_become_tombstones() {
        let rows = apply_changes(
            &base(),
            &[Change {
                seq: 5,
                entity: "issues",
                id: "i1".into(),
                op: Op::Delete,
                row: json!({"id": "i1", "title": "first", "deleted_at": null}),
            }],
        );
        assert!(!live(rows.get("issues", "i1").unwrap()));
        assert!(rows.live_get("issues", "i1").is_none());
        // The base is untouched.
        assert!(base().live_get("issues", "i1").is_some());
    }

    type Check = Box<dyn Fn(&Rows)>;

    #[test]
    fn replay_applies_requests_in_order() {
        let cases: Vec<(&str, Vec<Pending>, Check)> = vec![
            (
                "create fills issue defaults",
                vec![pending(
                    "issue.create",
                    json!({"id": "i9", "title": "new", "project_id": "p1"}),
                )],
                Box::new(|rows| {
                    let row = rows.get("issues", "i9").unwrap();
                    assert_eq!(row["status"], "backlog");
                    assert_eq!(row["number"], Value::Null);
                    assert_eq!(row["created_at"], "2026-01-02T00:00:00.000Z");
                }),
            ),
            (
                "update patches, later wins",
                vec![
                    pending(
                        "issue.update",
                        json!({"id": "i1", "patch": {"status": "done"}}),
                    ),
                    pending(
                        "issue.update",
                        json!({"id": "i1", "patch": {"status": "in_review", "title": "t"}}),
                    ),
                ],
                Box::new(|rows| {
                    let row = rows.get("issues", "i1").unwrap();
                    assert_eq!(
                        (row["status"].as_str(), row["title"].as_str()),
                        (Some("in_review"), Some("t"))
                    );
                    assert_eq!(row["number"], 1);
                }),
            ),
            (
                "moving project drops the number",
                vec![pending(
                    "issue.update",
                    json!({"id": "i1", "patch": {"project_id": "p2"}}),
                )],
                Box::new(|rows| {
                    assert_eq!(rows.get("issues", "i1").unwrap()["number"], Value::Null)
                }),
            ),
            (
                "delete takes sub-issues along",
                vec![pending("issue.delete", json!({"id": "i1"}))],
                Box::new(|rows| {
                    assert!(rows.live_get("issues", "i1").is_none());
                    assert!(rows.live_get("issues", "c1").is_none());
                }),
            ),
            (
                "approve settles the review only",
                vec![pending("issue.approve", json!({"id": "i1"}))],
                Box::new(|rows| {
                    assert!(!rows.get("notices", "n1").unwrap()["resolved_at"].is_null());
                    assert!(rows.get("notices", "n3").unwrap()["resolved_at"].is_null());
                }),
            ),
            (
                "answer leaves the terminal question",
                vec![pending("run.answer", json!({"id": "r1", "body": "yes"}))],
                Box::new(|rows| {
                    assert!(rows.get("notices", "n2").unwrap()["resolved_at"].is_null());
                    assert!(!rows.get("notices", "n3").unwrap()["resolved_at"].is_null());
                }),
            ),
            (
                "retry settles the failure of that run",
                vec![pending("run.retry", json!({"id": "r0"}))],
                Box::new(|rows| {
                    assert!(!rows.get("notices", "n4").unwrap()["resolved_at"].is_null())
                }),
            ),
            (
                "comment create",
                vec![pending(
                    "comment.create",
                    json!({"id": "m1", "issue_id": "i1", "body": "hi"}),
                )],
                Box::new(|rows| assert_eq!(rows.get("comments", "m1").unwrap()["body"], "hi")),
            ),
            (
                "setting.set",
                vec![pending(
                    "setting.set",
                    json!({"key": "max_running", "value": 3}),
                )],
                Box::new(|rows| assert_eq!(rows.get("settings", "s1").unwrap()["value"], 3)),
            ),
        ];
        for (name, list, check) in cases {
            let rows = replay(&base(), &list);
            check(&rows);
            // Replaying never changes the server rows.
            assert_eq!(
                base().get("issues", "i1").unwrap()["status"],
                "todo",
                "{name}"
            );
        }
    }

    #[test]
    fn settle_keeps_accepted_requests_until_their_change_arrives() {
        let a = pending("issue.update", json!({"id": "i1", "patch": {}}));
        let b = pending("issue.update", json!({"id": "i1", "patch": {}}));
        let mut list = vec![a.clone(), b.clone()];
        let mut accepted = HashMap::new();
        let ok = MutationResult::Ok {
            id: a.id.clone(),
            seq: Some(12),
        };
        assert_eq!(settle(&mut list, &mut accepted, 10, Some(&ok)), None);
        assert_eq!(list.len(), 2, "accepted but its change has not arrived");
        let no = MutationResult::Rejected {
            id: b.id.clone(),
            error: "issue is not open".into(),
        };
        assert_eq!(
            settle(&mut list, &mut accepted, 10, Some(&no)).as_deref(),
            Some("issue is not open")
        );
        assert_eq!(list, vec![a.clone()]);
        assert_eq!(settle(&mut list, &mut accepted, 12, None), None);
        assert!(list.is_empty() && accepted.is_empty());
    }

    #[test]
    fn rejection_texts() {
        for (en, ko) in [
            ("only the reviewer can approve", "확인자만 할 수 있습니다"),
            ("row not found: issues", "대상을 찾을 수 없습니다"),
            ("invalid status", "값이 올바르지 않습니다"),
            (
                "run is not waiting for an answer",
                "답변 대기 중이 아닙니다",
            ),
            ("project not found", "대상을 찾을 수 없습니다"),
            ("something else", "서버가 거절했습니다"),
        ] {
            assert_eq!(rejection_text(en), ko);
        }
    }

    #[test]
    fn uuid7_has_version_7() {
        let id = uuid7();
        assert_eq!(id.len(), 36);
        assert_eq!(&id[14..15], "7");
    }
}
