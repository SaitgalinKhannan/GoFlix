//! The test card: a channel is a colour and a big number, as on the TV and the phone.
use egui::{
    Align2, Color32, CornerRadius, FontData, FontDefinitions, FontFamily, FontId, Margin, Painter, Pos2, Rect, Response,
    RichText, Stroke, Ui, pos2,
    text::{LayoutJob, TextFormat, TextWrapping},
    vec2,
};

pub const INK: Color32 = Color32::from_rgb(0x15, 0x13, 0x0f);
pub const PANEL: Color32 = Color32::from_rgb(0x21, 0x1e, 0x18);
pub const LINE: Color32 = Color32::from_rgb(0x3a, 0x35, 0x2b);
pub const CREAM: Color32 = Color32::from_rgb(0xf3, 0xec, 0xdd);
pub const DIM: Color32 = Color32::from_rgb(0xb3, 0xa9, 0x95);
pub const BARS: [Color32; 6] = [
    Color32::from_rgb(0xf2, 0xc8, 0x3f),
    Color32::from_rgb(0x5b, 0xc4, 0xcd),
    Color32::from_rgb(0x84, 0xc9, 0x6a),
    Color32::from_rgb(0xe3, 0x85, 0xb8),
    Color32::from_rgb(0xf2, 0x74, 0x5c),
    Color32::from_rgb(0x85, 0xa3, 0xf5),
];

pub fn text(size: f32) -> FontId {
    FontId::new(size, FontFamily::Proportional)
}
pub fn strong(size: f32) -> FontId {
    FontId::new(size, FontFamily::Name("strong".into()))
}
pub fn display(size: f32) -> FontId {
    FontId::new(size, FontFamily::Name("display".into()))
}

pub fn dress(ctx: &egui::Context) {
    let mut fonts = FontDefinitions::empty();
    macro_rules! family {
        ($name:literal, $family:expr) => {
            for (part, bytes) in [
                (concat!($name, "-latin"), &include_bytes!(concat!("../fonts/", $name, "-latin.ttf"))[..]),
                (concat!($name, "-cyrillic"), &include_bytes!(concat!("../fonts/", $name, "-cyrillic.ttf"))[..]),
            ] {
                fonts.font_data.insert(part.into(), FontData::from_static(bytes).into());
                fonts.families.entry($family).or_default().push(part.into());
            }
        };
    }
    family!("text", FontFamily::Proportional);
    family!("strong", FontFamily::Name("strong".into()));
    family!("display", FontFamily::Name("display".into()));
    fonts.families.insert(FontFamily::Monospace, fonts.families[&FontFamily::Proportional].clone());
    ctx.set_fonts(fonts);

    ctx.set_theme(egui::Theme::Dark);
    ctx.global_style_mut(|style| {
        for font in style.text_styles.values_mut() {
            *font = text(16.0);
        }
        style.interaction.selectable_labels = false;
        style.spacing.item_spacing = vec2(8.0, 8.0);
        style.spacing.button_padding = vec2(20.0, 12.0);
        let v = &mut style.visuals;
        v.override_text_color = Some(CREAM);
        v.panel_fill = INK;
        v.window_fill = PANEL;
        v.window_stroke = Stroke::NONE;
        v.extreme_bg_color = PANEL;
        v.selection.bg_fill = BARS[0].gamma_multiply(0.45);
        v.selection.stroke = Stroke::new(2.0, BARS[0]);
        for w in [&mut v.widgets.inactive, &mut v.widgets.hovered, &mut v.widgets.active, &mut v.widgets.open] {
            w.corner_radius = CornerRadius::same(5);
            w.expansion = 0.0;
            w.bg_stroke = Stroke::new(1.0, LINE);
        }
        v.widgets.hovered.bg_stroke = Stroke::new(1.0, DIM);
    });
}

/// One line of text cut to `width`; returns the space it took.
pub fn line(painter: &Painter, at: Pos2, value: &str, font: FontId, color: Color32, width: f32) -> Rect {
    let mut job = LayoutJob::single_section(value.into(), TextFormat::simple(font, color));
    job.wrap = TextWrapping::truncate_at_width(width);
    let galley = painter.layout_job(job);
    let rect = Rect::from_min_size(at, galley.size());
    painter.galley(at, galley, color);
    rect
}

pub fn bars(painter: &Painter, rect: Rect) {
    let width = rect.width() / 6.0;
    for (i, color) in BARS.iter().enumerate() {
        let left = rect.left() + width * i as f32;
        painter.rect_filled(Rect::from_min_max(pos2(left, rect.top()), pos2(left + width, rect.bottom())), 0.0, *color);
    }
}

pub fn progress(painter: &Painter, rect: Rect, share: f64, color: Color32, back: Color32) {
    painter.rect_filled(rect, 0.0, back);
    let mut done = rect;
    done.set_width(rect.width() * share.clamp(0.0, 1.0) as f32);
    painter.rect_filled(done, 0.0, color);
}

pub fn main_button(ui: &mut Ui, label: &str) -> Response {
    let label = RichText::new(label).font(strong(16.0)).color(INK);
    ui.add(egui::Button::new(label).fill(BARS[0]).stroke(Stroke::NONE).min_size(vec2(0.0, 46.0)))
}

pub fn button(ui: &mut Ui, label: &str) -> Response {
    ui.add(egui::Button::new(RichText::new(label).font(strong(16.0))).fill(PANEL).min_size(vec2(0.0, 46.0)))
}

pub fn quiet_button(ui: &mut Ui, label: &str) -> Response {
    ui.add(egui::Button::new(RichText::new(label).font(text(15.0)).color(DIM)).fill(Color32::TRANSPARENT).stroke(Stroke::NONE))
}

pub fn field(ui: &mut Ui, value: &mut String, hint: &str, width: f32, password: bool) -> Response {
    let hint = RichText::new(hint).color(DIM);
    let edit = egui::TextEdit::singleline(value).hint_text(hint).password(password).margin(Margin::symmetric(16, 13));
    ui.add(edit.desired_width(width))
}

/// A number on a block of the channel's colour.
pub fn number(painter: &Painter, rect: Rect, number: u32, color: usize, size: f32) {
    painter.rect_filled(rect, 0.0, BARS[color % 6]);
    painter.text(rect.center(), Align2::CENTER_CENTER, number, display(size), INK);
}

/// TV noise of the channel's colour.
pub fn snow(color: usize, seed: u32) -> egui::ColorImage {
    let [r, g, b, _] = BARS[color % 6].to_array();
    let mut state = seed.wrapping_mul(2_654_435_761) | 1;
    let pixels = (0..240 * 135)
        .map(|_| {
            state ^= state << 13;
            state ^= state >> 17;
            state ^= state << 5;
            let light = (state >> 24) as f32 / 255.0;
            let light = if light > 0.8 { 0.85 } else { 0.38 * (1.0 - light) };
            let mix = |ink: u8, bar: u8| (ink as f32 + (bar as f32 - ink as f32) * light) as u8;
            Color32::from_rgb(mix(0x15, r), mix(0x13, g), mix(0x0f, b))
        })
        .collect();
    egui::ColorImage::new([240, 135], pixels)
}

// --- Words and numbers --------------------------------------------------------

fn decimal(value: f64) -> String {
    let digits = if value >= 100.0 || value.fract() < 0.05 { 0 } else { 1 };
    format!("{value:.digits$}").replace('.', ",")
}

pub fn bytes(value: f64) -> String {
    let units = ["Б", "КБ", "МБ", "ГБ", "ТБ"];
    let mut value = value.max(0.0);
    let mut unit = 0;
    while value >= 1024.0 && unit < units.len() - 1 {
        value /= 1024.0;
        unit += 1;
    }
    format!("{}\u{a0}{}", decimal(value), units[unit])
}

pub fn clock(seconds: f64) -> String {
    let s = seconds.max(0.0) as u64;
    format!("{}:{:02}:{:02}", s / 3600, s / 60 % 60, s % 60)
}

pub fn span(seconds: f64) -> String {
    let minutes = (seconds / 60.0).ceil().max(0.0) as u64;
    match (minutes / 60, minutes % 60) {
        (0, m) => format!("{m}\u{a0}мин"),
        (h, 0) => format!("{h}\u{a0}ч"),
        (h, m) => format!("{h}\u{a0}ч {m}\u{a0}мин"),
    }
}

pub fn joined(parts: &[String]) -> String {
    parts.iter().filter(|part| !part.is_empty()).cloned().collect::<Vec<_>>().join(" · ")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn people_read_numbers() {
        assert_eq!(bytes(0.0), "0\u{a0}Б");
        assert_eq!(bytes(1_572_864.0), "1,5\u{a0}МБ");
        assert_eq!(bytes(68_934_746_112.0), "64,2\u{a0}ГБ");
        assert_eq!(clock(3725.9), "1:02:05");
        assert_eq!(span(3600.0), "1\u{a0}ч");
        assert_eq!(span(4300.0), "1\u{a0}ч 12\u{a0}мин");
        assert_eq!(joined(&["1995".into(), String::new(), "4K".into()]), "1995 · 4K");
    }
}
