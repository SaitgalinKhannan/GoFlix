//! Watching a channel.
use crate::{
    api::{Api, Channel, Fail, Report},
    app::{News, Post, about},
    look::{self, BARS, CREAM, DIM, INK},
    player::{Happened, Player},
};
use chrono::{Local, TimeDelta};
use egui::{Align2, Color32, Key, Rect, Sense, Ui, pos2, vec2};
use std::{
    sync::Arc,
    time::{Duration, Instant},
};

pub enum Leave {
    Home,
    To(Channel),
}

pub struct Watch {
    pub channel: Channel,
    api: Arc<Api>,
    post: Post,
    position: f64,
    duration: f64,
    started: bool,
    awake: Instant,
    saved: Instant,
    /// Channel picked on the drum and when it was picked.
    drum: Option<(usize, Instant)>,
    typed: Option<(String, Instant)>,
    hint: Option<(String, Instant)>,
    snow: egui::TextureHandle,
    frame: u32,
}

const PLATE: Duration = Duration::from_millis(3500);
const NEAREST: egui::TextureOptions = egui::TextureOptions::NEAREST;

impl Watch {
    pub fn start(channel: Channel, api: Arc<Api>, post: Post, player: &mut Player, ctx: &egui::Context) -> Result<Self, String> {
        player.open(&api.film(&channel), &api.settings().player_token, channel.position, channel.audio)?;
        ctx.send_viewport_cmd(egui::ViewportCommand::Title(format!("{} · GoFlix", channel.title)));
        Ok(Self {
            position: channel.position,
            duration: channel.duration,
            started: false,
            awake: Instant::now(),
            saved: Instant::now(),
            drum: None,
            typed: None,
            hint: None,
            snow: ctx.load_texture("snow", look::snow(channel.color, 1), NEAREST),
            frame: 1,
            channel,
            api,
            post,
        })
    }

    fn report(&self, finished: bool, stopped: bool) -> Report {
        Report { channel: self.channel.id.clone(), file: self.channel.file.clone(), position: self.position, finished, stopped }
    }

    fn save(&mut self, stopped: bool) {
        self.saved = Instant::now();
        if !self.started {
            return;
        }
        let report = self.report(false, stopped);
        // A missed report is not worth a message: the next one comes soon.
        self.post.run(&self.api, move |api| match api.report(&report) {
            Err(Fail::Denied) => Err(Fail::Denied),
            _ => Ok(None),
        });
    }

    pub fn leave(mut self, player: &mut Player) {
        self.save(true);
        player.stop();
        self.snow.clone().set(look::snow(self.channel.color, 1), NEAREST);
    }

    /// The app is closing: there is no time for background work.
    pub fn save_now(mut self, player: &Player) {
        if let Some(position) = player.position.filter(|_| self.started) {
            self.position = position;
            let _ = self.api.report(&self.report(false, true));
        }
    }

    fn wake(&mut self) {
        self.awake = Instant::now();
    }

    fn finish(&mut self) {
        let report = self.report(true, false);
        self.started = false;
        self.post.run(&self.api, move |api| api.report(&report).map(|channel| Some(News::Continue(channel))));
    }

    pub fn show(&mut self, ui: &mut Ui, frame: &mut eframe::Frame, player: &mut Player, channels: &[Channel]) -> Option<Leave> {
        let ctx = ui.ctx().clone();
        for event in player.happened() {
            match event {
                // The server going away looks like an end, too.
                Happened::Ended if self.duration > 0.0 && self.position < (self.duration - 60.0).min(self.duration * 0.9) => {
                    self.post.send(News::Toast("Связь с сервером прервалась".into()));
                    self.save(true);
                    return Some(Leave::Home);
                }
                Happened::Ended => self.finish(),
                Happened::Failed(error) => {
                    self.post.send(News::Toast(format!("Не получилось включить: {error}")));
                    return Some(Leave::Home);
                }
            }
        }
        if let Some(position) = player.position {
            self.position = position;
        }
        if let Some(duration) = player.duration.filter(|d| *d > 0.0) {
            self.duration = duration;
        }
        if !self.started && player.playing() {
            self.started = true;
            self.wake();
            self.save(false);
        }
        if self.started && !player.paused && self.saved.elapsed() > Duration::from_secs(10) {
            self.save(false);
        }

        let area = ui.max_rect();
        ui.painter().rect_filled(area, 0.0, Color32::BLACK);
        let whole = Rect::from_min_max(pos2(0.0, 0.0), pos2(1.0, 1.0));
        // mpv starts only when somebody draws its pictures, so it draws under the snow, too.
        let pixels = area.size() * ctx.pixels_per_point();
        if let Some(texture) = player.picture(frame, [pixels.x.round() as i32, pixels.y.round() as i32]) {
            ui.painter().image(texture, area, whole, Color32::WHITE);
        }
        if !self.started {
            self.frame += 1;
            self.snow.set(look::snow(self.channel.color, self.frame), NEAREST);
            ui.painter().image(self.snow.id(), area, whole, Color32::WHITE);
            ctx.request_repaint_after(Duration::from_millis(60));
        }

        let screen = ui.interact(area, egui::Id::unique("film"), Sense::click());
        if ui.input(|i| i.pointer.delta() != egui::Vec2::ZERO || i.pointer.any_down()) {
            self.wake();
        }
        if screen.double_clicked() {
            toggle_fullscreen(&ctx);
        }
        if screen.clicked() {
            self.pause(player);
        }
        let leave = self.keys(&ctx, player, channels);

        let paused = player.paused;
        let visible = paused || !self.started || self.awake.elapsed() < PLATE;
        let mut wish = None;
        if visible && self.drum.is_none() {
            wish = self.plate(ui, area, player, paused);
        }
        ctx.set_cursor_icon(if visible { egui::CursorIcon::Default } else { egui::CursorIcon::None });
        self.draw_drum(ui, area, channels);
        self.draw_corner(ui, area);
        ctx.request_repaint_after(Duration::from_millis(250));
        leave.or(wish).or_else(|| self.drum_choice(channels))
    }

    fn pause(&mut self, player: &mut Player) {
        if self.started {
            player.pause(!player.paused);
            self.wake();
            self.save(false);
        }
    }

    fn hint(&mut self, text: String) {
        self.hint = Some((text, Instant::now()));
    }

    fn keys(&mut self, ctx: &egui::Context, player: &mut Player, channels: &[Channel]) -> Option<Leave> {
        let events = ctx.input(|i| i.events.clone());
        for event in events {
            match event {
                egui::Event::Key { key, pressed: true, .. } => match key {
                    Key::Escape if self.drum.take().is_some() => {}
                    Key::Escape if ctx.input(|i| i.viewport().fullscreen == Some(true)) => toggle_fullscreen(ctx),
                    Key::Escape | Key::Backspace => return Some(Leave::Home),
                    Key::ArrowUp | Key::PageUp => self.turn(-1, channels),
                    Key::ArrowDown | Key::PageDown => self.turn(1, channels),
                    Key::ArrowLeft => self.jump(player, -10.0),
                    Key::ArrowRight => self.jump(player, 10.0),
                    Key::Enter if self.drum.is_some() => return self.zap(channels),
                    Key::Enter | Key::Space => self.pause(player),
                    Key::F | Key::F11 => toggle_fullscreen(ctx),
                    Key::A => self.next_audio(player),
                    Key::S => self.next_subtitles(player),
                    Key::Plus | Key::Equals => self.volume(player, 5),
                    Key::Minus => self.volume(player, -5),
                    _ => {
                        if let Some(digit) = key.name().parse::<u8>().ok().filter(|d| *d < 10) {
                            let typed = self.typed.take().map_or(String::new(), |(typed, _)| typed);
                            self.typed = Some((format!("{typed}{digit}"), Instant::now()));
                        }
                    }
                },
                egui::Event::MouseWheel { delta, .. } if delta.y != 0.0 => self.volume(player, if delta.y > 0.0 { 5 } else { -5 }),
                _ => {}
            }
        }
        let highest = channels.iter().map(|c| c.number).max().unwrap_or(0);
        if let Some((typed, since)) = &self.typed {
            let number: u32 = typed.parse().unwrap_or(0);
            let patience = if number * 10 > highest { 350 } else { 1300 };
            if since.elapsed() > Duration::from_millis(patience) {
                self.typed = None;
                match channels.iter().find(|c| c.number == number) {
                    Some(channel) if channel.id != self.channel.id => return Some(Leave::To(channel.clone())),
                    Some(_) => self.wake(),
                    None => self.hint(format!("Канала {number} нет")),
                }
            }
        }
        None
    }

    fn jump(&mut self, player: &Player, seconds: f64) {
        if self.started {
            player.seek(seconds, "relative");
            self.wake();
        }
    }

    fn volume(&mut self, player: &Player, step: i64) {
        let volume = player.volume(step);
        self.hint(format!("Громкость {volume}%"));
    }

    fn next_audio(&mut self, player: &Player) {
        if let Some((track, name)) = player.next_audio() {
            self.hint(format!("Звук: {name}"));
            self.channel.audio = track;
            let id = self.channel.id.clone();
            self.post.run(&self.api, move |api| api.choose_audio(&id, track).map(|_| None));
        }
    }

    fn next_subtitles(&mut self, player: &Player) {
        let name = player.next_subtitles();
        self.hint(format!("Субтитры: {name}"));
    }

    // --- Drum of channels ---

    fn turn(&mut self, step: isize, channels: &[Channel]) {
        if channels.is_empty() {
            return;
        }
        let current = || channels.iter().position(|c| c.id == self.channel.id).unwrap_or(0);
        let chosen = self.drum.map_or_else(current, |(chosen, _)| chosen) as isize + step;
        self.drum = Some((chosen.rem_euclid(channels.len() as isize) as usize, Instant::now()));
    }

    fn zap(&mut self, channels: &[Channel]) -> Option<Leave> {
        let (chosen, _) = self.drum.take()?;
        self.wake();
        channels.get(chosen).filter(|c| c.id != self.channel.id).map(|c| Leave::To(c.clone()))
    }

    fn drum_choice(&mut self, channels: &[Channel]) -> Option<Leave> {
        self.drum.filter(|(_, since)| since.elapsed() > Duration::from_millis(900)).and_then(|_| self.zap(channels))
    }

    fn draw_drum(&self, ui: &Ui, area: Rect, channels: &[Channel]) {
        let Some((chosen, _)) = self.drum else { return };
        let painter = ui.painter();
        const ROW: f32 = 84.0;
        let width = 460.0_f32.min(area.width());
        painter.rect_filled(Rect::from_min_size(area.min, vec2(width, area.height())), 0.0, INK.gamma_multiply(0.94));
        for (i, channel) in channels.iter().enumerate() {
            let top = area.center().y - ROW / 2.0 + (i as f32 - chosen as f32) * ROW;
            if top > area.bottom() || top + ROW < area.top() {
                continue;
            }
            let on = i == chosen;
            let row = Rect::from_min_size(pos2(area.left(), top), vec2(if on { width + 60.0 } else { width }, ROW));
            let color = BARS[channel.color % 6];
            if on {
                painter.rect_filled(row, 0.0, color);
            }
            let (title, meta, digits) = if on { (INK, INK, INK) } else { (CREAM, DIM, color) };
            let size = if on { 40.0 } else { 28.0 };
            painter.text(pos2(row.left() + 36.0, row.center().y), Align2::LEFT_CENTER, channel.number, look::display(size), digits);
            look::line(painter, pos2(row.left() + 116.0, top + 18.0), &channel.title, look::strong(18.0), title, width - 130.0);
            look::line(painter, pos2(row.left() + 116.0, top + 44.0), &about(channel), look::text(14.0), meta, width - 130.0);
        }
    }

    // --- What is on ---

    fn plate(&mut self, ui: &mut Ui, area: Rect, player: &mut Player, paused: bool) -> Option<Leave> {
        let color = BARS[self.channel.color % 6];
        let shade = Rect::from_min_max(pos2(area.left(), area.bottom() - 230.0), area.max);
        let mut mesh = egui::Mesh::default();
        for (corner, alpha) in [
            (shade.left_top(), 0.0),
            (shade.right_top(), 0.0),
            (shade.left_top() + vec2(0.0, 90.0), 0.84),
            (shade.right_top() + vec2(0.0, 90.0), 0.84),
            (shade.left_bottom(), 0.96),
            (shade.right_bottom(), 0.96),
        ] {
            mesh.colored_vertex(corner, INK.gamma_multiply(alpha));
        }
        for [a, b, c] in [[0, 1, 2], [1, 2, 3], [2, 3, 4], [3, 4, 5]] {
            mesh.add_triangle(a, b, c);
        }
        ui.painter().add(mesh);

        let block = Rect::from_min_size(pos2(area.left() + 32.0, area.bottom() - 144.0), vec2(112.0, 112.0));
        look::number(ui.painter(), block, self.channel.number, self.channel.color, 58.0);
        let left = block.right() + 24.0;
        let right = area.right() - 32.0;
        look::line(ui.painter(), pos2(left, block.top() - 4.0), &self.channel.title, look::display(24.0), CREAM, right - left - 130.0);
        let meta = Channel { duration: 0.0, ..self.channel.clone() };
        look::line(ui.painter(), pos2(left, block.top() + 30.0), &about(&meta), look::text(15.0), DIM, right - left - 130.0);
        let now = if paused { "Пауза".to_string() } else { Local::now().format("%H:%M").to_string() };
        ui.painter().text(pos2(right, block.top()), Align2::RIGHT_TOP, now, look::strong(17.0), CREAM);

        let bar = Rect::from_min_max(pos2(left, block.top() + 60.0), pos2(right, block.top() + 68.0));
        let share = if self.duration > 0.0 { self.position / self.duration } else { 0.0 };
        look::progress(ui.painter(), bar, share, color, CREAM.gamma_multiply(0.24));
        let grip = ui.interact(bar.expand2(vec2(0.0, 10.0)), egui::Id::unique("seek"), Sense::click_and_drag());
        if let Some(point) = grip.interact_pointer_pos().filter(|_| self.started && (grip.clicked() || grip.drag_stopped())) {
            player.seek(((point.x - bar.left()) / bar.width()).clamp(0.0, 1.0) as f64 * self.duration, "absolute");
        }
        if let Some(point) = grip.hover_pos().filter(|_| self.duration > 0.0) {
            let at = ((point.x - bar.left()) / bar.width()).clamp(0.0, 1.0) as f64 * self.duration;
            ui.painter().text(pos2(point.x, bar.top() - 6.0), Align2::CENTER_BOTTOM, look::clock(at), look::strong(14.0), color);
        }

        let row = block.top() + 78.0;
        let times = format!("{} / {}", look::clock(self.position), look::clock(self.duration));
        let mut x = look::line(ui.painter(), pos2(left, row + 7.0), &times, look::text(15.0), CREAM, 220.0).right() + 16.0;
        let mut leave = None;
        let labels = ["К каналам", "−10 с", if paused { "Смотреть" } else { "Пауза" }, "+10 с", "Звук", "Субтитры", "Весь экран"];
        for (i, label) in labels.into_iter().enumerate() {
            let galley = ui.painter().layout_no_wrap(label.into(), look::strong(15.0), CREAM);
            let button = Rect::from_min_size(pos2(x, row), galley.size() + vec2(20.0, 14.0));
            if button.right() > right {
                break;
            }
            let answer = ui.interact(button, egui::Id::unique(("control", i)), Sense::click());
            if answer.hovered() {
                ui.painter().rect_filled(button, 4.0, CREAM.gamma_multiply(0.16));
            }
            ui.painter().galley(button.min + vec2(10.0, 7.0), galley, CREAM);
            if answer.clicked() {
                match i {
                    0 => leave = Some(Leave::Home),
                    1 => self.jump(player, -10.0),
                    2 => self.pause(player),
                    3 => self.jump(player, 10.0),
                    4 => self.next_audio(player),
                    5 => self.next_subtitles(player),
                    _ => toggle_fullscreen(ui.ctx()),
                }
            }
            x = button.right() + 4.0;
        }
        if !paused && self.duration > 0.0 {
            let ends = Local::now() + TimeDelta::seconds((self.duration - self.position).max(0.0) as i64);
            let text = format!("закончится в {}", ends.format("%H:%M"));
            if x + 170.0 < right {
                ui.painter().text(pos2(right, row + 7.0), Align2::RIGHT_TOP, text, look::text(15.0), DIM);
            }
        }
        leave
    }

    /// Typed digits and short messages.
    fn draw_corner(&mut self, ui: &Ui, area: Rect) {
        let corner = area.right_top() + vec2(-32.0, 28.0);
        if let Some((typed, _)) = &self.typed {
            let galley = ui.painter().layout_no_wrap(typed.clone(), look::display(72.0), INK);
            let rect = Rect::from_min_size(corner - vec2(galley.size().x + 48.0, 0.0), galley.size() + vec2(48.0, 16.0));
            ui.painter().rect_filled(rect, 0.0, CREAM);
            ui.painter().galley(rect.min + vec2(24.0, 8.0), galley, INK);
            return;
        }
        self.hint.take_if(|(_, since)| since.elapsed() > Duration::from_secs(2));
        if let Some((text, _)) = &self.hint {
            let galley = ui.painter().layout_no_wrap(text.clone(), look::strong(17.0), INK);
            let rect = Rect::from_min_size(corner - vec2(galley.size().x + 36.0, 0.0), galley.size() + vec2(36.0, 24.0));
            ui.painter().rect_filled(rect, 0.0, CREAM);
            ui.painter().galley(rect.min + vec2(18.0, 12.0), galley, INK);
        }
    }
}

fn toggle_fullscreen(ctx: &egui::Context) {
    let on = ctx.input(|i| i.viewport().fullscreen == Some(true));
    ctx.send_viewport_cmd(egui::ViewportCommand::Fullscreen(!on));
}
