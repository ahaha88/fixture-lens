# fixture-lens

`go-testfixtures/testfixtures`（YAML フィクスチャ）を使う Go の実 DB テストで、**既存のテストコードや YAML を一切変更せずに**、関連するフィクスチャレコードだけをエディタ上で即座に可視化するツールです。

- **VS Code** / **Zed** 両対応（`gopls` と並走・非干渉）
- **完全ローカル動作・読み取り専用**（外部通信・テレメトリ・ファイル改変なし）

---

## 主な機能（Phase 1 MVP）

- **フィクスチャパス自動検出**: `testfixtures.Directory` / `Files` / `Paths` / `FilesMultiTables`（エイリアス含む）、`.fixture-lens.yaml` の `custom_loaders`、さらに**同一 Go モジュール内別パッケージのヘルパー関数本体**まで AST 追跡
- **パス / ヘルパー Hover プレビュー**: パス文字列やヘルパー呼び出しへの Hover でテーブル一覧・件数・レコードを Markdown テーブル表示
- **ID / 値 Hover 逆引き ＋ FK 関連展開**: テスト内の ID（例: `103`）や文字列値（例: `"Alice"`）への Hover で、そのテストが読み込むフィクスチャから該当行と外部キー関連行（明示 `relations` 優先 → `<単数形>_id` 規約推定）だけを抽出表示
- **Inlay Hints**: フィクスチャ読み込み行の末尾に `users(4), scores(4), orders(2)` のように件数要約を表示
- **Go to Definition**: パス文字列・ヘルパー・ID/値リテラルから YAML ファイルの正確な該当行へジャンプ
- **ノイズ除外 & 設定**: `.fixture-lens.yaml` で非表示カラム（`created_at` 等）、最大表示行数、逆引き対象カラム（`match_columns`）などを調整可能（設定ファイルなしでも動作）

---

## アーキテクチャ

| コンポーネント | 言語 / パス | 役割 |
| :--- | :--- | :--- |
| Go コア / CLI | `cmd/fixture-lens/`, `internal/` | `go/ast` + `yaml.v3` 解析、YAML 行番号索引、FK 解決、CLI 出力 |
| Go LSP サーバー | `cmd/fixture-lens-lsp/` | VS Code / Zed 共通 LSP（`Hover` / `Definition` / `InlayHint`、`gopls` 並走） |
| VS Code 拡張 | `editors/vscode/` (TypeScript) | `fixture-lens-lsp` 起動・標準 LSP UI 連携（外部 npm 依存ゼロ） |
| Zed 拡張 | `editors/zed/` (Rust / Wasm) | `zed_extension_api` 経由で `fixture-lens-lsp` を Go 用セカンダリ LSP として起動 |

---

## クイックスタート（ローカル導入）

### 1. Go バイナリをインストール

```sh
# 公開リポジトリから直接インストール（推奨・会社 PC でも 1 コマンド）
go install github.com/ahaha88/fixture-lens/cmd/fixture-lens-lsp@latest
go install github.com/ahaha88/fixture-lens/cmd/fixture-lens@latest

# またはローカルクローンからインストール
go install ./cmd/fixture-lens ./cmd/fixture-lens-lsp
```

`$(go env GOPATH)/bin`（通常 `~/go/bin`）に `PATH` が通っていることを確認してください。

```sh
which fixture-lens-lsp
```

### 2. VS Code での利用

**開発モードで試す場合:**
```sh
cd editors/vscode
bun run build
```
VS Code で `editors/vscode` を開き `F5`（Extension Development Host）で起動します。

**`.vsix` パッケージとして常駐インストールする場合:**
```sh
cd editors/vscode
bun run build
npx @vscode/vsce package --no-dependencies
code --install-extension fixture-lens-0.1.0.vsix
```

> `fixture-lens-lsp` が `PATH` にない場合は、VS Code の **User Settings**（ワークスペース設定はセキュリティ上無効）で `fixtureLens.serverPath` にフルパスを指定してください。

### 3. Zed での利用

> [!NOTE]
> 現在は **Dev Extension** としてローカルで Rust 拡張をコンパイルする方式のため、導入する PC に **Rust（`rustup` / `cargo` / `wasm32-wasip2`）** が必要です（将来 Zed 公式 Extension Registry へ登録した後は Rust 不要になる予定です）。

1. **前提ツールを準備**（`fixture-lens-lsp` と Rust Wasm ターゲットを `PATH` に通す）
   ```sh
   # Rust 未導入の場合（macOS Homebrew 例）
   brew install rustup
   # Homebrew 版 rustup は keg-only のため、~/.zshrc 等に PATH を追加してください
   export PATH="/opt/homebrew/opt/rustup/bin:$HOME/go/bin:$PATH"

   rustup default stable
   rustup target add wasm32-wasip2
   ```
   > `~/.zshrc` を更新した場合は、**Zed を完全終了（`⌘Q`）して再起動**してから次へ進んでください。
2. `which fixture-lens-lsp cargo rustc` でいずれも解決できることを確認
3. Zed のコマンドパレットから **`zed: install dev extension`** を実行し、`editors/zed` ディレクトリを選択
4. もし Zed の `settings.json` で `languages.Go.language_servers` を明示指定している場合は、`"fixture-lens-lsp"`（または `"..."`）を含めてください：

```json
{
  "languages": {
    "Go": {
      "language_servers": ["gopls", "fixture-lens-lsp", "..."]
    }
  }
}
```

### 4. CLI での利用

```sh
# テストファイルが読み込む全フィクスチャと件数を一覧表示
fixture-lens list-fixtures --file internal/api/handler_test.go

# 指定行・列（1-based）の ID / 値を逆引きして Markdown テーブル出力
fixture-lens inspect --file internal/api/handler_test.go --line 50 --col 24

# JSON 形式出力（ツール連携・デバッグ用）
fixture-lens inspect --file internal/api/handler_test.go --line 50 --col 24 --format json
```

---

## 設定（`.fixture-lens.yaml`）

リポジトリルート（またはテストの親ディレクトリ）に配置します。**未配置でもゼロ設定で動作します。**

```yaml
base_dir: ""                          # 相対パス解決のフォールバック（モジュール/ワークスペース内のみ許可）
hidden_columns:                       # 表示・逆引きの両方から除外するカラム
  - created_at
  - updated_at
  - deleted_at
max_rows: 10                          # 1 テーブルの最大表示行数（超過時は "... (+N more rows)"）
max_relation_depth: 1                 # FK 関連展開のホップ数（デフォルト: 1、上限: 3）
max_helper_depth: 3                   # モジュール内別パッケージヘルパーの AST 追跡深さ（デフォルト: 3、上限: 5）
match_columns:                        # 値逆引きの対象カラム（デフォルト: ["*"] = hidden_columns 以外の全列）
  - "*"                               # 誤爆を抑えたい場合は ["id", "*_id", "code"] のように絞り込み可能
custom_loaders:                       # 独自フィクスチャ読み込み関数の明示登録（任意）
  - name: loadFixtureDir
    arg_indices: [2]                  # パス引数の 0 始まり位置（省略時は全文字列引数）
    multi_table: false                # true で FilesMultiTables 形式として解釈
relations:                            # 規約（<singular>_id -> <table>.id）以外の明示 FK
  - from: "scores.author_uid"
    to: "users.id"
```

---

## 会社 PC・チームへの配布方法

### パターン A（最も手軽・公開リポジトリ利用）: `go install` ＋ GitHub Releases（`.vsix`）
1. **バイナリ**: 会社 PC に Go がある場合は `go install github.com/ahaha88/fixture-lens/cmd/fixture-lens-lsp@latest` だけで導入完了
   - Go がない場合は [GitHub Releases](https://github.com/ahaha88/fixture-lens/releases) から OS 別のビルド済みバイナリをダウンロードして `PATH` 配下へ配置
2. **VS Code 拡張**: GitHub Releases に自動添付される `fixture-lens-v*.vsix` をダウンロードし、`code --install-extension fixture-lens-v0.1.0.vsix` を実行
3. **Zed 拡張**: リポジトリを clone して `zed: install dev extension` → `editors/zed` を選択（Zed Extension Registry 登録後は Zed 内から 1 クリック導入可能）

---

## 開発・テスト

```sh
# ビルド & 静的解析
go build ./...
go vet ./...

# 単体・結合テスト（Race Detector 有効）
go test -race ./internal/... ./cmd/...

# Gate 3 受入テスト（Go CLI / LSP JSON-RPC / VS Code & Zed 拡張ビルド）
go test -v ./tests/acceptance/...
```

## 仕様・設計ドキュメント（SDD）

- 最終仕様（Gate 1）: [`docs/sdd/spec.md`](docs/sdd/spec.md)
- UI 契約 & プロトタイプ（Gate 2）: [`docs/sdd/ui-contract.md`](docs/sdd/ui-contract.md) / [`docs/sdd/prototype/index.html`](docs/sdd/prototype/index.html)
- 受入シナリオ（Gate 3）: [`docs/sdd/scenarios.md`](docs/sdd/scenarios.md)
- ロードマップ（Phase 2 Delta 予定）: CodeLens `[Fixture Lens: Preview]` 起点の VS Code Webview サイドパネル / Zed 遅延起動ローカル HTTP ビューア
