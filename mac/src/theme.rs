//! SPEC §10.5 tokens. The web writes them in oklch; these are the same colors
//! converted to sRGB (oklab matrices), alpha in the last byte for `rgba`.

use gpui::{rgb, rgba, Hsla, Rgba};

pub const BACKGROUND: u32 = 0x0d0d0d;
pub const FOREGROUND: u32 = 0xfafafa;
pub const MUTED: u32 = 0xa4a4a4;
pub const FAINT: u32 = 0x808080;
pub const POPOVER: u32 = 0x1b1b1bf5;
pub const SIDEBAR: u32 = 0x04040480;
/// White 4.5%: cards and lists.
pub const PANEL: u32 = 0xffffff0b;
/// White 11% and 8%: borders and lines between rows.
pub const BORDER: u32 = 0xffffff1c;
pub const LINE: u32 = 0xffffff14;
pub const HOVER: u32 = 0xffffff0f;
pub const PRIMARY: u32 = 0xebebeb;
pub const PRIMARY_FOREGROUND: u32 = 0x121212;
pub const BRAND: u32 = 0x54d2a4;
pub const DONE: u32 = 0x449df0;
pub const ASK: u32 = 0xf79c40;
pub const DESTRUCTIVE: u32 = 0xff6467;

/// Sizes in px (§10.5).
pub const META: f32 = 13.;
pub const BODY: f32 = 14.;
pub const CARD_TITLE: f32 = 16.;
pub const TITLE: f32 = 20.;
pub const ROW: f32 = 36.;
pub const BADGE: f32 = 28.;
pub const HEADER: f32 = 56.;
pub const SIDEBAR_WIDTH: f32 = 248.;
pub const RADIUS_BADGE: f32 = 8.;
pub const RADIUS_CONTROL: f32 = 10.;
pub const RADIUS_CARD: f32 = 14.;

/// Geist and SUIT are not installed with macOS; the system face draws Hangul
/// with Apple SD Gothic Neo.
pub const MONO: &str = "Menlo";

pub fn c(color: u32) -> Rgba {
    rgb(color)
}

pub fn ca(color: u32) -> Rgba {
    rgba(color)
}

/// A workspace's color (web `--profile-*`: oklch(0.74 0.1 hue)).
pub fn workspace_color(name: &str) -> u32 {
    let hue = match name {
        "blue" => 250.,
        "amber" => 75.,
        "violet" => 300.,
        "rose" => 15.,
        "teal" => 205.,
        _ => 166.,
    };
    oklch(0.74, 0.1, hue)
}

pub fn status_color(status: &str) -> u32 {
    match status {
        "in_review" => BRAND,
        "done" => DONE,
        "in_progress" | "todo" => MUTED,
        _ => FAINT,
    }
}

pub fn kind_color(kind: &str) -> u32 {
    match kind {
        "review" => BRAND,
        "question" => ASK,
        _ => DESTRUCTIVE,
    }
}

/// A project's color as the web stores it: `oklch(0.74 0.1 166)` or `#rrggbb`.
pub fn css_color(text: &str) -> Hsla {
    parse_css(text).map_or_else(|| rgb(0x67bf9c).into(), |c| rgb(c).into())
}

fn parse_css(text: &str) -> Option<u32> {
    let text = text.trim();
    if let Some(hex) = text.strip_prefix('#') {
        return u32::from_str_radix(hex, 16).ok().filter(|_| hex.len() == 6);
    }
    let inner = text.strip_prefix("oklch(")?.strip_suffix(')')?;
    let parts: Vec<f64> = inner
        .split('/')
        .next()?
        .split_whitespace()
        .map(|p| p.trim_end_matches('%').parse::<f64>().ok())
        .collect::<Option<_>>()?;
    let [l, chroma, hue] = parts[..] else {
        return None;
    };
    Some(oklch(l, chroma, hue))
}

pub fn oklch(l: f64, chroma: f64, hue: f64) -> u32 {
    let (a, b) = (
        chroma * hue.to_radians().cos(),
        chroma * hue.to_radians().sin(),
    );
    let l_ = l + 0.396_337_777_4 * a + 0.215_803_757_3 * b;
    let m_ = l - 0.105_561_345_8 * a - 0.063_854_172_8 * b;
    let s_ = l - 0.089_484_177_5 * a - 1.291_485_548 * b;
    let (l3, m3, s3) = (l_.powi(3), m_.powi(3), s_.powi(3));
    let r = 4.076_741_662_1 * l3 - 3.307_711_591_3 * m3 + 0.230_969_929_2 * s3;
    let g = -1.268_438_004_6 * l3 + 2.609_757_401_1 * m3 - 0.341_319_396_5 * s3;
    let bl = -0.004_196_086_3 * l3 - 0.703_418_614_7 * m3 + 1.707_614_701 * s3;
    let enc = |x: f64| {
        let x = x.clamp(0., 1.);
        let v = if x <= 0.003_130_8 {
            12.92 * x
        } else {
            1.055 * x.powf(1. / 2.4) - 0.055
        };
        (v * 255.).round() as u32
    };
    (enc(r) << 16) | (enc(g) << 8) | enc(bl)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tokens_match_the_oklch_values() {
        assert_eq!(oklch(0.16, 0., 0.), BACKGROUND);
        assert_eq!(oklch(0.78, 0.13, 166.), BRAND);
        assert_eq!(oklch(0.68, 0.15, 250.), DONE);
        assert_eq!(oklch(0.77, 0.15, 62.), ASK);
        assert_eq!(oklch(0.704, 0.191, 22.216), DESTRUCTIVE);
        assert_eq!(parse_css("oklch(0.74 0.1 166)"), Some(0x67bf9c));
        assert_eq!(parse_css("#ff0000"), Some(0xff0000));
        assert_eq!(parse_css("red"), None);
    }
}
