---
schema_version: 1
doc_type: spec
project: "fixture-lens"
title: "fixture-lens"
mode: "full" # full | no-ui | delta
status: "draft" # draft | approved
cost_sensitive: false
updated_at: "2026-12-05"
---

# Final Specification: fixture-lens

> [!summary] TL;DR
> - **目的**: `go-testfixtures/testfixtures` を使う Go の実 DB テストで、既存テスト・YAML を変更せずに関連レコードをエディタ上で即座に把握できるようにする
> - **対象範囲**: Go 製単体 LSP サーバー（`fixture-lens-lsp`）、VS Code 拡張（TS）、Zed 拡張（Rust / Wasm）
> - **非目標**: 既存テストコードや YAML フィクスチャの書き換え・スキーマ変更の強制（詳細は Gate 1 で確定）

## 1. 機能要件（Functional Requirements）

| ID | 要件 | 優先度 | 備考 |
| :--- | :--- | :--- | :--- |
| `REQ-001` | （Gate 1 `/sdd-spec` で具体化） | Must | |

## 2. 非機能・セキュリティ・境界制約（Non-Functional & Boundaries）

| ID | 制約・品質基準 |
| :--- | :--- |
| `NFR-001` | 完全ローカル動作のみ。外部サーバー送信・テレメトリ一切禁止 |
| `NFR-002` | 既存 Go テストコードおよび YAML フィクスチャファイルへの書き込み・変更を行わない（読み取り専用解析） |

## 3. 非目標（Non-Goals）
- （Gate 1 `/sdd-spec` で明文化）

## 4. 受入基準（Acceptance Criteria）

| ID | 紐づく要件 | 完了条件（ユーザー観測可能な事実） |
| :--- | :--- | :--- |
| `AC-001` | `REQ-001` | （Gate 1 `/sdd-spec` で具体化） |
