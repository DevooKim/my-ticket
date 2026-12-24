//! What the screens show, derived from the rows: inbox items, issue lists,
//! timelines, and the requests each button sends. Ported from the web
//! (`notices.ts`, `runs.ts`, `timeline.ts`) with SPEC §10.6 words.

use serde_json::{json, Value};

use crate::model::{text, uuid7, Rows};
use crate::time;

pub const STATUSES: [(&str, &str); 6] = [
    ("in_progress", "진행 중"),
    ("in_review", "확인 필요"),
    ("todo", "할 일"),
    ("backlog", "백로그"),
    ("done", "완료"),
    ("canceled", "취소"),
];

pub const PRIORITIES: [&str; 5] = ["없음", "긴급", "높음", "보통", "낮음"];

pub fn status_label(status: &str) -> &'static str {
    STATUSES
        .iter()
        .find(|(k, _)| *k == status)
        .map_or("", |(_, v)| v)
}

fn status_rank(status: &str) -> usize {
    STATUSES
        .iter()
        .position(|(k, _)| *k == status)
        .unwrap_or(STATUSES.len())
}

pub fn priority_label(priority: i64) -> &'static str {
    usize::try_from(priority)
        .ok()
        .and_then(|p| PRIORITIES.get(p))
        .copied()
        .unwrap_or("")
}

pub fn run_state_label(state: &str) -> &'static str {
    match state {
        "queued" => "대기 중",
        "starting" => "시작 중",
        "running" => "실행 중",
        "waiting" => "답변 대기",
        "waiting_children" => "하위 이슈 대기",
        "reviewing" => "확인 대기",
        "finishing" => "마무리 중",
        "succeeded" => "완료",
        "failed" => "실패",
        "canceled" => "취소",
        _ => "",
    }
}

pub fn kind_label(kind: &str) -> &'static str {
    match kind {
        "review" => "리뷰 요청",
        "question" => "질문",
        "failed" => "실패",
        _ => "",
    }
}

pub fn ade_name(ade: &str) -> &str {
    match ade {
        "claude" => "Claude Code",
        "agy" => "Antigravity",
        "codex" => "Codex",
        other => other,
    }
}

/// `LIB-22`, or `LIB-…` before the server has numbered it (SPEC §6.2).
pub fn issue_number(rows: &Rows, issue: &Value) -> String {
    let key = rows
        .get("projects", text(issue, "project_id"))
        .map(|p| text(p, "key"))
        .filter(|k| !k.is_empty())
        .unwrap_or("LIB");
    match issue.get("number").and_then(Value::as_i64) {
        Some(n) => format!("{key}-{n}"),
        None => format!("{key}-…"),
    }
}

pub fn is_bot(rows: &Rows, actor_id: &str) -> bool {
    rows.get("actors", actor_id)
        .is_some_and(|a| text(a, "kind") == "bot")
}

/// An actor's name. Another member's bot goes by "sonnet · 민지" (SPEC §10.2):
/// only my own bots have a `bots` row, so a bot without one is someone else's.
pub fn actor_name(rows: &Rows, actor_id: &str) -> String {
    let Some(actor) = rows.get("actors", actor_id) else {
        return String::new();
    };
    let name = text(actor, "name").to_string();
    if text(actor, "kind") != "bot" || rows.get("bots", actor_id).is_some() {
        return name;
    }
    match rows.get("actors", text(actor, "owner_id")) {
        Some(owner) => format!("{name} · {}", text(owner, "name")),
        None => name,
    }
}

/// Live actors for the assignee picker: people first, then bots, by name.
/// Another member's bot is not offered (SPEC §13.3): only mine have a `bots` row.
pub fn actors(rows: &Rows) -> Vec<Value> {
    let mut list: Vec<Value> = rows
        .live("actors")
        .filter(|a| text(a, "kind") != "bot" || rows.live_get("bots", text(a, "id")).is_some())
        .cloned()
        .collect();
    list.sort_by(|a, b| {
        (text(a, "kind") != "human", text(a, "name"))
            .cmp(&(text(b, "kind") != "human", text(b, "name")))
    });
    list
}

/// An actor as the assignee picker lists it. Picking a bot picks the machine
/// it runs on, so with two runners or more a bot carries its runner's name.
pub fn assignee_label(rows: &Rows, actor: &Value) -> String {
    let name = text(actor, "name").to_string();
    if rows.live("runners").nth(1).is_none() {
        return name;
    }
    rows.live_get("bots", text(actor, "id"))
        .and_then(|bot| rows.live_get("runners", text(bot, "runner_id")))
        .map(|runner| format!("{name} · {}", text(runner, "name")))
        .unwrap_or(name)
}

/// Projects that are not archived, by name.
pub fn projects(rows: &Rows) -> Vec<Value> {
    let mut list: Vec<Value> = rows
        .live("projects")
        .filter(|p| p.get("archived_at").is_none_or(Value::is_null))
        .cloned()
        .collect();
    list.sort_by(|a, b| text(a, "name").cmp(text(b, "name")));
    list
}

#[derive(Clone, Debug)]
pub struct InboxItem {
    pub notice: Value,
    pub issue: Value,
    pub key: String,
    pub project: Option<Value>,
    pub run: Option<Value>,
    pub bot: Option<Value>,
    /// What 승인 sets off, for a review request (SPEC §10.6).
    pub approve_line: Option<String>,
}

/// What happens when a run waiting for review is approved. The server's
/// internal/steps and the web's finish-steps.ts say the same by the same rules.
#[derive(Clone, Debug, Default)]
pub struct Approval {
    /// A sub-issue merging back into its parent's branch.
    pub into_parent: bool,
    /// Merged on GitHub; `pr_number` is 0 until the pull request is open.
    pub pull_request: bool,
    pub pr_number: i64,
    pub squash: bool,
    pub base: String,
    /// A scope `deploy` bot merges a local run by itself.
    pub bot_merges: bool,
    /// The runner tests first: a run without approval whose checks failed.
    pub test: bool,
    pub push: bool,
    pub deploy: bool,
}

/// The object particle after a number as Korean reads it: 을 after 일, 삼,
/// 육, 칠, 팔, 영, 십, 를 after 이, 사, 오, 구.
fn object_particle(n: i64) -> &'static str {
    if matches!(n % 10, 2 | 4 | 5 | 9) {
        "를"
    } else {
        "을"
    }
}

impl Approval {
    /// "승인하면 main에 머지하고 배포합니다".
    pub fn line(&self) -> String {
        if self.into_parent {
            return "승인하면 상위 이슈의 브랜치에 머지합니다".to_string();
        }
        let merge = if self.squash {
            "스쿼시 머지"
        } else {
            "머지"
        };
        let mut verbs = vec![];
        if self.test {
            verbs.push("테스트".to_string());
        }
        verbs.push(match (self.pull_request, self.pr_number) {
            (true, n) if n > 0 => format!("PR #{n}{} {merge}", object_particle(n)),
            (true, _) => format!("PR을 {merge}"),
            _ if self.base.is_empty() => format!("기본 브랜치에 {merge}"),
            _ => format!("{}에 {merge}", self.base),
        });
        if self.push && !self.pull_request {
            verbs.push("push".to_string());
        }
        if self.deploy {
            verbs.push("배포".to_string());
        }
        let last = verbs.len() - 1;
        let chain: String = verbs
            .iter()
            .enumerate()
            .map(|(i, verb)| {
                let end = if i == last {
                    "합니다"
                } else if i + 1 == last && verbs.len() > 2 {
                    "한 뒤 "
                } else {
                    "하고 "
                };
                format!("{verb}{end}")
            })
            .collect();
        let who = if self.bot_merges { "봇이 " } else { "" };
        format!("승인하면 {who}{chain}")
    }
}

/// What approving a run of the rows does. The run settings are the
/// account's own, the bot owner's when the reader owns the bot; for another's
/// bot only the merge is told.
pub fn approval_of(rows: &Rows, run: &Value) -> Option<Approval> {
    let issue = rows.live_get("issues", text(run, "issue_id"))?;
    let project = rows.live_get("projects", text(issue, "project_id"))?;
    let base = text(run, "base_branch").trim();
    let default = text(project, "default_branch").trim();
    let mut a = Approval {
        base: if base.is_empty() { default } else { base }.to_string(),
        squash: text(project, "merge_method") == "squash",
        ..Approval::default()
    };
    if issue.get("parent_id").is_some_and(|p| !p.is_null()) && !base.is_empty() && base != default {
        a.into_parent = true;
        return Some(a);
    }
    a.pull_request =
        text(project, "merge_via") == "github" && !text(project, "github_repo").trim().is_empty();
    a.pr_number = run.get("pr_number").and_then(Value::as_i64).unwrap_or(0);
    let Some(bot) = rows.live_get("bots", text(run, "bot_id")) else {
        return Some(a);
    };
    let settings = rows
        .live("run_settings")
        .find(|r| text(r, "project_id") == text(project, "id"));
    let field = |f: &str| settings.map(|r| text(r, f).trim()).unwrap_or("");
    let approve = settings
        .and_then(|r| r.get("approve"))
        .and_then(Value::as_bool)
        != Some(false);
    let deploy_bot = text(bot, "scope") == "deploy";
    a.bot_merges = deploy_bot && !a.pull_request;
    a.test = !approve && !deploy_bot && !field("test_cmd").is_empty();
    a.push = settings
        .and_then(|r| r.get("push_after_merge"))
        .and_then(Value::as_bool)
        == Some(true);
    a.deploy = !field("deploy_cmd").is_empty();
    Some(a)
}

impl InboxItem {
    pub fn id(&self) -> &str {
        text(&self.notice, "id")
    }

    pub fn kind(&self) -> &str {
        text(&self.notice, "type")
    }

    /// A question the terminal itself asks can only be answered there.
    pub fn in_terminal(&self) -> bool {
        self.kind() == "question" && self.notice.get("in_terminal") == Some(&Value::Bool(true))
    }

    /// The bot's summary, the question, or why it failed.
    pub fn summary(&self) -> String {
        let body = text(&self.notice, "body");
        if !body.is_empty() {
            return body.to_string();
        }
        let run = self.run.as_ref();
        let summary = run.map(|r| text(r, "summary")).unwrap_or("");
        if !summary.is_empty() {
            return summary.to_string();
        }
        run.map(|r| text(r, "error").to_string())
            .unwrap_or_default()
    }

    /// The terminal screen under 터미널에서 확인 필요, without the heading the runner puts first.
    pub fn terminal_screen(&self) -> String {
        const TITLE: &str = "터미널에서 확인 필요";
        let body = text(&self.notice, "body");
        if body == TITLE {
            return String::new();
        }
        body.strip_prefix(&format!("{TITLE}\n\n"))
            .unwrap_or(body)
            .to_string()
    }

    /// Branch and run time for a review, wait for a question, attempt for a failure.
    pub fn meta(&self, now: i64) -> String {
        let run = self.run.as_ref();
        match self.kind() {
            "review" => {
                let mut parts = vec![];
                if let Some(branch) = run.map(|r| text(r, "branch")).filter(|b| !b.is_empty()) {
                    parts.push(branch.to_string());
                }
                parts.extend(self.review_time());
                parts.join(" · ")
            }
            "question" => time::parse(text(&self.notice, "created_at"))
                .map(|asked| format!("{} 대기 중", time::duration(now - asked)))
                .unwrap_or_default(),
            _ => {
                let mut parts = vec![];
                if let Some(attempt) = run.and_then(|r| r.get("attempt")).and_then(Value::as_i64) {
                    parts.push(format!("시도 {attempt}"));
                }
                if let Some(run) = run {
                    if let (Some(s), Some(e)) = (
                        time::parse(text(run, "started_at")),
                        time::parse(text(run, "ended_at")),
                    ) {
                        parts.push(time::duration(e - s));
                    }
                }
                parts.join(" · ")
            }
        }
    }

    /// How long the bot took until it asked for review.
    pub fn review_time(&self) -> Option<String> {
        let start = time::parse(text(self.run.as_ref()?, "started_at"))?;
        let asked = time::parse(text(&self.notice, "created_at"))?;
        Some(time::duration(asked - start))
    }

    /// `PR #12 · CI 통과` when the run opened a pull request (SPEC §10.6).
    pub fn pull_request(&self) -> Option<String> {
        pull_request(self.run.as_ref()?)
    }
}

pub fn pull_request(run: &Value) -> Option<String> {
    let number = run.get("pr_number").and_then(Value::as_i64)?;
    if !text(run, "pr_url").starts_with("https://") {
        return None;
    }
    let ci = match text(run, "checks") {
        "pending" => Some("CI 실행 중"),
        "passing" => Some("CI 통과"),
        "failing" => Some("CI 실패"),
        _ => None,
    };
    Some(match ci {
        Some(ci) => format!("PR #{number} · {ci}"),
        None => format!("PR #{number}"),
    })
}

/// Open inbox items whose issue still exists, newest first (same as the web).
pub fn inbox_items(rows: &Rows) -> Vec<InboxItem> {
    let mut items: Vec<InboxItem> = rows
        .live("notices")
        .filter(|n| n.get("resolved_at").is_none_or(Value::is_null))
        .filter(|n| matches!(text(n, "type"), "review" | "question" | "failed"))
        .filter_map(|notice| {
            let issue = rows.live_get("issues", text(notice, "issue_id"))?.clone();
            let run = rows.get("runs", text(notice, "run_id")).cloned();
            let bot = run
                .as_ref()
                .and_then(|r| rows.get("actors", text(r, "bot_id")))
                .cloned();
            let approve_line = run
                .as_ref()
                .filter(|_| text(notice, "type") == "review")
                .and_then(|r| approval_of(rows, r))
                .map(|a| a.line());
            Some(InboxItem {
                key: issue_number(rows, &issue),
                project: rows.get("projects", text(&issue, "project_id")).cloned(),
                notice: notice.clone(),
                issue,
                run,
                bot,
                approve_line,
            })
        })
        .collect();
    items.sort_by(|a, b| {
        let at = |i: &InboxItem| time::parse(text(&i.notice, "created_at")).unwrap_or(0);
        at(b).cmp(&at(a)).then_with(|| b.id().cmp(a.id()))
    });
    items
}

/// What a run says about itself: why it failed, else its summary; a queued
/// rework says what it was asked to fix.
pub fn run_summary(run: &Value) -> String {
    let t = |f: &str| text(run, f).trim().to_string();
    if text(run, "state") == "queued" {
        let feedback = t("feedback");
        return if feedback.is_empty() {
            String::new()
        } else {
            format!("수정 요청 · {feedback}")
        };
    }
    let error = t("error");
    if error.is_empty() {
        t("summary")
    } else {
        error
    }
}

/// What actually started: `Claude Code · opus · high`.
pub fn run_spec(run: &Value) -> String {
    [
        ade_name(text(run, "ade")),
        text(run, "model"),
        text(run, "effort"),
    ]
    .into_iter()
    .filter(|s| !s.is_empty())
    .collect::<Vec<_>>()
    .join(" · ")
}

/// The execution tools by the names people know them by (SPEC §8.5).
pub fn tool_name(tool: &str) -> &str {
    match tool {
        "tern" => "Tern",
        "herdr" => "Herdr",
        other => other,
    }
}

/// Brings a run's terminal up, typed on its runner's machine. A run keeps the
/// tool it was started with.
pub fn attach_command(run: &Value) -> Option<String> {
    let command = match text(run, "tool") {
        "tern" => "tern focus",
        "herdr" => "hc attach",
        _ => return None,
    };
    let terminal = text(run, "terminal");
    // "mt:" marks a Tern the runner keeps apart; only mt there knows where it is.
    if let Some(number) = terminal.strip_prefix("mt:") {
        return Some(format!("mt open {number}"));
    }
    (!terminal.is_empty()).then(|| format!("{command} {terminal}"))
}

/// The machine to type it on, when there is more than one: another machine's
/// tool may have a terminal under the same number.
pub fn attach_place(rows: &Rows, run: &Value) -> Option<String> {
    if rows.live("runners").count() < 2 {
        return None;
    }
    let name = text(rows.get("runners", text(run, "runner_id"))?, "name");
    (!name.is_empty()).then(|| name.to_string())
}

/// Issues for the list: by status (진행 중 first, as the web groups), newest first within.
pub fn issue_list(rows: &Rows) -> Vec<Value> {
    let mut list: Vec<Value> = rows.live("issues").cloned().collect();
    list.sort_by(|a, b| {
        status_rank(text(a, "status"))
            .cmp(&status_rank(text(b, "status")))
            .then_with(|| text(b, "created_at").cmp(text(a, "created_at")))
            .then_with(|| text(b, "id").cmp(text(a, "id")))
    });
    list
}

/// The runs of an issue, oldest first.
pub fn issue_runs(rows: &Rows, issue_id: &str) -> Vec<Value> {
    let mut runs: Vec<Value> = rows
        .live("runs")
        .filter(|r| text(r, "issue_id") == issue_id)
        .cloned()
        .collect();
    runs.sort_by(|a, b| {
        let attempt = |r: &Value| r.get("attempt").and_then(Value::as_i64).unwrap_or(0);
        attempt(a)
            .cmp(&attempt(b))
            .then_with(|| text(a, "created_at").cmp(text(b, "created_at")))
    });
    runs
}

pub fn latest_run(rows: &Rows, issue_id: &str) -> Option<Value> {
    issue_runs(rows, issue_id).pop()
}

#[derive(Clone, Debug)]
pub enum Entry {
    Comment(Value),
    Activity(Value),
    Run(Value),
}

impl Entry {
    fn at(&self) -> &str {
        match self {
            Entry::Comment(v) | Entry::Activity(v) | Entry::Run(v) => text(v, "created_at"),
        }
    }

    fn id(&self) -> &str {
        match self {
            Entry::Comment(v) | Entry::Activity(v) | Entry::Run(v) => text(v, "id"),
        }
    }
}

/// Comments, activities and runs of an issue in time order (SPEC §10.2).
pub fn timeline(rows: &Rows, issue_id: &str) -> Vec<Entry> {
    let of = |table: &str| -> Vec<Value> {
        rows.live(table)
            .filter(|r| text(r, "issue_id") == issue_id)
            .cloned()
            .collect()
    };
    let mut items: Vec<Entry> = of("comments")
        .into_iter()
        .map(Entry::Comment)
        .chain(of("activities").into_iter().map(Entry::Activity))
        .chain(of("runs").into_iter().map(Entry::Run))
        .collect();
    items.sort_by(|a, b| a.at().cmp(b.at()).then_with(|| a.id().cmp(b.id())));
    items
}

// 로/으로 follows the last syllable; non-Hangul endings (bot names) take 로.
fn toward(word: &str) -> &'static str {
    let Some(last) = word.chars().last() else {
        return "로";
    };
    let code = last as i64 - 0xac00;
    let batchim = code % 28;
    if (0..=11171).contains(&code) && batchim != 0 && batchim != 8 {
        "으로"
    } else {
        "로"
    }
}

/// "상태를 할 일에서 진행 중으로 변경", the same sentences as the web.
pub fn describe_activity(rows: &Rows, activity: &Value) -> String {
    let from = activity.get("from_value").and_then(Value::as_str);
    let to = activity.get("to_value").and_then(Value::as_str);
    let change = |label: &str, show: &dyn Fn(Option<&str>) -> String, quote: &str| {
        let after = show(to);
        format!(
            "{label} {quote}{}{quote}에서 {quote}{after}{quote}{} 변경",
            show(from),
            toward(&after)
        )
    };
    match text(activity, "type") {
        "status" => change(
            "상태를",
            &|v| {
                let v = v.unwrap_or("");
                let label = status_label(v);
                if label.is_empty() {
                    v.to_string()
                } else {
                    label.to_string()
                }
            },
            "",
        ),
        "priority" => change(
            "우선순위를",
            &|v| {
                let v = v.unwrap_or("");
                v.parse::<i64>()
                    .map(priority_label)
                    .map(str::to_string)
                    .unwrap_or(v.to_string())
            },
            "",
        ),
        "assignee_id" => change(
            "담당자를",
            &|v| match v {
                Some(id) if !id.is_empty() => actor_name(rows, id),
                _ => "담당자 없음".into(),
            },
            "",
        ),
        "reviewer_id" => change(
            "확인자를",
            &|v| match v {
                Some(id) if !id.is_empty() => actor_name(rows, id),
                _ => "없음".into(),
            },
            "",
        ),
        "title" => change("제목을", &|v| v.unwrap_or("").to_string(), "\""),
        // Who changed what the bot reads, not the text (SPEC §8.7).
        "description" => "설명을 고침".into(),
        "child_approve" => format!("하위 이슈 {} 승인", child_key(rows, to)),
        "child_rework" => match from.filter(|f| !f.is_empty()) {
            Some(note) => format!("하위 이슈 {} 수정 요청: {note}", child_key(rows, to)),
            None => format!("하위 이슈 {} 수정 요청", child_key(rows, to)),
        },
        other => format!("{other} 변경"),
    }
}

fn child_key(rows: &Rows, id: Option<&str>) -> String {
    let id = id.unwrap_or("");
    rows.get("issues", id)
        .map(|i| issue_number(rows, i))
        .unwrap_or_else(|| id.to_string())
}

/// Sub-issues of a parent under review: done/total and a line each (SPEC §10.2).
pub struct ChildSummary {
    pub done: usize,
    pub lines: Vec<(String, String, String, String)>,
}

pub fn child_summary(rows: &Rows, issue_id: &str) -> Option<ChildSummary> {
    let mut children: Vec<&Value> = rows
        .live("issues")
        .filter(|i| text(i, "parent_id") == issue_id)
        .collect();
    if children.is_empty() {
        return None;
    }
    children.sort_by(|a, b| {
        text(a, "created_at")
            .cmp(text(b, "created_at"))
            .then_with(|| text(a, "id").cmp(text(b, "id")))
    });
    let done = children
        .iter()
        .filter(|c| text(c, "status") == "done")
        .count();
    let lines = children
        .iter()
        .map(|c| {
            let line = latest_run(rows, text(c, "id"))
                .filter(|r| matches!(text(r, "state"), "succeeded" | "reviewing"))
                .map(|r| text(&r, "summary").to_string())
                .unwrap_or_default();
            (
                text(c, "status").to_string(),
                issue_number(rows, c),
                text(c, "title").to_string(),
                line,
            )
        })
        .collect();
    Some(ChildSummary { done, lines })
}

/// The named requests the screens send (SPEC §7.3), as (name, args).
pub mod req {
    use super::*;

    pub fn approve(issue_id: &str) -> (&'static str, Value) {
        ("issue.approve", json!({"id": issue_id}))
    }

    pub fn rework(issue_id: &str, body: &str) -> Option<(&'static str, Value)> {
        let body = body.trim();
        (!body.is_empty()).then(|| ("issue.rework", json!({"id": issue_id, "body": body})))
    }

    pub fn answer(run_id: &str, body: &str) -> Option<(&'static str, Value)> {
        let body = body.trim();
        (!body.is_empty()).then(|| ("run.answer", json!({"id": run_id, "body": body})))
    }

    pub fn retry(run_id: &str) -> (&'static str, Value) {
        ("run.retry", json!({"id": run_id}))
    }

    pub fn resolve(notice_id: &str) -> (&'static str, Value) {
        ("notice.resolve", json!({"id": notice_id}))
    }

    pub fn set_status(issue_id: &str, status: &str) -> (&'static str, Value) {
        (
            "issue.update",
            json!({"id": issue_id, "patch": {"status": status}}),
        )
    }

    /// An empty id clears the assignee.
    pub fn set_assignee(issue_id: &str, actor_id: &str) -> (&'static str, Value) {
        let value = if actor_id.is_empty() {
            Value::Null
        } else {
            json!(actor_id)
        };
        (
            "issue.update",
            json!({"id": issue_id, "patch": {"assignee_id": value}}),
        )
    }

    pub fn comment(issue_id: &str, body: &str) -> Option<(&'static str, Value)> {
        let body = body.trim();
        (!body.is_empty()).then(|| {
            (
                "comment.create",
                json!({"id": uuid7(), "issue_id": issue_id, "body": body}),
            )
        })
    }

    /// Quick entry (SPEC §10.2): title, project, assignee, status. The new id is in the args.
    pub fn create_issue(
        title: &str,
        project_id: &str,
        status: &str,
        assignee_id: Option<&str>,
    ) -> Option<(&'static str, Value)> {
        let title = title.trim();
        if title.is_empty() || project_id.is_empty() {
            return None;
        }
        Some((
            "issue.create",
            json!({
                "id": uuid7(), "title": title, "project_id": project_id, "status": status,
                "assignee_id": assignee_id.filter(|a| !a.is_empty()),
            }),
        ))
    }
}

/// A runner the server knows, as the sidebar shows it (web `runnerLines`, §10.6).
#[derive(Clone, Debug, PartialEq)]
pub struct RunnerLine {
    pub name: String,
    pub text: String,
    pub connected: bool,
    /// Only with one runner, as the web.
    pub tool: Option<String>,
}

const RUNNER_QUIET_MS: i64 = 90_000;
const RUNNER_LINES_MAX: usize = 3;

/// 0 connected, 1 never connected, 2 dropped out.
fn runner_state(runner: &Value, now: i64) -> usize {
    match time::parse(text(runner, "last_seen_at")) {
        Some(seen) if now - seen <= RUNNER_QUIET_MS => 0,
        Some(_) => 2,
        None => 1,
    }
}

const RUNNER_STATE_TEXT: [&str; 3] = ["연결됨", "연결 대기", "연결 끊김"];

/// The account's runners under the sidebar: one line each while there are
/// few, else one line with the worst state among them.
pub fn runner_lines(rows: &Rows, now: i64) -> Vec<RunnerLine> {
    let mut runners: Vec<&Value> = rows.live("runners").collect();
    runners.sort_by(|a, b| text(a, "id").cmp(text(b, "id")));
    if runners.len() > RUNNER_LINES_MAX {
        let states: Vec<usize> = runners.iter().map(|r| runner_state(r, now)).collect();
        let worst = states.iter().copied().max().unwrap_or(0);
        let text = if worst == 0 {
            RUNNER_STATE_TEXT[0].to_string()
        } else {
            let n = states.iter().filter(|s| **s == worst).count();
            format!("{} {n}개", RUNNER_STATE_TEXT[worst])
        };
        return vec![RunnerLine {
            name: format!("러너 {}개", runners.len()),
            text,
            connected: worst == 0,
            tool: None,
        }];
    }
    let one = runners.len() == 1;
    runners
        .iter()
        .map(|r| {
            let state = runner_state(r, now);
            let tool = text(r, "tool");
            RunnerLine {
                name: text(r, "name").to_string(),
                text: RUNNER_STATE_TEXT[state].to_string(),
                connected: state == 0,
                tool: (one && !tool.is_empty()).then(|| tool_name(tool).to_string()),
            }
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn rows() -> Rows {
        Rows::from_snapshot(&json!({
            "projects": [{"id": "p1", "key": "WEB", "name": "web", "deleted_at": null}],
            "actors": [
                {"id": "me", "kind": "human", "name": "나"},
                {"id": "b1", "kind": "bot", "name": "claude-opus"}
            ],
            "issues": [
                {"id": "i1", "project_id": "p1", "number": 22, "title": "목록 이미지 늦게 뜸", "status": "in_review", "created_at": "2026-12-01T00:00:00Z"},
                {"id": "i2", "project_id": "p1", "number": null, "title": "알림 시간 설정", "status": "todo", "created_at": "2026-12-02T00:00:00Z"},
                {"id": "c1", "project_id": "p1", "number": 23, "title": "썸네일", "status": "done", "parent_id": "i1", "created_at": "2026-12-01T01:00:00Z"},
                {"id": "c2", "project_id": "p1", "number": 24, "title": "캐시", "status": "todo", "parent_id": "i1", "created_at": "2026-12-01T02:00:00Z"},
                {"id": "gone", "project_id": "p1", "number": 9, "title": "x", "status": "todo", "deleted_at": "2026-12-01T00:00:00Z"}
            ],
            "runs": [
                {"id": "r1", "issue_id": "i1", "bot_id": "b1", "attempt": 1, "state": "reviewing", "branch": "mt/web-22",
                 "started_at": "2026-12-03T10:00:00Z", "summary": "썸네일 320px로 변경", "ade": "claude", "model": "opus", "effort": "",
                 "pr_number": 12, "pr_url": "https://github.com/acme/web/pull/12", "checks": "passing", "created_at": "2026-12-03T10:00:00Z"},
                {"id": "r2", "issue_id": "i2", "bot_id": "b1", "attempt": 2, "state": "failed", "error": "저장소 경로 없음",
                 "started_at": "2026-12-03T10:00:00Z", "ended_at": "2026-12-03T10:02:00Z"},
                {"id": "rc1", "issue_id": "c1", "attempt": 1, "state": "succeeded", "summary": "320px"}
            ],
            "notices": [
                {"id": "n1", "type": "review", "issue_id": "i1", "run_id": "r1", "body": "", "created_at": "2026-12-03T10:12:00Z", "resolved_at": null},
                {"id": "n2", "type": "failed", "issue_id": "i2", "run_id": "r2", "body": "", "created_at": "2026-12-03T10:13:00Z", "resolved_at": null},
                {"id": "n3", "type": "question", "issue_id": "i2", "run_id": "r2", "in_terminal": true,
                 "body": "터미널에서 확인 필요\n\nTrust this folder?", "created_at": "2026-12-03T10:14:00Z", "resolved_at": null},
                {"id": "n4", "type": "review", "issue_id": "gone", "created_at": "2026-12-03T10:15:00Z", "resolved_at": null},
                {"id": "n5", "type": "review", "issue_id": "i1", "created_at": "2026-12-03T10:16:00Z", "resolved_at": "2026-12-03T10:17:00Z"},
                {"id": "n6", "type": "assigned", "issue_id": "i1", "actor_id": "u1", "created_at": "2026-12-03T10:18:00Z", "resolved_at": null},
                {"id": "n7", "type": "mention", "issue_id": "i1", "actor_id": "u1", "body": "@minji 확인", "created_at": "2026-12-03T10:19:00Z", "resolved_at": null},
                {"id": "n8", "type": "added", "issue_id": null, "project_id": "p1", "actor_id": "u1", "created_at": "2026-12-03T10:20:00Z", "resolved_at": null},
                {"id": "n9", "type": "canceled", "issue_id": "i1", "run_id": "r1", "actor_id": "u1", "body": "claude-opus", "created_at": "2026-12-03T10:21:00Z", "resolved_at": null}
            ],
            "comments": [{"id": "m1", "issue_id": "i1", "body": "확인", "created_at": "2026-12-03T10:05:00Z"}],
            "activities": [{"id": "a1", "issue_id": "i1", "type": "status", "from_value": "todo", "to_value": "in_progress", "created_at": "2026-12-03T09:59:00Z"}]
        }))
    }

    #[test]
    fn inbox_lists_open_items_newest_first() {
        let rows = rows();
        let items = inbox_items(&rows);
        let ids: Vec<&str> = items.iter().map(InboxItem::id).collect();
        assert_eq!(
            ids,
            ["n3", "n2", "n1"],
            "resolved and deleted-issue items are left out"
        );
        let review = &items[2];
        assert_eq!(review.key, "WEB-22");
        assert_eq!(review.summary(), "썸네일 320px로 변경");
        let now = time::parse("2026-12-03T10:20:00Z").unwrap();
        assert_eq!(review.meta(now), "mt/web-22 · 12분");
        assert_eq!(review.pull_request().as_deref(), Some("PR #12 · CI 통과"));
        assert_eq!(text(review.bot.as_ref().unwrap(), "name"), "claude-opus");
        assert_eq!(items[1].summary(), "저장소 경로 없음");
        assert_eq!(items[1].meta(now), "시도 2 · 2분");
        assert_eq!(items[1].key, "WEB-…");
        assert!(items[0].in_terminal());
        assert_eq!(items[0].terminal_screen(), "Trust this folder?");
        assert_eq!(items[0].meta(now), "6분 대기 중");
    }

    #[test]
    fn issue_list_timeline_and_children() {
        let rows = rows();
        let list = issue_list(&rows);
        let ids: Vec<&str> = list.iter().map(|i| text(i, "id")).collect();
        assert_eq!(ids, ["i1", "i2", "c2", "c1"]);
        let entries = timeline(&rows, "i1");
        assert!(matches!(entries[0], Entry::Activity(_)));
        assert!(matches!(entries[1], Entry::Run(_)));
        assert!(matches!(entries[2], Entry::Comment(_)));
        if let Entry::Activity(a) = &entries[0] {
            assert_eq!(
                describe_activity(&rows, a),
                "상태를 할 일에서 진행 중으로 변경"
            );
        }
        let summary = child_summary(&rows, "i1").unwrap();
        assert_eq!(summary.done, 1);
        assert_eq!(
            summary.lines[0],
            (
                "done".into(),
                "WEB-23".into(),
                "썸네일".into(),
                "320px".into()
            )
        );
        assert_eq!(summary.lines[1].3, "");
        assert!(child_summary(&rows, "i2").is_none());
        assert_eq!(
            run_spec(rows.get("runs", "r1").unwrap()),
            "Claude Code · opus"
        );
        for (tool, want) in [
            ("tern", Some("tern focus 4294967297")),
            ("herdr", Some("hc attach 4294967297")),
            ("fake", None),
        ] {
            let run = json!({"tool": tool, "terminal": "4294967297"});
            assert_eq!(attach_command(&run).as_deref(), want);
        }
        assert_eq!(
            run_summary(&json!({"state": "queued", "feedback": "테스트 추가"})),
            "수정 요청 · 테스트 추가"
        );
    }

    #[test]
    fn activity_sentences() {
        let rows = rows();
        for (activity, want) in [
            (
                json!({"type": "assignee_id", "from_value": null, "to_value": "b1"}),
                "담당자를 담당자 없음에서 claude-opus로 변경",
            ),
            (
                json!({"type": "priority", "from_value": "0", "to_value": "1"}),
                "우선순위를 없음에서 긴급으로 변경",
            ),
            (
                json!({"type": "title", "from_value": "a", "to_value": "목록"}),
                "제목을 \"a\"에서 \"목록\"으로 변경",
            ),
            (
                json!({"type": "child_approve", "to_value": "c1"}),
                "하위 이슈 WEB-23 승인",
            ),
            (
                json!({"type": "child_rework", "from_value": "캐시 추가", "to_value": "c1"}),
                "하위 이슈 WEB-23 수정 요청: 캐시 추가",
            ),
        ] {
            assert_eq!(describe_activity(&rows, &activity), want);
        }
    }

    #[test]
    fn requests() {
        assert_eq!(req::approve("i1"), ("issue.approve", json!({"id": "i1"})));
        assert_eq!(req::rework("i1", "  "), None);
        assert_eq!(
            req::rework("i1", " 테스트 추가 \n"),
            Some(("issue.rework", json!({"id": "i1", "body": "테스트 추가"})))
        );
        assert_eq!(
            req::answer("r1", "오전 9시"),
            Some(("run.answer", json!({"id": "r1", "body": "오전 9시"})))
        );
        assert_eq!(req::retry("r2"), ("run.retry", json!({"id": "r2"})));
        assert_eq!(req::resolve("n2"), ("notice.resolve", json!({"id": "n2"})));
        assert_eq!(
            req::set_assignee("i1", ""),
            (
                "issue.update",
                json!({"id": "i1", "patch": {"assignee_id": null}})
            )
        );
        let (name, args) = req::comment("i1", "좋아요").unwrap();
        assert_eq!(
            (name, args["issue_id"].as_str(), args["body"].as_str()),
            ("comment.create", Some("i1"), Some("좋아요"))
        );
        assert_eq!(args["id"].as_str().unwrap().len(), 36);
        let (_, args) = req::create_issue(" 알림 시간 설정 ", "p1", "todo", Some("b1")).unwrap();
        assert_eq!(
            (
                args["title"].as_str(),
                args["status"].as_str(),
                args["assignee_id"].as_str()
            ),
            (Some("알림 시간 설정"), Some("todo"), Some("b1"))
        );
        assert_eq!(
            req::create_issue("x", "p1", "backlog", Some("")).unwrap().1["assignee_id"],
            Value::Null
        );
        assert!(req::create_issue(" ", "p1", "todo", None).is_none());
        assert!(req::create_issue("x", "", "todo", None).is_none());
    }

    #[test]
    fn assignee_names_the_runner_only_when_there_are_two() {
        let mut snapshot = json!({
            "actors": [
                {"id": "me", "kind": "human", "name": "나"},
                {"id": "b1", "kind": "bot", "name": "claude-opus"},
                {"id": "b2", "kind": "bot", "name": "server-opus"}
            ],
            "bots": [
                {"actor_id": "b1", "runner_id": "mac"},
                {"actor_id": "b2", "runner_id": "home"}
            ],
            "runners": [{"id": "mac", "name": "mac"}]
        });
        let labels = |snapshot: &Value| {
            let rows = Rows::from_snapshot(snapshot);
            actors(&rows)
                .iter()
                .map(|a| assignee_label(&rows, a))
                .collect::<Vec<_>>()
        };
        assert_eq!(labels(&snapshot), ["나", "claude-opus", "server-opus"]);
        snapshot["runners"]
            .as_array_mut()
            .unwrap()
            .push(json!({"id": "home", "name": "home"}));
        assert_eq!(
            labels(&snapshot),
            ["나", "claude-opus · mac", "server-opus · home"]
        );
    }

    #[test]
    fn another_members_bot_reads_bot_and_owner_and_its_reduced_run_draws() {
        // A member's view (SPEC §7.6): their bot has no bots row here, and
        // its run comes with the owner-only columns null.
        let rows = Rows::from_snapshot(&json!({
            "actors": [
                {"id": "me", "kind": "human", "name": "서연"},
                {"id": "minji", "kind": "human", "name": "민지"},
                {"id": "mine", "kind": "bot", "name": "claude-opus", "owner_id": "me"},
                {"id": "hers", "kind": "bot", "name": "sonnet", "owner_id": "minji"}
            ],
            "bots": [{"actor_id": "mine", "runner_id": "mac"}],
            "runs": [{"id": "r9", "issue_id": "i9", "bot_id": "hers", "attempt": 1, "state": "running",
                "summary": null, "ade": null, "model": null, "effort": null, "runner_id": null, "terminal": null,
                "branch": null, "error": null, "feedback": null, "pr_number": 7, "pr_url": "https://github.com/acme/web/pull/7"}],
            "activities": [{"id": "a9", "issue_id": "i9", "actor_id": "minji", "type": "description",
                "from_value": null, "to_value": null, "created_at": "2026-12-03T09:59:00Z"}]
        }));
        assert_eq!(actor_name(&rows, "hers"), "sonnet · 민지");
        assert_eq!(actor_name(&rows, "mine"), "claude-opus");
        let names: Vec<String> = actors(&rows)
            .iter()
            .map(|a| text(a, "name").to_string())
            .collect();
        assert_eq!(names, ["민지", "서연", "claude-opus"]);
        let run = rows.get("runs", "r9").unwrap();
        assert_eq!(run_spec(run), "");
        assert_eq!(run_summary(run), "");
        assert_eq!(attach_command(run), None);
        assert_eq!(attach_command(&json!({"tool": "tern"})), None);
        assert_eq!(
            attach_command(&json!({"tool": "tern", "terminal": "mt:7"})).as_deref(),
            Some("mt open 7")
        );
        assert_eq!(
            describe_activity(&rows, rows.get("activities", "a9").unwrap()),
            "설명을 고침"
        );
    }

    // The same cases as the server's internal/steps and the web's finish-steps.test.ts (SPEC §10.6).
    #[test]
    fn approval_lines() {
        let local = |f: fn(&mut Approval)| {
            let mut a = Approval {
                base: "main".into(),
                ..Approval::default()
            };
            f(&mut a);
            a.line()
        };
        let pr = |n: i64, f: fn(&mut Approval)| {
            let mut a = Approval {
                pull_request: true,
                pr_number: n,
                ..Approval::default()
            };
            f(&mut a);
            a.line()
        };
        for (got, want) in [
            (local(|_| {}), "승인하면 main에 머지합니다"),
            (
                local(|a| a.deploy = true),
                "승인하면 main에 머지하고 배포합니다",
            ),
            (
                local(|a| {
                    a.push = true;
                    a.deploy = true
                }),
                "승인하면 main에 머지하고 push한 뒤 배포합니다",
            ),
            (
                local(|a| {
                    a.base = "trunk".into();
                    a.squash = true
                }),
                "승인하면 trunk에 스쿼시 머지합니다",
            ),
            (
                pr(18, |a| a.squash = true),
                "승인하면 PR #18을 스쿼시 머지합니다",
            ),
            (
                pr(12, |a| a.deploy = true),
                "승인하면 PR #12를 머지하고 배포합니다",
            ),
            (pr(0, |_| {}), "승인하면 PR을 머지합니다"),
            (pr(3, |a| a.push = true), "승인하면 PR #3을 머지합니다"),
            (
                local(|a| {
                    a.into_parent = true;
                    a.deploy = true
                }),
                "승인하면 상위 이슈의 브랜치에 머지합니다",
            ),
            (
                local(|a| {
                    a.bot_merges = true;
                    a.deploy = true
                }),
                "승인하면 봇이 main에 머지하고 배포합니다",
            ),
            (
                pr(7, |a| a.test = true),
                "승인하면 테스트하고 PR #7을 머지합니다",
            ),
            (
                pr(9, |a| {
                    a.test = true;
                    a.deploy = true
                }),
                "승인하면 테스트하고 PR #9를 머지한 뒤 배포합니다",
            ),
            (pr(10, |_| {}), "승인하면 PR #10을 머지합니다"),
        ] {
            assert_eq!(got, want);
        }
    }

    #[test]
    fn approval_of_reads_the_rows() {
        let rows = Rows::from_snapshot(&json!({
            "projects": [{"id": "p1", "default_branch": "main", "merge_via": "local", "merge_method": "squash"},
                {"id": "p2", "default_branch": "main", "merge_via": "github", "github_repo": "acme/web", "merge_method": "merge"}],
            "run_settings": [{"id": "s1", "project_id": "p1", "approve": true, "deploy_cmd": "make deploy", "push_after_merge": true},
                {"id": "s2", "project_id": "p2", "approve": false, "test_cmd": "make test"}],
            "bots": [{"actor_id": "b1", "scope": "commit"}, {"actor_id": "b2", "scope": "deploy"}],
            "issues": [{"id": "i1", "project_id": "p1"}, {"id": "i2", "project_id": "p1", "parent_id": "i1"},
                {"id": "i3", "project_id": "p2"}, {"id": "i4", "project_id": "p2", "parent_id": "i3"}]
        }));
        let line = |run: Value| approval_of(&rows, &run).map(|a| a.line());
        for (run, want) in [
            (
                json!({"issue_id": "i1", "bot_id": "b1", "base_branch": "main"}),
                "승인하면 main에 스쿼시 머지하고 push한 뒤 배포합니다",
            ),
            (
                json!({"issue_id": "i2", "bot_id": "b1", "base_branch": "mt/web-1"}),
                "승인하면 상위 이슈의 브랜치에 머지합니다",
            ),
            (
                json!({"issue_id": "i3", "bot_id": "b1", "base_branch": "main", "pr_number": 18}),
                "승인하면 테스트하고 PR #18을 머지합니다",
            ),
            (
                json!({"issue_id": "i4", "bot_id": "b2", "base_branch": "main"}),
                "승인하면 PR을 머지합니다",
            ),
            (
                json!({"issue_id": "i1", "bot_id": "b2", "base_branch": "main"}),
                "승인하면 봇이 main에 스쿼시 머지하고 push한 뒤 배포합니다",
            ),
            (
                json!({"issue_id": "i1", "bot_id": "theirs", "base_branch": "main"}),
                "승인하면 main에 스쿼시 머지합니다",
            ),
        ] {
            assert_eq!(line(run).as_deref(), Some(want));
        }
        assert_eq!(line(json!({"issue_id": "gone"})), None);
    }

    #[test]
    fn runner_lines_follow_the_web() {
        let now = time::parse("2026-12-04T10:00:00Z").unwrap();
        let rows = |runners: Value| Rows::from_snapshot(&json!({ "runners": runners }));
        let one = rows(
            json!([{"id": "r1", "name": "mac", "tool": "tern", "last_seen_at": "2026-12-04T09:59:30Z"}]),
        );
        let run = json!({"tool": "tern", "terminal": "1", "runner_id": "r1"});
        assert_eq!(attach_place(&one, &run), None);
        assert_eq!(
            runner_lines(&one, now),
            [RunnerLine {
                name: "mac".into(),
                text: "연결됨".into(),
                connected: true,
                tool: Some("Tern".into())
            }]
        );
        let two = rows(json!([
            {"id": "r2", "name": "server", "tool": "herdr", "last_seen_at": "2026-12-04T09:00:00Z"},
            {"id": "r1", "name": "mac", "tool": "tern", "last_seen_at": ""},
        ]));
        assert_eq!(attach_place(&two, &run).as_deref(), Some("mac"));
        assert_eq!(attach_place(&two, &json!({"runner_id": "gone"})), None);
        let lines = runner_lines(&two, now);
        assert_eq!(
            lines
                .iter()
                .map(|l| (l.name.as_str(), l.text.as_str(), l.tool.is_none()))
                .collect::<Vec<_>>(),
            [("mac", "연결 대기", true), ("server", "연결 끊김", true)]
        );
        let many = rows(json!([
            {"id": "r1", "name": "a", "last_seen_at": "2026-12-04T09:59:30Z"},
            {"id": "r2", "name": "b", "last_seen_at": "2026-12-04T09:00:00Z"},
            {"id": "r3", "name": "c", "last_seen_at": "2026-12-04T09:00:00Z"},
            {"id": "r4", "name": "d", "last_seen_at": "2026-12-04T09:59:30Z"},
        ]));
        assert_eq!(
            runner_lines(&many, now),
            [RunnerLine {
                name: "러너 4개".into(),
                text: "연결 끊김 2개".into(),
                connected: false,
                tool: None
            }]
        );
        assert!(runner_lines(&Rows::default(), now).is_empty());
    }
}
