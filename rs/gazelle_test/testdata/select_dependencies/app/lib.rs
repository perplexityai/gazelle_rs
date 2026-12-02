pub fn run() {
    common::common();
    #[cfg(target_os = "macos")]
    apple::apple();
    #[cfg(target_os = "linux")]
    linux::linux();
}
