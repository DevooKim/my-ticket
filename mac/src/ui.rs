//! The main window: the inbox (first screen), the issue list with its detail,
//! and the first-run sign-in. Desktop layout of §10.4: sidebar, list, detail.

use std::sync::Arc;

use gpui::{
    actions, anchored, deferred, div, prelude::*, px, uniform_list, App, ClickEvent, ClipboardItem,
    Context, Entity, FocusHandle, Focusable, FontWeight, KeyBinding, ScrollHandle, ScrollStrategy,
    SharedString, UniformListScrollHandle, Window,
};
use mtcore::model::{text, Rows};
use mtcore::runner::Status as RunnerStatus;
use mtcore::time;
use mtcore::view::{self, req, Entry, InboxItem};
use serde_json::Value;

use mtcore::workspace::COLORS;

use crate::app::{Model, Target};
use crate::input::{field, InputEvent, TextInput};
use crate::theme::{self, c, ca};
use crate::widgets::{
    actor_tag, badge, button, disabled, kind_mark, meta, mono, project_dot, section_title,
    status_mark, Tone,
};

actions!(
    main_window,
    [
        SelectNext,
        SelectPrevious,
        CloseDetail,
        OpenStatus,
        OpenAssignee
    ]
);

/// The web's desktop keys (SPEC §10.4) that have a place in the Mac app. They
/// are single letters, so not while a text field has the focus.
pub fn bind_keys(cx: &mut App) {
    let ctx = Some("Root && !TextInput");
    cx.bind_keys([
        KeyBinding::new("c", crate::NewIssue, ctx),
        KeyBinding::new("j", SelectNext, ctx),
        KeyBinding::new("k", SelectPrevious, ctx),
        KeyBinding::new("s", OpenStatus, ctx),
        KeyBinding::new("a", OpenAssignee, ctx),
        KeyBinding::new("escape", CloseDetail, ctx),
    ]);
}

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
    /// The workspace switcher's list is open.
    switcher: bool,
    /// Renaming a workspace: its id and the color picked.
    editing: Option<(String, String)>,
    label: Entity<TextInput>,
    confirm_sign_out: bool,
    /// The sign-in screen this window last filled in.
    login_epoch: u64,
    /// What `debug_state` put aside while it draws every state.
    debug_saved: Option<(Section, Option<String>, Option<String>)>,
    focus: FocusHandle,
    inbox_scroll: ScrollHandle,
    issues_scroll: UniformListScrollHandle,
}

impl Root {
    pub fn new(model: Entity<Model>, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let answer = cx.new(|cx| TextInput::new("답변 입력", cx));
        let rework = cx.new(|cx| TextInput::new("의견", cx));
        let comment = cx.new(|cx| TextInput::new("댓글 쓰기", cx));
        let server = cx.new(|cx| TextInput::new("https://", cx));
        let token = cx.new(|cx| TextInput::new("", cx));
        let label = cx.new(|cx| TextInput::new("", cx));
        if let Some(stored) = model.read(cx).login().and_then(|l| l.server) {
            server.update(cx, |input, cx| input.set_text(&stored, cx));
        }
        cx.subscribe_in(&label, window, |this, _, event, window, cx| match event {
            InputEvent::Submit(_) => this.save_label(cx),
            InputEvent::Cancel => {
                this.editing = None;
                window.focus(&this.focus);
                cx.notify();
            }
            InputEvent::Changed => {}
        })
        .detach();
        // Esc in a field hands the keys back to the window (J/K, S, A).
        cx.subscribe_in(&answer, window, |this, _, event, window, cx| match event {
            InputEvent::Submit(body) => this.send_answer(body.clone(), cx),
            InputEvent::Cancel => window.focus(&this.focus),
            InputEvent::Changed => {}
        })
        .detach();
        cx.subscribe_in(&rework, window, |this, _, event, window, cx| match event {
            InputEvent::Submit(body) => this.send_rework(body.clone(), cx),
            InputEvent::Cancel => {
                this.reworking = false;
                window.focus(&this.focus);
                cx.notify();
            }
            InputEvent::Changed => {}
        })
        .detach();
        cx.subscribe_in(&comment, window, |this, _, event, window, cx| match event {
            InputEvent::Submit(body) => this.send_comment(body.clone(), cx),
            InputEvent::Cancel => window.focus(&this.focus),
            InputEvent::Changed => {}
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
        cx.observe(&model, |this: &mut Self, _, cx| {
            this.follow_workspace(cx);
            cx.notify();
        })
        .detach();
        // Runner lines say "연결됨" by the time of the last row; read the clock again (web `useNow`).
        cx.spawn(async move |this, cx| loop {
            cx.background_executor()
                .timer(std::time::Duration::from_secs(30))
                .await;
            if this.update(cx, |_, cx| cx.notify()).is_err() {
                return;
            }
        })
        .detach();
        let login_epoch = model.read(cx).login_epoch;
        let focus = cx.focus_handle();
        window.focus(&focus);
        Self {
            switcher: false,
            editing: None,
            label,
            confirm_sign_out: false,
            login_epoch,
            debug_saved: None,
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
            focus,
            inbox_scroll: ScrollHandle::new(),
            issues_scroll: UniformListScrollHandle::new(),
        }
    }

    /// J/K: the next or previous row of the list on screen, kept in view.
    fn step(&mut self, by: isize, cx: &mut Context<Self>) {
        let ids: Vec<String> = match self.section {
            Section::Inbox => self
                .model
                .read(cx)
                .inbox
                .iter()
                .map(|i| i.id().to_string())
                .collect(),
            Section::Issues => view::issue_list(&self.model.read(cx).rows)
                .iter()
                .map(|i| text(i, "id").to_string())
                .collect(),
        };
        if ids.is_empty() {
            return;
        }
        let current = match self.section {
            Section::Inbox => self.current_item(cx).map(|i| i.id().to_string()),
            Section::Issues => self.issue.clone(),
        };
        let at = current.and_then(|id| ids.iter().position(|i| *i == id));
        let next = match at {
            Some(at) => at.saturating_add_signed(by).min(ids.len() - 1),
            None => 0,
        };
        let id = Some(ids[next].clone());
        match self.section {
            Section::Inbox => {
                self.select_notice(id, cx);
                self.inbox_scroll.scroll_to_item(next);
            }
            Section::Issues => {
                self.select_issue(id, cx);
                self.issues_scroll.scroll_to_item(next, ScrollStrategy::Top);
            }
        }
    }

    fn select_next(&mut self, _: &SelectNext, _: &mut Window, cx: &mut Context<Self>) {
        self.step(1, cx);
    }

    fn select_previous(&mut self, _: &SelectPrevious, _: &mut Window, cx: &mut Context<Self>) {
        self.step(-1, cx);
    }

    /// S and A open the pickers of the issue shown in the detail.
    fn open_picker(&mut self, kind: Picker, cx: &mut Context<Self>) {
        if self.section == Section::Issues && self.issue.is_some() {
            self.picker = (self.picker != Some(kind)).then_some(kind);
            cx.notify();
        }
    }

    fn open_status(&mut self, _: &OpenStatus, _: &mut Window, cx: &mut Context<Self>) {
        self.open_picker(Picker::Status, cx);
    }

    fn open_assignee(&mut self, _: &OpenAssignee, _: &mut Window, cx: &mut Context<Self>) {
        self.open_picker(Picker::Assignee, cx);
    }

    /// Esc closes what is open, the innermost first: a picker, the rework
    /// field, then the issue in the detail.
    fn close_detail(&mut self, _: &CloseDetail, _: &mut Window, cx: &mut Context<Self>) {
        let closed = self.picker.take().is_some() || std::mem::take(&mut self.reworking);
        if !closed && self.section == Section::Issues {
            self.select_issue(None, cx);
        }
        cx.notify();
    }

    /// Another workspace, or the sign-in screen for one: its address in the
    /// field, no token, and nothing of the last workspace left open.
    fn follow_workspace(&mut self, cx: &mut Context<Self>) {
        let model = self.model.read(cx);
        if model.login_epoch == self.login_epoch {
            return;
        }
        self.login_epoch = model.login_epoch;
        let server = model.login().and_then(|l| l.server);
        if let Some(server) = server {
            self.server.update(cx, |i, cx| i.set_text(&server, cx));
        }
        self.token.update(cx, |i, cx| i.clear(cx));
        self.section = Section::Inbox;
        self.notice = None;
        self.issue = None;
        self.picker = None;
        self.reworking = false;
    }

    pub fn show(&mut self, target: Target, cx: &mut Context<Self>) {
        // A click from another workspace switched it first; take that in before the target.
        self.follow_workspace(cx);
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
            .key_context("Root")
            .track_focus(&self.focus)
            .on_action(cx.listener(Self::select_next))
            .on_action(cx.listener(Self::select_previous))
            .on_action(cx.listener(Self::open_status))
            .on_action(cx.listener(Self::open_assignee))
            .on_action(cx.listener(Self::close_detail));
        if model.needs_login() {
            return base.child(self.render_login(window, cx)).into_any_element();
        }
        let confirm = self.confirm_sign_out;
        let toast = model.toast.clone();
        let body = match self.section {
            Section::Inbox => self.render_inbox(window, cx).into_any_element(),
            Section::Issues => self.render_issues(window, cx).into_any_element(),
        };
        base.child(self.render_sidebar(window, cx))
            .child(body)
            .when(confirm, |el| el.child(self.render_confirm_sign_out(cx)))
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
                        .child(button("toast-close", "✕", Tone::Ghost).h(px(28.)).on_click(
                            cx.listener(|this, _, _, cx| {
                                this.model.update(cx, |m, cx| m.dismiss_toast(cx))
                            }),
                        )),
                )
            })
            .into_any_element()
    }
}

// Sidebar

impl Root {
    fn render_sidebar(&self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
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
                    .on_click(cx.listener(move |this, _, window, cx| {
                        window.focus(&this.focus);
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
        let runner_rows = view::runner_lines(&model.rows, time::now_ms());
        let runner = self.render_runner(cx);
        let switcher = self.render_switcher(window, cx);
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
            .children(runner_rows.into_iter().map(|line| {
                let name = match &line.tool {
                    Some(tool) => format!("{} · {tool}", line.name),
                    None => line.name.clone(),
                };
                div()
                    .px(px(10.))
                    .pt(px(6.))
                    .flex()
                    .items_center()
                    .gap(px(8.))
                    .text_size(px(theme::META))
                    .line_height(px(16.))
                    .text_color(c(theme::MUTED))
                    .child(
                        div()
                            .size(px(6.))
                            .flex_none()
                            .rounded_full()
                            .bg(c(if line.connected {
                                theme::BRAND
                            } else {
                                theme::FAINT
                            })),
                    )
                    .child(div().flex_1().min_w_0().truncate().child(name))
                    .child(div().text_color(c(theme::FAINT)).child(line.text))
            }))
            .child(
                meta(format!("버전 {}", mtcore::version::version()))
                    .px(px(10.))
                    .pt(px(8.)),
            )
            .child(switcher)
    }

    /// The embedded runners: only problems are shown (§10.6 runner words).
    /// A workspace runner's own launchd job has its own label.
    fn render_runner(&self, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let uid = unsafe { libc::getuid() };
        let problems: Vec<(String, Option<String>)> = model
            .runners
            .iter()
            .filter_map(|(name, status)| {
                let label = if name == "default" {
                    model.launchd_label.clone()
                } else {
                    format!("{}.{name}", model.launchd_label)
                };
                match status {
                    RunnerStatus::Launchd => Some((
                        "launchd 러너가 실행 중입니다. 끄면 앱이 러너를 실행합니다.".into(),
                        Some(format!("launchctl bootout gui/{uid}/{label}")),
                    )),
                    // A workspace runner is only watched once registered.
                    RunnerStatus::NotRegistered if name == "default" => Some((
                        "러너가 등록되지 않았습니다".into(),
                        Some("mt runner register --url … --token …".into()),
                    )),
                    RunnerStatus::NoBinary if name == "default" => {
                        Some(("mt를 찾을 수 없습니다".into(), None))
                    }
                    RunnerStatus::Waiting { .. } => Some(("러너 연결 끊김".into(), None)),
                    _ => None,
                }
            })
            .collect();
        // With a workspace runner and the default one both left to launchd, one line says it.
        let mut shown: Vec<String> = Vec::new();
        let copied = self.copied.clone();
        div().px(px(10.)).flex().flex_col().gap(px(6.)).children(
            problems
                .into_iter()
                .enumerate()
                .map(|(n, (line, command))| {
                    let repeat = shown.contains(&line);
                    shown.push(line.clone());
                    div()
                        .pt(px(8.))
                        .flex()
                        .flex_col()
                        .gap(px(6.))
                        .when(!repeat, |d| d.child(meta(line)))
                        .when_some(command, |d, command| {
                            let label = if copied.as_deref() == Some(command.as_str()) {
                                "복사됨"
                            } else {
                                "터미널 명령 복사"
                            };
                            d.child(mono(command.clone()).whitespace_normal()).child(
                                button(
                                    SharedString::from(format!("copy-runner-{n}")),
                                    label,
                                    Tone::Outline,
                                )
                                .h(px(28.))
                                .text_size(px(theme::META))
                                .on_click(
                                    cx.listener(move |this, _, _, cx| {
                                        this.copy(command.clone(), cx)
                                    }),
                                ),
                            )
                        })
                }),
        )
    }
}

// Sign-in

impl Root {
    fn render_login(&self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let failed = model.login_failed;
        let busy = model.signing_in;
        let login = model.login();
        let hint = login
            .as_ref()
            .and_then(|l| l.login.clone())
            .map(|login| format!("{login}로 로그인하세요"));
        let cancel = login.is_some_and(|l| l.cancel);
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
                    .when_some(hint, |d, hint| d.child(meta(hint)))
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
                    .child(
                        div()
                            .flex()
                            .justify_end()
                            .gap(px(8.))
                            .when(cancel, |d| {
                                d.child(button("login-cancel", "취소", Tone::Outline).on_click(
                                    cx.listener(|this, _, _, cx| {
                                        this.model.update(cx, |m, cx| m.cancel_login(cx))
                                    }),
                                ))
                            })
                            .child(if busy { disabled(submit) } else { submit }),
                    ),
            )
    }
}

// Workspaces

impl Root {
    fn close_switcher(&mut self, cx: &mut Context<Self>) {
        self.switcher = false;
        self.editing = None;
        cx.notify();
    }

    fn edit_workspace(&mut self, id: String, window: &mut Window, cx: &mut Context<Self>) {
        let Some(w) = self.model.read(cx).hub.workspace(&id).cloned() else {
            return;
        };
        self.label
            .update(cx, |input, cx| input.set_text(&w.title(), cx));
        self.label.read(cx).focus(window);
        self.editing = Some((id, w.color));
        cx.notify();
    }

    fn save_label(&mut self, cx: &mut Context<Self>) {
        let Some((id, color)) = self.editing.take() else {
            return;
        };
        let label = self.label.read(cx).text();
        self.model
            .update(cx, |m, cx| m.rename(&id, &label, &color, cx));
        cx.notify();
    }

    /// The last row of the sidebar (SPEC §10.4): the current workspace's dot
    /// and name; the list opens upward.
    fn render_switcher(&self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let model = self.model.read(cx);
        let Some(current) = model.current().cloned() else {
            return div().into_any_element();
        };
        let trigger = div()
            .id("workspace-switcher")
            .mt(px(4.))
            .h(px(36.))
            .px(px(8.))
            .flex()
            .flex_none()
            .items_center()
            .gap(px(8.))
            .rounded(px(theme::RADIUS_CONTROL))
            .bg(ca(theme::HOVER))
            .cursor_pointer()
            .child(dot(&current.color, 8.))
            .child(div().flex_1().min_w_0().truncate().child(current.title()))
            .child(div().text_color(c(theme::FAINT)).child("⇅"))
            .on_click(cx.listener(|this, _, _, cx| {
                this.switcher = !this.switcher;
                this.editing = None;
                cx.notify();
            }));
        let menu = self.switcher.then(|| {
            let content = match self.editing.clone() {
                Some((id, color)) => self.render_editor(id, color, window, cx).into_any_element(),
                None => self
                    .render_workspace_list(&current.id, cx)
                    .into_any_element(),
            };
            deferred(
                anchored().anchor(gpui::Corner::BottomLeft).child(
                    div()
                        .id("workspace-menu")
                        .mb(px(8.))
                        .w(px(224.))
                        .p(px(8.))
                        .flex()
                        .flex_col()
                        .gap(px(4.))
                        .rounded(px(theme::RADIUS_CARD))
                        .bg(ca(theme::POPOVER))
                        .border_1()
                        .border_color(ca(theme::BORDER))
                        .occlude()
                        .on_mouse_down_out(cx.listener(|this, _, _, cx| this.close_switcher(cx)))
                        .child(content),
                ),
            )
            .with_priority(1)
        });
        div()
            .flex()
            .flex_col()
            .children(menu)
            .child(trigger)
            .into_any_element()
    }

    fn render_workspace_list(&self, current: &str, cx: &mut Context<Self>) -> impl IntoElement {
        let hub = &self.model.read(cx).hub;
        let list = hub.workspaces_by_use();
        let servers: std::collections::HashSet<&str> =
            list.iter().map(|w| w.server.as_str()).collect();
        let several_servers = servers.len() > 1;
        let rows: Vec<_> = list
            .iter()
            .map(|w| {
                let session = hub.session(&w.id);
                let expired = session.is_some_and(|s| s.expired);
                let count = session.map_or(0, |s| s.inbox().len());
                let sub = [
                    w.login.clone(),
                    several_servers.then(|| w.host().to_string()),
                ]
                .into_iter()
                .flatten()
                .collect::<Vec<_>>()
                .join(" · ");
                (w.clone(), w.id == current, expired, count, sub)
            })
            .collect();
        let row = |id: SharedString| {
            div()
                .id(id)
                .w_full()
                .min_h(px(44.))
                .px(px(8.))
                .py(px(4.))
                .flex()
                .items_center()
                .gap(px(8.))
                .rounded(px(theme::RADIUS_CONTROL))
                .cursor_pointer()
                .hover(|d| d.bg(ca(theme::HOVER)))
        };
        div()
            .flex()
            .flex_col()
            .gap(px(4.))
            .children(rows.into_iter().map(|(w, active, expired, count, sub)| {
                let (pick, edit) = (w.id.clone(), w.id.clone());
                let end = if active {
                    Some(div().text_color(c(theme::FOREGROUND)).child("✓"))
                } else if expired {
                    Some(meta("로그인 필요"))
                } else if count > 0 {
                    Some(
                        div()
                            .font_family(theme::MONO)
                            .text_size(px(theme::META))
                            .text_color(c(theme::BRAND))
                            .child(count.to_string()),
                    )
                } else {
                    None
                };
                row(SharedString::from(format!("workspace-{}", w.id)))
                    .when(active, |d| d.bg(ca(theme::HOVER)))
                    .child(dot(&w.color, 8.))
                    .child(
                        div()
                            .flex_1()
                            .min_w_0()
                            .flex()
                            .flex_col()
                            .child(div().truncate().child(w.title()))
                            .when(!sub.is_empty(), |d| d.child(mono(sub).truncate())),
                    )
                    .children(end)
                    .child(
                        div()
                            .id(SharedString::from(format!("workspace-edit-{}", w.id)))
                            .w(px(24.))
                            .h(px(28.))
                            .flex()
                            .flex_none()
                            .items_center()
                            .justify_center()
                            .rounded(px(theme::RADIUS_BADGE))
                            .text_color(c(theme::FAINT))
                            .hover(|d| d.bg(ca(theme::HOVER)))
                            .child("⋯")
                            .on_click(cx.listener(move |this, _, window, cx| {
                                cx.stop_propagation();
                                this.edit_workspace(edit.clone(), window, cx);
                            })),
                    )
                    .on_click(cx.listener(move |this, _, _, cx| {
                        this.close_switcher(cx);
                        this.model.update(cx, |m, cx| m.select(&pick, cx));
                    }))
            }))
            .child(
                div()
                    .mt(px(4.))
                    .pt(px(4.))
                    .border_t_1()
                    .border_color(ca(theme::LINE))
                    .flex()
                    .flex_col()
                    .gap(px(4.))
                    .child(
                        row("workspace-add".into())
                            .child("+")
                            .child("워크스페이스 추가")
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.close_switcher(cx);
                                this.model.update(cx, |m, cx| m.add_workspace(cx));
                            })),
                    )
                    .child(
                        row("workspace-sign-out".into())
                            .child("↪")
                            .child("로그아웃")
                            .on_click(cx.listener(|this, _, _, cx| {
                                this.close_switcher(cx);
                                this.confirm_sign_out = true;
                                cx.notify();
                            })),
                    ),
            )
    }

    /// The smallest form of the web's "워크스페이스 · 이 기기" group: the name and the color.
    fn render_editor(
        &self,
        id: String,
        color: String,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> impl IntoElement {
        let focused = self.label.read(cx).focus_handle(cx).is_focused(window);
        div()
            .id(SharedString::from(format!("workspace-editor-{id}")))
            .p(px(4.))
            .flex()
            .flex_col()
            .gap(px(12.))
            .child(section_title("워크스페이스 · 이 기기"))
            .child(
                div()
                    .flex()
                    .flex_col()
                    .gap(px(8.))
                    .child("워크스페이스 이름")
                    .child(field(&self.label, focused)),
            )
            .child(
                div().flex().flex_col().gap(px(8.)).child("색").child(
                    div()
                        .flex()
                        .flex_wrap()
                        .gap(px(4.))
                        .children(COLORS.iter().map(|option| {
                            let picked = *option == color;
                            div()
                                .id(SharedString::from(format!("workspace-color-{option}")))
                                .size(px(28.))
                                .flex()
                                .items_center()
                                .justify_center()
                                .rounded(px(theme::RADIUS_BADGE))
                                .border_1()
                                .border_color(if picked {
                                    ca(theme::FOREGROUND)
                                } else {
                                    ca(0x00000000)
                                })
                                .cursor_pointer()
                                .child(dot(option, 14.))
                                .on_click(cx.listener(move |this, _, _, cx| {
                                    if let Some((_, color)) = &mut this.editing {
                                        *color = option.to_string();
                                    }
                                    cx.notify();
                                }))
                        })),
                ),
            )
            .child(
                div()
                    .flex()
                    .justify_end()
                    .gap(px(8.))
                    .child(
                        button("workspace-cancel", "취소", Tone::Outline).on_click(cx.listener(
                            |this, _, _, cx| {
                                this.editing = None;
                                cx.notify();
                            },
                        )),
                    )
                    .child(
                        button("workspace-save", "저장", Tone::Primary)
                            .on_click(cx.listener(|this, _, _, cx| this.save_label(cx))),
                    ),
            )
    }

    /// Asks first (§10.2 "삭제·보관·로그아웃은 확인을 묻는다").
    fn render_confirm_sign_out(&self, cx: &mut Context<Self>) -> impl IntoElement {
        div()
            .id("sign-out-confirm")
            .absolute()
            .inset_0()
            .flex()
            .items_center()
            .justify_center()
            .bg(ca(0x00000080))
            .occlude()
            .child(
                div()
                    .w(px(360.))
                    .p(px(20.))
                    .flex()
                    .flex_col()
                    .gap(px(12.))
                    .rounded(px(theme::RADIUS_CARD))
                    .bg(ca(theme::POPOVER))
                    .border_1()
                    .border_color(ca(theme::BORDER))
                    .child(
                        div()
                            .text_size(px(theme::CARD_TITLE))
                            .font_weight(FontWeight::MEDIUM)
                            .child("로그아웃할까요?"),
                    )
                    .child(
                        div()
                            .text_color(c(theme::MUTED))
                            .child("이 기기에 받아 둔 데이터를 지웁니다."),
                    )
                    .child(
                        div()
                            .flex()
                            .justify_end()
                            .gap(px(8.))
                            .child(button("sign-out-cancel", "취소", Tone::Outline).on_click(
                                cx.listener(|this, _, _, cx| {
                                    this.confirm_sign_out = false;
                                    cx.notify();
                                }),
                            ))
                            .child(button("sign-out", "로그아웃", Tone::Primary).on_click(
                                cx.listener(|this, _, _, cx| {
                                    this.confirm_sign_out = false;
                                    this.model.update(cx, |m, cx| m.sign_out(cx));
                                }),
                            )),
                    ),
            )
    }
}

/// A workspace's color dot.
fn dot(color: &str, size: f32) -> gpui::Div {
    div()
        .size(px(size))
        .flex_none()
        .rounded_full()
        .bg(c(theme::workspace_color(color)))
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
                    .on_click(cx.listener(move |this, _, window, cx| {
                        window.focus(&this.focus);
                        this.select_notice(Some(id.clone()), cx)
                    }))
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
                    .track_scroll(&self.inbox_scroll)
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
            facts.extend(item.review_time());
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
                actions
                    .when_some(item.approve_line.clone(), |d, line| {
                        d.child(div().text_size(px(theme::META)).child(line))
                    })
                    .child(row)
                    .when(self.reworking, |d| {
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
                                        .child(
                                            button("rework-cancel", "취소", Tone::Outline)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    this.reworking = false;
                                                    cx.notify();
                                                })),
                                        )
                                        .child(
                                            button("rework-send", "수정 요청", Tone::Primary)
                                                .on_click(cx.listener(|this, _, _, cx| {
                                                    let body = this.rework.read(cx).text();
                                                    this.send_rework(body, cx);
                                                })),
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
                let place = item
                    .run
                    .as_ref()
                    .and_then(|run| view::attach_place(&self.model.read(cx).rows, run));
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
                                let label = match place {
                                    _ if copied.as_deref() != Some(command.as_str()) => {
                                        "터미널 명령 복사".to_string()
                                    }
                                    Some(place) => format!("복사됨 · {place}에서 실행"),
                                    None => "복사됨".to_string(),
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
                            move |this, _: &ClickEvent, window, cx| {
                                window.focus(&this.focus);
                                this.select_issue(Some(id.clone()), cx)
                            },
                        ))
                    })
                    .collect::<Vec<_>>()
            }),
        )
        .track_scroll(self.issues_scroll.clone())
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
                            view::assignee_label(rows, a),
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
    /// state worth drawing; `None` restores what was shown.
    pub fn debug_state(&mut self, step: Option<usize>, cx: &mut Context<Self>) {
        let rows = self.model.read(cx).rows.clone();
        let first_issue = view::issue_list(&rows)
            .first()
            .map(|i| text(i, "id").to_string());
        match step {
            Some(0) => {
                self.debug_saved = Some((self.section, self.issue.clone(), self.notice.clone()));
                self.section = Section::Issues;
                self.issue = first_issue;
                self.picker = Some(Picker::Status);
            }
            Some(1) => {
                self.picker = Some(Picker::Assignee);
            }
            Some(2) => {
                self.section = Section::Inbox;
                self.picker = None;
                self.reworking = true;
                self.switcher = true;
            }
            Some(_) => {
                // The switcher with the rename form, and the sign-out question.
                self.editing = self
                    .model
                    .read(cx)
                    .current()
                    .map(|w| (w.id.clone(), w.color.clone()));
                self.confirm_sign_out = true;
            }
            None => {
                // Back to what was shown before.
                let (section, issue, notice) =
                    self.debug_saved
                        .take()
                        .unwrap_or((Section::Inbox, None, None));
                self.section = section;
                self.issue = issue;
                self.notice = notice;
                self.picker = None;
                self.reworking = false;
                self.switcher = false;
                self.editing = None;
                self.confirm_sign_out = false;
            }
        }
        cx.notify();
    }
}

impl Root {
    /// Test hooks (`MT_DEBUG_KEYS`): the issue list with nothing open and the
    /// keys going to the window, the comment field focused, and what the keys did.
    pub fn debug_show_issues(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.section = Section::Issues;
        self.select_issue(None, cx);
        window.focus(&self.focus);
    }

    pub fn debug_focus_comment(&mut self, window: &mut Window, cx: &mut Context<Self>) {
        self.comment.read(cx).focus(window);
    }

    /// What the window shows (`MT_DEBUG_STEPS` `open:`).
    pub fn debug_view(&self, cx: &App) -> String {
        let rows = &self.model.read(cx).rows;
        let issue = self
            .issue
            .as_deref()
            .and_then(|id| rows.get("issues", id))
            .map(|i| text(i, "title").to_string())
            .unwrap_or_default();
        let section = match self.section {
            Section::Inbox => "inbox",
            Section::Issues => "issues",
        };
        format!("section={section} issue={issue:?}")
    }

    pub fn debug_keys_state(&self, window: &Window, cx: &App) -> String {
        let rows = &self.model.read(cx).rows;
        let at = self.issue.as_ref().and_then(|id| {
            view::issue_list(rows)
                .iter()
                .position(|i| text(i, "id") == id)
        });
        let picker = match self.picker {
            Some(Picker::Status) => "status",
            Some(Picker::Assignee) => "assignee",
            None => "none",
        };
        let field = self.comment.read(cx).focus_handle(cx).is_focused(window);
        format!(
            "issue={} picker={picker} comment={:?}{}",
            at.map_or("-".to_string(), |at| at.to_string()),
            self.comment.read(cx).text(),
            if field { " (field)" } else { "" }
        )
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
