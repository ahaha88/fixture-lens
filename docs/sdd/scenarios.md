---
schema_version: 1
doc_type: scenarios
project: "fixture-lens"
status: "approved"
updated_at: "2026-12-05"
---

# Acceptance Scenarios (Gate 3): fixture-lens（Phase 1 MVP）

> [!summary] TL;DR
> - 人間がレビューする対象は本ファイルの **ユーザー観測可能な受入シナリオ（Given / When / Then）** のみです。単体・結合テストは AI が自律生成します。
> - Phase 1 MVP の全受入基準（`AC-001`〜`AC-007`）と UI 状態（`UI-001`〜`UI-005`）を、自動検証 12 件（`SCEN-001`〜`SCEN-012`）＋実機スモーク 2 件（`SCEN-013`〜`SCEN-014`）で網羅します。

---

## 1. 自動受入シナリオ（`automated-mock-boundary`）

CLI（`fixture-lens`）・LSP JSON-RPC（`fixture-lens-lsp` over stdio）・拡張構成/ビルドをモック境界上で自動検証します。

| ID | 紐づくAC / UI | 実行境界 | Given（前提） | When（操作） | Then（期待結果） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `SCEN-001` | `AC-001` (`REQ-001`, `REQ-002`, `REQ-008`) | `automated-mock-boundary` | `testfixtures` の `Directory` / `Files` / `Paths` / `FilesMultiTables`（インポートエイリアス含む）および `.fixture-lens.yaml` の `custom_loaders` を使う `*_test.go` と対応 YAML がある | `fixture-lens list-fixtures --file <test>` を Markdown および JSON 形式で実行する | 全対象テーブル名・YAML パス・正確なレコード件数が出力され、単一テーブル形式と `FilesMultiTables` 形式の双方が正しく集計される |
| `SCEN-002` | `AC-001` (`REQ-001`, `REQ-002`, `REQ-008`) | `automated-mock-boundary` | 同一 Go モジュール内別パッケージのヘルパー関数（引数なしハードコードパスを持つ `testutil.SetupBaseFixtures(t, db)` や多段ヘルパー）を呼び出す `*_test.go` がある | `fixture-lens list-fixtures --file <test>` を実行する | モジュール内ヘルパー経由のフィクスチャが `max_helper_depth` 以内で解決され全テーブル・件数が出力される（標準ライブラリ・外部モジュールは追跡しない） |
| `SCEN-003` | `AC-002`, `UI-001` (`REQ-003`, `REQ-007`) | `automated-mock-boundary` | `hidden_columns` 該当列・`max_rows` 超過行数・特殊文字（`\|`, 改行, `` ` ``, `null`, 64文字超）を含む YAML と、直接パスおよびヘルパー呼び出しを持つ `*_test.go` がある | フィクスチャパス文字列および `testutil.SetupBaseFixtures` 呼び出し位置で LSP `textDocument/hover` を要求する | `hidden_columns` 除外・セル値正規化済み GFM テーブル・総件数が返却され、`max_rows` 超過時は `... (+N more rows)`、ヘルパー経由時は冒頭に解決トレース行が付与される |
| `SCEN-004` | `AC-003`, `UI-002` (`REQ-004`, `REQ-007`, `REQ-008`) | `automated-mock-boundary` | 規約 FK（`scores.user_id` → `users.id`）と `.fixture-lens.yaml` 明示 `relations`（`scores.author_uid` → `users.id`）を持つフィクスチャを読み込むテストに、ID `103`・文字列 `"Alice"`・同スコープ `const`/`var` がある（デフォルト `match_columns: ["*"]`） | `103` や `"Alice"` 上で LSP Hover または `fixture-lens inspect` を実行する | 該当レコード（行番号 `Lxx` 付き）に加え、明示 `relations`（`[explicit (.fixture-lens.yaml)]`）優先→規約（`[convention]`）の順で他テーブル関連レコードが Markdown テーブルで返却される |
| `SCEN-005` | `AC-003`, `UI-002`, `UI-004` (`REQ-004`, `REQ-007`) | `automated-mock-boundary` | 異なるフィクスチャを読む複数テスト関数（`TestA` / `TestB` / サブテスト `t.Run` / `TestMain`）が存在し、さらに `.fixture-lens.yaml` で `match_columns: ["id", "*_id"]` へ絞り込んだケースも用意する | 各テスト内の値リテラル上で LSP Hover / `fixture-lens inspect` を実行する | 所属スコープ（`t.Run` ∪ `TestXxx` ∪ `TestMain`）外のテストが読み込むフィクスチャは一切混入せず、`match_columns` 絞り込み時は対象外カラムのみに存在する `"Alice"` への Hover が `null` を返す |
| `SCEN-006` | `AC-004` (`REQ-005`) | `automated-mock-boundary` | 標準 API・ヘルパー呼び出し・5 テーブル以上を読み込む行・一部破損 YAML をスキップした行・フィクスチャ無関係な通常 Go 行を含む `*_test.go` がある | LSP `textDocument/inlayHint` を要求する | 読み込み行末に `users(5), scores(6)` 形式（`paddingLeft: true`）が返却され、5 テーブル以上は先頭 4 件＋`, +N tables`、一部スキップ時は末尾 ` ⚠` が付き、無関係行・0 件行は空となる |
| `SCEN-007` | `AC-005`, `UI-003` (`REQ-006`) | `automated-mock-boundary` | 単一 YAML（`Files`）・ディレクトリ（`Directory`）・複数テーブル YAML（`FilesMultiTables`）・別パッケージヘルパー呼び出しを含む `*_test.go` がある | 各フィクスチャパス文字列およびヘルパー呼び出し上で LSP `textDocument/definition` を要求する | 単一 YAML は対象ファイル `line: 0`、`Directory`・ヘルパーは配下ファイル群（`[]Location`、パス辞書順）、`FilesMultiTables` は各 `<table_name>:` キーの正確な 0-based 行番号が返却される |
| `SCEN-008` | `AC-005`, `UI-003` (`REQ-006`) | `automated-mock-boundary` | 複数レコードを持つ YAML を読み込むテスト関数内に、単一レコードに一致する値（`103`）と複数レコードに一致する値リテラルがある | 各値リテラル上で LSP `textDocument/definition` を要求する | テストスコープ内で一致した YAML レコード開始行の正確な 0-based 行番号（エディタ 1-based 行と一致）を指す `Location`（複数一致時は `[]Location`）が返却される |
| `SCEN-009` | `AC-006`, `UI-004` (`NFR-004`) | `automated-mock-boundary` | `fmt.Println`・`err != nil`・外部型などフィクスチャ無関係な Go コードを含む `*_test.go` を LSP に開いている | フィクスチャ無関係な位置で LSP `Hover` / `Definition` を要求する | いずれも `null` を返し、Go 向けの診断・補完も一切発行せず `gopls` の動作を妨害しない |
| `SCEN-010` | `AC-006`, `UI-005` (`NFR-002`, `NFR-003`) | `automated-mock-boundary` | ワークスペース/モジュール外を指すパス（例: `../../etc/passwd`）を含む `*_test.go` と通常のフィクスチャ群がある | CLI 実行および該当パス上の LSP `Hover` / `Definition` を要求し、前後で全対象ファイルのハッシュを比較する | 範囲外ファイルは一切読み取られずブロックされ（Hover は境界警告コールアウトのみ返却、Definition は `null`）、全 `*_test.go`・YAML・設定ファイルの SHA-256 ハッシュが前後で完全に不変である |
| `SCEN-011` | `AC-006`, `UI-005` (`NFR-006`) | `automated-mock-boundary` | 構文破損 YAML・Go テンプレート構文（`{{ ... }}`）・構文エラーを含む Go ファイル・相互に循環呼び出しするヘルパー関数と、健全な YAML が混在するテストがある | CLI（`list-fixtures` / `inspect`）および LSP（`Hover` / `InlayHint` / `Definition`）を実行する | プロセスはクラッシュせず不正要素・循環を安全にスキップし、健全な YAML テーブルは継続して表示・一覧出力され、破損ファイルを含む読み込みパス Hover 末尾にスキップ警告コールアウトが付与される |
| `SCEN-012` | `AC-007` (`REQ-009`) | `automated-mock-boundary` | リポジトリ内に VS Code 拡張（`editors/vscode`）および Zed 拡張（`editors/zed`）が配置されている | 各拡張の必須マニフェスト・Go 向け `fixture-lens-lsp` 起動設定の検証およびビルドコマンドを実行する | VS Code（TypeScript）と Zed（Rust/Wasm）双方が `fixture-lens-lsp` を起動する構成を備え、エラーなく構成検証・ビルドを通過する |

---

## 2. 実機スモークシナリオ（`manual-device-smoke`）

自律 TDD 完了後、実機デスクトップエディタ上で `gopls` との並走動作を最終確認します。

| ID | 紐づくAC / UI | 実行境界 | Given（前提） | When（操作） | Then（期待結果） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `SCEN-013` | `AC-007`, `UI-001`〜`UI-004` (`REQ-009`, `NFR-004`) | `manual-device-smoke` | 実機 VS Code で Go 拡張（`gopls`）と `editors/vscode` 拡張を有効化し、サンプル Go プロジェクトの `*_test.go` を開いている | パス・ヘルパー・ID/値リテラルおよび通常 Go シンボル上で Hover / `F12`（`Cmd+Click`）を行い、Inlay Hints 表示を確認する | `gopls` の型情報・補完・定義ジャンプを妨げずに、フィクスチャ Markdown テーブル・Inlay Hints・YAML 該当行ジャンプが並走動作する |
| `SCEN-014` | `AC-007`, `UI-001`〜`UI-004` (`REQ-009`, `NFR-004`) | `manual-device-smoke` | 実機 Zed デスクトップで `gopls` と `editors/zed` 拡張を有効化し、サンプル Go プロジェクトの `*_test.go` を開いている | パス・ヘルパー・ID/値リテラルおよび通常 Go シンボル上で `gh`（マウスホバー）/ `gd`（`Cmd+Click`）を行い、Inlay Hints 表示を確認する | `gopls` と並走して、Zed 標準 UI 上にフィクスチャ Markdown テーブル・Inlay Hints・YAML 該当行ジャンプが正常表示・遷移する |
