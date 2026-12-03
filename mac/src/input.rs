//! A one-line text field. GPUI 0.2.2 has no text input, so this follows its
//! `examples/input.rs`: the view is the window's `EntityInputHandler`, which is
//! the path macOS uses for typed keys and for composed Hangul (marked text).
//! The editing rules live in `mtcore::edit` and are tested there.

use std::ops::Range;

use gpui::{
    actions, div, fill, point, prelude::*, px, relative, size, App, Bounds, ClipboardItem,
    ContentMask, Context, CursorStyle, ElementId, ElementInputHandler, Entity, EntityInputHandler,
    EventEmitter, FocusHandle, Focusable, GlobalElementId, KeyBinding, LayoutId, MouseButton,
    MouseDownEvent, MouseMoveEvent, MouseUpEvent, PaintQuad, Pixels, Point, ShapedLine,
    SharedString, Style, TextRun, UTF16Selection, UnderlineStyle, Window,
};
use mtcore::edit::Editor;

use crate::theme;

actions!(
    text_input,
    [
        Backspace,
        Delete,
        DeleteWordBack,
        DeleteWordForward,
        DeleteToStart,
        DeleteToEnd,
        Left,
        Right,
        WordLeft,
        WordRight,
        Home,
        End,
        SelectLeft,
        SelectRight,
        SelectWordLeft,
        SelectWordRight,
        SelectToStart,
        SelectToEnd,
        SelectAll,
        Undo,
        Redo,
        Paste,
        Cut,
        Copy,
        Submit,
        Cancel,
    ]
);

/// The editing keys of a macOS text field (NSStandardKeyBindingResponding).
/// GPUI hands us the keystroke, not the selector macOS picked for it, so each
/// one is bound here. Home/End move the caret as most single-line fields do.
pub fn bind_keys(cx: &mut App) {
    let ctx = Some("TextInput");
    cx.bind_keys([
        KeyBinding::new("backspace", Backspace, ctx),
        KeyBinding::new("shift-backspace", Backspace, ctx),
        KeyBinding::new("ctrl-h", Backspace, ctx),
        KeyBinding::new("delete", Delete, ctx),
        KeyBinding::new("ctrl-d", Delete, ctx),
        KeyBinding::new("alt-backspace", DeleteWordBack, ctx),
        KeyBinding::new("alt-delete", DeleteWordForward, ctx),
        KeyBinding::new("cmd-backspace", DeleteToStart, ctx),
        KeyBinding::new("cmd-delete", DeleteToEnd, ctx),
        KeyBinding::new("ctrl-k", DeleteToEnd, ctx),
        KeyBinding::new("left", Left, ctx),
        KeyBinding::new("ctrl-b", Left, ctx),
        KeyBinding::new("right", Right, ctx),
        KeyBinding::new("ctrl-f", Right, ctx),
        KeyBinding::new("alt-left", WordLeft, ctx),
        KeyBinding::new("alt-right", WordRight, ctx),
        KeyBinding::new("home", Home, ctx),
        KeyBinding::new("cmd-left", Home, ctx),
        KeyBinding::new("ctrl-a", Home, ctx),
        KeyBinding::new("up", Home, ctx),
        KeyBinding::new("cmd-up", Home, ctx),
        KeyBinding::new("end", End, ctx),
        KeyBinding::new("cmd-right", End, ctx),
        KeyBinding::new("ctrl-e", End, ctx),
        KeyBinding::new("down", End, ctx),
        KeyBinding::new("cmd-down", End, ctx),
        KeyBinding::new("shift-left", SelectLeft, ctx),
        KeyBinding::new("shift-right", SelectRight, ctx),
        KeyBinding::new("alt-shift-left", SelectWordLeft, ctx),
        KeyBinding::new("alt-shift-right", SelectWordRight, ctx),
        KeyBinding::new("shift-home", SelectToStart, ctx),
        KeyBinding::new("cmd-shift-left", SelectToStart, ctx),
        KeyBinding::new("shift-up", SelectToStart, ctx),
        KeyBinding::new("cmd-shift-up", SelectToStart, ctx),
        KeyBinding::new("shift-end", SelectToEnd, ctx),
        KeyBinding::new("cmd-shift-right", SelectToEnd, ctx),
        KeyBinding::new("shift-down", SelectToEnd, ctx),
        KeyBinding::new("cmd-shift-down", SelectToEnd, ctx),
        KeyBinding::new("cmd-a", SelectAll, ctx),
        KeyBinding::new("cmd-z", Undo, ctx),
        KeyBinding::new("cmd-shift-z", Redo, ctx),
        KeyBinding::new("cmd-v", Paste, ctx),
        KeyBinding::new("cmd-c", Copy, ctx),
        KeyBinding::new("cmd-x", Cut, ctx),
        KeyBinding::new("enter", Submit, ctx),
        KeyBinding::new("escape", Cancel, ctx),
    ]);
}

pub enum InputEvent {
    /// Enter. A syllable still being composed is part of the text.
    Submit(String),
    Cancel,
    Changed,
}

pub struct TextInput {
    focus: FocusHandle,
    editor: Editor,
    placeholder: SharedString,
    last_layout: Option<ShapedLine>,
    last_bounds: Option<Bounds<Pixels>>,
    scroll_x: Pixels,
    selecting: bool,
    /// `MT_DEBUG_IME`: log every input method call, so a person can tell an
    /// input method that never composes from text drawn wrong.
    log_ime: bool,
}

impl EventEmitter<InputEvent> for TextInput {}

impl TextInput {
    pub fn new(placeholder: &str, cx: &mut Context<Self>) -> Self {
        Self {
            focus: cx.focus_handle(),
            editor: Editor::default(),
            placeholder: SharedString::from(placeholder.to_string()),
            last_layout: None,
            last_bounds: None,
            scroll_x: px(0.),
            selecting: false,
            log_ime: std::env::var_os("MT_DEBUG_IME").is_some(),
        }
    }

    fn log_ime(&self, call: std::fmt::Arguments) {
        if self.log_ime {
            eprintln!(
                "[mt] ime {call} -> text={:?} marked={:?} selected={:?} active={}",
                self.editor.text(),
                self.editor.marked_utf16(),
                self.editor.selected_utf16().0,
                crate::platform::is_active()
            );
        }
    }

    pub fn text(&self) -> String {
        self.editor.committed()
    }

    pub fn set_text(&mut self, text: &str, cx: &mut Context<Self>) {
        self.editor.set_text(text);
        cx.notify();
    }

    pub fn clear(&mut self, cx: &mut Context<Self>) {
        self.editor.clear();
        self.scroll_x = px(0.);
        cx.notify();
    }

    /// Clears only if the text is still what was sent, so typing that arrived
    /// while the request was being stored is not lost (web: clearIfSent).
    pub fn clear_if(&mut self, sent: &str, cx: &mut Context<Self>) {
        if self.editor.committed() == sent {
            self.clear(cx);
        }
    }

    pub fn focus(&self, window: &mut Window) {
        window.focus(&self.focus);
    }

    fn changed(&mut self, cx: &mut Context<Self>) {
        cx.emit(InputEvent::Changed);
        cx.notify();
    }

    /// Runs one editing key on the editor.
    fn key(&mut self, cx: &mut Context<Self>, run: impl FnOnce(&mut Editor)) {
        let before = self.editor.text().to_string();
        let was_marked = self.editor.marked().is_some();
        run(&mut self.editor);
        if was_marked && self.editor.marked().is_none() {
            // Later, outside this update: the input method may call back into the field.
            cx.spawn(async |_, _| crate::platform::discard_marked_text())
                .detach();
        }
        if self.editor.text() != before {
            self.changed(cx);
        } else {
            cx.notify();
        }
    }
    fn paste(&mut self, _: &Paste, _: &mut Window, cx: &mut Context<Self>) {
        if let Some(text) = cx.read_from_clipboard().and_then(|item| item.text()) {
            self.key(cx, |e| e.insert(&text.replace(['\r', '\n'], " ")));
        }
    }

    fn copy(&mut self, _: &Copy, _: &mut Window, cx: &mut Context<Self>) {
        let selected = self.editor.selected_text();
        if !selected.is_empty() {
            cx.write_to_clipboard(ClipboardItem::new_string(selected.to_string()));
        }
    }

    fn cut(&mut self, _: &Cut, _: &mut Window, cx: &mut Context<Self>) {
        let selected = self.editor.selected_text().to_string();
        if !selected.is_empty() {
            cx.write_to_clipboard(ClipboardItem::new_string(selected));
            self.key(cx, |e| e.insert(""));
        }
    }

    fn submit(&mut self, _: &Submit, _: &mut Window, cx: &mut Context<Self>) {
        // Enter may reach here before the input method commits the syllable; it counts.
        self.key(cx, |e| {
            e.unmark();
        });
        cx.emit(InputEvent::Submit(self.editor.committed()));
    }

    fn cancel(&mut self, _: &Cancel, _: &mut Window, cx: &mut Context<Self>) {
        cx.emit(InputEvent::Cancel);
    }

    fn index_for_position(&self, position: Point<Pixels>) -> usize {
        let (Some(bounds), Some(line)) = (self.last_bounds.as_ref(), self.last_layout.as_ref())
        else {
            return 0;
        };
        if self.editor.is_empty() || position.y < bounds.top() {
            return 0;
        }
        if position.y > bounds.bottom() {
            return self.editor.text().len();
        }
        line.closest_index_for_x(position.x - bounds.left() + self.scroll_x)
    }

    fn on_mouse_down(
        &mut self,
        event: &MouseDownEvent,
        window: &mut Window,
        cx: &mut Context<Self>,
    ) {
        window.focus(&self.focus);
        self.selecting = true;
        let index = self.index_for_position(event.position);
        if event.modifiers.shift {
            self.editor.select_to(index);
        } else {
            self.editor.move_to(index);
        }
        cx.notify();
    }

    fn on_mouse_up(&mut self, _: &MouseUpEvent, _: &mut Window, _: &mut Context<Self>) {
        self.selecting = false;
    }

    fn on_mouse_move(&mut self, event: &MouseMoveEvent, _: &mut Window, cx: &mut Context<Self>) {
        if self.selecting {
            self.editor
                .select_to(self.index_for_position(event.position));
            cx.notify();
        }
    }
}

/// One handler per editing action, each calling the editor method of the same idea.
macro_rules! keys {
    ($($name:ident: $action:ident => $method:ident;)*) => {
        impl TextInput {
            $(fn $name(&mut self, _: &$action, _: &mut Window, cx: &mut Context<Self>) {
                self.key(cx, |e| {
                    e.$method();
                });
            })*
        }

        fn on_keys(div: gpui::Div, cx: &mut Context<TextInput>) -> gpui::Div {
            div$(.on_action(cx.listener(TextInput::$name)))*
        }
    };
}

keys! {
    backspace: Backspace => backspace;
    delete: Delete => delete;
    delete_word_back: DeleteWordBack => delete_word_back;
    delete_word_forward: DeleteWordForward => delete_word_forward;
    delete_to_start: DeleteToStart => delete_to_start;
    delete_to_end: DeleteToEnd => delete_to_end;
    left: Left => left;
    right: Right => right;
    word_left: WordLeft => word_left;
    word_right: WordRight => word_right;
    home: Home => home;
    end: End => end;
    select_left: SelectLeft => select_left;
    select_right: SelectRight => select_right;
    select_word_left: SelectWordLeft => select_word_left;
    select_word_right: SelectWordRight => select_word_right;
    select_to_start: SelectToStart => select_to_start;
    select_to_end: SelectToEnd => select_to_end;
    select_all: SelectAll => select_all;
    undo: Undo => undo;
    redo: Redo => redo;
}

impl EntityInputHandler for TextInput {
    fn text_for_range(
        &mut self,
        range: Range<usize>,
        actual: &mut Option<Range<usize>>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<String> {
        let (text, range) = self.editor.text_for_range(range);
        *actual = Some(range);
        Some(text)
    }

    fn selected_text_range(
        &mut self,
        _ignore_disabled_input: bool,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<UTF16Selection> {
        let (range, reversed) = self.editor.selected_utf16();
        Some(UTF16Selection { range, reversed })
    }

    fn marked_text_range(&self, _: &mut Window, _: &mut Context<Self>) -> Option<Range<usize>> {
        self.editor.marked_utf16()
    }

    fn unmark_text(&mut self, _: &mut Window, _: &mut Context<Self>) {
        self.editor.unmark();
        self.log_ime(format_args!("unmarkText"));
    }

    fn replace_text_in_range(
        &mut self,
        range: Option<Range<usize>>,
        text: &str,
        _: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.editor.replace(range.clone(), text);
        self.log_ime(format_args!("insertText {text:?} replacement={range:?}"));
        self.changed(cx);
    }

    fn replace_and_mark_text_in_range(
        &mut self,
        range: Option<Range<usize>>,
        text: &str,
        selected: Option<Range<usize>>,
        _: &mut Window,
        cx: &mut Context<Self>,
    ) {
        self.editor
            .replace_and_mark(range.clone(), text, selected.clone());
        self.log_ime(format_args!(
            "setMarkedText {text:?} selected={selected:?} replacement={range:?}"
        ));
        self.changed(cx);
    }

    fn bounds_for_range(
        &mut self,
        range: Range<usize>,
        bounds: Bounds<Pixels>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<Bounds<Pixels>> {
        // Where the input method puts its candidate window. An empty field has
        // no layout yet; its left edge keeps the window by the field.
        let range16 = range.clone();
        let range = self.editor.range_from_utf16(&range);
        let left = bounds.left() - self.scroll_x;
        let (start, end) = match self.last_layout.as_ref() {
            Some(layout) => (
                layout.x_for_index(range.start),
                layout.x_for_index(range.end),
            ),
            None => (px(0.), px(0.)),
        };
        let rect = Bounds::from_corners(
            point(left + start, bounds.top()),
            point(left + end, bounds.bottom()),
        );
        self.log_ime(format_args!("firstRect {range16:?} = {rect:?}"));
        Some(rect)
    }

    fn character_index_for_point(
        &mut self,
        point: Point<Pixels>,
        _: &mut Window,
        _: &mut Context<Self>,
    ) -> Option<usize> {
        let bounds = self.last_bounds?;
        let layout = self.last_layout.as_ref()?;
        let index = layout.index_for_x(point.x - bounds.left() + self.scroll_x)?;
        Some(self.editor.to_utf16(index))
    }
}

impl Focusable for TextInput {
    fn focus_handle(&self, _: &App) -> FocusHandle {
        self.focus.clone()
    }
}

impl Render for TextInput {
    fn render(&mut self, _: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        on_keys(div(), cx)
            .flex()
            .flex_1()
            .min_w_0()
            .key_context("TextInput")
            .track_focus(&self.focus)
            .cursor(CursorStyle::IBeam)
            .on_action(cx.listener(Self::paste))
            .on_action(cx.listener(Self::cut))
            .on_action(cx.listener(Self::copy))
            .on_action(cx.listener(Self::submit))
            .on_action(cx.listener(Self::cancel))
            .on_mouse_down(MouseButton::Left, cx.listener(Self::on_mouse_down))
            .on_mouse_up(MouseButton::Left, cx.listener(Self::on_mouse_up))
            .on_mouse_up_out(MouseButton::Left, cx.listener(Self::on_mouse_up))
            .on_mouse_move(cx.listener(Self::on_mouse_move))
            .child(TextElement { input: cx.entity() })
    }
}

/// A bordered 36px field around an input (§10.5: 10px radius).
pub fn field(input: &Entity<TextInput>, focused: bool) -> gpui::Div {
    div()
        .h(px(36.))
        .px(px(12.))
        .flex()
        .items_center()
        .rounded(px(theme::RADIUS_CONTROL))
        .border_1()
        .border_color(theme::ca(if focused { 0xffffff33 } else { theme::BORDER }))
        .bg(theme::ca(theme::PANEL))
        .text_size(px(theme::BODY))
        .line_height(px(20.))
        .text_color(theme::c(theme::FOREGROUND))
        .child(input.clone())
}

struct TextElement {
    input: Entity<TextInput>,
}

struct Prepaint {
    line: Option<ShapedLine>,
    cursor: Option<PaintQuad>,
    selection: Option<PaintQuad>,
    offset: Pixels,
}

impl IntoElement for TextElement {
    type Element = Self;

    fn into_element(self) -> Self::Element {
        self
    }
}

impl Element for TextElement {
    type RequestLayoutState = ();
    type PrepaintState = Prepaint;

    fn id(&self) -> Option<ElementId> {
        None
    }

    fn source_location(&self) -> Option<&'static core::panic::Location<'static>> {
        None
    }

    fn request_layout(
        &mut self,
        _: Option<&GlobalElementId>,
        _: Option<&gpui::InspectorElementId>,
        window: &mut Window,
        cx: &mut App,
    ) -> (LayoutId, Self::RequestLayoutState) {
        let mut style = Style::default();
        style.size.width = relative(1.).into();
        style.size.height = window.line_height().into();
        (window.request_layout(style, [], cx), ())
    }

    fn prepaint(
        &mut self,
        _: Option<&GlobalElementId>,
        _: Option<&gpui::InspectorElementId>,
        bounds: Bounds<Pixels>,
        _: &mut Self::RequestLayoutState,
        window: &mut Window,
        cx: &mut App,
    ) -> Self::PrepaintState {
        let input = self.input.read(cx);
        let text = input.editor.text().to_string();
        let selected = input.editor.selected();
        let marked = input.editor.marked();
        let cursor = input.editor.cursor();
        let style = window.text_style();
        let (shown, color) = if text.is_empty() {
            (input.placeholder.clone(), theme::c(theme::FAINT).into())
        } else {
            (SharedString::from(text), style.color)
        };
        let run = TextRun {
            len: shown.len(),
            font: style.font(),
            color,
            background_color: None,
            underline: None,
            strikethrough: None,
        };
        // The syllable being composed is underlined, as macOS draws it.
        let runs = match marked.filter(|_| !input.editor.is_empty()) {
            Some(m) => [
                TextRun {
                    len: m.start,
                    ..run.clone()
                },
                TextRun {
                    len: m.end - m.start,
                    underline: Some(UnderlineStyle {
                        color: Some(run.color),
                        thickness: px(1.),
                        wavy: false,
                    }),
                    ..run.clone()
                },
                TextRun {
                    len: shown.len() - m.end,
                    ..run
                },
            ]
            .into_iter()
            .filter(|r| r.len > 0)
            .collect(),
            None => vec![run],
        };
        let font_size = style.font_size.to_pixels(window.rem_size());
        let line = window
            .text_system()
            .shape_line(shown, font_size, &runs, None);

        // Keep the caret in view in a field narrower than its text.
        let caret_x = if input.editor.is_empty() {
            px(0.)
        } else {
            line.x_for_index(cursor)
        };
        let width = bounds.size.width;
        let mut offset = input.scroll_x;
        if caret_x - offset > width - px(2.) {
            offset = caret_x - width + px(2.);
        }
        if caret_x < offset {
            offset = caret_x;
        }
        if line.width <= width {
            offset = px(0.);
        }
        let left = bounds.left() - offset;
        let (selection, cursor) = if selected.is_empty() {
            (
                None,
                Some(fill(
                    Bounds::new(
                        point(left + caret_x, bounds.top()),
                        size(px(1.5), bounds.size.height),
                    ),
                    theme::c(theme::FOREGROUND),
                )),
            )
        } else {
            (
                Some(fill(
                    Bounds::from_corners(
                        point(left + line.x_for_index(selected.start), bounds.top()),
                        point(left + line.x_for_index(selected.end), bounds.bottom()),
                    ),
                    theme::ca(0x449df066),
                )),
                None,
            )
        };
        Prepaint {
            line: Some(line),
            cursor,
            selection,
            offset,
        }
    }

    fn paint(
        &mut self,
        _: Option<&GlobalElementId>,
        _: Option<&gpui::InspectorElementId>,
        bounds: Bounds<Pixels>,
        _: &mut Self::RequestLayoutState,
        prepaint: &mut Self::PrepaintState,
        window: &mut Window,
        cx: &mut App,
    ) {
        let focus = self.input.read(cx).focus.clone();
        window.handle_input(
            &focus,
            ElementInputHandler::new(bounds, self.input.clone()),
            cx,
        );
        let offset = prepaint.offset;
        let line = prepaint.line.take();
        window.with_content_mask(Some(ContentMask { bounds }), |window| {
            if let Some(selection) = prepaint.selection.take() {
                window.paint_quad(selection);
            }
            if let Some(line) = &line {
                let origin = point(bounds.left() - offset, bounds.top());
                let _ = line.paint(origin, window.line_height(), window, cx);
            }
            if focus.is_focused(window) {
                if let Some(cursor) = prepaint.cursor.take() {
                    window.paint_quad(cursor);
                }
            }
        });
        // The placeholder is drawn, but positions are only meaningful for real text.
        let empty = self.input.read(cx).editor.is_empty();
        self.input.update(cx, |input, _| {
            input.last_layout = if empty { None } else { line };
            input.last_bounds = Some(bounds);
            input.scroll_x = offset;
        });
    }
}
