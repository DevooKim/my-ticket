//! A single-line text editor's state, kept apart from GPUI so composition
//! (IME marked text, as Korean input uses) can be tested without a window.
//!
//! macOS speaks UTF-16 offsets through `NSTextInputClient`; the text is kept as
//! UTF-8, and every offset coming in or going out is converted here.

use std::ops::Range;

use unicode_segmentation::UnicodeSegmentation;

#[derive(Clone, Debug, Default, PartialEq)]
pub struct Editor {
    text: String,
    /// Byte range; the caret when empty.
    selected: Range<usize>,
    /// The caret is at `selected.start` instead of the end.
    reversed: bool,
    /// Byte range of the text still being composed.
    marked: Option<Range<usize>>,
    history: History,
}

/// Undo and redo, as text fields on macOS keep them: a run of typing is one
/// step, and moving the caret starts a new one.
#[derive(Clone, Debug, Default, PartialEq)]
struct History {
    undo: Vec<Snapshot>,
    redo: Vec<Snapshot>,
    /// The kind of the step still open, which the next edit of the same kind joins.
    open: Option<Kind>,
}

#[derive(Clone, Debug, PartialEq)]
struct Snapshot {
    text: String,
    selected: Range<usize>,
    reversed: bool,
}

#[derive(Clone, Copy, Debug, PartialEq)]
enum Kind {
    /// Keys and composed syllables.
    Typing,
    /// Backspace and forward delete, one character at a time.
    Deleting,
    /// Paste, cut and the word and line deletes: always a step of their own.
    Other,
}

const HISTORY_LIMIT: usize = 100;

impl Editor {
    pub fn new(text: &str) -> Self {
        let mut editor = Editor::default();
        editor.set_text(text);
        editor
    }

    pub fn text(&self) -> &str {
        &self.text
    }

    /// The text as it would be saved: a syllable still being composed counts,
    /// so pressing Enter mid-composition does not drop the last letter.
    pub fn committed(&self) -> String {
        self.text.clone()
    }

    pub fn is_empty(&self) -> bool {
        self.text.is_empty()
    }

    pub fn selected(&self) -> Range<usize> {
        self.selected.clone()
    }

    pub fn marked(&self) -> Option<Range<usize>> {
        self.marked.clone()
    }

    pub fn cursor(&self) -> usize {
        if self.reversed {
            self.selected.start
        } else {
            self.selected.end
        }
    }

    /// Replaces the whole text, as loading or clearing a field does; the
    /// previous text cannot be brought back with undo.
    pub fn set_text(&mut self, text: &str) {
        self.text = text.to_string();
        self.selected = text.len()..text.len();
        self.reversed = false;
        self.marked = None;
        self.history = History::default();
    }

    pub fn clear(&mut self) {
        self.set_text("");
    }

    // UTF-16 <-> UTF-8 offsets. Offsets that fall inside a character snap forward.

    pub fn to_utf16(&self, offset: usize) -> usize {
        utf16_len_until(&self.text, offset)
    }

    pub fn from_utf16(&self, offset: usize) -> usize {
        utf8_offset(&self.text, offset)
    }

    pub fn range_to_utf16(&self, range: &Range<usize>) -> Range<usize> {
        self.to_utf16(range.start)..self.to_utf16(range.end)
    }

    pub fn range_from_utf16(&self, range: &Range<usize>) -> Range<usize> {
        let start = self.from_utf16(range.start);
        start..self.from_utf16(range.end).max(start)
    }

    // NSTextInputClient

    /// The text in a UTF-16 range and the range actually returned.
    pub fn text_for_range(&self, range16: Range<usize>) -> (String, Range<usize>) {
        let range = self.range_from_utf16(&range16);
        (
            self.text[range.clone()].to_string(),
            self.range_to_utf16(&range),
        )
    }

    pub fn selected_utf16(&self) -> (Range<usize>, bool) {
        (self.range_to_utf16(&self.selected), self.reversed)
    }

    pub fn marked_utf16(&self) -> Option<Range<usize>> {
        self.marked.as_ref().map(|r| self.range_to_utf16(r))
    }

    /// Keeps the composing text as typed text. Returns whether anything was marked.
    pub fn unmark(&mut self) -> bool {
        self.marked.take().is_some()
    }

    fn target(&self, range16: Option<Range<usize>>) -> Range<usize> {
        range16
            .map(|r| self.range_from_utf16(&r))
            .or_else(|| self.marked.clone())
            .unwrap_or_else(|| self.selected.clone())
    }

    /// `insertText`: commits text (a finished syllable, or a typed key) in place
    /// of the given range, else the composing text, else the selection.
    pub fn replace(&mut self, range16: Option<Range<usize>>, new_text: &str) {
        self.edit(Kind::Typing, |e| {
            let range = e.target(range16);
            e.text.replace_range(range.clone(), new_text);
            let caret = range.start + new_text.len();
            e.selected = caret..caret;
            e.reversed = false;
            e.marked = None;
        });
    }

    /// `setMarkedText`: shows composing text. `selected16` is relative to `new_text`.
    pub fn replace_and_mark(
        &mut self,
        range16: Option<Range<usize>>,
        new_text: &str,
        selected16: Option<Range<usize>>,
    ) {
        self.edit(Kind::Typing, |e| {
            let range = e.target(range16);
            e.text.replace_range(range.clone(), new_text);
            e.marked = (!new_text.is_empty()).then(|| range.start..range.start + new_text.len());
            e.selected = match selected16 {
                Some(sel) => {
                    let start = utf8_offset(new_text, sel.start);
                    let end = utf8_offset(new_text, sel.end).max(start);
                    range.start + start..range.start + end
                }
                None => {
                    let caret = range.start + new_text.len();
                    caret..caret
                }
            };
            e.reversed = false;
        });
    }

    // Editing keys. While composing, macOS gives these keys to the input method
    // first; the Korean one commits the syllable and passes the key on, so they
    // normally arrive here with nothing marked. If something is still marked,
    // each key treats it as typed text, which gives the same result.

    /// Backspace. Still composing, it takes away the composing text only.
    pub fn backspace(&mut self) {
        self.edit(Kind::Deleting, |e| {
            if let Some(marked) = e.marked.take() {
                e.selected = marked;
            } else if e.selected.is_empty() {
                e.select_to(e.previous_boundary(e.cursor()));
            }
            e.replace_selection("");
        });
    }

    /// Forward delete (fn-delete, ⌃D).
    pub fn delete(&mut self) {
        self.delete_to(Kind::Deleting, Editor::next_boundary);
    }

    /// ⌥⌫
    pub fn delete_word_back(&mut self) {
        self.delete_to(Kind::Other, Editor::previous_word_start);
    }

    /// ⌥⌦
    pub fn delete_word_forward(&mut self) {
        self.delete_to(Kind::Other, Editor::next_word_end);
    }

    /// ⌘⌫
    pub fn delete_to_start(&mut self) {
        self.delete_to(Kind::Other, |_, _| 0);
    }

    /// ⌘⌦, ⌃K
    pub fn delete_to_end(&mut self) {
        self.delete_to(Kind::Other, |e, _| e.text.len());
    }

    /// Deletes the selection, or from the caret to where `to` points.
    fn delete_to(&mut self, kind: Kind, to: impl Fn(&Editor, usize) -> usize) {
        self.edit(kind, |e| {
            e.marked = None;
            if e.selected.is_empty() {
                let caret = e.cursor();
                let target = to(e, caret);
                e.selected = caret.min(target)..caret.max(target);
            }
            e.replace_selection("");
        });
    }

    /// Typing or pasting outside composition.
    pub fn insert(&mut self, text: &str) {
        self.edit(Kind::Other, |e| {
            e.marked = None;
            e.replace_selection(text);
        });
    }

    fn replace_selection(&mut self, text: &str) {
        let range = self.selected.clone();
        self.text.replace_range(range.clone(), text);
        let caret = range.start + text.len();
        self.selected = caret..caret;
        self.reversed = false;
    }

    // Caret movement. Each one keeps composing text as typed and ends the undo step.

    /// ←: one character, or to the start of the selection.
    pub fn left(&mut self) {
        self.unmark();
        let to = if self.selected.is_empty() {
            self.previous_boundary(self.cursor())
        } else {
            self.selected.start
        };
        self.move_to(to);
    }

    /// →: one character, or to the end of the selection.
    pub fn right(&mut self) {
        self.unmark();
        let to = if self.selected.is_empty() {
            self.next_boundary(self.cursor())
        } else {
            self.selected.end
        };
        self.move_to(to);
    }

    /// ⌥←
    pub fn word_left(&mut self) {
        self.unmark();
        self.move_to(self.previous_word_start(self.selected.start));
    }

    /// ⌥→
    pub fn word_right(&mut self) {
        self.unmark();
        self.move_to(self.next_word_end(self.selected.end));
    }

    /// ⌘←, Home, ⌃A, ↑
    pub fn home(&mut self) {
        self.unmark();
        self.move_to(0);
    }

    /// ⌘→, End, ⌃E, ↓
    pub fn end(&mut self) {
        self.unmark();
        self.move_to(self.text.len());
    }

    /// ⇧←
    pub fn select_left(&mut self) {
        self.unmark();
        self.select_to(self.previous_boundary(self.cursor()));
    }

    /// ⇧→
    pub fn select_right(&mut self) {
        self.unmark();
        self.select_to(self.next_boundary(self.cursor()));
    }

    /// ⇧⌥←
    pub fn select_word_left(&mut self) {
        self.unmark();
        self.select_to(self.previous_word_start(self.cursor()));
    }

    /// ⇧⌥→
    pub fn select_word_right(&mut self) {
        self.unmark();
        self.select_to(self.next_word_end(self.cursor()));
    }

    /// ⇧⌘←, ⇧Home, ⇧↑
    pub fn select_to_start(&mut self) {
        self.unmark();
        self.select_to(0);
    }

    /// ⇧⌘→, ⇧End, ⇧↓
    pub fn select_to_end(&mut self) {
        self.unmark();
        self.select_to(self.text.len());
    }

    /// ⌘A
    pub fn select_all(&mut self) {
        self.unmark();
        self.selected = 0..self.text.len();
        self.reversed = false;
        self.history.open = None;
    }

    pub fn selected_text(&self) -> &str {
        &self.text[self.selected.clone()]
    }

    pub fn move_to(&mut self, offset: usize) {
        let offset = self.snap(offset);
        self.selected = offset..offset;
        self.reversed = false;
        self.history.open = None;
    }

    /// Extends the selection from its anchor to `offset` (shift+arrow, drag).
    pub fn select_to(&mut self, offset: usize) {
        let offset = self.snap(offset);
        if self.reversed {
            self.selected.start = offset;
        } else {
            self.selected.end = offset;
        }
        if self.selected.end < self.selected.start {
            self.reversed = !self.reversed;
            self.selected = self.selected.end..self.selected.start;
        }
        self.history.open = None;
    }

    // Undo and redo (⌘Z, ⇧⌘Z). Composing text is kept as typed first, so it
    // belongs to the step being undone.

    pub fn undo(&mut self) -> bool {
        self.unmark();
        let Some(snapshot) = self.history.undo.pop() else {
            return false;
        };
        let current = self.snapshot();
        self.history.redo.push(current);
        self.restore(snapshot);
        true
    }

    pub fn redo(&mut self) -> bool {
        self.unmark();
        let Some(snapshot) = self.history.redo.pop() else {
            return false;
        };
        let current = self.snapshot();
        self.history.undo.push(current);
        self.restore(snapshot);
        true
    }

    fn snapshot(&self) -> Snapshot {
        Snapshot {
            text: self.text.clone(),
            selected: self.selected.clone(),
            reversed: self.reversed,
        }
    }

    fn restore(&mut self, snapshot: Snapshot) {
        self.text = snapshot.text;
        self.selected = snapshot.selected;
        self.reversed = snapshot.reversed;
        self.marked = None;
        self.history.open = None;
    }

    /// Runs one edit and records the text before it, unless the edit joins
    /// the open step (more typing after typing). Edits that change nothing
    /// leave the history alone.
    fn edit(&mut self, kind: Kind, change: impl FnOnce(&mut Editor)) {
        let before = self.snapshot();
        let open = self.history.open;
        change(self);
        if self.text == before.text {
            return;
        }
        let joins = kind != Kind::Other && open == Some(kind);
        if !joins {
            self.history.undo.push(before);
            if self.history.undo.len() > HISTORY_LIMIT {
                self.history.undo.remove(0);
            }
        }
        self.history.redo.clear();
        self.history.open = Some(kind);
    }

    fn snap(&self, offset: usize) -> usize {
        let mut offset = offset.min(self.text.len());
        while !self.text.is_char_boundary(offset) {
            offset += 1;
        }
        offset
    }

    pub fn previous_boundary(&self, offset: usize) -> usize {
        self.text
            .grapheme_indices(true)
            .rev()
            .find_map(|(i, _)| (i < offset).then_some(i))
            .unwrap_or(0)
    }

    pub fn next_boundary(&self, offset: usize) -> usize {
        self.text
            .grapheme_indices(true)
            .find_map(|(i, _)| (i > offset).then_some(i))
            .unwrap_or(self.text.len())
    }

    /// The start of the word before `offset`, skipping spaces and punctuation
    /// first. Hangul, Latin letters and digits are word characters alike, so a
    /// word ends only at a space or a punctuation mark ("이슈를", "API를").
    pub fn previous_word_start(&self, offset: usize) -> usize {
        let mut graphemes = self.text[..offset].grapheme_indices(true).rev().peekable();
        while graphemes.next_if(|(_, g)| !is_word(g)).is_some() {}
        let mut start = graphemes.peek().map_or(0, |(i, g)| i + g.len());
        while let Some((i, _)) = graphemes.next_if(|(_, g)| is_word(g)) {
            start = i;
        }
        start
    }

    /// The end of the word after `offset`, skipping spaces and punctuation first.
    pub fn next_word_end(&self, offset: usize) -> usize {
        let mut graphemes = self.text[offset..].grapheme_indices(true).peekable();
        while graphemes.next_if(|(_, g)| !is_word(g)).is_some() {}
        let mut end = graphemes
            .peek()
            .map_or(self.text.len() - offset, |(i, _)| *i);
        while let Some((i, g)) = graphemes.next_if(|(_, g)| is_word(g)) {
            end = i + g.len();
        }
        offset + end
    }
}

fn is_word(grapheme: &str) -> bool {
    grapheme
        .chars()
        .next()
        .is_some_and(|c| c.is_alphanumeric() || c == '_')
}

/// The marked texts a Korean input method shows while one syllable is typed:
/// 한 → ㅎ, 하, 한. Other characters are typed as they are.
pub fn hangul_stages(ch: char) -> Vec<String> {
    const INITIALS: [char; 19] = [
        'ㄱ', 'ㄲ', 'ㄴ', 'ㄷ', 'ㄸ', 'ㄹ', 'ㅁ', 'ㅂ', 'ㅃ', 'ㅅ', 'ㅆ', 'ㅇ', 'ㅈ', 'ㅉ', 'ㅊ',
        'ㅋ', 'ㅌ', 'ㅍ', 'ㅎ',
    ];
    let code = ch as u32;
    if !(0xac00..=0xd7a3).contains(&code) {
        return vec![ch.to_string()];
    }
    let index = code - 0xac00;
    let (initial, final_) = (index / (21 * 28), index % 28);
    let open = char::from_u32(code - final_).unwrap_or(ch);
    let mut stages = vec![INITIALS[initial as usize].to_string(), open.to_string()];
    if final_ != 0 {
        stages.push(ch.to_string());
    }
    stages
}

fn utf16_len_until(text: &str, offset: usize) -> usize {
    let mut count = 0;
    for (i, ch) in text.char_indices() {
        if i >= offset {
            break;
        }
        count += ch.len_utf16();
    }
    count
}

fn utf8_offset(text: &str, offset16: usize) -> usize {
    let mut count = 0;
    for (i, ch) in text.char_indices() {
        if count >= offset16 {
            return i;
        }
        count += ch.len_utf16();
    }
    text.len()
}

#[cfg(test)]
mod tests {
    use super::*;

    /// What the macOS Korean input method sends, one call per jamo typed.
    enum Ime {
        Mark(&'static str),
        Commit(&'static str),
    }

    fn type_keys(editor: &mut Editor, keys: &[Ime]) {
        for key in keys {
            match key {
                // setMarkedText:selectedRange:(len,0) replacementRange:NSNotFound
                Ime::Mark(text) => {
                    let len = text.encode_utf16().count();
                    editor.replace_and_mark(None, text, Some(len..len));
                }
                // insertText:replacementRange:NSNotFound
                Ime::Commit(text) => editor.replace(None, text),
            }
            check(editor);
        }
    }

    // The ranges must always be inside the text and on character boundaries.
    fn check(editor: &Editor) {
        let text = editor.text();
        for r in [Some(editor.selected()), editor.marked()]
            .into_iter()
            .flatten()
        {
            assert!(r.start <= r.end && r.end <= text.len(), "{r:?} in {text:?}");
            assert!(text.is_char_boundary(r.start) && text.is_char_boundary(r.end));
        }
    }

    use Ime::{Commit, Mark};

    #[test]
    fn composing_hangeul_replaces_the_syllable_in_place() {
        let mut e = Editor::default();
        type_keys(&mut e, &[Mark("ㅎ"), Mark("하"), Mark("한")]);
        assert_eq!(e.text(), "한");
        assert_eq!(e.marked_utf16(), Some(0..1));
        assert_eq!(e.selected_utf16(), (1..1, false));

        // ㄱ starts a new syllable: 한 is committed, ㄱ is composing.
        type_keys(&mut e, &[Commit("한"), Mark("ㄱ"), Mark("그"), Mark("글")]);
        assert_eq!(e.text(), "한글");
        assert_eq!(e.marked_utf16(), Some(1..2));
        type_keys(&mut e, &[Commit("글")]);
        assert_eq!((e.text(), e.marked()), ("한글", None));
        assert_eq!(e.cursor(), "한글".len());
    }

    #[test]
    fn a_vowel_moves_the_last_consonant_to_the_next_syllable() {
        let mut e = Editor::default();
        // 한 + ㅏ → 하 committed, 나 composing.
        type_keys(
            &mut e,
            &[Mark("ㅎ"), Mark("하"), Mark("한"), Commit("하"), Mark("나")],
        );
        assert_eq!(e.text(), "하나");
        assert_eq!(e.marked_utf16(), Some(1..2));
    }

    #[test]
    fn composing_after_existing_text_and_mid_text() {
        let mut e = Editor::new("목록 늦게");
        // Caret after "목록 ", then compose 이미지.
        e.move_to("목록 ".len());
        type_keys(
            &mut e,
            &[
                Mark("ㅇ"),
                Mark("이"),
                Commit("이"),
                Mark("ㅁ"),
                Mark("미"),
                Commit("미"),
                Mark("ㅈ"),
                Mark("지"),
                Commit("지"),
                Commit(" "),
            ],
        );
        assert_eq!(e.text(), "목록 이미지 늦게");
        assert_eq!(e.cursor(), "목록 이미지 ".len());
    }

    #[test]
    fn selection_inside_marked_text_is_relative_to_it() {
        // The official GPUI example offsets the end by the replaced range's end; replacing
        // a marked syllable after other text then points past the end of the text.
        let mut e = Editor::new("가");
        e.replace_and_mark(None, "ㅎ", Some(1..1));
        e.replace_and_mark(None, "하", Some(1..1));
        check(&e);
        assert_eq!(e.selected_utf16(), (2..2, false));
        // An input method may also select part of what it marks.
        e.replace_and_mark(None, "한자", Some(0..1));
        assert_eq!(e.selected_utf16(), (1..2, false));
        assert_eq!(e.marked_utf16(), Some(1..3));
    }

    #[test]
    fn enter_mid_composition_keeps_the_last_syllable() {
        let mut e = Editor::default();
        type_keys(&mut e, &[Mark("ㄱ"), Mark("그"), Mark("글")]);
        // Submitting reads the text before the input method has committed it.
        assert_eq!(e.committed(), "글");
        // The input method then commits the same text; nothing doubles.
        type_keys(&mut e, &[Commit("글")]);
        assert_eq!(e.text(), "글");
    }

    #[test]
    fn backspace_while_composing_and_not() {
        let mut e = Editor::new("한");
        type_keys(&mut e, &[Mark("ㄱ"), Mark("그")]);
        // The input method shrinks the syllable itself …
        type_keys(&mut e, &[Mark("ㄱ")]);
        assert_eq!(e.text(), "한ㄱ");
        // … and empties it with an empty marked text.
        e.replace_and_mark(None, "", Some(0..0));
        assert_eq!((e.text(), e.marked()), ("한", None));
        // If a backspace reaches the editor while composing, the composing text goes.
        type_keys(&mut e, &[Mark("ㄱ")]);
        e.backspace();
        assert_eq!((e.text(), e.marked()), ("한", None));
        // Not composing: one grapheme.
        e.backspace();
        assert_eq!(e.text(), "");
        e.backspace();
        assert_eq!(e.text(), "");
    }

    #[test]
    fn hangul_stages_follow_the_input_method() {
        assert_eq!(hangul_stages('한'), ["ㅎ", "하", "한"]);
        assert_eq!(hangul_stages('그'), ["ㄱ", "그"]);
        assert_eq!(hangul_stages('뜸'), ["ㄸ", "뜨", "뜸"]);
        assert_eq!(hangul_stages('a'), ["a"]);
        // Typing a title stage by stage leaves exactly the title.
        let mut e = Editor::default();
        for ch in "목록 이미지 늦게 뜸".chars() {
            for stage in hangul_stages(ch) {
                let len = stage.encode_utf16().count();
                e.replace_and_mark(None, &stage, Some(len..len));
            }
            e.replace(None, &ch.to_string());
        }
        assert_eq!((e.text(), e.marked()), ("목록 이미지 늦게 뜸", None));
    }

    #[test]
    fn surrogate_pairs_and_graphemes() {
        let mut e = Editor::new("a😀b");
        assert_eq!(e.to_utf16(e.text().len()), 4);
        assert_eq!(e.from_utf16(3), "a😀".len());
        // A UTF-16 offset inside the pair snaps to a boundary.
        assert!(e.text().is_char_boundary(e.from_utf16(2)));
        e.left();
        e.backspace();
        assert_eq!(e.text(), "ab");
        let (text, actual) = Editor::new("가😀나").text_for_range(1..3);
        assert_eq!((text.as_str(), actual), ("😀", 1..3));
        // A flag is two code points but one grapheme.
        let mut e = Editor::new("🇰🇷");
        e.backspace();
        assert_eq!(e.text(), "");
    }

    #[test]
    fn cursor_selection_and_insert() {
        let mut e = Editor::new("abc");
        e.left();
        e.select_left();
        assert_eq!(e.selected_text(), "b");
        e.insert("X");
        assert_eq!(e.text(), "aXc");
        e.home();
        e.select_right();
        e.select_right();
        assert_eq!(e.selected_text(), "aX");
        e.right();
        assert_eq!(e.cursor(), 2);
        e.select_all();
        e.delete();
        assert_eq!(e.text(), "");
        e.insert("한");
        e.end();
        e.select_left();
        e.select_left();
        assert_eq!(e.selected(), 0..3);
        // Shift+right from a reversed selection shrinks it from the caret side.
        e.select_right();
        assert_eq!(e.selected(), 3..3);
        // An explicit replacement range wins over the marked text.
        let mut e = Editor::new("abc");
        e.replace_and_mark(None, "가", None);
        e.replace(Some(0..1), "Z");
        assert_eq!((e.text(), e.marked()), ("Zbc가", None));
    }

    /// Builds an editor from a picture of its state: `|` is the caret, `[`…`]`
    /// a selection with the caret at `]` (written `]`…`[` when the caret is at
    /// the start), `{`…`}` the composing text.
    fn parse(picture: &str) -> Editor {
        let mut text = String::new();
        let (mut caret, mut open, mut close, mut mark) = (None, None, None, (None, None));
        for ch in picture.chars() {
            match ch {
                '|' => caret = Some(text.len()),
                '[' => open = Some(text.len()),
                ']' => close = Some(text.len()),
                '{' => mark.0 = Some(text.len()),
                '}' => mark.1 = Some(text.len()),
                _ => text.push(ch),
            }
        }
        let mut e = Editor::new(&text);
        match (open, close) {
            (Some(a), Some(b)) => {
                e.selected = a.min(b)..a.max(b);
                e.reversed = b < a;
            }
            _ => {
                let at = caret.or(mark.1).unwrap_or(text.len());
                e.selected = at..at;
            }
        }
        if let (Some(a), Some(b)) = mark {
            e.marked = Some(a..b);
        }
        check(&e);
        e
    }

    fn picture(e: &Editor) -> String {
        let mut marks: Vec<(usize, char)> = Vec::new();
        if let Some(m) = e.marked() {
            marks.push((m.start, '{'));
            marks.push((m.end, '}'));
        }
        let s = e.selected();
        if s.is_empty() {
            marks.push((s.start, '|'));
        } else if e.reversed {
            marks.push((s.start, ']'));
            marks.push((s.end, '['));
        } else {
            marks.push((s.start, '['));
            marks.push((s.end, ']'));
        }
        // At the same offset: a closing mark before the caret, an opening one after.
        marks.sort_by_key(|&(at, ch)| (at, "}]|[{".find(ch)));
        let mut out = String::new();
        let mut last = 0;
        for (at, ch) in marks {
            out.push_str(&e.text()[last..at]);
            out.push(ch);
            last = at;
        }
        out.push_str(&e.text()[last..]);
        out
    }

    #[test]
    fn pictures_read_back() {
        for p in ["ab|c", "[ab]c", "]ab[c", "ab{한}|", "|", "목록 {ㅇ}|"] {
            assert_eq!(picture(&parse(p)), p);
        }
    }

    type Key = fn(&mut Editor);

    #[test]
    fn editing_keys() {
        let cases: &[(&str, &str, Key, &str)] = &[
            // ⌥← / ⌥→: spaces and punctuation separate words; Hangul and Latin do not.
            ("⌥←", "목록 이미지|", Editor::word_left, "목록 |이미지"),
            (
                "⌥← over a space",
                "목록 |이미지",
                Editor::word_left,
                "|목록 이미지",
            ),
            ("⌥← mixed", "API를 고침|", Editor::word_left, "API를 |고침"),
            (
                "⌥← mixed 2",
                "API를| 고침",
                Editor::word_left,
                "|API를 고침",
            ),
            (
                "⌥← punctuation",
                "로그인, 저장.|",
                Editor::word_left,
                "로그인, |저장.",
            ),
            ("⌥← at start", "|abc", Editor::word_left, "|abc"),
            ("⌥← only spaces", "   |", Editor::word_left, "|   "),
            (
                "⌥← from a selection",
                "ab cd[ef]",
                Editor::word_left,
                "ab |cdef",
            ),
            ("⌥→", "|목록 이미지", Editor::word_right, "목록| 이미지"),
            (
                "⌥→ over punctuation",
                "목록|, 이미지",
                Editor::word_right,
                "목록, 이미지|",
            ),
            ("⌥→ at end", "abc|", Editor::word_right, "abc|"),
            (
                "⌥→ emoji is not a word",
                "a| 😀 b",
                Editor::word_right,
                "a 😀 b|",
            ),
            (
                "⌥→ snake_case is one word",
                "|my_ticket x",
                Editor::word_right,
                "my_ticket| x",
            ),
            // ⌘← / ⌘→ (also Home/End, ⌃A/⌃E, ↑/↓)
            ("⌘←", "ab|c", Editor::home, "|abc"),
            ("⌘→", "a[b]c", Editor::end, "abc|"),
            // Arrows collapse a selection to its side.
            ("← selection", "a[bc]", Editor::left, "a|bc"),
            ("→ reversed selection", "a]bc[", Editor::right, "abc|"),
            ("← grapheme", "🇰🇷|", Editor::left, "|🇰🇷"),
            // Shift extends from the anchor.
            (
                "⇧⌥←",
                "목록 이미지|",
                Editor::select_word_left,
                "목록 ]이미지[",
            ),
            (
                "⇧⌥→",
                "|목록 이미지",
                Editor::select_word_right,
                "[목록] 이미지",
            ),
            (
                "⇧⌥← shrinks",
                "[목록 이미지]",
                Editor::select_word_left,
                "[목록 ]이미지",
            ),
            ("⇧⌘←", "ab|c", Editor::select_to_start, "]ab[c"),
            ("⇧⌘→", "a|bc", Editor::select_to_end, "a[bc]"),
            ("⇧⌘→ from reversed", "a]b[c", Editor::select_to_end, "ab[c]"),
            ("⇧←", "ab|", Editor::select_left, "a]b["),
            ("⌘A", "a|bc", Editor::select_all, "[abc]"),
            // Deletes take the selection when there is one.
            ("⌫", "한글|", Editor::backspace, "한|"),
            ("⌫ selection", "a[bc]", Editor::backspace, "a|"),
            ("⌦", "|한글", Editor::delete, "|글"),
            ("⌥⌫", "목록 이미지|", Editor::delete_word_back, "목록 |"),
            (
                "⌥⌫ after punctuation",
                "로그인, |",
                Editor::delete_word_back,
                "|",
            ),
            ("⌥⌫ mid-word", "이미|지", Editor::delete_word_back, "|지"),
            (
                "⌥⌫ selection",
                "목록 [이미]지",
                Editor::delete_word_back,
                "목록 |지",
            ),
            (
                "⌥⌦",
                "|목록 이미지",
                Editor::delete_word_forward,
                "| 이미지",
            ),
            ("⌘⌫", "목록 이미|지", Editor::delete_to_start, "|지"),
            (
                "⌘⌫ selection",
                "목록 [이미]지",
                Editor::delete_to_start,
                "목록 |지",
            ),
            ("⌃K", "목록 |이미지", Editor::delete_to_end, "목록 |"),
            // Composing: backspace takes the syllable only; other keys keep it as typed.
            ("⌫ composing", "목록 {한}|", Editor::backspace, "목록 |"),
            ("⌘⌫ composing", "목록 {한}|", Editor::delete_to_start, "|"),
            (
                "⌥⌫ composing",
                "목록 이{미}|",
                Editor::delete_word_back,
                "목록 |",
            ),
            ("⌃K composing", "{한}|글", Editor::delete_to_end, "한|"),
            ("← composing", "목록{한}|", Editor::left, "목록|한"),
            (
                "⌥← composing",
                "목록 이{미}|",
                Editor::word_left,
                "목록 |이미",
            ),
            ("⌘A composing", "a{한}|", Editor::select_all, "[a한]"),
        ];
        for (name, before, key, after) in cases {
            let mut e = parse(before);
            key(&mut e);
            check(&e);
            assert_eq!(picture(&e), *after, "{name}: {before}");
        }
    }

    #[test]
    fn undo_steps() {
        // Typing (with composition) is one step; a move starts the next one.
        let mut e = Editor::default();
        type_keys(&mut e, &[Mark("ㅁ"), Mark("모"), Mark("목"), Commit("목")]);
        type_keys(&mut e, &[Commit(" ")]);
        e.home();
        type_keys(&mut e, &[Commit("a")]);
        assert_eq!(e.text(), "a목 ");
        assert!(e.undo());
        assert_eq!(picture(&e), "|목 ");
        assert!(e.undo());
        assert_eq!(picture(&e), "|");
        assert!(!e.undo());
        assert!(e.redo());
        assert_eq!(e.text(), "목 ");
        assert!(e.redo());
        assert_eq!(e.text(), "a목 ");
        assert!(!e.redo());

        // Backspaces in a row are one step; ⌘⌫ and paste are steps of their own.
        let mut e = Editor::default();
        e.insert("목록 이미지");
        e.backspace();
        e.backspace();
        e.delete_to_start();
        assert_eq!(e.text(), "");
        e.undo();
        assert_eq!(picture(&e), "목록 이|");
        e.undo();
        assert_eq!(picture(&e), "목록 이미지|");
        e.undo();
        assert_eq!(picture(&e), "|");

        // Undo while composing takes the syllable with the step it belongs to.
        let mut e = Editor::default();
        e.insert("목록 ");
        type_keys(&mut e, &[Mark("ㅇ"), Mark("이")]);
        e.undo();
        assert_eq!(picture(&e), "목록 |");

        // A new edit drops what could be redone; edits that change nothing are not steps.
        let mut e = Editor::new("ab");
        e.backspace();
        e.undo();
        e.insert("c");
        assert!(!e.redo());
        e.move_to(0);
        e.backspace();
        e.undo();
        assert_eq!(e.text(), "ab");

        // Loading or clearing a field starts a new history.
        let mut e = Editor::default();
        e.insert("보낸 댓글");
        e.clear();
        assert!(!e.undo());
    }

    #[test]
    fn history_is_capped() {
        let mut e = Editor::default();
        for i in 0..(HISTORY_LIMIT + 20) {
            e.insert(&i.to_string());
        }
        let mut steps = 0;
        while e.undo() {
            steps += 1;
        }
        assert_eq!(steps, HISTORY_LIMIT);
    }
}
