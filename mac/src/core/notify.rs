//! Which inbox items deserve a system notification and what it says (SPEC §11,
//! the same text the web push sends). Posting it is the shell's job.

use std::collections::HashMap;

use serde_json::Value;

use crate::model::{text, Rows};
use crate::view::{inbox_items, kind_label, InboxItem};

#[derive(Clone, Debug, PartialEq)]
pub struct Note {
    pub notice_id: String,
    pub issue_id: String,
    pub title: String,
    pub body: String,
}

/// Remembers what has been seen so a notice is announced once, and again only
/// when its text changes (a second question joins the first).
#[derive(Default)]
pub struct Notifier {
    seen: Option<HashMap<String, String>>,
}

impl Notifier {
    /// The first call with a synced copy (`ready`) only records what is
    /// already open: items from before the app started, or from before the
    /// first sign-in, are not news.
    pub fn update(&mut self, rows: &Rows, ready: bool) -> Vec<Note> {
        if !ready {
            return Vec::new();
        }
        let items = inbox_items(rows);
        let current: HashMap<String, String> = items
            .iter()
            .map(|i| (i.id().to_string(), text(&i.notice, "body").to_string()))
            .collect();
        let Some(seen) = self.seen.replace(current) else {
            return Vec::new();
        };
        items
            .iter()
            .filter(|i| seen.get(i.id()) != Some(&text(&i.notice, "body").to_string()))
            .filter(|i| kind_on(rows, i.kind()))
            .map(note)
            .collect()
    }
}

/// `push_review`, `push_question`, `push_failed`: unset means on.
fn kind_on(rows: &Rows, kind: &str) -> bool {
    match rows
        .get("settings", &format!("push_{kind}"))
        .and_then(|s| s.get("value"))
    {
        Some(Value::Bool(on)) => *on,
        Some(Value::String(s)) => s != "false",
        _ => true,
    }
}

fn one_line(text: &str) -> String {
    let first = text.trim().lines().next().unwrap_or("").trim();
    let chars: Vec<char> = first.chars().collect();
    if chars.len() > 120 {
        chars[..119].iter().collect::<String>() + "…"
    } else {
        first.to_string()
    }
}

fn note(item: &InboxItem) -> Note {
    let numbered = item.issue.get("number").and_then(Value::as_i64).is_some();
    let title = if numbered {
        format!("{} · {}", kind_label(item.kind()), item.key)
    } else {
        kind_label(item.kind()).to_string()
    };
    let summary = one_line(&item.summary());
    let mut body = text(&item.issue, "title").to_string();
    if !summary.is_empty() {
        body.push('\n');
        body.push_str(&summary);
    }
    Note {
        notice_id: item.id().to_string(),
        issue_id: text(&item.issue, "id").to_string(),
        title,
        body,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn rows(notices: Value, settings: Value) -> Rows {
        Rows::from_snapshot(&json!({
            "projects": [{"id": "p", "key": "WEB"}],
            "issues": [{"id": "i", "project_id": "p", "number": 3, "title": "알림 시간 설정"}],
            "runs": [{"id": "r", "issue_id": "i", "summary": "설정 화면 추가\n테스트 통과"}],
            "notices": notices,
            "settings": settings,
        }))
    }

    impl Notifier {
        fn update_ready(&mut self, rows: &Rows) -> Vec<Note> {
            self.update(rows, true)
        }
    }

    #[test]
    fn nothing_open_at_the_first_sync_is_news() {
        let mut n = Notifier::default();
        // A fresh device: nothing stored yet, then the first bootstrap brings open items.
        assert!(n.update(&Rows::default(), false).is_empty());
        let open = json!([{"id": "n1", "type": "review", "issue_id": "i", "body": ""}]);
        assert!(n.update(&rows(open, json!([])), true).is_empty());
    }

    #[test]
    fn announces_new_and_changed_items_once() {
        let mut n = Notifier::default();
        let old = json!({"id": "n0", "type": "failed", "issue_id": "i", "body": "x"});
        assert!(
            n.update_ready(&rows(json!([old.clone()]), json!([])))
                .is_empty(),
            "open before start"
        );

        let review =
            json!({"id": "n1", "type": "review", "issue_id": "i", "run_id": "r", "body": ""});
        let notes = n.update_ready(&rows(json!([old.clone(), review.clone()]), json!([])));
        assert_eq!(
            notes,
            [Note {
                notice_id: "n1".into(),
                issue_id: "i".into(),
                title: "리뷰 요청 · WEB-3".into(),
                body: "알림 시간 설정\n설정 화면 추가".into()
            }]
        );
        assert!(n
            .update_ready(&rows(json!([old.clone(), review.clone()]), json!([])))
            .is_empty());

        let ask = json!({"id": "n2", "type": "question", "issue_id": "i", "body": "몇 시?"});
        let more =
            json!({"id": "n2", "type": "question", "issue_id": "i", "body": "몇 시?\n분 단위?"});
        assert_eq!(n.update_ready(&rows(json!([ask]), json!([]))).len(), 1);
        assert_eq!(
            n.update_ready(&rows(json!([more]), json!([]))).len(),
            1,
            "a joined question is news"
        );

        // Switched off in settings.
        let fail =
            json!({"id": "n3", "type": "failed", "issue_id": "i", "body": "저장소 경로 없음"});
        let off = json!([{"key": "push_failed", "value": "false"}]);
        assert!(n.update_ready(&rows(json!([fail]), off)).is_empty());
    }
}
