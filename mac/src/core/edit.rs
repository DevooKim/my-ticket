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
}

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

    pub fn set_text(&mut self, text: &str) {
        self.text = text.to_string();
        self.selected = text.len()..text.len();
        self.reversed = false;
        self.marked = None;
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

    pub fn unmark(&mut self) {
        self.marked = None;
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
        let range = self.target(range16);
        self.text.replace_range(range.clone(), new_text);
        let caret = range.start + new_text.len();
        self.selected = caret..caret;
        self.reversed = false;
        self.marked = None;
    }

    /// `setMarkedText`: shows composing text. `selected16` is relative to `new_text`.
    pub fn replace_and_mark(
        &mut self,
        range16: Option<Range<usize>>,
        new_text: &str,
        selected16: Option<Range<usize>>,
    ) {
        let range = self.target(range16);
        self.text.replace_range(range.clone(), new_text);
        self.marked = (!new_text.is_empty()).then(|| range.start..range.start + new_text.len());
        self.selected = match selected16 {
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
        self.reversed = false;
    }

    // Editing keys. While composing, macOS gives these keys to the input
    // method first, so they normally arrive here only with nothing marked.

    pub fn backspace(&mut self) {
        if let Some(marked) = self.marked.take() {
            self.selected = marked;
        } else if self.selected.is_empty() {
            self.select_to(self.previous_boundary(self.cursor()));
        }
        self.replace_selection("");
    }

    pub fn delete(&mut self) {
        if let Some(marked) = self.marked.take() {
            self.selected = marked;
        } else if self.selected.is_empty() {
            self.select_to(self.next_boundary(self.cursor()));
        }
        self.replace_selection("");
    }

    /// Typing or pasting outside composition.
    pub fn insert(&mut self, text: &str) {
        self.marked = None;
        self.replace_selection(text);
    }

    fn replace_selection(&mut self, text: &str) {
        let range = self.selected.clone();
        self.text.replace_range(range.clone(), text);
        let caret = range.start + text.len();
        self.selected = caret..caret;
        self.reversed = false;
    }

    pub fn left(&mut self) {
        let to = if self.selected.is_empty() {
            self.previous_boundary(self.cursor())
        } else {
            self.selected.start
        };
        self.move_to(to);
    }

    pub fn right(&mut self) {
        let to = if self.selected.is_empty() {
            self.next_boundary(self.cursor())
        } else {
            self.selected.end
        };
        self.move_to(to);
    }

    pub fn select_left(&mut self) {
        self.select_to(self.previous_boundary(self.cursor()));
    }

    pub fn select_right(&mut self) {
        self.select_to(self.next_boundary(self.cursor()));
    }

    pub fn home(&mut self) {
        self.move_to(0);
    }

    pub fn end(&mut self) {
        self.move_to(self.text.len());
    }

    pub fn select_all(&mut self) {
        self.selected = 0..self.text.len();
        self.reversed = false;
    }

    pub fn selected_text(&self) -> &str {
        &self.text[self.selected.clone()]
    }

    pub fn move_to(&mut self, offset: usize) {
        let offset = self.snap(offset);
        self.selected = offset..offset;
        self.reversed = false;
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
}
