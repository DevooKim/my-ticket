//! UTC ISO 8601 timestamps without a date crate: the server and the web write
//! `2026-12-03T09:15:02.123Z`, and the app compares and prints the same form.

use std::time::{SystemTime, UNIX_EPOCH};

pub fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

pub fn iso(ms: i64) -> String {
    let (days, rem) = (ms.div_euclid(86_400_000), ms.rem_euclid(86_400_000));
    let (y, m, d) = civil_from_days(days);
    let (h, min, s, milli) = (
        rem / 3_600_000,
        rem / 60_000 % 60,
        rem / 1000 % 60,
        rem % 1000,
    );
    format!("{y:04}-{m:02}-{d:02}T{h:02}:{min:02}:{s:02}.{milli:03}Z")
}

pub fn now_iso() -> String {
    iso(now_ms())
}

/// Parses the ISO forms the server writes (fraction and offset optional).
pub fn parse(text: &str) -> Option<i64> {
    let b = text.as_bytes();
    if b.len() < 19 || b[4] != b'-' || b[7] != b'-' || b[13] != b':' || b[16] != b':' {
        return None;
    }
    let num = |r: std::ops::Range<usize>| text.get(r)?.parse::<i64>().ok();
    let (y, mo, d) = (num(0..4)?, num(5..7)?, num(8..10)?);
    let (h, mi, s) = (num(11..13)?, num(14..16)?, num(17..19)?);
    let mut rest = &text[19..];
    let mut milli = 0;
    if let Some(frac) = rest.strip_prefix('.') {
        let digits: String = frac.chars().take_while(char::is_ascii_digit).collect();
        rest = &frac[digits.len()..];
        let padded = format!("{digits:0<3}");
        milli = padded.get(0..3)?.parse().ok()?;
    }
    let offset = match rest {
        "" | "Z" => 0,
        _ => {
            let sign = if rest.starts_with('-') { -1 } else { 1 };
            let hm = rest.get(1..)?.replace(':', "");
            let oh: i64 = hm.get(0..2)?.parse().ok()?;
            let om: i64 = hm.get(2..4).unwrap_or("00").parse().ok()?;
            sign * (oh * 60 + om) * 60_000
        }
    };
    let days = days_from_civil(y, mo, d);
    Some(days * 86_400_000 + ((h * 60 + mi) * 60 + s) * 1000 + milli - offset)
}

// Howard Hinnant's civil calendar algorithms.
fn days_from_civil(y: i64, m: i64, d: i64) -> i64 {
    let y = if m <= 2 { y - 1 } else { y };
    let era = y.div_euclid(400);
    let yoe = y - era * 400;
    let doy = (153 * (if m > 2 { m - 3 } else { m + 9 }) + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146_097 + doe - 719_468
}

fn civil_from_days(z: i64) -> (i64, i64, i64) {
    let z = z + 719_468;
    let era = z.div_euclid(146_097);
    let doe = z - era * 146_097;
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    (yoe + era * 400 + i64::from(m <= 2), m, d)
}

/// Short relative time for list rows, as the web writes it: 방금, 2분, 1시간, 어제, 3일, 1주.
pub fn relative(iso_text: &str, now: i64) -> String {
    let Some(time) = parse(iso_text) else {
        return String::new();
    };
    let minutes = (now - time).max(0) / 60_000;
    if minutes < 1 {
        return "방금".into();
    }
    if minutes < 60 {
        return format!("{minutes}분");
    }
    let hours = minutes / 60;
    if hours < 24 {
        return format!("{hours}시간");
    }
    let days = hours / 24;
    match days {
        0..=1 => "어제".into(),
        2..=6 => format!("{days}일"),
        7..=29 => format!("{}주", days / 7),
        30..=364 => format!("{}개월", days / 30),
        _ => format!("{}년", days / 365),
    }
}

/// Same as the web's formatDuration: 40초, 12분, 1시간 5분, 2일 3시간.
pub fn duration(ms: i64) -> String {
    let seconds = (ms / 1000).max(0);
    if seconds < 60 {
        return format!("{seconds}초");
    }
    let minutes = seconds / 60;
    if minutes < 60 {
        return format!("{minutes}분");
    }
    let hours = minutes / 60;
    if hours < 24 {
        return if minutes % 60 > 0 {
            format!("{hours}시간 {}분", minutes % 60)
        } else {
            format!("{hours}시간")
        };
    }
    let days = hours / 24;
    if hours % 24 > 0 {
        format!("{days}일 {}시간", hours % 24)
    } else {
        format!("{days}일")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn iso_round_trips() {
        for (text, ms) in [
            ("1970-01-01T00:00:00.000Z", 0),
            ("2026-12-03T09:15:02.123Z", 1_796_289_302_123),
            ("2000-02-29T23:59:59.999Z", 951_868_799_999),
        ] {
            assert_eq!(parse(text), Some(ms), "{text}");
            assert_eq!(iso(ms), text);
        }
        assert_eq!(parse("2026-12-03T09:15:02Z"), Some(1_796_289_302_000));
        assert_eq!(parse("2026-12-03T18:15:02+09:00"), Some(1_796_289_302_000));
        assert_eq!(parse("nope"), None);
    }

    #[test]
    fn relative_and_duration_match_the_web() {
        let now = parse("2026-12-03T12:00:00Z").unwrap();
        for (at, want) in [
            ("2026-12-03T11:59:30Z", "방금"),
            ("2026-12-03T11:58:00Z", "2분"),
            ("2026-12-03T10:00:00Z", "2시간"),
            ("2026-12-02T10:00:00Z", "어제"),
            ("2026-11-30T10:00:00Z", "3일"),
            ("2026-11-19T12:00:00Z", "2주"),
        ] {
            assert_eq!(relative(at, now), want, "{at}");
        }
        assert_eq!(duration(40_000), "40초");
        assert_eq!(duration(65 * 60_000), "1시간 5분");
        assert_eq!(duration(51 * 3_600_000), "2일 3시간");
    }
}
