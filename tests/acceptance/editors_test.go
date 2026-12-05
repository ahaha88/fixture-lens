package acceptance_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func findExecutable(t *testing.T, name string, fallbacks ...string) string {
	t.Helper()
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, fb := range fallbacks {
		if fb == "" {
			continue
		}
		if info, err := os.Stat(fb); err == nil && !info.IsDir() {
			return fb
		}
	}
	t.Fatalf("required build tool %q not found in PATH or fallbacks %v", name, fallbacks)
	return ""
}

func envWithPrependPath(dir string) []string {
	env := os.Environ()
	updated := false
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + dir + string(os.PathListSeparator) + strings.TrimPrefix(kv, "PATH=")
			updated = true
			break
		}
	}
	if !updated {
		env = append(env, "PATH="+dir)
	}
	return env
}

// TestSCEN012_EditorExtensionsManifestAndBuild verifies SCEN-012 (AC-007, REQ-009):
// Both editors/vscode (TypeScript) and editors/zed (Rust/Wasm) provide valid manifests and
// fixture-lens-lsp Go launch wiring, and pass their respective builds (bun run build / cargo build --target wasm32-wasip1).
func TestSCEN012_EditorExtensionsManifestAndBuild(t *testing.T) {
	root := repoRoot(t)

	// --- 1. VS Code Extension (editors/vscode) ---
	t.Run("vscode", func(t *testing.T) {
		vscodeDir := filepath.Join(root, "editors", "vscode")
		pkgPath := filepath.Join(vscodeDir, "package.json")
		rawPkg, err := os.ReadFile(pkgPath)
		if err != nil {
			t.Fatalf("missing VS Code extension manifest %s: %v", pkgPath, err)
		}

		var pkg struct {
			Name             string            `json:"name"`
			Version          string            `json:"version"`
			Main             string            `json:"main"`
			Engines          map[string]string `json:"engines"`
			ActivationEvents []string          `json:"activationEvents"`
			Scripts          map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(rawPkg, &pkg); err != nil {
			t.Fatalf("invalid editors/vscode/package.json: %v", err)
		}
		if pkg.Name == "" || pkg.Version == "" || pkg.Main == "" {
			t.Errorf("package.json must declare non-empty name, version, main (got name=%q version=%q main=%q)", pkg.Name, pkg.Version, pkg.Main)
		}
		if pkg.Engines["vscode"] == "" {
			t.Errorf("package.json must declare engines.vscode")
		}
		if pkg.Scripts["build"] == "" {
			t.Errorf("package.json must declare scripts.build")
		}

		hasGoActivation := false
		for _, ev := range pkg.ActivationEvents {
			if ev == "onLanguage:go" || strings.Contains(ev, "go") {
				hasGoActivation = true
				break
			}
		}
		if !hasGoActivation {
			t.Errorf("package.json activationEvents must activate on Go (e.g. 'onLanguage:go'), got %v", pkg.ActivationEvents)
		}

		// Verify TypeScript sources reference fixture-lens-lsp and Go document selector
		srcDir := filepath.Join(vscodeDir, "src")
		foundLSPBin := false
		foundGoLang := false
		err = filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".ts") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			txt := string(data)
			if strings.Contains(txt, "fixture-lens-lsp") {
				foundLSPBin = true
			}
			if strings.Contains(txt, `"go"`) || strings.Contains(txt, `'go'`) {
				foundGoLang = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("failed to scan editors/vscode/src: %v", err)
		}
		if !foundLSPBin {
			t.Errorf("editors/vscode/src must reference 'fixture-lens-lsp'")
		}
		if !foundGoLang {
			t.Errorf("editors/vscode/src must configure Go language selector ('go')")
		}

		// Run `bun run build`
		bunBin := findExecutable(t, "bun", filepath.Join(os.Getenv("HOME"), ".bun", "bin", "bun"))
		cmd := exec.Command(bunBin, "run", "build")
		cmd.Dir = vscodeDir
		cmd.Env = envWithPrependPath(filepath.Dir(bunBin))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("VS Code extension build (bun run build) failed: %v\n%s", err, string(out))
		}

		// Verify built entry point declared by package.json `main` exists
		mainOut := filepath.Join(vscodeDir, filepath.FromSlash(pkg.Main))
		if info, err := os.Stat(mainOut); err != nil || info.IsDir() || info.Size() == 0 {
			t.Errorf("VS Code build output %s missing or empty after build: err=%v", mainOut, err)
		}
	})

	// --- 2. Zed Extension (editors/zed) ---
	t.Run("zed", func(t *testing.T) {
		zedDir := filepath.Join(root, "editors", "zed")

		extTomlPath := filepath.Join(zedDir, "extension.toml")
		extTomlBytes, err := os.ReadFile(extTomlPath)
		if err != nil {
			t.Fatalf("missing Zed extension manifest %s: %v", extTomlPath, err)
		}
		extToml := string(extTomlBytes)
		for _, req := range []string{"id", "name", "version", "schema_version", "[language_servers.", `"Go"`} {
			if !strings.Contains(extToml, req) {
				t.Errorf("editors/zed/extension.toml missing required field/section %q:\n%s", req, extToml)
			}
		}

		cargoTomlPath := filepath.Join(zedDir, "Cargo.toml")
		cargoTomlBytes, err := os.ReadFile(cargoTomlPath)
		if err != nil {
			t.Fatalf("missing Zed Cargo.toml %s: %v", cargoTomlPath, err)
		}
		cargoToml := string(cargoTomlBytes)
		if !strings.Contains(cargoToml, "zed_extension_api") {
			t.Errorf("editors/zed/Cargo.toml must depend on zed_extension_api:\n%s", cargoToml)
		}
		if !strings.Contains(cargoToml, "cdylib") {
			t.Errorf("editors/zed/Cargo.toml must declare crate-type = [\"cdylib\"]:\n%s", cargoToml)
		}

		libRsPath := filepath.Join(zedDir, "src", "lib.rs")
		libRsBytes, err := os.ReadFile(libRsPath)
		if err != nil {
			t.Fatalf("missing Zed extension source %s: %v", libRsPath, err)
		}
		libRs := string(libRsBytes)
		if !strings.Contains(libRs, "fixture-lens-lsp") {
			t.Errorf("editors/zed/src/lib.rs must launch 'fixture-lens-lsp'")
		}
		if !strings.Contains(libRs, "language_server_command") {
			t.Errorf("editors/zed/src/lib.rs must implement language_server_command")
		}

		// Run `cargo build --target wasm32-wasip1`
		cargoBin := findExecutable(t, "cargo", "/opt/homebrew/opt/rustup/bin/cargo")
		cmd := exec.Command(cargoBin, "build", "--target", "wasm32-wasip1")
		cmd.Dir = zedDir
		cmd.Env = envWithPrependPath(filepath.Dir(cargoBin))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Zed extension build (cargo build --target wasm32-wasip1) failed: %v\n%s", err, string(out))
		}

		// Verify a .wasm artifact was emitted under target/wasm32-wasip1/debug/
		wasmDir := filepath.Join(zedDir, "target", "wasm32-wasip1", "debug")
		entries, err := os.ReadDir(wasmDir)
		if err != nil {
			t.Fatalf("failed to read Zed wasm output dir %s: %v", wasmDir, err)
		}
		foundWasm := false
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".wasm") {
				foundWasm = true
				break
			}
		}
		if !foundWasm {
			t.Errorf("no .wasm artifact produced under %s", wasmDir)
		}
	})
}
