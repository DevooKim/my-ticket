//! Quick entry (SPEC §10.2): title, project, assignee, status. Opened from the
//! global hotkey over any app; Enter creates the issue, Esc closes. With two
//! workspaces or more it shows the workspace the issue goes to (the main
//! window's at first) and ⌘1–⌘9 or its badge changes it (SPEC §12).

use gpui::{
    actions, div, prelude::*, px, App, Context, Entity, FocusHandle, Focusable, KeyBinding,
    SharedString, Window,
};
use mtcore::model::text;
use mtcore::view::{self, req};

use mtcore::workspace::Workspace;

use crate::app::Model;
use crate::input::{field, InputEvent, TextInput};
use crate::platform::Previous;
use crate::theme::{self, c, ca};
use crate::widgets::{badge, button, disabled, project_dot, status_mark, Tone};

actions!(
    quick_entry,
    [
        Workspace1, Workspace2, Workspace3, Workspace4, Workspace5, Workspace6, Workspace7,
        Workspace8, Workspace9
    ]
);

pub fn bind_keys(cx: &mut App) {
    let ctx = Some("QuickEntry");
    cx.bind_keys([
        KeyBinding::new("cmd-1", Workspace1, ctx),
        KeyBinding::new("cmd-2", Workspace2, ctx),
        KeyBinding::new("cmd-3", Workspace3, ctx),
        KeyBinding::new("cmd-4", Workspace4, ctx),
        KeyBinding::new("cmd-5", Workspace5, ctx),
        KeyBinding::new("cmd-6", Workspace6, ctx),
        KeyBinding::new("cmd-7", Workspace7, ctx),
        KeyBinding::new("cmd-8", Workspace8, ctx),
        KeyBinding::new("cmd-9", Workspace9, ctx),
    ]);
}

#[derive(Clone, Copy, PartialEq)]
enum Picker {
    Workspace,
    Project,
    Assignee,
    Status,
}

pub struct QuickEntry {
    model: Entity<Model>,
    /// The workspace the issue goes to.
    workspace: Option<String>,
    title: Entity<TextInput>,
    project: Option<String>,
    assignee: String,
    status: String,
    picker: Option<Picker>,
    focus: FocusHandle,
    /// The app that was in front when the hotkey was pressed.
    previous: Option<Previous>,
}

impl QuickEntry {
    pub fn new(
        model: Entity<Model>,
        previous: Option<Previous>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) -> Self {
        let title = cx.new(|cx| TextInput::new("제목", cx));
        cx.subscribe_in(&title, window, |this, _, event, window, cx| match event {
            InputEvent::Submit(text) => this.submit(text.clone(), window, cx),
            InputEvent::Cancel => this.close(window),
            InputEvent::Changed => {}
        })
        .detach();
        cx.observe(&model, |_, _, cx| cx.notify()).detach();
        title.read(cx).focus(window);
        let workspace = model.read(cx).current_id();
        Self {
            model,
            workspace,
            title,
            project: None,
            assignee: String::new(),
            status: "backlog".into(),
            picker: None,
            focus: cx.focus_handle(),
            previous,
        }
    }

    /// The hotkey again while open: forward, key, the title focused. The app
    /// remembered first stays, since this one may be my-ticket itself by now.
    pub fn raise(
        &mut self,
        previous: Option<Previous>,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        if self.previous.is_none() {
            self.previous = previous;
        }
        window.activate_window();
        self.title.read(cx).focus(window);
    }

    /// Esc, or the issue stored: the panel goes and the app that was in front
    /// gets the focus back.
    fn close(&mut self, window: &mut Window) {
        window.remove_window();
        if let Some(previous) = self.previous.take() {
            let back = previous.activate();
            eprintln!(
                "[mt] quick entry returned to pid={} ok={back}",
                previous.pid()
            );
        }
    }

    /// The workspaces in the switcher's order: the most recently used first.
    fn workspaces(&self, cx: &Context<Self>) -> Vec<Workspace> {
        self.model.read(cx).hub.workspaces_by_use()
    }

    fn rows(&self, cx: &Context<Self>) -> std::sync::Arc<mtcore::model::Rows> {
        match &self.workspace {
            Some(id) => self.model.read(cx).rows_of(id),
            None => self.model.read(cx).rows.clone(),
        }
    }

    /// Another workspace: its projects and people, so the picks start over.
    fn choose_workspace(&mut self, id: String, cx: &mut Context<Self>) {
        if self.workspace.as_deref() != Some(&id) {
            eprintln!("[mt] quick entry workspace={id}");
            self.workspace = Some(id);
            self.project = None;
            self.assignee = String::new();
        }
        self.picker = None;
        cx.notify();
    }

    fn workspace_at(&mut self, n: usize, cx: &mut Context<Self>) {
        if let Some(w) = self.workspaces(cx).get(n) {
            let id = w.id.clone();
            self.choose_workspace(id, cx);
        }
    }

    fn project_id(&self, cx: &Context<Self>) -> Option<String> {
        let rows = self.rows(cx);
        let projects = view::projects(&rows);
        self.project
            .clone()
            .filter(|id| projects.iter().any(|p| text(p, "id") == id))
            .or_else(|| projects.first().map(|p| text(p, "id").to_string()))
    }

    fn submit(&mut self, title: String, window: &mut Window, cx: &mut Context<Self>) {
        let Some(project) = self.project_id(cx) else {
            return;
        };
        let Some(request) = req::create_issue(&title, &project, &self.status, Some(&self.assignee))
        else {
            return;
        };
        let Some(workspace) = self.workspace.clone() else {
            return;
        };
        // The window closes only once the device store has the issue.
        if self
            .model
            .update(cx, |m, cx| m.request_in(&workspace, request, cx))
        {
            eprintln!("[mt] quick entry created at={}", mtcore::time::now_ms());
            self.close(window);
        }
    }
}

impl QuickEntry {
    /// Test hooks (`MT_DEBUG_QUICK`).
    pub fn debug_state(&self, window: &Window, cx: &gpui::App) -> String {
        format!(
            "active={} key={} focused={}",
            crate::platform::is_active(),
            window.is_window_active(),
            self.title.read(cx).focus_handle(cx).is_focused(window)
        )
    }

    pub fn debug_workspace(&self) -> Option<String> {
        self.workspace.clone()
    }

    pub fn debug_title(&self) -> Entity<TextInput> {
        self.title.clone()
    }

    /// Types the title through the input handler the way the Korean input
    /// method calls it, then presses Enter in the app.
    pub fn debug_type(&mut self, title: &str, window: &mut Window, cx: &mut Context<Self>) {
        use gpui::EntityInputHandler;
        self.title.update(cx, |input, cx| {
            input.clear(cx);
            for ch in title.chars() {
                for stage in mtcore::edit::hangul_stages(ch) {
                    let len = stage.encode_utf16().count();
                    input.replace_and_mark_text_in_range(None, &stage, Some(len..len), window, cx);
                }
                input.replace_text_in_range(None, &ch.to_string(), window, cx);
            }
        });
        eprintln!("[mt] quick entry typed {:?}", self.title.read(cx).text());
        window.dispatch_action(Box::new(crate::input::Submit), cx);
    }
}

impl Focusable for QuickEntry {
    fn focus_handle(&self, _: &gpui::App) -> FocusHandle {
        self.focus.clone()
    }
}

impl Render for QuickEntry {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let workspaces = self.workspaces(cx);
        // Signed out meanwhile: the main window's workspace.
        if !workspaces
            .iter()
            .any(|w| Some(&w.id) == self.workspace.as_ref())
        {
            self.workspace = self.model.read(cx).current_id();
        }
        let current = workspaces
            .iter()
            .find(|w| Some(&w.id) == self.workspace.as_ref())
            .cloned();
        let rows = self.rows(cx);
        let projects = view::projects(&rows);
        let project_id = self.project_id(cx);
        let project = project_id
            .as_deref()
            .and_then(|id| rows.get("projects", id))
            .cloned();
        let focused = self.title.read(cx).focus_handle(cx).is_focused(window);
        let toggle = |kind: Picker| {
            move |this: &mut Self, _: &gpui::ClickEvent, _: &mut Window, cx: &mut Context<Self>| {
                this.picker = if this.picker == Some(kind) {
                    None
                } else {
                    Some(kind)
                };
                cx.notify();
            }
        };
        let choices: Vec<(String, String)> = match self.picker {
            Some(Picker::Workspace) => workspaces
                .iter()
                .map(|w| (w.id.clone(), w.title()))
                .collect(),
            Some(Picker::Project) => projects
                .iter()
                .map(|p| (text(p, "id").to_string(), text(p, "name").to_string()))
                .collect(),
            Some(Picker::Assignee) => std::iter::once((String::new(), "담당자 없음".to_string()))
                .chain(
                    view::actors(&rows)
                        .iter()
                        .map(|a| (text(a, "id").to_string(), view::assignee_label(&rows, a))),
                )
                .collect(),
            Some(Picker::Status) => view::STATUSES
                .iter()
                .map(|(k, v)| (k.to_string(), v.to_string()))
                .collect(),
            None => Vec::new(),
        };
        let picker = self.picker;
        let chosen_value = match picker {
            Some(Picker::Workspace) => self.workspace.clone().unwrap_or_default(),
            Some(Picker::Project) => project_id.clone().unwrap_or_default(),
            Some(Picker::Assignee) => self.assignee.clone(),
            Some(Picker::Status) => self.status.clone(),
            None => String::new(),
        };
        let title_ok = !self.title.read(cx).text().trim().is_empty();
        let submit =
            button("create", "등록", Tone::Primary).on_click(cx.listener(|this, _, window, cx| {
                let title = this.title.read(cx).text();
                this.submit(title, window, cx);
            }));
        let root = div()
            .id("quick-entry")
            .size_full()
            .p(px(16.))
            .flex()
            .flex_col()
            .gap(px(12.))
            .bg(c(0x1b1b1b))
            .border_1()
            .border_color(ca(theme::BORDER))
            .rounded(px(theme::RADIUS_CARD))
            .text_color(c(theme::FOREGROUND))
            .text_size(px(theme::BODY))
            .line_height(px(20.))
            .key_context("QuickEntry")
            .on_action(cx.listener(|this, _: &Workspace1, _, cx| this.workspace_at(0, cx)))
            .on_action(cx.listener(|this, _: &Workspace2, _, cx| this.workspace_at(1, cx)))
            .on_action(cx.listener(|this, _: &Workspace3, _, cx| this.workspace_at(2, cx)))
            .on_action(cx.listener(|this, _: &Workspace4, _, cx| this.workspace_at(3, cx)))
            .on_action(cx.listener(|this, _: &Workspace5, _, cx| this.workspace_at(4, cx)))
            .on_action(cx.listener(|this, _: &Workspace6, _, cx| this.workspace_at(5, cx)))
            .on_action(cx.listener(|this, _: &Workspace7, _, cx| this.workspace_at(6, cx)))
            .on_action(cx.listener(|this, _: &Workspace8, _, cx| this.workspace_at(7, cx)))
            .on_action(cx.listener(|this, _: &Workspace9, _, cx| this.workspace_at(8, cx)))
            .track_focus(&self.focus);
        let several = workspaces.len() > 1;
        let workspace_badge = current.filter(|_| several).map(|w| {
            badge("q-workspace")
                .child(workspace_dot(&w.color))
                .child(w.title())
                .on_click(cx.listener(toggle(Picker::Workspace)))
        });
        if project.is_none() {
            return root
                .child(
                    div()
                        .flex()
                        .items_center()
                        .gap(px(8.))
                        .children(workspace_badge)
                        .child(div().text_color(c(theme::MUTED)).child("프로젝트 없음")),
                )
                .when(picker == Some(Picker::Workspace), |d| {
                    d.child(choice_list(
                        choices,
                        chosen_value,
                        picker,
                        &workspaces,
                        &rows,
                        cx,
                    ))
                })
                .into_any_element();
        }
        root.child(
            field(&self.title, focused)
                .h(px(40.))
                .text_size(px(theme::CARD_TITLE)),
        )
        .child(
            div()
                .flex()
                .items_center()
                .gap(px(8.))
                .children(workspace_badge)
                .child(
                    badge("q-status")
                        .child(status_mark(&self.status))
                        .child(view::status_label(&self.status))
                        .on_click(cx.listener(toggle(Picker::Status))),
                )
                .child(
                    badge("q-assignee")
                        .child(if self.assignee.is_empty() {
                            "담당자 없음".to_string()
                        } else {
                            view::actor_name(&rows, &self.assignee)
                        })
                        .on_click(cx.listener(toggle(Picker::Assignee))),
                )
                .child(
                    badge("q-project")
                        .child(project_dot(project.as_ref()))
                        .child(
                            project
                                .as_ref()
                                .map(|p| text(p, "name").to_string())
                                .unwrap_or_default(),
                        )
                        .on_click(cx.listener(toggle(Picker::Project))),
                )
                .child(div().flex_1())
                .child(if title_ok { submit } else { disabled(submit) }),
        )
        .when(picker.is_some(), |d| {
            d.child(choice_list(
                choices,
                chosen_value,
                picker,
                &workspaces,
                &rows,
                cx,
            ))
        })
        .into_any_element()
    }
}

fn workspace_dot(color: &str) -> gpui::Div {
    div()
        .size(px(8.))
        .flex_none()
        .rounded_full()
        .bg(c(theme::workspace_color(color)))
}

/// The open picker's rows. Workspaces show their dot and the key that picks them.
fn choice_list(
    choices: Vec<(String, String)>,
    chosen_value: String,
    picker: Option<Picker>,
    workspaces: &[Workspace],
    rows: &mtcore::model::Rows,
    cx: &mut Context<QuickEntry>,
) -> impl IntoElement {
    div()
        .id("q-choices")
        .flex_1()
        .min_h_0()
        .overflow_y_scroll()
        .flex()
        .flex_col()
        .p(px(4.))
        .rounded(px(10.))
        .bg(ca(theme::PANEL))
        .children(choices.into_iter().enumerate().map(|(n, (value, label))| {
            let chosen = value == chosen_value;
            let bot = view::is_bot(rows, &value);
            let mark = (picker == Some(Picker::Status)).then(|| status_mark(&value));
            let dot = (picker == Some(Picker::Workspace))
                .then(|| workspaces.iter().find(|w| w.id == value))
                .flatten()
                .map(|w| workspace_dot(&w.color));
            let key = (picker == Some(Picker::Workspace) && n < 9).then(|| {
                div()
                    .ml_auto()
                    .font_family(theme::MONO)
                    .text_size(px(theme::META))
                    .text_color(c(theme::FAINT))
                    .child(format!("⌘{}", n + 1))
            });
            div()
                .id(SharedString::from(format!("q-choice-{value}")))
                .h(px(32.))
                .px(px(8.))
                .flex()
                .flex_none()
                .items_center()
                .gap(px(8.))
                .rounded(px(8.))
                .cursor_pointer()
                .hover(|d| d.bg(ca(theme::HOVER)))
                .when(chosen, |d| d.bg(ca(theme::HOVER)))
                .children(mark)
                .children(dot)
                .child(div().when(bot, |d| d.font_family(theme::MONO)).child(label))
                .children(key)
                .on_click(cx.listener(move |this, _, window, cx| {
                    match picker {
                        Some(Picker::Workspace) => {
                            this.choose_workspace(value.clone(), cx);
                        }
                        Some(Picker::Project) => this.project = Some(value.clone()),
                        Some(Picker::Assignee) => this.assignee = value.clone(),
                        Some(Picker::Status) => this.status = value.clone(),
                        None => {}
                    }
                    this.picker = None;
                    this.title.read(cx).focus(window);
                    cx.notify();
                }))
        }))
}
