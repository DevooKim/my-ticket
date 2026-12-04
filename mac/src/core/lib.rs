//! Everything the Mac app does that does not draw: the SPEC §7 local store and
//! sync, request assembly, inbox and issue views, text editing, the embedded
//! runner and secrets. Kept free of GPUI so it can be tested on its own.

pub mod api;
pub mod edit;
pub mod engine;
pub mod error;
pub mod model;
pub mod notify;
pub mod runner;
pub mod secrets;
pub mod store;
pub mod sync;
pub mod time;
pub mod version;
pub mod view;
pub mod workspace;

pub use error::{Error, Result};
