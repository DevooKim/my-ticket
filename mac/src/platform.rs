//! The few AppKit calls GPUI 0.2.2 does not make for us: which app was in
//! front before the quick entry, handing focus back to it, and telling the
//! input method to drop a syllable the field has already dropped (MY-75).

use objc2::rc::Retained;
use objc2::MainThreadMarker;
use objc2_app_kit::{
    NSApplication, NSApplicationActivationOptions, NSRunningApplication, NSTextInputContext,
    NSWorkspace,
};

/// The app in front, unless it is this one.
#[derive(Clone)]
pub struct Previous(Retained<NSRunningApplication>);

impl Previous {
    pub fn frontmost() -> Option<Self> {
        let app = NSWorkspace::sharedWorkspace().frontmostApplication()?;
        (app.processIdentifier() != std::process::id() as i32).then_some(Self(app))
    }

    pub fn pid(&self) -> i32 {
        self.0.processIdentifier()
    }

    /// Gives the focus back. Allowed because this app is the active one now.
    pub fn activate(&self) -> bool {
        if self.0.isTerminated() {
            return false;
        }
        self.0
            .activateWithOptions(NSApplicationActivationOptions::empty())
    }
}

/// Whether this app is the active one, the state macOS needs before it lets
/// the input method compose in our window.
pub fn is_active() -> bool {
    MainThreadMarker::new().is_some_and(|mtm| NSApplication::sharedApplication(mtm).isActive())
}

/// Test hook: puts another app's turn in front without pressing keys.
pub fn deactivate() {
    if let Some(mtm) = MainThreadMarker::new() {
        NSApplication::sharedApplication(mtm).deactivate();
    }
}

/// The frontmost app's process id, for the test log.
pub fn frontmost_pid() -> Option<i32> {
    NSWorkspace::sharedWorkspace()
        .frontmostApplication()
        .map(|app| app.processIdentifier())
}

/// The field ended a composition on its own (a key the input method passed
/// on while still composing); the input method must start the next syllable
/// fresh instead of rewriting the old one.
pub fn discard_marked_text() {
    if let Some(context) = MainThreadMarker::new().and_then(NSTextInputContext::currentInputContext)
    {
        context.discardMarkedText();
    }
}
