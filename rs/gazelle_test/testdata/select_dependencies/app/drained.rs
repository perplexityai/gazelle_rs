pub fn run() {
    #[cfg(target_os = "macos")]
    apple::apple();
}
