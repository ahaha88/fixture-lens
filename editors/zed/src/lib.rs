use zed_extension_api::{self as zed, LanguageServerId, Result};

struct FixtureLensExtension;

impl zed::Extension for FixtureLensExtension {
    fn new() -> Self {
        Self
    }

    fn language_server_command(
        &mut self,
        _language_server_id: &LanguageServerId,
        worktree: &zed::Worktree,
    ) -> Result<zed::Command> {
        let binary_path = worktree.which("fixture-lens-lsp").ok_or_else(|| {
            "fixture-lens-lsp binary not found in PATH; install via `go install ./cmd/fixture-lens-lsp`"
                .to_string()
        })?;

        Ok(zed::Command {
            command: binary_path,
            args: Vec::new(),
            env: worktree.shell_env(),
        })
    }
}

zed::register_extension!(FixtureLensExtension);
