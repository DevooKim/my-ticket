//! Where the API token lives (SPEC §13): the macOS Keychain in the app, an
//! in-memory map in tests so a test never creates a real Keychain item.

use std::collections::HashMap;
use std::sync::Mutex;

use crate::{Error, Result};

pub trait Secrets: Send + Sync {
    fn get(&self, account: &str) -> Result<Option<String>>;
    fn set(&self, account: &str, secret: &str) -> Result<()>;
    fn delete(&self, account: &str) -> Result<()>;
}

/// Generic passwords under one service name, one account per server address.
pub struct Keychain {
    pub service: String,
}

// errSecItemNotFound
const NOT_FOUND: i32 = -25300;

impl Secrets for Keychain {
    fn get(&self, account: &str) -> Result<Option<String>> {
        match security_framework::passwords::get_generic_password(&self.service, account) {
            Ok(bytes) => String::from_utf8(bytes)
                .map(Some)
                .map_err(|_| Error::Invalid("keychain item")),
            Err(err) if err.code() == NOT_FOUND => Ok(None),
            Err(err) => Err(Error::Other(format!("keychain: {err}"))),
        }
    }

    fn set(&self, account: &str, secret: &str) -> Result<()> {
        security_framework::passwords::set_generic_password(
            &self.service,
            account,
            secret.as_bytes(),
        )
        .map_err(|err| Error::Other(format!("keychain: {err}")))
    }

    fn delete(&self, account: &str) -> Result<()> {
        match security_framework::passwords::delete_generic_password(&self.service, account) {
            Err(err) if err.code() != NOT_FOUND => Err(Error::Other(format!("keychain: {err}"))),
            _ => Ok(()),
        }
    }
}

#[derive(Default)]
pub struct Memory(Mutex<HashMap<String, String>>);

impl Secrets for Memory {
    fn get(&self, account: &str) -> Result<Option<String>> {
        Ok(self
            .0
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(account)
            .cloned())
    }

    fn set(&self, account: &str, secret: &str) -> Result<()> {
        self.0
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .insert(account.into(), secret.into());
        Ok(())
    }

    fn delete(&self, account: &str) -> Result<()> {
        self.0
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .remove(account);
        Ok(())
    }
}

/// The app's sign-in: the server address (kept in the local db) and its token.
pub struct Credentials {
    pub server: String,
    pub token: String,
}

/// Saves a new sign-in: the token under the server's address.
pub fn save(secrets: &dyn Secrets, server: &str, token: &str) -> Result<()> {
    secrets.set(server, token.trim())
}

/// The token for a server, if one was saved.
pub fn load(secrets: &dyn Secrets, server: &str) -> Result<Option<Credentials>> {
    Ok(secrets.get(server)?.map(|token| Credentials {
        server: server.to_string(),
        token,
    }))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn memory_store_round_trips() {
        let secrets = Memory::default();
        assert!(load(&secrets, "https://a").unwrap().is_none());
        save(&secrets, "https://a", " t1 \n").unwrap();
        assert_eq!(load(&secrets, "https://a").unwrap().unwrap().token, "t1");
        assert!(load(&secrets, "https://b").unwrap().is_none());
        secrets.delete("https://a").unwrap();
        assert!(load(&secrets, "https://a").unwrap().is_none());
    }
}
