//! Finds libmpv. Linking normally needs the bulky `libmpv-dev`; this makes the
//! small runtime package `libmpv2` enough.
use std::{env, fs, os::unix::fs::symlink, path::PathBuf};

fn main() {
    println!("cargo:rerun-if-changed=build.rs");
    println!("cargo:rerun-if-env-changed=MPV_LIB_DIR");
    let out = PathBuf::from(env::var("OUT_DIR").unwrap());
    let usual = ["/usr/local/lib", "/usr/lib/x86_64-linux-gnu", "/usr/lib/aarch64-linux-gnu", "/usr/lib64", "/usr/lib"];
    let dirs = env::var("MPV_LIB_DIR").into_iter().chain(usual.map(String::from));
    for dir in dirs {
        for name in ["libmpv.so", "libmpv.so.2"] {
            let library = PathBuf::from(&dir).join(name);
            if library.exists() {
                let link = out.join("libmpv.so");
                let _ = fs::remove_file(&link);
                symlink(library, link).expect("cannot link libmpv");
                println!("cargo:rustc-link-search=native={}", out.display());
                return;
            }
        }
    }
    panic!("libmpv is not installed. Run: sudo apt install libmpv2");
}
