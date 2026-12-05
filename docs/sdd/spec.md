---
schema_version: 1
doc_type: spec
project: "fixture-lens"
title: "fixture-lens"
mode: "full" # full | no-ui | delta
status: "approved" # draft | approved
cost_sensitive: false
updated_at: "2026-12-05"
---

# Final Specification: fixture-lens（Phase 1 MVP）

> [!summary] TL;DR
> - **目的**: `go-testfixtures/testfixtures` を用いる Go 実 DB テストで、既存テスト・YAML を一切変更せずに、関連するフィクスチャレコードだけを **VS Code** / **Zed** 上で即座に可視化する。
> - **本サイクルのスコープ（Phase 1 MVP）**: 単体 Go コア（CLI `fixture-lens` + LSP `fixture-lens-lsp`、`gopls` と並走）＋ VS Code / Zed の最小 LSP 接続拡張。
> - **次回 `delta` サイクル（Phase 2 Rich UI）**: CodeLens 起点の共通 HTML ベースプレビュー（VS Code 右側 Webview / Zed 遅延起動ローカル HTTP ビューア）は本サイクル完了後に分離して実装する。

---

## 1. アーキテクチャ & 配布構成（Phase 1）

| コンポーネント | 実装言語 / パス | Phase 1 の役割 |
| :--- | :--- | :--- |
| コアエンジン (`internal/`) | Go (`go/ast`, `yaml.v3`) | `*_test.go` & モジュール内ヘルパー AST 解析、YAML 行番号インデックス、FK 解決、Markdown/JSON 描画 |
| CLI (`cmd/fixture-lens`) | Go | Step 1 検証・CI/手動デバッグ用 CLI（`inspect`, `list-fixtures`） |
| LSP サーバー (`cmd/fixture-lens-lsp`) | Go (LSP over stdio) | VS Code / Zed 共通 LSP（`Hover` / `Definition` / `InlayHint`、`gopls` 並走） |
| VS Code 拡張 (`editors/vscode`) | TypeScript | `fixture-lens-lsp` 起動・Go ファイル向け LSP クライアント接続 |
| Zed 拡張 (`editors/zed`) | Rust / Wasm (`zed_extension_api`) | `fixture-lens-lsp` を Go 用セカンダリ LSP として起動し標準 LSP UI で表示 |

---

## 2. 機能要件（Functional Requirements — Phase 1 MVP）

| ID | 要件 | 優先度 | 詳細仕様 |
| :--- | :--- | :--- | :--- |
| `REQ-001` | フィクスチャパス検出（モジュール内別パッケージ追跡含む） | Must | `*_test.go` を `go/ast` で静的解析し、`testfixtures.Directory` / `Files` / `Paths` / `FilesMultiTables`（インポートエイリアス含む）および `.fixture-lens.yaml` の `custom_loaders` 呼び出しからパスを抽出する。文字列リテラル・`filepath.Join`・同パッケージ `const`/`var` に加え、**同一 Go モジュール（`go.mod` ルート配下）内の別パッケージに定義されたヘルパー関数本体（例: `testutil.SetupBaseFixtures(t, db)`）まで AST を辿ってパスを抽出**する（探索深さ上限 `max_helper_depth`、循環呼び出し防止、標準ライブラリ・外部モジュールは非追跡）。テストスコープは「所属 `t.Run` ∪ 所属 `TestXxx` ∪ 同パッケージ `TestMain`」とし、実パスは呼び出し元またはヘルパー所在ディレクトリ基準（未検出時は `base_dir` / モジュールルートへフォールバック）で解決する。 |
| `REQ-002` | YAML 行番号インデックス | Must | `gopkg.in/yaml.v3`（`yaml.Node`）で `.yml` / `.yaml` を解析し、テーブル名・各レコードの 1 始まり行番号・カラム値を保持する。単一テーブル形式（ファイル名 stem = テーブル名、ルート配列）と `FilesMultiTables` 形式（ルートキー = テーブル名）の両方に対応し、mtime ベースでキャッシュする。 |
| `REQ-003` | パス Hover プレビュー | Must | 検出したフィクスチャパス文字列（またはハードコードパスを持つヘルパー呼び出し箇所）上で LSP `textDocument/hover` を実行した際、対象テーブル名・ファイルパス・総件数・レコード一覧を Markdown テーブルで返却する。 |
| `REQ-004` | ID / 値 Hover 逆引き＆FK 関連展開 | Must | テスト関数内の数値/文字列リテラル（または同スコープ `const`/`var`）上で Hover した際、そのテストが読み込むフィクスチャ内から該当レコードを抽出し、**他テーブルの FK 関連レコード**も併せて Markdown テーブルで表示する。逆引き対象カラム `match_columns` のデフォルトは **全非表示除外カラム（`["*"]`、`hidden_columns` に含まれるカラムは除外）** とし、必要に応じ `.fixture-lens.yaml` で `["id", "*_id"]` 等へ絞り込み可能にする。FK 解決は **(1) `.fixture-lens.yaml` の `relations` 明示定義（最優先）→ (2) 規約ベース推定（`<テーブル単数形>_id` ↔ `<テーブル>.id` の双方向）** の順で行い、展開深さは `max_relation_depth`（デフォルト 1、上限 3、循環防止）に従う。 |
| `REQ-005` | Inlay Hints | Must | LSP `textDocument/inlayHint` により、フィクスチャ読み込み行（ヘルパー呼び出し行含む）の末尾にテーブル名とレコード件数の要約（例: `users(5), scores(12)`）を表示する。 |
| `REQ-006` | Go to Definition | Must | LSP `textDocument/definition` により、①フィクスチャパス文字列から該当 YAML の先頭（`FilesMultiTables` はテーブルキー行、ディレクトリは配下ファイル群 `[]Location`）へ、②ID/値リテラルから該当レコードの正確な YAML 行（複数一致時は `[]Location`）へジャンプする。 |
| `REQ-007` | 設定ファイル（`.fixture-lens.yaml`） | Must | ワークスペースルート（または最寄り親ディレクトリ）の `.fixture-lens.yaml` を任意読み込み（未配置でもゼロ設定で動作）。`hidden_columns`、`max_rows`、`match_columns`、`max_relation_depth`、`max_helper_depth`、`custom_loaders`、`relations`、`base_dir` を設定可能とする。 |
| `REQ-008` | Go CLI インターフェース | Must | `fixture-lens inspect --file <path> --line <n> --col <n> [--format markdown\|json]` および `fixture-lens list-fixtures --file <path> [--format markdown\|json]` を提供し、LSP と同一コアで結果出力する。 |
| `REQ-009` | VS Code / Zed 最小 LSP 拡張統合 | Must | VS Code 拡張（TypeScript）と Zed 拡張（Rust / Wasm `zed_extension_api`）を提供し、Go ファイル編集時に `fixture-lens-lsp` を `gopls` と並走起動して Hover / Definition / InlayHint を動作させる。 |

---

## 3. 設定スキーマ（`.fixture-lens.yaml`）

```yaml
base_dir: ""                          # 任意: 相対パス解決のフォールバック基準ディレクトリ
hidden_columns:                       # デフォルト: [created_at, updated_at, deleted_at]（表示＆逆引き対象から除外）
  - created_at
  - updated_at
  - deleted_at
max_rows: 10                          # Hover / CLI の 1 テーブル最大表示行数（超過時は "... (+N more rows)"）
max_relation_depth: 1                 # FK 関連展開ホップ数（デフォルト: 1、上限: 3）
max_helper_depth: 3                   # モジュール内ヘルパー関数の AST 追跡深さ上限（デフォルト: 3、上限: 5）
match_columns:                        # ID/値逆引きの対象カラム名/グロブ（デフォルト: ["*"] = hidden_columns 以外の全カラム）
  - "*"                               # 誤爆を抑えたい場合は ["id", "*_id", "code"] 等へ絞り込み可能
custom_loaders:                       # AST 自動追跡に加えて明示指定したい独自ローダー設定（任意）
  - name: loadFixtures                # 関数名 または メソッド名（例: "loadFixtures", "suite.loadFixtures"）
    arg_indices: [1]                  # パス引数の 0 始まり位置（省略時は全文字列引数）
    multi_table: false                # true で FilesMultiTables 形式として解釈
relations:                            # 規約（<singular>_id -> <table>.id）で解決できない FK の明示定義
  - from: "scores.author_uid"
    to: "users.id"
```

---

## 4. 非機能・セキュリティ・境界制約（Non-Functional & Boundaries）

| ID | カテゴリ | 制約・品質基準 |
| :--- | :--- | :--- |
| `NFR-001` | ローカル完結 | 完全ローカル動作のみ。外部サーバー通信・テレメトリ送信を一切行わない。 |
| `NFR-002` | 読み取り専用 | ユーザーの `*_test.go`・YAML フィクスチャ・プロジェクト設定ファイルへの書き込み・変更を一切行わない。 |
| `NFR-003` | パス境界 | フィクスチャパス解決および別パッケージ AST 追跡は、ワークスペース / Go モジュールルート（または設定された `base_dir`）配下のみ許可し、`../` 等による範囲外ファイル読み取りおよび外部モジュール（`GOPATH/pkg/mod`・stdlib）追跡を拒否する。 |
| `NFR-004` | `gopls` 非干渉 | LSP はフィクスチャ関連の `Hover` / `Definition` / `InlayHint` のみ提供し、非該当カーソル位置では `null` または空配列を返却する。Go 言語の補完・診断・型チェックには介入しない。 |
| `NFR-005` | 性能＆キャッシュ | 50 YAML ファイル・合計 5,000 行規模で初回インデックス構築 500ms 以内、キャッシュ済み Hover/Definition 応答 100ms 以内。別パッケージ AST もファイル mtime ベースでキャッシュする。 |
| `NFR-006` | 耐障害性 | 不正 YAML、Go テンプレート構文（`{{ ... }}`）、構文エラーを含む Go ファイル、循環呼び出しするヘルパー関数に遭遇してもクラッシュせず、安全にスキップまたは警告ログ出力する。 |

---

## 5. 非目標（Non-Goals — 本 Phase 1 サイクル対象外）

- **Phase 2 Rich UI（次回 `delta` サイクルへ分離）**: CodeLens `[Fixture Lens: Preview]`、VS Code 右側 Webview パネル、Zed 向け内蔵ローカル HTTP サーバー（合意済み方針: CodeLens 実行時に `127.0.0.1:0` で遅延起動＋`code_lens` 無効環境向け Hover 末尾導線、128-bit ランダムトークン＆`Host`/`Origin` 検証）。
- 既存 Go テストコードや YAML フィクスチャの自動編集・フォーマット・スキーマ移行の強制。
- 実 DB（PostgreSQL / MySQL / SQLite 等）への接続や SQL DDL / マイグレーション解析による FK 自動取得。
- YAML 内 Go テンプレート（`testfixtures.Template()`）の任意式評価・コード実行。
- `go-testfixtures/testfixtures` 以外のフィクスチャ方式（生 SQL ファイル、Factory パターン等）のビルトイン対応。
- Figma への UI エクスポート（Gate 2 はローカル HTML プロトタイプのみで承認完結）。

---

## 6. 開発ステップ & 受入基準（Acceptance Criteria — Phase 1）

> [!note] 開発ステップ対応
> Step 1（Go CLI）→ Step 2（Go LSP）→ Step 3（VS Code / Zed 最小拡張接続）の順で構築し、`tests/acceptance/`（Go 受入テスト）で CLI・LSP JSON-RPC を自動検証する。Gate 2 では Phase 1 の Hover Markdown / InlayHint / Definition 体験（および将来 Phase 2 の参考イメージ）をクリック可能なローカル HTML プロトタイプで先行確認する。

| ID | 紐づく要件 | 完了条件（ユーザー観測可能な事実） |
| :--- | :--- | :--- |
| `AC-001` | `REQ-001`, `REQ-002`, `REQ-008` | `Directory` / `Files` / `Paths` / `FilesMultiTables`、`.fixture-lens.yaml` の `custom_loaders`、および**同一 Go モジュール内別パッケージのヘルパー関数本体（引数なしハードコードパス含む）**を使う `*_test.go` に対し、`fixture-lens list-fixtures` が全対象テーブルとレコード件数を正確に一覧出力できる。 |
| `AC-002` | `REQ-003`, `REQ-007` | フィクスチャパス文字列（またはハードコードパスを持つヘルパー呼び出し）上で LSP `textDocument/hover` を要求すると、`hidden_columns` が除外され `max_rows` 以内に制限された Markdown テーブルと総件数が返却される。 |
| `AC-003` | `REQ-004`, `REQ-007`, `REQ-008` | テスト関数内の値リテラル（ID `103` だけでなく `"Alice"` / `"ORD-001"` 等の非非表示カラム値を含むデフォルト `"*"` 対象）上で Hover / `fixture-lens inspect` を実行すると、そのテストが読み込むフィクスチャのみから該当レコードと FK 関連レコード（規約＋明示 `relations`）が Markdown テーブルで返却され、無関係なテストのフィクスチャは混入しない。また `.fixture-lens.yaml` で `match_columns: ["id", "*_id"]` に絞り込んだ場合は対象外カラムに反応しない。 |
| `AC-004` | `REQ-005` | フィクスチャ読み込み行（ヘルパー呼び出し行含む）に対し LSP `textDocument/inlayHint` が `users(5), scores(12)` 形式のテーブル名・件数要約を返却する。 |
| `AC-005` | `REQ-006` | フィクスチャパス文字列および ID/値リテラル上で LSP `textDocument/definition` を要求すると、該当 YAML ファイルの正確な 0-based LSP 行番号（YAML 実ファイル行と一致）を指す `Location` が返却される。 |
| `AC-006` | `NFR-002`, `NFR-003`, `NFR-004`, `NFR-006` | ①非フィクスチャ位置の Hover が `null` を返し `gopls` を妨害しない、②ワークスペース/モジュール外パス（`../../etc/passwd` 等）が拒否される、③不正 YAML や循環呼び出しヘルパーを含んでも LSP がクラッシュしない、④テスト・YAML ファイルのハッシュが解析前後で不変である。 |
| `AC-007` | `REQ-009` | VS Code 拡張（`editors/vscode`）と Zed 拡張（`editors/zed`）が `fixture-lens-lsp` を起動する設定・エントリポイントを備え、それぞれの構成・ビルド検証を通過する。 |
