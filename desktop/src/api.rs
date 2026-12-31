//! Client of the GoFlix server.
use crate::settings::Settings;
use serde::{Deserialize, Serialize, de::DeserializeOwned};
use serde_json::json;
use std::{path::Path, sync::Mutex, time::Duration};
use ureq::{Agent, Body, http::Response, unversioned::multipart::Form};

#[derive(Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Channel {
    pub id: String,
    pub number: u32,
    pub color: usize,
    pub title: String,
    pub year: u32,
    pub episode: String,
    pub quality: String,
    pub file: String,
    pub position: f64,
    pub duration: f64,
    pub audio: i64,
    pub on_air: bool,
}

#[derive(Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase", default)]
pub struct Torrent {
    pub id: String,
    pub name: String,
    pub status: String,
    pub progress: f64,
    pub download_speed: f64,
    pub upload_speed: f64,
    pub eta: f64,
    pub size: f64,
    pub downloaded: f64,
    pub error: String,
}

#[derive(Clone, Serialize)]
pub struct Report {
    pub channel: String,
    pub file: String,
    pub position: f64,
    pub finished: bool,
    pub stopped: bool,
}

pub enum Fail {
    /// The server does not answer.
    Offline,
    /// The keys are no longer valid, a new sign-in is needed.
    Denied,
    Other(String),
}

impl From<ureq::Error> for Fail {
    fn from(error: ureq::Error) -> Self {
        match error {
            ureq::Error::Json(error) => Fail::Other(error.to_string()),
            _ => Fail::Offline,
        }
    }
}

type Answer = Result<Response<Body>, ureq::Error>;

pub struct Api {
    agent: Agent,
    settings: Mutex<Settings>,
    access: Mutex<String>,
}

fn agent() -> Agent {
    Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(15)))
        .timeout_connect(Some(Duration::from_secs(4)))
        .http_status_as_error(false)
        .build()
        .into()
}

fn check(mut response: Response<Body>) -> Result<Response<Body>, Fail> {
    match response.status().as_u16() {
        200..300 => Ok(response),
        401 => Err(Fail::Denied),
        status => {
            #[derive(Deserialize)]
            struct Message {
                error: String,
            }
            let text = response.body_mut().read_json::<Message>().map(|m| m.error);
            Err(Fail::Other(text.unwrap_or_else(|_| format!("ответ {status}"))))
        }
    }
}

fn read<T: DeserializeOwned>(response: Response<Body>) -> Result<T, Fail> {
    Ok(check(response)?.body_mut().read_json()?)
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Tokens {
    access_token: String,
    refresh_token: String,
}

impl Api {
    pub fn new(settings: Settings) -> Self {
        Self { agent: agent(), settings: Mutex::new(settings), access: Mutex::default() }
    }

    /// Exchanges the login and password for keys.
    pub fn sign_in(server: &str, username: &str, password: &str) -> Result<Settings, Fail> {
        let agent = agent();
        let body = json!({ "username": username, "password": password });
        let tokens: Tokens = read(agent.post(format!("{server}/api/v1/auth/login")).send_json(body)?)?;
        #[derive(Deserialize)]
        struct Player {
            token: String,
        }
        let player: Player = read(
            agent
                .get(format!("{server}/api/v1/player-token"))
                .header("Authorization", format!("Bearer {}", tokens.access_token))
                .call()?,
        )?;
        Ok(Settings { server: server.into(), player_token: player.token, refresh_token: tokens.refresh_token })
    }

    pub fn settings(&self) -> Settings {
        self.settings.lock().unwrap().clone()
    }

    fn url(&self, path: &str) -> String {
        format!("{}/api/v1{path}", self.settings.lock().unwrap().server)
    }

    pub fn film(&self, channel: &Channel) -> String {
        self.url(&format!("/media/{}", channel.file))
    }

    // Watching needs only the permanent player key.

    pub fn channels(&self) -> Result<Vec<Channel>, Fail> {
        let key = self.settings().player_token;
        read(self.agent.get(self.url("/channels")).header("X-Player-Token", key).call()?)
    }

    /// Saves the place; the answer is how the channel continues.
    pub fn report(&self, report: &Report) -> Result<Channel, Fail> {
        let key = self.settings().player_token;
        read(self.agent.post(self.url("/channels/progress")).header("X-Player-Token", key).send_json(report)?)
    }

    pub fn choose_audio(&self, channel: &str, audio: i64) -> Result<Channel, Fail> {
        let key = self.settings().player_token;
        let url = self.url(&format!("/channels/{channel}/options"));
        read(self.agent.post(url).header("X-Player-Token", key).send_json(json!({ "audio": audio }))?)
    }

    // Downloads need a short-lived access token, renewed when it expires.

    fn renew(&self) -> Result<String, Fail> {
        let refresh = json!({ "refreshToken": self.settings().refresh_token });
        let tokens: Tokens = read(self.agent.post(self.url("/auth/refresh")).send_json(refresh)?)?;
        let mut settings = self.settings.lock().unwrap();
        settings.refresh_token = tokens.refresh_token;
        if let Err(error) = settings.save() {
            eprintln!("cannot save settings: {error}");
        }
        *self.access.lock().unwrap() = tokens.access_token.clone();
        Ok(tokens.access_token)
    }

    fn signed(&self, call: impl Fn(String) -> Answer) -> Result<Response<Body>, Fail> {
        let access = self.access.lock().unwrap().clone();
        if !access.is_empty() {
            let response = call(format!("Bearer {access}"))?;
            if response.status() != 401 {
                return check(response);
            }
        }
        check(call(format!("Bearer {}", self.renew()?))?)
    }

    pub fn torrents(&self) -> Result<Vec<Torrent>, Fail> {
        read(self.signed(|key| self.agent.get(self.url("/torrents")).header("Authorization", key).call())?)
    }

    /// Adds a magnet link or a .torrent file.
    pub fn add(&self, source: &str) -> Result<(), Fail> {
        let send = |key: String| {
            let form = Form::new();
            let form = if source.starts_with("magnet:") {
                form.text("magnet", source)
            } else {
                form.file("file", Path::new(source))?
            };
            self.agent.post(self.url("/torrents")).header("Authorization", key).send(form)
        };
        if !source.starts_with("magnet:") && !Path::new(source).is_file() {
            return Err(Fail::Other("это не magnet-ссылка и не файл".into()));
        }
        self.signed(send).map(drop)
    }

    /// Sends "start" or "stop" to a torrent.
    pub fn command(&self, id: &str, command: &str) -> Result<(), Fail> {
        let url = self.url(&format!("/torrents/{id}/{command}"));
        self.signed(|key| self.agent.post(&url).header("Authorization", key).send_empty()).map(drop)
    }

    pub fn delete(&self, id: &str) -> Result<(), Fail> {
        let url = self.url(&format!("/torrents/{id}?deleteFiles=true"));
        self.signed(|key| self.agent.delete(&url).header("Authorization", key).call()).map(drop)
    }
}
