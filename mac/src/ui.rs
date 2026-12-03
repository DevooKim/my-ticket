//! The main window: the inbox (first screen), the issue list with its detail,
//! and the first-run sign-in. Desktop layout of §10.4: sidebar, list, detail.

use std::sync::Arc;

use gpui::{
    anchored, deferred, div, prelude::*, px, uniform_list, ClickEvent, ClipboardItem, Context,
    Entity, FocusHandle, Focusable, FontWeight, SharedString, Window,
};
use mtcore::model::{text, Rows};
use mtcore::runner::Status as RunnerStatus;
use mtcore::time;
use mtcore::view::{self, req, Entry, InboxItem};
use serde_json::Value;

use crate::app::{Model, Target};
use crate::input::{field, InputEvent, TextInput};
use crate::theme::{self, c, ca};
use crate::widgets::{
    actor_tag, badge, button, disabled, kind_mark, meta, mono, project_dot, section_title,
    status_mark, Tone,
};

#[derive(Clone, Copy, PartialEq)]
pub enum Section {
    Inbox,
    Issues,
}

#[derive(Clone, Copy, PartialEq)]
enum Picker {
    Status,
    Assignee,
}

pub struct Root {
    model: Entity<Model>,
    section: Section,
    notice: Option<String>,
    issue: Option<String>,
    reworking: bool,
    picker: Option<Picker>,
    copied: Option<String>,
    answer: Entity<TextInput>,
    rework: Entity<TextInput>,
    comment: Entity<TextInput>,
    server: Entity<TextInput>,
    token: Entity<TextInput>,
    focus: FocusHandle,
}

impl Root {
    pub fn new(model: Entity<Model>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let answer = cx.new(|cx| TextInput::new("답변 입력", cx));
        let rework = cx.new(|cx| TextInput::new("의견", cx));
        let comment = cx.new(|cx| TextInput::new("댓글 쓰기", cx));
        let server = cx.new(|cx| TextInput::new("https://", cx));
        let token = cx.new(|cx| TextInput::new("", cx));
        if let Some(stored) = model.read(cx).server.clone() {
            server.update(cx, |input, cx| input.set_text(&stored, cx));
        }
        cx.subscribe_in(&answer, window, |this, _, event, _, cx| {
            if let InputEvent::Submit(body) = event {
                this.send_answer(body.clone(), cx);
            }
        })
        .detach();
        cx.subscribe_in(&rework, window, |this, _, event, _, cx| match event {
            InputEvent::Submit(body) => this.send_rework(body.clone(), cx),
            InputEvent::Cancel => {
                this.reworking = false;
                cx.notify();
            }
            InputEvent::Changed => {}
        })
        .detach();
        cx.subscribe_in(&comment, window, |this, _, event, _, cx| {
            if let InputEvent::Submit(body) = event {
                this.send_comment(body.clone(), cx);
            }
        })
        .detach();
        for input in [&server, &token] {
            cx.subscribe_in(input, window, |this, _, event, _, cx| {
                if let InputEvent::Submit(_) = event {
                    this.sign_in(cx);
                }
            })
            .detach();
        }
        cx.observe(&model, |_, _, cx| cx.notify()).detach();
        Self {
            model,
            section: Section::Inbox,
            notice: None,
            issue: None,
            reworking: false,
            picker: None,
            copied: None,
            answer,
            rework,
            comment,
            server,
            token,
            focus: cx.focus_handle(),
        }
    }

    pub fn show(&mut self, target: Target, cx: &mut Context<Self>) {
        match target {
            Target::Inbox(notice) => {
                self.section = Section::Inbox;
                if notice.is_some() {
                    self.select_notice(notice, cx);
                }
            }
            Target::Issue(issue) => {
                self.section = Section::Issues;
                self.select_issue(Some(issue), cx);
            }
        }
        cx.notify();
    }

    fn select_notice(&mut self, notice: Option<String>, cx: &mut Context<Self>) {
        if self.notice != notice {
            self.notice = notice;
            self.reworking = false;
            self.answer.update(cx, |i, cx| i.clear(cx));
            self.rework.update(cx, |i, cx| i.clear(cx));
        }
        cx.notify();
    }

    fn select_issue(&mut self, issue: Option<String>, cx: &mut Context<Self>) {
        if self.issue != issue {
            self.issue = issue;
            self.picker = None;
            self.reworking = false;
            self.comment.update(cx, |i, cx| i.clear(cx));
            self.rework.update(cx, |i, cx| i.clear(cx));
            self.answer.update(cx, |i, cx| i.clear(cx));
        }
        cx.notify();
    }

    fn current_item(&self, cx: &Context<Self>) -> Option<InboxItem> {
        let inbox = &self.model.read(cx).inbox;
        inbox
            .iter()
            .find(|i| Some(i.id()) == self.notice.as_deref())
            .or_else(|| inbox.first())
            .cloned()
    }

    /// The inbox item a button acts on: the selected one in the inbox, or the
    /// open item of the issue shown in the detail.
    fn acting_item(&self, cx: &Context<Self>) -> Option<InboxItem> {
        match self.section {
            Section::Inbox => self.current_item(cx),
            Section::Issues => {
                let issue = self.issue.as_deref()?;
                self.model
                    .read(cx)
                    .inbox
                    .iter()
                    .find(|i| text(&i.issue, "id") == issue)
                    .cloned()
            }
        }
    }

    fn request(&mut self, request: (&'static str, Value), cx: &mut Context<Self>) -> bool {
        self.model.update(cx, |m, cx| m.request(request, cx))
    }

    fn send_answer(&mut self, body: String, cx: &mut Context<Self>) {
        let Some(run) = self.acting_item(cx).and_then(|i| i.run) else {
            return;
        };
        if let Some(r) = req::answer(text(&run, "id"), &body) {
            if self.request(r, cx) {
                self.answer.update(cx, |i, cx| i.clear_if(&body, cx));
            }
        }
    }

    fn send_rework(&mut self, body: String, cx: &mut Context<Self>) {
        let Some(item) = self.acting_item(cx) else {
            return;
        };
        if let Some(r) = req::rework(text(&item.issue, "id"), &body) {
            if self.request(r, cx) {
                self.rework.update(cx, |i, cx| i.clear_if(&body, cx));
                self.reworking = false;
            }
        }
    }

    fn send_comment(&mut self, body: String, cx: &mut Context<Self>) {
        let Some(issue) = self.issue.clone() else {
            return;
        };
        if let Some(r) = req::comment(&issue, &body) {
            if self.request(r, cx) {
                self.comment.update(cx, |i, cx| i.clear_if(&body, cx));
            }
        }
    }

    fn sign_in(&mut self, cx: &mut Context<Self>) {
        let server = self.server.read(cx).text();
        let token = self.token.read(cx).text();
        self.model
            .update(cx, |m, cx| m.sign_in(&server, &token, cx));
    }

    fn copy(&mut self, command: String, cx: &mut Context<Self>) {
        cx.write_to_clipboard(ClipboardItem::new_string(command.clone()));
        self.copied = Some(command);
        cx.notify();
    }
}

impl Focusable for Root {
    fn focus_handle(&self, _: &gpui::App) -> FocusHandle {
        self.focus.clone()
    }
}

impl Render for Root {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let base = div()
            .size_full()
            .relative()
            .flex()
            .bg(c(theme::BACKGROUND))
            .text_color(c(theme::FOREGROUND))
            .text_size(px(theme::BODY))
            .line_height(px(20.))
            .track_focus(&self.focus);
        if model.needs_login {
            return base.child(self.render_login(window, cx)).into_any_element();
        }
        let toast = model.toast.clone();
        let body = match self.section {
            Section::Inbox => self.render_inbox(window, cx).into_any_element(),
            Section::Issues => self.render_issues(window, cx).into_any_element(),
        };
        base.child(self.render_sidebar(cx))
            .child(body)
            .when_some(toast, |el, toast| {
                el.child(
                    div()
                        .absolute()
                        .bottom(px(16.))
                        .right(px(16.))
                        .max_w(px(420.))
                        .p(px(12.))
                        .flex()
                        .gap(px(12.))
                        .items_start()
                        .rounded(px(theme::RADIUS_CARD))
                        .bg(ca(theme::POPOVER))
                        .border_1()
                        .border_color(ca(theme::BORDER))
                        .child(div().flex_1().child(toast))
                        .child(
                            button("toast-close", "닫기", Tone::Ghost)
                                .h(px(28.))
                                .on_click(cx.listener(|this, _, _, cx| {
                                    this.model.update(cx, |m, cx| m.dismiss_toast(cx))
                                })),
                        ),
                )
            })
            .into_any_element()
    }
}

// Sidebar

impl Root {
    fn render_sidebar(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let count = model.inbox.len();
        let nav =
            |id: &'static str, label: &'static str, section: Section, cx: &mut Context<Self>| {
                let active = self.section == section;
                div()
                    .id(id)
                    .h(px(32.))
                    .px(px(10.))
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .rounded(px(8.))
                    .cursor_pointer()
                    .when(active, |d| d.bg(ca(theme::HOVER)))
                    .hover(|d| d.bg(ca(theme::HOVER)))
                    .text_color(c(if active {
                        theme::FOREGROUND
                    } else {
                        theme::MUTED
                    }))
                    .child(label)
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.section = section;
                        this.picker = None;
                        cx.notify();
                    }))
            };
        let mut status_lines: Vec<String> = Vec::new();
        if !model.online {
            status_lines.push("다시 연결 중".into());
        }
        if model.pending > 0 {
            status_lines.push(format!("전송 대기 {}개", model.pending));
        }
        let runner = self.render_runner(cx);
        div()
            .w(px(theme::SIDEBAR_WIDTH))
            .h_full()
            .flex_none()
            .flex()
            .flex_col()
            .p(px(12.))
            .gap(px(2.))
            .bg(ca(theme::SIDEBAR))
            .border_r_1()
            .border_color(ca(theme::LINE))
            .child(
                nav("nav-inbox", "확인함", Section::Inbox, cx).child(
                    div()
                        .ml_auto()
                        .text_size(px(theme::META))
                        .text_color(c(theme::BRAND))
                        .when(count > 0, |d| d.child(count.to_string())),
                ),
            )
            .child(nav("nav-issues", "이슈", Section::Issues, cx))
            .child(div().flex_1())
            .children(status_lines.into_iter().map(|line| meta(line).px(px(10.))))
            .child(runner)
    }

    /// The embedded runner: only problems are shown, plus the runner's own
    /// connection state as the server sees it (§10.6 runner words).
    fn render_runner(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let launchd = format!(
            "launchctl bootout gui/{}/{}",
            unsafe { libc::getuid() },
            model.launchd_label
        );
        let (line, command): (Option<String>, Option<String>) = match &model.runner {
            RunnerStatus::Launchd => (
                Some("launchd 러너가 실행 중입니다. 끄면 앱이 러너를 실행합니다.".into()),
                Some(launchd),
            ),
            RunnerStatus::NotRegistered => (
                Some("러너가 등록되지 않았습니다".into()),
                Some("mt runner register --url … --token …".into()),
            ),
            RunnerStatus::NoBinary => (Some("mt를 찾을 수 없습니다".into()), None),
            RunnerStatus::Waiting { .. } => (Some("러너 연결 끊김".into()), None),
            RunnerStatus::Running { .. } | RunnerStatus::Stopped => (None, None),
        };
        let copied = self.copied.clone();
        div()
            .px(px(10.))
            .pt(px(8.))
            .flex()
            .flex_col()
            .gap(px(6.))
            .when_some(line, |d, line| d.child(meta(line)))
            .when_some(command, |d, command| {
                let label = if copied.as_deref() == Some(command.as_str()) {
                    "복사됨"
                } else {
                    "터미널 명령 복사"
                };
                d.child(mono(command.clone()).whitespace_normal()).child(
                    button("copy-runner", label, Tone::Outline)
                        .h(px(28.))
                        .text_size(px(theme::META))
                        .on_click(
                            cx.listener(move |this, _, _, cx| this.copy(command.clone(), cx)),
                        ),
                )
            })
    }
}

// Sign-in

impl Root {
    fn render_login(&self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let failed = model.login_failed;
        let busy = model.signing_in;
        let server_focused = self.server.read(cx).focus_handle(cx).is_focused(window);
        let token_focused = self.token.read(cx).focus_handle(cx).is_focused(window);
        let submit = button("login", "로그인", Tone::Primary)
            .on_click(cx.listener(|this, _, _, cx| this.sign_in(cx)));
        div()
            .size_full()
            .flex()
            .items_center()
            .justify_center()
            .child(
                div()
                    .w(px(400.))
                    .p(px(24.))
                    .flex()
                    .flex_col()
                    .gap(px(16.))
                    .rounded(px(theme::RADIUS_CARD))
                    .bg(ca(theme::PANEL))
                    .border_1()
                    .border_color(ca(theme::BORDER))
                    .child(
                        div()
                            .text_size(px(theme::TITLE))
                            .line_height(px(28.))
                            .child("로그인"),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .child("서버 주소")
                            .child(field(&self.server, server_focused)),
                    )
                    .child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .child("API 토큰")
                            .child(field(&self.token, token_focused)),
                    )
                    .when(failed, |d| {
                        d.child(div().text_color(c(theme::DESTRUCTIVE)).child("로그인 실패"))
                    })
                    .child(div().flex().justify_end().child(if busy {
                        disabled(submit)
                    } else {
                        submit
                    })),
            )
    }
}

// Inbox

impl Root {
    fn render_inbox(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let items = self.model.read(cx).inbox.clone();
        if items.is_empty() {
            return div()
                .flex_1()
                .p(px(24.))
                .child(
                    div()
                        .p(px(16.))
                        .rounded(px(theme::RADIUS_CARD))
                        .bg(ca(theme::PANEL))
                        .text_color(c(theme::MUTED))
                        .child("확인할 것이 없습니다"),
                )
                .into_any_element();
        }
        let current = self.current_item(cx);
        let current_id = current.as_ref().map(|i| i.id().to_string());
        let rows: Vec<_> = items
            .iter()
            .map(|item| {
                let id = item.id().to_string();
                let selected = current_id.as_deref() == Some(id.as_str());
                let summary = if item.in_terminal() {
                    "터미널에서 확인 필요".to_string()
                } else {
                    first_line(&item.summary())
                };
                div()
                    .id(SharedString::from(format!("notice-{id}")))
                    .px(px(12.))
                    .py(px(10.))
                    .flex()
                    .flex_col()
                    .gap(px(4.))
                    .rounded(px(10.))
                    .cursor_pointer()
                    .when(selected, |d| d.bg(ca(theme::HOVER)))
                    .hover(|d| d.bg(ca(theme::HOVER)))
                    .child(notice_head(item, true))
                    .child(
                        div()
                            .truncate()
                            .child(text(&item.issue, "title").to_string()),
                    )
                    .child(
                        div()
                            .truncate()
                            .text_size(px(theme::META))
                            .text_color(c(theme::MUTED))
                            .child(summary),
                    )
                    .on_click(
                        cx.listener(move |this, _, _, cx| this.select_notice(Some(id.clone()), cx)),
                    )
            })
            .collect();
        div()
            .flex_1()
            .h_full()
            .flex()
            .min_w_0()
            .child(
                div()
                    .id("inbox-list")
                    .w(px(340.))
                    .h_full()
                    .flex_none()
                    .overflow_y_scroll()
                    .p(px(8.))
                    .flex()
                    .flex_col()
                    .gap(px(2.))
                    .border_r_1()
                    .border_color(ca(theme::LINE))
                    .children(rows),
            )
            .when_some(current, |d, item| {
                d.child(
                    div()
                        .id("notice-detail")
                        .flex_1()
                        .h_full()
                        .min_w_0()
                        .overflow_y_scroll()
                        .p(px(24.))
                        .child(self.render_notice_detail(&item, window, cx)),
                )
            })
            .into_any_element()
    }

    fn render_notice_detail(
        &self,
        item: &InboxItem,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> impl IntoElement {
        let rows = self.model.read(cx).rows.clone();
        let issue_id = text(&item.issue, "id").to_string();
        let summary = item.summary();
        let description = text(&item.issue, "description").trim().to_string();
        let mut detail = div()
            .flex()
            .flex_col()
            .gap(px(16.))
            .p(px(16.))
            .rounded(px(theme::RADIUS_CARD))
            .bg(ca(theme::PANEL))
            .border_1()
            .border_color(ca(theme::LINE))
            .child(notice_head(item, false))
            .child(
                div()
                    .id("notice-title")
                    .text_size(px(theme::TITLE))
                    .line_height(px(28.))
                    .cursor_pointer()
                    .hover(|d| d.text_color(c(theme::MUTED)))
                    .child(text(&item.issue, "title").to_string())
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.show(Target::Issue(issue_id.clone()), cx)
                    })),
            );
        if item.kind() == "review" {
            if !description.is_empty() {
                detail = detail.child(qa("요청", description));
            }
            detail = detail.child(qa("결과", summary));
            if let Some(children) = view::child_summary(&rows, text(&item.issue, "id")) {
                detail = detail.child(child_summary(children));
            }
            let mut facts: Vec<String> = Vec::new();
            if let Some(run) = &item.run {
                let branch = text(run, "branch");
                if !branch.is_empty() {
                    facts.push(branch.to_string());
                }
                facts.extend(item.pull_request());
                let spec = view::run_spec(run);
                if !spec.is_empty() {
                    facts.push(spec);
                }
            }
            let took = item.meta(time::now_ms());
            if let Some(t) = took.rsplit(" · ").next().filter(|t| !t.is_empty()) {
                if !facts.iter().any(|f| f == t) {
                    facts.push(t.to_string());
                }
            }
            detail = detail.child(
                div()
                    .flex()
                    .flex_wrap()
                    .gap(px(12.))
                    .children(facts.into_iter().map(meta)),
            );
        } else if !item.in_terminal() {
            detail = detail.child(div().whitespace_normal().child(summary));
        }
        detail.child(self.render_actions(item, window, cx))
    }

    /// 승인 and 수정 요청, 답변, 재실행 and 닫기, or the terminal note (SPEC §10.2).
    fn render_actions(
        &self,
        item: &InboxItem,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> impl IntoElement {
        let actions = div().flex().flex_col().gap(px(12.));
        match item.kind() {
            "review" => {
                let issue = text(&item.issue, "id").to_string();
                let ci = item.run.as_ref().and_then(|r| match text(r, "checks") {
                    "pending" if view::pull_request(r).is_some() => {
                        Some(("CI 실행 중", theme::MUTED))
                    }
                    "failing" if view::pull_request(r).is_some() => {
                        Some(("CI 실패", theme::DESTRUCTIVE))
                    }
                    _ => None,
                });
                let row = div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .child(
                        button("approve", "승인", Tone::Primary).on_click(cx.listener(
                            move |this, _, _, cx| {
                                this.request(req::approve(&issue), cx);
                            },
                        )),
                    )
                    .when_some(ci, |d, (label, color)| {
                        d.child(div().text_color(c(color)).child(label))
                    })
                    .child(button("rework-open", "수정 요청", Tone::Outline).on_click(
                        cx.listener(|this, _, window, cx| {
                            this.reworking = true;
                            this.rework.read(cx).focus(window);
                            cx.notify();
                        }),
                    ));
                let focused = self.rework.read(cx).focus_handle(cx).is_focused(window);
                actions.child(row).when(self.reworking, |d| {
                    d.child(
                        div()
                            .flex()
                            .flex_col()
                            .gap(px(8.))
                            .child(field(&self.rework, focused))
                            .child(
                                div()
                                    .flex()
                                    .justify_end()
                                    .gap(px(8.))
                                    .child(button("rework-cancel", "취소", Tone::Outline).on_click(
                                        cx.listener(|this, _, _, cx| {
                                            this.reworking = false;
                                            cx.notify();
                                        }),
                                    ))
                                    .child(
                                        button("rework-send", "수정 요청", Tone::Primary).on_click(
                                            cx.listener(|this, _, _, cx| {
                                                let body = this.rework.read(cx).text();
                                                this.send_rework(body, cx);
                                            }),
                                        ),
                                    ),
                            ),
                    )
                })
            }
            "failed" => {
                let run = item.run.as_ref().map(|r| text(r, "id").to_string());
                let notice = item.id().to_string();
                actions.child(
                    div()
                        .flex()
                        .gap(px(8.))
                        .when_some(run, |d, run| {
                            d.child(
                                button("retry", "재실행", Tone::Outline).on_click(cx.listener(
                                    move |this, _, _, cx| {
                                        this.request(req::retry(&run), cx);
                                    },
                                )),
                            )
                        })
                        .child(
                            button("resolve", "닫기", Tone::Outline).on_click(cx.listener(
                                move |this, _, _, cx| {
                                    this.request(req::resolve(&notice), cx);
                                },
                            )),
                        ),
                )
            }
            _ if item.in_terminal() => {
                // Terminal keys need the person's web session (SPEC §8.5); the app has a token.
                let screen = item.terminal_screen();
                let command = item.run.as_ref().and_then(view::attach_command);
                let copied = self.copied.clone();
                actions
                    .child(
                        div()
                            .flex()
                            .items_center()
                            .gap(px(12.))
                            .child(
                                div()
                                    .text_color(c(theme::ASK))
                                    .child("터미널에서 확인 필요"),
                            )
                            .when_some(command, |d, command| {
                                let label = if copied.as_deref() == Some(command.as_str()) {
                                    "복사됨"
                                } else {
                                    "터미널 명령 복사"
                                };
                                d.child(button("copy-attach", label, Tone::Outline).on_click(
                                    cx.listener(move |this, _, _, cx| {
                                        this.copy(command.clone(), cx)
                                    }),
                                ))
                            }),
                    )
                    .when(!screen.is_empty(), |d| {
                        d.child(
                            div()
                                .p(px(12.))
                                .rounded(px(10.))
                                .bg(ca(0x00000066))
                                .font_family(theme::MONO)
                                .text_size(px(theme::META))
                                .whitespace_normal()
                                .children(
                                    screen
                                        .lines()
                                        .map(|l| div().child(l.to_string()))
                                        .collect::<Vec<_>>(),
                                ),
                        )
                    })
            }
            _ => {
                let focused = self.answer.read(cx).focus_handle(cx).is_focused(window);
                actions.child(
                    div()
                        .flex()
                        .gap(px(8.))
                        .child(div().flex_1().child(field(&self.answer, focused)))
                        .child(button("answer-send", "보내기", Tone::Primary).on_click(
                            cx.listener(|this, _, _, cx| {
                                let body = this.answer.read(cx).text();
                                this.send_answer(body, cx);
                            }),
                        )),
                )
            }
        }
    }
}

fn first_line(text: &str) -> String {
    text.trim().lines().next().unwrap_or("").to_string()
}

fn notice_head(item: &InboxItem, compact: bool) -> impl IntoElement {
    let kind = item.kind();
    div()
        .flex()
        .items_center()
        .gap(px(6.))
        .text_size(px(theme::META))
        .text_color(c(theme::MUTED))
        .child(kind_mark(kind))
        .child(view::kind_label(kind))
        .child(project_dot(item.project.as_ref()))
        .when(!compact, |d| {
            d.child(
                item.project
                    .as_ref()
                    .map(|p| text(p, "name").to_string())
                    .unwrap_or_default(),
            )
        })
        .child(mono(item.key.clone()))
        .when_some(
            item.bot.as_ref().map(|b| text(b, "name").to_string()),
            |d, bot| d.child(div().ml_auto().font_family(theme::MONO).child(bot)),
        )
}

fn qa(title: &str, body: String) -> impl IntoElement {
    div()
        .flex()
        .flex_col()
        .gap(px(4.))
        .child(section_title(title))
        .child(div().whitespace_normal().child(body))
}

fn child_summary(summary: view::ChildSummary) -> impl IntoElement {
    let total = summary.lines.len();
    div()
        .flex()
        .flex_col()
        .gap(px(4.))
        .child(
            div()
                .flex()
                .gap(px(6.))
                .child(section_title("하위 이슈"))
                .child(mono(format!("{}/{}", summary.done, total))),
        )
        .children(summary.lines.into_iter().map(|(status, key, title, line)| {
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .child(status_mark(&status))
                .child(mono(key))
                .child(div().truncate().child(title))
                .when(!line.is_empty(), |d| {
                    d.child(div().truncate().text_color(c(theme::MUTED)).child(line))
                })
        }))
}

// Issues

impl Root {
    fn render_issues(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let rows = self.model.read(cx).rows.clone();
        let issues = Arc::new(view::issue_list(&rows));
        let selected = self.issue.clone();
        let count = issues.len();
        let list_issues = issues.clone();
        let list_rows = rows.clone();
        let list = uniform_list(
            "issues",
            count,
            cx.processor(move |this, range: std::ops::Range<usize>, _, cx| {
                range
                    .map(|ix| {
                        let issue = &list_issues[ix];
                        let id = text(issue, "id").to_string();
                        let active = this.issue.as_deref() == Some(id.as_str());
                        issue_row(&list_rows, issue, active).on_click(cx.listener(
                            move |this, _: &ClickEvent, _, cx| {
                                this.select_issue(Some(id.clone()), cx)
                            },
                        ))
                    })
                    .collect::<Vec<_>>()
            }),
        )
        .h_full();
        let detail = selected
            .as_deref()
            .and_then(|id| rows.live_get("issues", id).cloned())
            .map(|issue| self.render_issue_detail(&rows, &issue, window, cx));
        div()
            .flex_1()
            .h_full()
            .min_w_0()
            .flex()
            .child(
                div()
                    .w(px(420.))
                    .h_full()
                    .flex_none()
                    .flex()
                    .flex_col()
                    .border_r_1()
                    .border_color(ca(theme::LINE))
                    .child(
                        div()
                            .h(px(theme::HEADER))
                            .px(px(16.))
                            .flex()
                            .items_center()
                            .gap(px(8.))
                            .border_b_1()
                            .border_color(ca(theme::LINE))
                            .child(div().text_size(px(theme::CARD_TITLE)).child("이슈"))
                            .child(mono(count.to_string())),
                    )
                    .child(div().flex_1().min_h_0().child(list)),
            )
            .when_some(detail, |d, detail| d.child(detail))
    }

    fn render_issue_detail(
        &self,
        rows: &Rows,
        issue: &Value,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> impl IntoElement {
        let id = text(issue, "id").to_string();
        let status = text(issue, "status").to_string();
        let assignee = text(issue, "assignee_id").to_string();
        let project = rows.get("projects", text(issue, "project_id")).cloned();
        let description = text(issue, "description").trim().to_string();
        let item = self
            .model
            .read(cx)
            .inbox
            .iter()
            .find(|i| text(&i.issue, "id") == id)
            .cloned();
        let comment_focused = self.comment.read(cx).focus_handle(cx).is_focused(window);
        let picker = self.picker;

        let status_badge = badge("status-badge")
            .child(status_mark(&status))
            .child(view::status_label(&status))
            .on_click(cx.listener(|this, _, _, cx| {
                this.picker = if this.picker == Some(Picker::Status) {
                    None
                } else {
                    Some(Picker::Status)
                };
                cx.notify();
            }));
        let assignee_badge = badge("assignee-badge")
            .child(if assignee.is_empty() {
                div().text_color(c(theme::MUTED)).child("담당자 없음")
            } else {
                div()
                    .child(view::actor_name(rows, &assignee))
                    .when(view::is_bot(rows, &assignee), |d| {
                        d.font_family(theme::MONO)
                    })
            })
            .on_click(cx.listener(|this, _, _, cx| {
                this.picker = if this.picker == Some(Picker::Assignee) {
                    None
                } else {
                    Some(Picker::Assignee)
                };
                cx.notify();
            }));

        let choices: Vec<(String, String, bool)> = match picker {
            Some(Picker::Status) => view::STATUSES
                .iter()
                .map(|(k, v)| (k.to_string(), v.to_string(), false))
                .collect(),
            Some(Picker::Assignee) => {
                std::iter::once((String::new(), "담당자 없음".to_string(), false))
                    .chain(view::actors(rows).iter().map(|a| {
                        (
                            text(a, "id").to_string(),
                            text(a, "name").to_string(),
                            text(a, "kind") == "bot",
                        )
                    }))
                    .collect()
            }
            None => Vec::new(),
        };
        let current = match picker {
            Some(Picker::Status) => status.clone(),
            _ => assignee.clone(),
        };
        let menu = picker.map(|kind| {
            let issue_id = id.clone();
            deferred(
                anchored().child(
                    div()
                        .id("picker")
                        .mt(px(4.))
                        .w(px(220.))
                        .p(px(4.))
                        .flex()
                        .flex_col()
                        .rounded(px(theme::RADIUS_CARD))
                        .bg(ca(theme::POPOVER))
                        .border_1()
                        .border_color(ca(theme::BORDER))
                        .occlude()
                        .on_mouse_down_out(cx.listener(|this, _, _, cx| {
                            this.picker = None;
                            cx.notify();
                        }))
                        .children(choices.into_iter().map(|(value, label, bot)| {
                            let chosen = value == current;
                            let issue_id = issue_id.clone();
                            div()
                                .id(SharedString::from(format!("choice-{value}")))
                                .h(px(32.))
                                .px(px(8.))
                                .flex()
                                .items_center()
                                .gap(px(8.))
                                .rounded(px(8.))
                                .cursor_pointer()
                                .hover(|d| d.bg(ca(theme::HOVER)))
                                .when(chosen, |d| d.bg(ca(theme::HOVER)))
                                .when(kind == Picker::Status, |d| d.child(status_mark(&value)))
                                .child(div().when(bot, |d| d.font_family(theme::MONO)).child(label))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    this.picker = None;
                                    if value != current_value(this, kind, &issue_id, cx) {
                                        let r = match kind {
                                            Picker::Status => req::set_status(&issue_id, &value),
                                            Picker::Assignee => {
                                                req::set_assignee(&issue_id, &value)
                                            }
                                        };
                                        this.request(r, cx);
                                    }
                                    cx.notify();
                                }))
                        })),
                ),
            )
            .with_priority(1)
        });

        let (status_menu, assignee_menu) = match picker {
            Some(Picker::Status) => (menu, None),
            Some(Picker::Assignee) => (None, menu),
            None => (None, None),
        };
        let timeline = view::timeline(rows, &id);
        let entries: Vec<_> = timeline
            .into_iter()
            .map(|entry| timeline_entry(rows, entry))
            .collect();

        div()
            .id("issue-detail")
            .flex_1()
            .h_full()
            .min_w_0()
            .overflow_y_scroll()
            .p(px(24.))
            .flex()
            .flex_col()
            .gap(px(16.))
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .text_size(px(theme::META))
                    .text_color(c(theme::MUTED))
                    .child(project_dot(project.as_ref()))
                    .child(
                        project
                            .as_ref()
                            .map(|p| text(p, "name").to_string())
                            .unwrap_or_default(),
                    )
                    .child(mono(view::issue_number(rows, issue))),
            )
            .child(
                div()
                    .text_size(px(theme::TITLE))
                    .line_height(px(28.))
                    .whitespace_normal()
                    .child(text(issue, "title").to_string()),
            )
            .child(
                div()
                    .flex()
                    .gap(px(8.))
                    .child(div().relative().child(status_badge).children(status_menu))
                    .child(
                        div()
                            .relative()
                            .child(assignee_badge)
                            .children(assignee_menu),
                    ),
            )
            .when(!description.is_empty(), |d| {
                d.child(
                    div()
                        .whitespace_normal()
                        .text_color(c(theme::MUTED))
                        .child(description),
                )
            })
            .when_some(view::child_summary(rows, &id), |d, s| {
                d.child(child_summary(s))
            })
            .when_some(item, |d, item| {
                d.child(
                    div()
                        .p(px(16.))
                        .flex()
                        .flex_col()
                        .gap(px(12.))
                        .rounded(px(theme::RADIUS_CARD))
                        .bg(ca(theme::PANEL))
                        .border_1()
                        .border_color(ca(theme::LINE))
                        .child(notice_head(&item, false))
                        .when(!item.in_terminal(), |d| {
                            d.child(div().whitespace_normal().child(item.summary()))
                        })
                        .child(self.render_actions(&item, window, cx)),
                )
            })
            .child(div().flex().flex_col().gap(px(12.)).children(entries))
            .child(
                div()
                    .flex()
                    .gap(px(8.))
                    .child(div().flex_1().child(field(&self.comment, comment_focused)))
                    .child(
                        button("comment-send", "등록", Tone::Primary).on_click(cx.listener(
                            |this, _, _, cx| {
                                let body = this.comment.read(cx).text();
                                this.send_comment(body, cx);
                            },
                        )),
                    ),
            )
    }
}

fn current_value(this: &Root, kind: Picker, issue_id: &str, cx: &Context<Root>) -> String {
    let rows = this.model.read(cx).rows.clone();
    rows.get("issues", issue_id)
        .map(|i| {
            text(
                i,
                match kind {
                    Picker::Status => "status",
                    Picker::Assignee => "assignee_id",
                },
            )
            .to_string()
        })
        .unwrap_or_default()
}

fn issue_row(rows: &Rows, issue: &Value, active: bool) -> gpui::Stateful<gpui::Div> {
    let project = rows.get("projects", text(issue, "project_id"));
    let assignee = text(issue, "assignee_id");
    div()
        .id(SharedString::from(format!("issue-{}", text(issue, "id"))))
        .h(px(theme::ROW))
        .px(px(16.))
        .flex()
        .items_center()
        .gap(px(10.))
        .cursor_pointer()
        .when(active, |d| d.bg(ca(theme::HOVER)))
        .hover(|d| d.bg(ca(theme::HOVER)))
        .border_b_1()
        .border_color(ca(theme::LINE))
        .child(status_mark(text(issue, "status")))
        .child(project_dot(project))
        .child(mono(view::issue_number(rows, issue)).w(px(64.)))
        .child(
            div()
                .flex_1()
                .min_w_0()
                .truncate()
                .child(text(issue, "title").to_string()),
        )
        .when(!assignee.is_empty(), |d| d.child(actor_tag(rows, assignee)))
}

fn timeline_entry(rows: &Rows, entry: Entry) -> impl IntoElement {
    match entry {
        Entry::Comment(comment) => div()
            .flex()
            .flex_col()
            .gap(px(4.))
            .p(px(12.))
            .rounded(px(10.))
            .bg(ca(theme::PANEL))
            .child(
                div()
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .child(actor_tag(rows, text(&comment, "author_id")))
                    .child(meta(time::relative(
                        text(&comment, "created_at"),
                        time::now_ms(),
                    ))),
            )
            .child(
                div()
                    .whitespace_normal()
                    .child(text(&comment, "body").to_string()),
            ),
        Entry::Activity(activity) => div()
            .flex()
            .items_center()
            .gap(px(8.))
            .text_size(px(theme::META))
            .text_color(c(theme::FAINT))
            .when(!text(&activity, "actor_id").is_empty(), |d| {
                d.child(actor_tag(rows, text(&activity, "actor_id")))
            })
            .child(view::describe_activity(rows, &activity))
            .child(time::relative(
                text(&activity, "created_at"),
                time::now_ms(),
            )),
        Entry::Run(run) => {
            let state = text(&run, "state");
            let attempt = run.get("attempt").and_then(Value::as_i64).unwrap_or(1);
            let summary = view::run_summary(&run);
            let color = match state {
                "failed" => theme::DESTRUCTIVE,
                "waiting" => theme::ASK,
                "running" | "starting" | "finishing" => theme::BRAND,
                _ => theme::MUTED,
            };
            div()
                .flex()
                .flex_col()
                .gap(px(4.))
                .p(px(12.))
                .rounded(px(10.))
                .border_1()
                .border_color(ca(theme::LINE))
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .text_size(px(theme::META))
                        .child(
                            div()
                                .text_color(c(color))
                                .font_weight(FontWeight::MEDIUM)
                                .child(view::run_state_label(state)),
                        )
                        .child(meta(format!("시도 {attempt}")))
                        .child(meta(view::run_spec(&run)))
                        .when_some(view::pull_request(&run), |d, pr| d.child(meta(pr))),
                )
                .when(!summary.is_empty(), |d| {
                    d.child(div().whitespace_normal().child(summary))
                })
        }
    }
}

impl Root {
    /// Test hook for a locked screen (`MT_DEBUG_DRAW`): puts the window in each
    /// state worth drawing; `None` restores the inbox.
    pub fn debug_state(&mut self, step: Option<usize>, cx: &mut Context<Self>) {
        let rows = self.model.read(cx).rows.clone();
        let first_issue = view::issue_list(&rows)
            .first()
            .map(|i| text(i, "id").to_string());
        match step {
            Some(0) => {
                self.section = Section::Issues;
                self.issue = first_issue;
                self.picker = Some(Picker::Status);
            }
            Some(1) => {
                self.picker = Some(Picker::Assignee);
            }
            Some(_) => {
                self.section = Section::Inbox;
                self.picker = None;
                self.reworking = true;
            }
            None => {
                self.section = Section::Inbox;
                self.picker = None;
                self.reworking = false;
            }
        }
        cx.notify();
    }
}

impl Root {
    /// Test hook (`MT_DEBUG_SIGN_IN`): fills the first-run fields and presses 로그인.
    pub fn debug_sign_in(&mut self, server: &str, token: &str, cx: &mut Context<Self>) {
        self.server.update(cx, |i, cx| i.set_text(server, cx));
        self.token.update(cx, |i, cx| i.set_text(token, cx));
        self.sign_in(cx);
    }
}
