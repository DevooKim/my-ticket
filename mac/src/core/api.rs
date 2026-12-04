//! The SPEC §7 wire format: what the app sends and how it reads the answers.
//! Parsing is separate from the HTTP calls so it can be tested without a server.

use std::time::Duration;

use serde_json::{json, Value};

use crate::model::{row_id, table_name, Change, MutationResult, Op, Pending};
use crate::{Error, Result};

/// The server address as typed, without a trailing slash.
pub fn normalize_server(input: &str) -> Option<String> {
    let trimmed = input.trim().trim_end_matches('/');
    let rest = trimmed
        .strip_prefix("https://")
        .or_else(|| trimmed.strip_prefix("http://"))?;
    if rest.is_empty() || rest.contains(char::is_whitespace) {
        return None;
    }
    Some(trimmed.to_string())
}

pub fn ws_url(server: &str, since: i64) -> String {
    let base = if let Some(rest) = server.strip_prefix("https://") {
        format!("wss://{rest}")
    } else if let Some(rest) = server.strip_prefix("http://") {
        format!("ws://{rest}")
    } else {
        server.to_string()
    };
    format!("{base}/api/sync/ws?since={since}")
}

pub fn parse_bootstrap(data: &Value) -> Result<(i64, Value)> {
    let seq = data
        .get("seq")
        .and_then(Value::as_i64)
        .filter(|s| *s >= 0)
        .ok_or(Error::Invalid("bootstrap"))?;
    let rows = data
        .get("rows")
        .filter(|r| r.is_object())
        .ok_or(Error::Invalid("bootstrap"))?;
    Ok((seq, rows.clone()))
}

/// A WebSocket message the app acts on.
#[derive(Debug, PartialEq)]
pub enum Incoming {
    Change(Change),
    /// The account's view changed: drop the rows and bootstrap again (SPEC §7.7).
    Resync,
    /// A ping's cursor: every change the account sees up to it was sent
    /// before it, so the device moves past the ones it does not see (SPEC §7.2).
    Cursor(i64),
}

/// One WebSocket message. `Ok(None)` for messages the app ignores (ping,
/// run events, unknown kinds); an error for a change that does not parse.
pub fn parse_message(text: &str) -> Result<Option<Incoming>> {
    let data: Value = serde_json::from_str(text)?;
    match data.get("t").and_then(Value::as_str) {
        Some("change") => {}
        Some("resync") => return Ok(Some(Incoming::Resync)),
        Some("ping") => {
            return Ok(data
                .get("seq")
                .and_then(Value::as_i64)
                .filter(|s| *s >= 0)
                .map(Incoming::Cursor))
        }
        _ => return Ok(None),
    }
    let entity = data
        .get("entity")
        .and_then(Value::as_str)
        .and_then(table_name)
        .ok_or(Error::Invalid("change"))?;
    let seq = data
        .get("seq")
        .and_then(Value::as_i64)
        .filter(|s| *s >= 0)
        .ok_or(Error::Invalid("change"))?;
    let id = data
        .get("id")
        .and_then(Value::as_str)
        .ok_or(Error::Invalid("change"))?;
    let op = match data.get("op").and_then(Value::as_str) {
        Some("put") => Op::Put,
        Some("delete") => Op::Delete,
        _ => return Err(Error::Invalid("change")),
    };
    let row = data
        .get("row")
        .filter(|r| r.is_object())
        .ok_or(Error::Invalid("change"))?;
    if row_id(entity, row).as_deref() != Some(id) {
        return Err(Error::Invalid("change"));
    }
    Ok(Some(Incoming::Change(Change {
        seq,
        entity,
        id: id.into(),
        op,
        row: row.clone(),
    })))
}

pub fn mutations_body(sent: &[Pending]) -> Value {
    json!({"mutations": sent.iter().map(|p| json!({"id": p.id, "name": p.name, "args": p.args})).collect::<Vec<_>>()})
}

/// Results must answer the sent requests one for one, in order.
pub fn parse_results(data: &Value, sent: &[Pending]) -> Result<Vec<MutationResult>> {
    let list = data
        .get("results")
        .and_then(Value::as_array)
        .filter(|l| l.len() == sent.len())
        .ok_or(Error::Invalid("results"))?;
    list.iter()
        .zip(sent)
        .map(|(value, request)| {
            let id = value.get("id").and_then(Value::as_str);
            if id != Some(request.id.as_str()) {
                return Err(Error::Invalid("result"));
            }
            let id = request.id.clone();
            match value.get("ok") {
                Some(Value::Bool(true)) => {
                    let seq = match value.get("seq") {
                        None | Some(Value::Null) => None,
                        Some(s) => Some(
                            s.as_i64()
                                .filter(|s| *s >= 0)
                                .ok_or(Error::Invalid("result"))?,
                        ),
                    };
                    Ok(MutationResult::Ok { id, seq })
                }
                Some(Value::Bool(false)) => {
                    let error = value
                        .get("error")
                        .and_then(Value::as_str)
                        .ok_or(Error::Invalid("result"))?;
                    Ok(MutationResult::Rejected {
                        id,
                        error: error.into(),
                    })
                }
                _ => Err(Error::Invalid("result")),
            }
        })
        .collect()
}

/// The account a token belongs to (`GET /api/me`, SPEC §13.1).
#[derive(Clone, Debug, PartialEq)]
pub struct Me {
    pub id: String,
    pub login: Option<String>,
    pub name: String,
}

pub fn parse_me(data: &Value) -> Result<Me> {
    let id = data
        .get("id")
        .and_then(Value::as_str)
        .filter(|id| !id.is_empty())
        .ok_or(Error::Invalid("me"))?;
    let name = data
        .get("name")
        .and_then(Value::as_str)
        .ok_or(Error::Invalid("me"))?;
    let login = match data.get("login") {
        None | Some(Value::Null) => None,
        Some(Value::String(login)) => Some(login.clone()),
        Some(_) => return Err(Error::Invalid("me")),
    };
    Ok(Me {
        id: id.into(),
        login,
        name: name.into(),
    })
}

/// HTTP calls with the API token (SPEC §13).
#[derive(Clone)]
pub struct Client {
    pub server: String,
    token: String,
    agent: ureq::Agent,
}

impl Client {
    pub fn new(server: &str, token: &str) -> Self {
        let agent = ureq::AgentBuilder::new()
            .timeout_connect(Duration::from_secs(10))
            .timeout(Duration::from_secs(15))
            .build();
        Self {
            server: server.to_string(),
            token: token.to_string(),
            agent,
        }
    }

    pub fn bearer(&self) -> String {
        format!("Bearer {}", self.token)
    }

    pub fn bootstrap(&self) -> Result<(i64, Value)> {
        let data: Value = self
            .agent
            .get(&format!("{}/api/sync/bootstrap", self.server))
            .set("Authorization", &self.bearer())
            .call()?
            .into_json()?;
        parse_bootstrap(&data)
    }

    pub fn me(&self) -> Result<Me> {
        let data: Value = self
            .agent
            .get(&format!("{}/api/me", self.server))
            .set("Authorization", &self.bearer())
            .call()?
            .into_json()?;
        parse_me(&data)
    }

    pub fn mutate(&self, sent: &[Pending]) -> Result<Vec<MutationResult>> {
        let data: Value = self
            .agent
            .post(&format!("{}/api/mutations", self.server))
            .set("Authorization", &self.bearer())
            .send_json(mutations_body(sent))?
            .into_json()?;
        parse_results(&data, sent)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn pending(id: &str) -> Pending {
        Pending {
            id: id.into(),
            name: "issue.update".into(),
            args: json!({"id": "i"}),
            at: String::new(),
        }
    }

    #[test]
    fn servers_and_ws_urls() {
        assert_eq!(
            normalize_server(" https://t.example/ ").as_deref(),
            Some("https://t.example")
        );
        assert_eq!(
            normalize_server("http://127.0.0.1:18048").as_deref(),
            Some("http://127.0.0.1:18048")
        );
        assert_eq!(normalize_server("t.example"), None);
        assert_eq!(normalize_server("https://"), None);
        assert_eq!(
            ws_url("https://t.example", 7),
            "wss://t.example/api/sync/ws?since=7"
        );
        assert_eq!(
            ws_url("http://127.0.0.1:1", 0),
            "ws://127.0.0.1:1/api/sync/ws?since=0"
        );
    }

    #[test]
    fn messages() {
        let Some(Incoming::Change(change)) = parse_message(
            r#"{"t":"change","seq":3,"entity":"bots","id":"a","op":"put","row":{"actor_id":"a"}}"#,
        )
        .unwrap() else {
            panic!("not a change");
        };
        assert_eq!((change.seq, change.entity, change.op), (3, "bots", Op::Put));
        assert_eq!(parse_message(r#"{"t":"ping"}"#).unwrap(), None);
        assert_eq!(
            parse_message(r#"{"t":"ping","seq":42}"#).unwrap(),
            Some(Incoming::Cursor(42))
        );
        assert_eq!(
            parse_message(r#"{"t":"resync"}"#).unwrap(),
            Some(Incoming::Resync)
        );
        assert_eq!(
            parse_message(r#"{"t":"run_event","run":"r"}"#).unwrap(),
            None
        );
        for bad in [
            r#"{"t":"change","seq":3,"entity":"nope","id":"a","op":"put","row":{"id":"a"}}"#,
            r#"{"t":"change","seq":3,"entity":"issues","id":"a","op":"put","row":{"id":"b"}}"#,
            r#"{"t":"change","seq":-1,"entity":"issues","id":"a","op":"put","row":{"id":"a"}}"#,
            r#"{"t":"change","seq":3,"entity":"issues","id":"a","op":"patch","row":{"id":"a"}}"#,
            "not json",
        ] {
            assert!(parse_message(bad).is_err(), "{bad}");
        }
    }

    #[test]
    fn results_match_requests() {
        let sent = [pending("a"), pending("b")];
        let body = mutations_body(&sent);
        assert_eq!(body["mutations"][1]["id"], "b");
        assert_eq!(body["mutations"][0]["args"]["id"], "i");
        let ok = json!({"results": [{"id": "a", "ok": true, "seq": 9}, {"id": "b", "ok": false, "error": "no"}]});
        assert_eq!(
            parse_results(&ok, &sent).unwrap(),
            [
                MutationResult::Ok {
                    id: "a".into(),
                    seq: Some(9)
                },
                MutationResult::Rejected {
                    id: "b".into(),
                    error: "no".into()
                }
            ]
        );
        for bad in [
            json!({"results": [{"id": "a", "ok": true}]}),
            json!({"results": [{"id": "b", "ok": true}, {"id": "a", "ok": true}]}),
            json!({"results": [{"id": "a", "ok": "yes"}, {"id": "b", "ok": true}]}),
            json!({}),
        ] {
            assert!(parse_results(&bad, &sent).is_err(), "{bad}");
        }
        assert!(parse_bootstrap(&json!({"seq": 1, "rows": {}})).is_ok());
        assert!(parse_bootstrap(&json!({"seq": 1})).is_err());
    }

    #[test]
    fn me() {
        let me = parse_me(
            &json!({"id": "a1", "login": null, "name": "민지", "admin": true, "inbox": 2}),
        )
        .unwrap();
        assert_eq!(
            (me.id.as_str(), me.login, me.name.as_str()),
            ("a1", None, "민지")
        );
        let me = parse_me(&json!({"id": "a2", "login": "minji", "name": "민지"})).unwrap();
        assert_eq!(me.login.as_deref(), Some("minji"));
        for bad in [
            json!({"name": "x"}),
            json!({"id": "", "name": "x"}),
            json!({"id": "a", "name": "x", "login": 3}),
        ] {
            assert!(parse_me(&bad).is_err(), "{bad}");
        }
    }
}
