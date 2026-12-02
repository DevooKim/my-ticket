//! Read-only issue list and the quick-entry window.

use std::ops::Range;

use gpui::{
    canvas, div, prelude::*, px, rgb, uniform_list, App, Bounds, Context, ElementInputHandler,
    Entity, EntityInputHandler, FocusHandle, Focusable, KeyDownEvent, Pixels, UTF16Selection,
    Window,
};

use crate::store::{IssueRow, Store};

// Approximations of the SPEC §10.5 dark tokens in sRGB.
const BACKGROUND: u32 = 0x141414;
const FOREGROUND: u32 = 0xfafafa;
const MUTED: u32 = 0xa3a3a3;
const FAINT: u32 = 0x808080;
const BRAND: u32 = 0x4ccfa2;
const DONE: u32 = 0x5b9bf0;
const LINE: u32 = 0x2a2a2a;

fn status_label(status: &str) -> (&'static str, u32) {
    match status {
        "backlog" => ("백로그", FAINT),
        "todo" => ("할 일", MUTED),
        "in_progress" => ("진행 중", MUTED),
        "in_review" => ("확인 필요", BRAND),
        "done" => ("완료", DONE),
        "canceled" => ("취소", FAINT),
        _ => ("", FAINT),
    }
}

fn priority_label(priority: i64) -> &'static str {
    match priority {
        1 => "긴급",
        2 => "높음",
        3 => "보통",
        4 => "낮음",
        _ => "",
    }
}

pub struct IssueList {
    store: Store,
    issues: Vec<IssueRow>,
    pending: i64,
    status: String,
    last_probe: String,
}

impl IssueList {
    pub fn new(store: Store) -> Self {
        let mut list = Self {
            store,
            issues: Vec::new(),
            pending: 0,
            status: "연결 중".into(),
            last_probe: String::new(),
        };
        list.reload();
        list
    }

    pub fn reload(&mut self) {
        match self.store.issues() {
            Ok(issues) => self.issues = issues,
            Err(err) => eprintln!("[mt] read issues failed: {err}"),
        }
        self.pending = self.store.pending_notices().unwrap_or(0);
    }

    pub fn pending(&self) -> i64 {
        self.pending
    }

    pub fn set_status(&mut self, status: String) {
        self.status = status;
    }
}

impl gpui::Render for IssueList {
    fn render(&mut self, _window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        eprintln!(
            "[mt] ui render issues={} top={:?} at={}",
            self.issues.len(),
            self.issues.first().map(|i| i.title.as_str()),
            crate::now_ms()
        );
        let header = div()
            .h(px(56.))
            .px(px(24.))
            .flex()
            .items_center()
            .justify_between()
            .border_b_1()
            .border_color(rgb(LINE))
            .child(
                div()
                    .flex()
                    .gap(px(8.))
                    .items_center()
                    .child(div().text_size(px(20.)).child("확인함"))
                    .child(
                        div()
                            .text_size(px(14.))
                            .text_color(rgb(BRAND))
                            .child(self.pending.to_string()),
                    ),
            )
            .child(
                div()
                    .text_size(px(13.))
                    .text_color(rgb(FAINT))
                    .child(format!("이슈 {} · {}", self.issues.len(), self.status)),
            );

        let list = uniform_list(
            "issues",
            self.issues.len(),
            cx.processor(|this, range: Range<usize>, _window, _cx| {
                range
                    .map(|ix| {
                        let issue = this.issues[ix].clone();
                        // Latency probe: the title a test run stamps with a "LAT-" marker.
                        if issue.title.starts_with("LAT-") && this.last_probe != issue.title {
                            eprintln!(
                                "[mt] ui row drawn title={} at={}",
                                issue.title,
                                crate::now_ms()
                            );
                            this.last_probe = issue.title.clone();
                        }
                        let (label, color) = status_label(&issue.status);
                        div()
                            .id(ix)
                            .h(px(36.))
                            .px(px(24.))
                            .flex()
                            .items_center()
                            .gap(px(12.))
                            .child(
                                div()
                                    .w(px(72.))
                                    .text_size(px(13.))
                                    .text_color(rgb(color))
                                    .child(label),
                            )
                            .child(
                                div()
                                    .w(px(88.))
                                    .font_family("Menlo")
                                    .text_size(px(13.))
                                    .text_color(rgb(FAINT))
                                    .child(issue.key),
                            )
                            .child(div().flex_1().text_size(px(14.)).child(issue.title))
                            .child(
                                div()
                                    .text_size(px(13.))
                                    .text_color(rgb(FAINT))
                                    .child(priority_label(issue.priority)),
                            )
                    })
                    .collect::<Vec<_>>()
            }),
        )
        .flex_1();

        div()
            .size_full()
            .flex()
            .flex_col()
            .bg(rgb(BACKGROUND))
            .text_color(rgb(FOREGROUND))
            .child(header)
            .child(list)
    }
}

/// Small input window raised by the global hotkey. It accepts text through the
/// platform input handler, the same path an IME uses for composed Korean.
pub struct QuickEntry {
    text: String,
    marked: Option<Range<usize>>,
    focus: FocusHandle,
}

impl QuickEntry {
    pub fn new(cx: &mut Context<Self>) -> Self {
        Self {
            text: String::new(),
            marked: None,
            focus: cx.focus_handle(),
        }
    }

    fn utf8(&self, utf16: usize) -> usize {
        let mut count = 0;
        for (index, ch) in self.text.char_indices() {
            if count >= utf16 {
                return index;
            }
            count += ch.len_utf16();
        }
        self.text.len()
    }

    fn utf16(&self, utf8: usize) -> usize {
        self.text[..utf8.min(self.text.len())]
            .encode_utf16()
            .count()
    }

    fn on_key(&mut self, event: &KeyDownEvent, window: &mut Window, _cx: &mut Context<Self>) {
        match event.keystroke.key.as_str() {
            "escape" => window.remove_window(),
            "enter" => {
                eprintln!("[mt] quick entry submit text={:?}", self.text);
                window.remove_window();
            }
            _ => {}
        }
    }
}

impl Focusable for QuickEntry {
    fn focus_handle(&self, _cx: &App) -> FocusHandle {
        self.focus.clone()
    }
}

impl EntityInputHandler for QuickEntry {
    fn text_for_range(
        &mut self,
        range: Range<usize>,
        actual: &mut Option<Range<usize>>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<String> {
        let (start, end) = (self.utf8(range.start), self.utf8(range.end));
        *actual = Some(range);
        self.text.get(start..end).map(str::to_string)
    }

    fn selected_text_range(
        &mut self,
        _: bool,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<UTF16Selection> {
        let end = self.utf16(self.text.len());
        Some(UTF16Selection {
            range: end..end,
            reversed: false,
        })
    }

    fn marked_text_range(&self, _: &mut Window, _: &mut Context<Self>) -> Option<Range<usize>> {
        self.marked
            .as_ref()
            .map(|r| self.utf16(r.start)..self.utf16(r.end))
    }

    fn unmark_text(&mut self, _: &mut Window, _: &mut Context<Self>) {
        self.marked = None;
    }

    fn replace_text_in_range(
        &mut self,
        range: Option<Range<usize>>,
        text: &str,
        _: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let range = range
            .map(|r| self.utf8(r.start)..self.utf8(r.end))
            .or(self.marked.clone())
            .unwrap_or(self.text.len()..self.text.len());
        self.text.replace_range(range.clone(), text);
        self.marked = None;
        eprintln!("[mt] quick entry text={:?}", self.text);
        cx.notify();
    }

    fn replace_and_mark_text_in_range(
        &mut self,
        range: Option<Range<usize>>,
        text: &str,
        _: Option<Range<usize>>,
        _: &mut Window,
        cx: &mut Context<Self>,
    ) {
        let range = range
            .map(|r| self.utf8(r.start)..self.utf8(r.end))
            .or(self.marked.clone())
            .unwrap_or(self.text.len()..self.text.len());
        self.text.replace_range(range.clone(), text);
        self.marked = Some(range.start..range.start + text.len());
        cx.notify();
    }

    fn bounds_for_range(
        &mut self,
        _: Range<usize>,
        element_bounds: Bounds<Pixels>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<Bounds<Pixels>> {
        Some(element_bounds)
    }

    fn character_index_for_point(
        &mut self,
        _: gpui::Point<Pixels>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<usize> {
        None
    }
}

impl gpui::Render for QuickEntry {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        window.focus(&self.focus);
        let entity: Entity<Self> = cx.entity();
        let focus = self.focus.clone();
        let shown = if self.text.is_empty() {
            "새 이슈 제목".to_string()
        } else {
            self.text.clone()
        };
        let color = if self.text.is_empty() {
            FAINT
        } else {
            FOREGROUND
        };
        div()
            .id("quick-entry")
            .track_focus(&self.focus)
            .on_key_down(cx.listener(Self::on_key))
            .size_full()
            .bg(rgb(BACKGROUND))
            .p(px(16.))
            .child(
                div()
                    .h(px(36.))
                    .px(px(12.))
                    .flex()
                    .items_center()
                    .rounded(px(10.))
                    .border_1()
                    .border_color(rgb(LINE))
                    .text_size(px(14.))
                    .text_color(rgb(color))
                    .child(shown)
                    // Zero-size element that registers this view as the window's text input.
                    .child(
                        canvas(
                            |bounds, _, _| bounds,
                            move |bounds, _, window, cx| {
                                window.handle_input(
                                    &focus,
                                    ElementInputHandler::new(bounds, entity.clone()),
                                    cx,
                                );
                            },
                        )
                        .size_0(),
                    ),
            )
    }
}
