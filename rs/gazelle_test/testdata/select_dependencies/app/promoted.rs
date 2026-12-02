pub fn run() {
    common::common();
    #[cfg(target_os = "macos")]
    apple::apple();
}
