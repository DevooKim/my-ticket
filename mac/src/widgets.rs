//! Small drawing pieces shared by the windows: buttons, badges, status marks.

use gpui::{div, prelude::*, px, Div, ElementId, FontWeight, Hsla, SharedString, Stateful};
use mtcore::model::{text, Rows};
use mtcore::view;
use serde_json::Value;

use crate::theme::{self, c, ca};

#[derive(Clone, Copy, PartialEq)]
pub enum Tone {
    /// Ink button: 승인, 등록 (§10.5 primary).
    Primary,
    Outline,
    Ghost,
}

pub fn button(
    id: impl Into<ElementId>,
    label: impl Into<SharedString>,
    tone: Tone,
) -> Stateful<Div> {
    let base = div()
        .id(id.into())
        .h(px(36.))
        .px(px(14.))
        .flex()
        .flex_none()
        .items_center()
        .justify_center()
        .gap(px(6.))
        .rounded(px(theme::RADIUS_CONTROL))
        .text_size(px(theme::BODY))
        .font_weight(FontWeight::MEDIUM)
        .cursor_pointer()
        .child(label.into());
    match tone {
        Tone::Primary => base
            .bg(c(theme::PRIMARY))
            .text_color(c(theme::PRIMARY_FOREGROUND))
            .hover(|s| s.bg(c(0xffffff))),
        Tone::Outline => base
            .border_1()
            .border_color(ca(theme::BORDER))
            .text_color(c(theme::FOREGROUND))
            .hover(|s| s.bg(ca(theme::HOVER))),
        Tone::Ghost => base
            .text_color(c(theme::MUTED))
            .hover(|s| s.bg(ca(theme::HOVER))),
    }
}

pub fn disabled(button: Stateful<Div>) -> Stateful<Div> {
    button.opacity(0.4).cursor_default()
}

/// A 28px property badge: icon and value, no label (§10.1).
pub fn badge(id: impl Into<ElementId>) -> Stateful<Div> {
    div()
        .id(id.into())
        .h(px(theme::BADGE))
        .px(px(10.))
        .flex()
        .flex_none()
        .items_center()
        .gap(px(6.))
        .rounded(px(theme::RADIUS_BADGE))
        .border_1()
        .border_color(ca(theme::BORDER))
        .text_size(px(theme::META))
        .text_color(c(theme::FOREGROUND))
        .cursor_pointer()
        .hover(|s| s.bg(ca(theme::HOVER)))
}

pub fn meta(text: impl Into<SharedString>) -> Div {
    div()
        .text_size(px(theme::META))
        .line_height(px(16.))
        .text_color(c(theme::FAINT))
        .child(text.into())
}

pub fn mono(text: impl Into<SharedString>) -> Div {
    div()
        .font_family(theme::MONO)
        .text_size(px(theme::META))
        .text_color(c(theme::FAINT))
        .flex_none()
        .child(text.into())
}

/// The 16px status mark (§10.5), drawn with plain boxes.
pub fn status_mark(status: &str) -> Div {
    let color = c(theme::status_color(status));
    let ring = div()
        .size(px(13.))
        .flex_none()
        .rounded_full()
        .border_1()
        .border_color(color)
        .flex()
        .items_center()
        .justify_center();
    let mark = match status {
        "backlog" => ring.border_dashed(),
        "in_progress" => ring.child(div().size(px(5.)).rounded_full().bg(color)),
        "in_review" => ring.child(div().size(px(5.)).rounded_full().bg(color)),
        "done" => ring
            .bg(color)
            .text_color(c(theme::BACKGROUND))
            .text_size(px(10.))
            .child("✓"),
        "canceled" => ring.bg(color),
        _ => ring,
    };
    div()
        .size(px(16.))
        .flex_none()
        .flex()
        .items_center()
        .justify_center()
        .child(mark)
}

/// Failure X and question bars for inbox items (§10.5).
pub fn kind_mark(kind: &str) -> Div {
    let color = c(theme::kind_color(kind));
    match kind {
        "review" => status_mark("in_review"),
        "question" => div()
            .size(px(16.))
            .flex_none()
            .flex()
            .items_center()
            .justify_center()
            .gap(px(3.))
            .child(div().w(px(2.)).h(px(10.)).bg(color))
            .child(div().w(px(2.)).h(px(10.)).bg(color)),
        _ => div()
            .size(px(16.))
            .flex_none()
            .flex()
            .items_center()
            .justify_center()
            .text_color(color)
            .text_size(px(14.))
            .child("✕"),
    }
}

/// The 8px square project dot (§10.5).
pub fn project_dot(project: Option<&Value>) -> Div {
    let color: Hsla = theme::css_color(project.map(|p| text(p, "color")).unwrap_or(""));
    div().size(px(8.)).flex_none().rounded(px(2.)).bg(color)
}

/// A person is a round name tag, a bot a square one in mono (§10.1).
pub fn actor_tag(rows: &Rows, actor_id: &str) -> Div {
    let name = view::actor_name(rows, actor_id);
    let bot = view::is_bot(rows, actor_id);
    let tag = div()
        .h(px(20.))
        .px(px(6.))
        .flex()
        .flex_none()
        .items_center()
        .text_size(px(theme::META))
        .text_color(c(theme::MUTED))
        .bg(ca(theme::PANEL))
        .border_1()
        .border_color(ca(theme::LINE))
        .child(name);
    if bot {
        tag.rounded(px(6.)).font_family(theme::MONO)
    } else {
        tag.rounded_full()
    }
}

pub fn section_title(label: &str) -> Div {
    div()
        .text_size(px(theme::META))
        .text_color(c(theme::FAINT))
        .child(label.to_string())
}
