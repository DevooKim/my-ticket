//! The app's version, the one `VERSION` at the repository root holds (SPEC §19).

/// The version to show and report: `MT_VERSION` from the build (`make mac-app` and `make mac-check` set it
/// to 0.1.0, or 0.1.0+abc1234 when the commit is not the release), else Cargo.toml's version.
pub fn version() -> &'static str {
    match option_env!("MT_VERSION") {
        Some(version) if !version.is_empty() => version,
        _ => env!("CARGO_PKG_VERSION"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn shows_the_release_number_of_cargo_toml() {
        // `scripts/version.sh check` keeps Cargo.toml equal to VERSION; the build version only adds +commit.
        assert_eq!(
            version().split('+').next(),
            Some(env!("CARGO_PKG_VERSION")),
            "MT_VERSION and Cargo.toml disagree"
        );
    }

    #[test]
    fn looks_like_a_version() {
        let mut parts = version().split('+').next().unwrap_or("").split('.');
        for _ in 0..3 {
            assert!(parts.next().is_some_and(|n| n.parse::<u32>().is_ok()));
        }
        assert!(parts.next().is_none());
    }
}
