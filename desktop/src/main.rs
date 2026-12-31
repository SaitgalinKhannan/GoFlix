//! GoFlix for the desktop: films as TV channels, played by mpv.
mod api;
mod app;
mod look;
mod player;
mod settings;
mod watch;

fn main() -> eframe::Result {
    // Magnet links and .torrent files opened from other programs.
    let sources = std::env::args().skip(1).collect();
    let icon = eframe::icon_data::from_png_bytes(include_bytes!("../icon.png")).expect("bad icon");
    let options = eframe::NativeOptions {
        renderer: eframe::Renderer::Glow,
        viewport: egui::ViewportBuilder::default()
            .with_app_id("goflix")
            .with_title("GoFlix")
            .with_icon(icon)
            .with_inner_size([1240.0, 800.0])
            .with_min_inner_size([640.0, 420.0]),
        ..Default::default()
    };
    eframe::run_native("goflix", options, Box::new(|cc| Ok(Box::new(app::App::new(cc, sources)?))))
}
