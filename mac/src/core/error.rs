use std::fmt;

#[derive(Debug)]
pub enum Error {
    /// The server refused the token (HTTP 401).
    Unauthorized,
    Http(u16),
    Network(String),
    Invalid(&'static str),
    Db(rusqlite::Error),
    Other(String),
}

pub type Result<T> = std::result::Result<T, Error>;

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Unauthorized => write!(f, "unauthorized"),
            Error::Http(code) => write!(f, "HTTP {code}"),
            Error::Network(text) => write!(f, "network: {text}"),
            Error::Invalid(what) => write!(f, "invalid {what}"),
            Error::Db(err) => write!(f, "local db: {err}"),
            Error::Other(text) => f.write_str(text),
        }
    }
}

impl std::error::Error for Error {}

impl From<rusqlite::Error> for Error {
    fn from(err: rusqlite::Error) -> Self {
        Error::Db(err)
    }
}

impl From<serde_json::Error> for Error {
    fn from(_: serde_json::Error) -> Self {
        Error::Invalid("json")
    }
}

impl From<ureq::Error> for Error {
    fn from(err: ureq::Error) -> Self {
        match err {
            ureq::Error::Status(401, _) => Error::Unauthorized,
            ureq::Error::Status(code, _) => Error::Http(code),
            ureq::Error::Transport(t) => Error::Network(t.to_string()),
        }
    }
}

impl From<tungstenite::Error> for Error {
    fn from(err: tungstenite::Error) -> Self {
        match err {
            tungstenite::Error::Http(response) if response.status() == 401 => Error::Unauthorized,
            tungstenite::Error::Http(response) => Error::Http(response.status().as_u16()),
            other => Error::Network(other.to_string()),
        }
    }
}

impl From<std::io::Error> for Error {
    fn from(err: std::io::Error) -> Self {
        Error::Other(err.to_string())
    }
}
