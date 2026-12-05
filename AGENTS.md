# fixture-lens Agent Guidelines

本リポジトリは **SDD × TDD ワークフロー（`sdd-tdd-kit`）** で管理されています。設定の正本は `.agents/sdd-tdd.json`、仕様・UI・受入シナリオの正本は `docs/sdd/` にあります。

## プロジェクト概要
- **コア**: Go 製単体 LSP サーバー（`fixture-lens-lsp`）— `go/ast` で `*_test.go` を解析し、`go-testfixtures/testfixtures` の YAML フィクスチャを索引化
- **VS Code 拡張**: TypeScript（LSP クライアント ＋ Phase 2 Webview サイドパネル）
- **Zed 拡張**: Rust / Wasm（`zed_extension_api` ＋ Phase 2 ローカル HTTP ビューア導線）

## SDD × TDD 設定
- 設定ファイル: `.agents/sdd-tdd.json`（Git 管理対象）
- 実行状態ファイル: `.agents/sdd-state.json`（`.gitignore` 対象）
- モード: `full`（Gate 1: Spec → Gate 2: ローカル HTML プロトタイプ / UI Contract → Gate 3: Scenarios → 自律 TDD）
- Gate 2 はローカル HTML プロトタイプ（`docs/sdd/prototype/index.html`）で完結（Figma MCP 書き出しなし、`cost_sensitive: false`）

## 主要コマンド（Go コア）
- ビルド: `go build ./...`
- 単体テスト: `go test ./...`
- 受入テスト（Gate 3 保護対象）: `go test -v ./tests/acceptance/...`
- 静的解析: `go vet ./...`

> Phase 3 以降で VS Code 拡張（TypeScript / Bun）や Zed 拡張（Rust / Cargo）を追加する際は、ここおよび `.agents/sdd-tdd.json` に該当コマンドを追記すること。

## 保護対象（Gate 3 ロック後）
- `docs/sdd/scenarios.md`
- `tests/acceptance/`

Gate 3 承認後に上記ファイルの期待値を弱めたり削除したりしてはなりません。仕様矛盾が見つかった場合は人間へエスカレーションしてください。
