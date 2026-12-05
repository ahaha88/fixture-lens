---
schema_version: 1
doc_type: ui-contract
project: "fixture-lens"
status: "approved" # draft | approved | skipped
prototype_path: "docs/sdd/prototype/index.html"
figma_url: ""
updated_at: "2026-12-05"
---

# UI Contract: fixture-lens（Phase 1 MVP）

> [!summary] TL;DR
> - **対象エディタ / 形態**: **VS Code** / **Zed** 共通の標準 LSP UI（`Hover` Markdown / `InlayHint` / `Definition`、`gopls` と並走）。独自 Webview は持たずエディタ標準描画へ委譲する。
> - **プロトタイプ**: スタンドアロン HTML プロトタイプ（[`docs/sdd/prototype/index.html`](./prototype/index.html)）のみで Gate 2 を完結（Figma MCP 呼び出しゼロ・オフライン動作）。
> - **スコープ境界**: Phase 2 Delta の `[Fixture Lens: Preview]` サイドパネルは参考イメージ（`UI-P2-REF`）として明示分離し、Phase 1 受入基準には含めない。

---

## 1. 画面・状態一覧（States）

| State ID | スコープ | 状態名 | 対応要件 | 表示要素 | 遷移トリガー |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `UI-001` | Phase 1 | パス / ヘルパー Hover | `REQ-001`, `REQ-002`, `REQ-003`, `REQ-007` | 対象テーブル名・YAML 相対パス・総件数・ヘルパー解決経路（該当時）・`hidden_columns` 除外済み Markdown テーブル・`max_rows` 超過時の `... (+N more rows)` 省略行 | フィクスチャパス文字列（`Directory`, `Files`, `Paths`, `FilesMultiTables`, `custom_loaders`）または同一モジュール内ヘルパー呼び出し（例: `testutil.SetupBaseFixtures`）への Hover |
| `UI-002` | Phase 1 | 値 / ID Hover 逆引き + FK 関連展開 | `REQ-004`, `REQ-007` | テストスコープ内で一致したレコード（行番号 `Lxx` 付き）＋他テーブルの FK 関連レコード（明示 `relations` 優先 → 規約 `<singular>_id ↔ <table>.id` 双方向、`max_relation_depth` 制御）。`match_columns` / `hidden_columns` 設定を即時反映 | テスト関数内の数値・文字列リテラルまたは同スコープ `const`/`var` への Hover（例: `103`, `"Alice"`, `"ORD-001"`） |
| `UI-003` | Phase 1 | Go to Definition（YAML 行ジャンプ） | `REQ-006` | 該当 YAML ファイルを開き、対象レコードまたはテーブル先頭の正確な行（LSP 0-based `line` = エディタ 1-based 行番号）へカーソル移動・ハイライト。複数候補時はエディタ標準の複数 `Location` ピッカーを表示 | フィクスチャパス文字列 / ヘルパー呼び出し / ID・値リテラル上で `F12` または `Cmd/Ctrl+Click`（`textDocument/definition`） |
| `UI-004` | Phase 1 | 非該当カーソル（`gopls` 非干渉） | `NFR-004` | `fixture-lens-lsp` は `Hover: null` / `Definition: null` / `InlayHint: []` を返却し、エディタは通常どおり `gopls` の型情報・定義ジャンプのみを表示 | フィクスチャ無関係の Go コード（`fmt.Println`, `err != nil`, 外部型など）または `match_columns` 対象外値への Hover / Definition |
| `UI-005` | Phase 1 | 耐障害性（不正 YAML / 範囲外パス / 循環ヘルパー） | `NFR-002`, `NFR-003`, `NFR-006` | 破損 YAML・Go テンプレート構文・範囲外パス（`../` 等）・循環ヘルパーを安全にスキップし、健全な YAML テーブルは継続表示。LSP `window/logMessage`（Warn）＋Hover 内注意コールアウト（該当パス上のみ）で通知し、クラッシュおよび Go 誤診断を発生させない | 破損 YAML を含む `Files(...)`・範囲外パス（`../../etc/passwd`）・循環ヘルパー呼び出しを含むテストの解析 / Hover |
| `UI-P2-REF` | **Phase 2 Delta 参考** | リッチサイドパネル / ローカル HTTP ビューア | Non-Goals（次回 delta） | `TestXxx` 上の CodeLens `[Fixture Lens: Preview]` から開く検索・フィルタ付きテーブルビューア（VS Code 右側 Webview / Zed 遅延起動 `127.0.0.1:0`） | CodeLens クリック（**Phase 1 実装対象外**） |

---

## 2. Hover Markdown 出力契約（Phase 1 規範仕様）

`textDocument/hover` の返却形式は `MarkupContent { kind: "markdown", value: <string> }` とし、VS Code / Zed 双方の標準 Markdown レンダラで崩れない GFM テーブル構造を採用する。

### 2.1 `UI-001`: パス / ヘルパー Hover フォーマット

```markdown
### Fixture: `users` (5 rows)
_File: `testdata/fixtures/users.yaml` — hidden: `created_at`, `updated_at`, `deleted_at`_

| line | id | name | email | role |
| :--- | :--- | :--- | :--- | :--- |
| L1 | 101 | Tanaka | tanaka@example.com | admin |
| L7 | 102 | Sato | sato@example.com | member |
| L13 | 103 | Alice | alice@example.com | member |

... (+2 more rows)
```

- **ヘルパー呼び出し経由の場合**: 冒頭に解決トレース行を付与する。
  - `_Resolved via helper \`testutil.SetupBaseFixtures\` (\`internal/testutil/fixtures.go:L14\`) → \`testdata/fixtures\`_`
- **複数テーブル（ディレクトリ / `FilesMultiTables`）**: 各テーブルセクションを `---` で区切り、テーブル名辞書順に出力する。
- **空テーブル（0 件）**: テーブルの代わりに `_0 rows (empty fixture)_` を出力する。
- **行数上限**: `.fixture-lens.yaml` の `max_rows`（デフォルト `10`）を超過した場合のみ末尾に `... (+N more rows)` を出力する。
- **`hidden_columns`**: デフォルト `["created_at", "updated_at", "deleted_at"]` の列はテーブルから除外する。

### 2.2 `UI-002`: 値 / ID Hover 逆引き + FK 関連展開フォーマット

```markdown
### Match: `users` (`id` = `103`, L13)
_File: `testdata/fixtures/users.yaml` (scope: `TestOrderWorkflow`)_

| line | id | name | email | role |
| :--- | :--- | :--- | :--- | :--- |
| L13 | 103 | Alice | alice@example.com | member |

#### Related: `scores` ← `scores.user_id → users.id` [convention] (2 rows)
_File: `testdata/fixtures/scores.yaml`_

| line | id | user_id | author_uid | points | note |
| :--- | :--- | :--- | :--- | :--- | :--- |
| L1 | 501 | 103 | 101 | 95 | Weekly bonus |
| L8 | 502 | 103 | 102 | 88 | Referral \| campaign |

#### Related: `scores` ← `scores.author_uid → users.id` [explicit (.fixture-lens.yaml)] (1 row)
_File: `testdata/fixtures/scores.yaml`_

| line | id | user_id | author_uid | points | note |
| :--- | :--- | :--- | :--- | :--- | :--- |
| L15 | 503 | 102 | 103 | 72 | Reviewed by Alice |
```

- **スコープ分離**: 所属 `t.Run` ∪ 所属 `TestXxx` ∪ 同パッケージ `TestMain` が読み込むフィクスチャのみを対象とし、無関係なテスト関数のフィクスチャは絶対に含めない。
- **`match_columns` 制御**:
  - デフォルト `["*"]`: `hidden_columns` に含まれない全カラムを逆引き対象とする（`"Alice"` や `"ORD-001"` 等にも反応）。
  - 絞り込み時（例 `["id", "*_id"]`）: パターン不一致カラムのみに存在する値（例 `"Alice"`）は **非該当（`null`）** として `gopls` へ委譲する。
- **FK 優先順位**:
  1. `.fixture-lens.yaml` の `relations` 明示定義（`[explicit (.fixture-lens.yaml)]`）
  2. 規約ベース推定 `<テーブル単数形>_id` ↔ `<テーブル>.id` の双方向（`[convention]`）
  3. 展開深さは `max_relation_depth`（デフォルト `1`、上限 `3`、循環防止）に従う。

### 2.3 セル値エスケープ & 正規化規則

| 対象 | 変換ルール |
| :--- | :--- |
| パイプ `\|` | `\\\|` にエスケープ（Markdown テーブル列崩れ防止） |
| 改行 `\r\n` / `\n` | 単一スペース `" "` に置換 |
| バッククォート `` ` `` | `` \` `` にエスケープ |
| `null` / 未設定値 | `_null_` |
| 64 文字超の文字列 | 先頭 64 文字 + `…` で省略 |

### 2.4 `UI-005`: エラー・耐障害性コールアウト規則

- 破損 YAML を含む複数ファイル読み込み時: 健全なテーブルを通常描画しつつ、末尾に以下を付加する。
  - `> ⚠️ Skipped \`testdata/broken.yaml\`: invalid YAML syntax (line 4)`
- 範囲外パス（`NFR-003` 違反、例 `../../etc/passwd`）上の Hover: ファイル内容は一切読み取らず、以下の警告のみ返却（またはログ出力）する。
  - `> ⚠️ Blocked path \`../../etc/passwd\`: outside workspace/module boundary (NFR-003)`

---

## 3. Inlay Hints 出力契約（`textDocument/inlayHint`）

| 項目 | 仕様 |
| :--- | :--- |
| 表示位置 | フィクスチャ読み込み呼び出し行（`Directory` / `Files` / `Paths` / `FilesMultiTables` / `custom_loaders` / モジュール内ヘルパー呼び出し行）の行末 |
| フォーマット | `{table}({count})` を `", "` で連結（例: `users(5), scores(6), orders(3)`） |
| パディング | `paddingLeft: true`, `paddingRight: false` |
| 多数テーブル省略 | 5 テーブル以上の場合、先頭 4 テーブル＋`, +N tables`（例: `audit_logs(2), coupons(3), orders(3), scores(6), +2 tables`） |
| 一部スキップ時 | 破損ファイル等をスキップして部分成功した場合、末尾に ` ⚠` を付与（例: `users(5) ⚠`） |
| 非該当行 / 0 件 | ヒントを返却しない（空配列・ノイズゼロ） |

---

## 4. Go to Definition ターゲット規則（`textDocument/definition`）

LSP レスポンスの `Range.start.line` は **0-based**（エディタ表示行は 1-based = `line + 1`）とする。

| 対象トークン | ジャンプ先 `Location` / `[]Location` | 行番号ルール |
| :--- | :--- | :--- |
| 単一テーブル YAML パス（`Files("testdata/users.yaml")`） | 対象 YAML ファイル | `line: 0`（エディタ 1 行目） |
| ディレクトリパス（`Directory("testdata/fixtures")`） | 配下の有効 YAML ファイル群（`[]Location`、パス辞書順） | 各ファイル `line: 0` |
| `FilesMultiTables` パス（`FilesMultiTables("testdata/multi.yaml")`） | 同一ファイル内の各テーブルキー行（`[]Location`、または単一テーブル時は `Location`） | 該当 `<table_name>:` キー行 |
| ヘルパー呼び出し（`testutil.SetupBaseFixtures(t, db)`） | ヘルパーが解決したフィクスチャ YAML 群（`[]Location`） | 各ファイル/テーブル先頭行 |
| ID / 値リテラル（`103`, `"Alice"`, `"ORD-001"`） | テストスコープ内で一致したレコード行（単一なら `Location`、複数一致なら `[]Location`） | 一致レコードの開始行（`- id: ...` 行の正確な 0-based 行番号） |
| 非該当トークン / `match_columns` 対象外 / 範囲外パス | `null` | `gopls` へ委譲（範囲外パスはブロック） |

---

## 5. インタラクション・ショートカット対応

| 操作 | VS Code | Zed | ローカルプロトタイプ (`index.html`) | 期待動作 |
| :--- | :--- | :--- | :--- | :--- |
| Hover プレビュー | マウスホバー / `Cmd+K Cmd+I` | マウスホバー / `gh` | トークンにホバー（クリックで固定表示） | `UI-001` / `UI-002` / `UI-004` / `UI-005` の Hover ポップオーバー表示 |
| Go to Definition | `F12` / `Cmd+Click` | `gd` / `Cmd+Click` | `Cmd/Ctrl+Click`・`F12`・ポップオーバー内「Go to Definition」ボタン | `UI-003` 右ペイン YAML の正確な行へジャンプ・ハイライト（複数候補時はピッカー表示） |
| Raw Markdown 確認 | — | — | ポップオーバー内 `Rendered / Raw MD` 切替 | LSP が返す生 Markdown テキストの検証 |
| Inlay Hints 切替 | `editor.inlayHints.enabled` | `inlay_hints.enabled` | 上部ツールバー `Inlay Hints` トグル | 読み込み行末尾の `users(5), scores(6)` 表示 ON/OFF |
| 状態クイック遷移 | — | — | 上部ステートボタン / キー `1`〜`5` | `UI-001`〜`UI-005` の各確認シナリオへ即座にフォーカス |
| ポップオーバー閉じる | `Esc` | `Esc` | `Esc` キーまたは背景クリック | 固定ポップオーバー / 複数候補ピッカーを閉じる |

---

## 6. Phase 1 MVP vs Phase 2 Delta の境界

| 観点 | Phase 1 MVP（本サイクル承認対象） | Phase 2 Delta（参考イメージ `UI-P2-REF`・次回サイクル） |
| :--- | :--- | :--- |
| UI サーフェス | エディタ標準 `Hover` / `InlayHint` / `Definition` のみ | CodeLens `[Fixture Lens: Preview]` → VS Code Webview / Zed ローカル HTTP ビューア |
| ネットワーク / ポート | **一切なし**（LSP over stdio のみ） | Zed 向けに `127.0.0.1:0` 遅延起動＋128-bit トークン＆`Host`/`Origin` 検証 |
| 検索・ソート・タブ切替 | 対象外（Markdown テーブル閲覧＋YAML 行ジャンプ） | サイドパネル内検索・テーブルタブ・FK グラフ移動 |
| 受け入れテスト対象 | `AC-001`〜`AC-007`（CLI・LSP・最小エディタ拡張） | 次回 `delta` サイクルで別ゲート承認 |
