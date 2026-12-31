//! What the app remembers between launches: the server and the keys to it.
//! The password itself is never stored.
use serde::{Deserialize, Serialize};
use std::{env, fs, io, io::Write, os::unix::fs::OpenOptionsExt, path::PathBuf};

#[derive(Clone, Default, Serialize, Deserialize)]
pub struct Settings {
    pub server: String,
    pub player_token: String,
    pub refresh_token: String,
}

fn path() -> PathBuf {
    let base = env::var_os("XDG_CONFIG_HOME")
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(env::var_os("HOME").unwrap_or_default()).join(".config"));
    base.join("goflix/settings.json")
}

impl Settings {
    pub fn load() -> Self {
        fs::read(path()).ok().and_then(|text| serde_json::from_slice(&text).ok()).unwrap_or_default()
    }

    pub fn save(&self) -> io::Result<()> {
        let path = path();
        fs::create_dir_all(path.parent().unwrap())?;
        let draft = path.with_extension("new");
        let _ = fs::remove_file(&draft);
        let mut file = fs::OpenOptions::new().write(true).create_new(true).mode(0o600).open(&draft)?;
        file.write_all(&serde_json::to_vec_pretty(self)?)?;
        fs::rename(draft, path)
    }
}
