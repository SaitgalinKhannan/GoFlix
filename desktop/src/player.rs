//! The film itself: mpv draws into a texture that the interface shows.
use eframe::glow::{self, HasContext};
use libmpv2::{
    Format, Mpv, mpv_end_file_reason,
    events::{Event, PropertyData},
    render::{OpenGLInitParams, RenderContext, RenderParam, RenderParamApiType},
};
use raw_window_handle::{HasDisplayHandle, RawDisplayHandle};
use std::{
    ffi::{CStr, CString, c_void},
    process::{Child, Command, Stdio},
    sync::Arc,
};

type Loader = Arc<dyn Fn(&CStr) -> *const c_void + Send + Sync>;

pub enum Happened {
    Ended,
    Failed(String),
}

pub struct Player {
    mpv: &'static Mpv, // lives as long as the app
    render: Option<RenderContext<'static>>,
    gl: Arc<glow::Context>,
    target: glow::Framebuffer,
    texture: glow::Texture,
    shown: Option<egui::TextureId>,
    size: [i32; 2],
    awake: Option<Child>,
    // What mpv last said about itself. Asking it directly could freeze the
    // window while it opens a file or the sound card.
    pub position: Option<f64>,
    pub duration: Option<f64>,
    pub paused: bool,
    pub seeking: bool,
}

fn load(loader: &Loader, name: &str) -> *mut c_void {
    CString::new(name).map_or(std::ptr::null_mut(), |name| loader(&name).cast_mut())
}

impl Player {
    pub fn new(cc: &eframe::CreationContext<'_>) -> Result<Self, String> {
        // Extra mpv options for unusual computers: GOFLIX_MPV="hwdec=no,profile=fast".
        let extra = std::env::var("GOFLIX_MPV").unwrap_or_default();
        let mut mpv = Mpv::with_initializer(|init| {
            let usual = [
                ("vo", "libmpv"),
                ("hwdec", "auto-safe"),
                ("video-timing-offset", "0"),
                ("audio-client-name", "GoFlix"),
                ("network-timeout", "20"),
                ("demuxer-max-bytes", "200MiB"),
                ("sub-auto", "no"),
                ("sid", "no"),
                ("ytdl", "no"),
                ("osc", "no"),
                ("load-stats-overlay", "no"),
                ("load-scripts", "no"),
            ];
            for (name, value) in usual.into_iter().chain(extra.split(',').filter_map(|option| option.split_once('='))) {
                // An option missing in some mpv version is not worth failing for.
                if let Err(error) = init.set_option(name, value) {
                    eprintln!("mpv option {name}: {error}");
                }
            }
            Ok(())
        })
        .map_err(|error| format!("mpv: {error}"))?;
        let ctx = cc.egui_ctx.clone();
        mpv.set_wakeup_callback(move || ctx.request_repaint());
        for (name, format) in
            [("time-pos", Format::Double), ("duration", Format::Double), ("pause", Format::Flag), ("seeking", Format::Flag)]
        {
            mpv.observe_property(name, format, 0).map_err(|error| format!("mpv: {error}"))?;
        }
        let mpv: &'static Mpv = Box::leak(Box::new(mpv));

        let gl = cc.gl.clone().ok_or("нет OpenGL")?;
        let loader: Loader = cc.get_proc_address.clone().ok_or("нет OpenGL")?;
        let mut params = vec![
            RenderParam::ApiType(RenderParamApiType::OpenGl),
            RenderParam::InitParams(OpenGLInitParams { get_proc_address: load, ctx: loader }),
        ];
        // Lets the video card decode straight into the texture.
        match cc.display_handle().map(|handle| handle.as_raw()) {
            Ok(RawDisplayHandle::Wayland(handle)) => params.push(RenderParam::WaylandDisplay(handle.display.as_ptr())),
            Ok(RawDisplayHandle::Xlib(handle)) => {
                if let Some(display) = handle.display {
                    params.push(RenderParam::X11Display(display.as_ptr()));
                }
            }
            _ => {}
        }
        let mut render = mpv.create_render_context(params).map_err(|error| format!("mpv: {error}"))?;
        let ctx = cc.egui_ctx.clone();
        render.set_update_callback(move || ctx.request_repaint());

        // SAFETY: eframe keeps the GL context current while the app is created.
        let (target, texture) = unsafe { (gl.create_framebuffer()?, gl.create_texture()?) };
        Ok(Self {
            mpv,
            render: Some(render),
            gl,
            target,
            texture,
            shown: None,
            size: [0, 0],
            awake: None,
            position: None,
            duration: None,
            paused: false,
            seeking: false,
        })
    }

    pub fn open(&mut self, url: &str, key: &str, start: f64, audio: i64) -> Result<(), String> {
        self.stop();
        while self.mpv.wait_event(0.0).is_some() {} // news of the previous film
        (self.position, self.duration, self.paused) = (None, None, false);
        let set = |name: &str, value: &str| self.mpv.set_property(name, value).map_err(|error| format!("{name}: {error}"));
        set("http-header-fields", &format!("X-Player-Token: {key}"))?;
        set("start", &format!("{start:.2}"))?;
        set("aid", &(audio + 1).to_string())?;
        set("sid", "no")?;
        set("pause", "no")?;
        self.mpv.command("loadfile", &[url, "replace"]).map_err(|error| error.to_string())?;
        self.keep_awake(true);
        Ok(())
    }

    pub fn stop(&mut self) {
        let _ = self.mpv.command("stop", &[]);
        self.keep_awake(false);
    }

    /// Frees what needs the GL context.
    pub fn close(&mut self) {
        self.stop();
        self.render = None;
    }

    /// Keeps the computer from sleeping while a film is on.
    fn keep_awake(&mut self, on: bool) {
        if let Some(mut child) = self.awake.take() {
            let _ = child.kill();
            let _ = child.wait();
        }
        if on {
            // Ends together with the app, even if the app crashes.
            let while_alive = format!("--pid={}", std::process::id());
            self.awake = Command::new("systemd-inhibit")
                .args(["--what=idle:sleep", "--who=GoFlix", "--why=Идёт фильм", "tail", &while_alive, "-f", "/dev/null"])
                .stdin(Stdio::null())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
                .ok();
        }
    }

    pub fn happened(&mut self) -> Vec<Happened> {
        let mut out = Vec::new();
        while let Some(event) = self.mpv.wait_event(0.0) {
            match event {
                Ok(Event::EndFile(reason)) if reason == mpv_end_file_reason::Eof => out.push(Happened::Ended),
                Ok(Event::PropertyChange { name, change, .. }) => match (name, change) {
                    ("time-pos", PropertyData::Double(at)) => self.position = Some(at),
                    ("time-pos", _) => self.position = None,
                    ("duration", PropertyData::Double(length)) => self.duration = Some(length),
                    ("pause", PropertyData::Flag(on)) => self.paused = on,
                    ("seeking", PropertyData::Flag(on)) => self.seeking = on,
                    _ => {}
                },
                Ok(_) => {}
                Err(error) => out.push(Happened::Failed(error.to_string())),
            }
        }
        out
    }

    /// Draws the current picture and returns it as a texture.
    pub fn picture(&mut self, frame: &mut eframe::Frame, size: [i32; 2]) -> Option<egui::TextureId> {
        let render = self.render.as_ref()?;
        let gl = &self.gl;
        // SAFETY: called from App::ui, where the GL context is current.
        unsafe {
            if self.size != size {
                self.size = size;
                gl.bind_texture(glow::TEXTURE_2D, Some(self.texture));
                let empty = glow::PixelUnpackData::Slice(None);
                gl.tex_image_2d(glow::TEXTURE_2D, 0, glow::RGBA8 as i32, size[0], size[1], 0, glow::RGBA, glow::UNSIGNED_BYTE, empty);
                for (name, value) in [
                    (glow::TEXTURE_MIN_FILTER, glow::LINEAR),
                    (glow::TEXTURE_MAG_FILTER, glow::LINEAR),
                    (glow::TEXTURE_WRAP_S, glow::CLAMP_TO_EDGE),
                    (glow::TEXTURE_WRAP_T, glow::CLAMP_TO_EDGE),
                ] {
                    gl.tex_parameter_i32(glow::TEXTURE_2D, name, value as i32);
                }
                gl.bind_texture(glow::TEXTURE_2D, None);
                gl.bind_framebuffer(glow::FRAMEBUFFER, Some(self.target));
                gl.framebuffer_texture_2d(glow::FRAMEBUFFER, glow::COLOR_ATTACHMENT0, glow::TEXTURE_2D, Some(self.texture), 0);
            }
            // mpv expects the default GL state.
            for feature in [glow::SCISSOR_TEST, glow::BLEND, glow::DEPTH_TEST, glow::CULL_FACE, glow::STENCIL_TEST] {
                gl.disable(feature);
            }
            let _ = render.update();
            let result = render.render::<Loader>(self.target.0.get() as i32, size[0], size[1], false);
            gl.bind_framebuffer(glow::FRAMEBUFFER, None);
            if let Err(error) = result {
                eprintln!("mpv render: {error}");
            }
        }
        Some(*self.shown.get_or_insert_with(|| frame.register_native_glow_texture(self.texture)))
    }

    /// Whether the picture is moving, not loading.
    pub fn playing(&self) -> bool {
        self.position.is_some() && !self.seeking
    }

    pub fn pause(&mut self, on: bool) {
        self.paused = on;
        let _ = self.mpv.set_property("pause", on);
        self.keep_awake(!on);
    }

    pub fn seek(&self, seconds: f64, how: &str) {
        let _ = self.mpv.command("seek", &[&format!("{seconds:.2}"), how]);
    }

    pub fn volume(&self, step: i64) -> i64 {
        let volume = (self.mpv.get_property::<i64>("volume").unwrap_or(100) + step).clamp(0, 130);
        let _ = self.mpv.set_property("volume", volume);
        volume
    }

    /// Switches to the next sound track: its number and name.
    pub fn next_audio(&self) -> Option<(i64, String)> {
        self.mpv.command("cycle", &["aid"]).ok()?;
        if self.mpv.get_property::<i64>("aid").is_err() {
            // "No sound" is one of the steps of the cycle; skip it.
            self.mpv.command("cycle", &["aid"]).ok()?;
        }
        let track = self.mpv.get_property::<i64>("aid").ok()?;
        Some((track - 1, self.track_name("audio").unwrap_or_else(|| format!("Дорожка {track}"))))
    }

    pub fn next_subtitles(&self) -> String {
        let _ = self.mpv.command("cycle", &["sid"]);
        match self.mpv.get_property::<i64>("sid") {
            Ok(track) => self.track_name("sub").unwrap_or_else(|| format!("Дорожка {track}")),
            Err(_) => "Выключены".into(),
        }
    }

    fn track_name(&self, kind: &str) -> Option<String> {
        let get = |what: &str| self.mpv.get_property::<String>(&format!("current-tracks/{kind}/{what}")).ok();
        let language = get("lang").map(|code| {
            let name = match code.as_str() {
                "rus" | "ru" => "Русский",
                "eng" | "en" => "Английский",
                "jpn" | "ja" => "Японский",
                "ukr" | "uk" => "Украинский",
                "bak" | "ba" => "Башкирский",
                "tat" | "tt" => "Татарский",
                _ => return code,
            };
            name.to_string()
        });
        let parts: Vec<_> = [language, get("title")].into_iter().flatten().collect();
        (!parts.is_empty()).then(|| parts.join(", "))
    }
}
