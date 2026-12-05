import { ChildProcessWithoutNullStreams, spawn } from "child_process";

// Minimal structural typing for the VS Code host API so the extension builds cleanly without external npm packages.
interface VSCodeModule {
  workspace: {
    isTrusted?: boolean;
    getConfiguration(section: string): { get<T>(key: string, defaultValue: T): T };
    workspaceFolders?: ReadonlyArray<{ uri: { fsPath: string; toString(): string } }>;
    textDocuments: ReadonlyArray<VSCodeTextDocument>;
    onDidOpenTextDocument(listener: (doc: VSCodeTextDocument) => void): VSCodeDisposable;
    onDidChangeTextDocument(listener: (event: { document: VSCodeTextDocument }) => void): VSCodeDisposable;
    onDidCloseTextDocument(listener: (doc: VSCodeTextDocument) => void): VSCodeDisposable;
  };
  languages: {
    registerHoverProvider(selector: DocumentSelector, provider: HoverProvider): VSCodeDisposable;
    registerDefinitionProvider(selector: DocumentSelector, provider: DefinitionProvider): VSCodeDisposable;
    registerInlayHintsProvider(selector: DocumentSelector, provider: InlayHintsProvider): VSCodeDisposable;
  };
  window: {
    createOutputChannel(name: string): OutputChannel;
  };
  Uri: {
    parse(value: string): unknown;
  };
  Position: new (line: number, character: number) => VSCodePosition;
  Range: new (start: VSCodePosition, end: VSCodePosition) => VSCodeRange;
  Location: new (uri: unknown, range: VSCodeRange) => unknown;
  MarkdownString: new (value?: string) => { value: string; isTrusted?: boolean };
  Hover: new (contents: unknown, range?: VSCodeRange) => unknown;
  InlayHint: new (position: VSCodePosition, label: string) => {
    paddingLeft?: boolean;
    paddingRight?: boolean;
  };
}

interface VSCodeDisposable {
  dispose(): void;
}

interface VSCodePosition {
  line: number;
  character: number;
}

interface VSCodeRange {
  start: VSCodePosition;
  end: VSCodePosition;
}

interface VSCodeTextDocument {
  languageId: string;
  version: number;
  uri: { scheme: string; fsPath: string; toString(): string };
  getText(): string;
}

interface DocumentSelector {
  language: string;
  scheme: string;
}

interface HoverProvider {
  provideHover(document: VSCodeTextDocument, position: VSCodePosition): Promise<unknown>;
}

interface DefinitionProvider {
  provideDefinition(document: VSCodeTextDocument, position: VSCodePosition): Promise<unknown>;
}

interface InlayHintsProvider {
  provideInlayHints(document: VSCodeTextDocument, range: VSCodeRange): Promise<unknown[]>;
}

interface OutputChannel extends VSCodeDisposable {
  appendLine(value: string): void;
}

interface ExtensionContext {
  subscriptions: VSCodeDisposable[];
}

interface LSPPosition {
  line: number;
  character: number;
}

interface LSPRange {
  start: LSPPosition;
  end: LSPPosition;
}

interface LSPLocation {
  uri: string;
  range: LSPRange;
}

interface LSPHoverResult {
  contents?: { kind?: string; value?: string };
  range?: LSPRange;
}

interface LSPInlayHintResult {
  position: LSPPosition;
  label: string;
  paddingLeft?: boolean;
  paddingRight?: boolean;
}

class FixtureLensLSPClient implements VSCodeDisposable {
  private proc: ChildProcessWithoutNullStreams | null = null;
  private buffer = Buffer.alloc(0);
  private nextID = 1;
  private pending = new Map<number, { resolve: (val: unknown) => void; reject: (err: Error) => void }>();
  private initialized = false;
  private initPromise: Promise<void> | null = null;

  constructor(
    private readonly serverPath: string,
    private readonly workspaceRootUri: string,
    private readonly output: OutputChannel
  ) {}

  async start(): Promise<void> {
    if (this.initPromise) {
      return this.initPromise;
    }
    this.initPromise = this.spawnAndInitialize();
    return this.initPromise;
  }

  private async spawnAndInitialize(): Promise<void> {
    const proc = spawn(this.serverPath, [], { stdio: ["pipe", "pipe", "pipe"] });
    this.proc = proc;

    proc.stdout.on("data", (chunk: Buffer) => this.onData(chunk));
    proc.stderr.on("data", (chunk: Buffer) => {
      this.output.appendLine(chunk.toString("utf8").trimEnd());
    });
    proc.on("error", (err: Error) => {
      this.output.appendLine(`fixture-lens-lsp error: ${err.message}`);
      this.proc = null;
      this.initialized = false;
      this.initPromise = null;
      this.rejectAll(err);
    });
    proc.on("exit", (code: number | null) => {
      this.output.appendLine(`fixture-lens-lsp exited with code ${code ?? -1}`);
      this.proc = null;
      this.initialized = false;
      this.initPromise = null;
      this.rejectAll(new Error("fixture-lens-lsp exited"));
    });

    try {
      await this.request("initialize", {
        processId: process.pid,
        rootUri: this.workspaceRootUri || null,
        capabilities: {
          textDocument: {
            hover: { contentFormat: ["markdown", "plaintext"] },
          },
        },
      });
      this.notify("initialized", {});
      this.initialized = true;
    } catch (err) {
      this.initialized = false;
      this.initPromise = null;
      throw err;
    }
  }

  private rejectAll(err: Error): void {
    for (const entry of this.pending.values()) {
      entry.reject(err);
    }
    this.pending.clear();
  }

  private onData(chunk: Buffer): void {
    this.buffer = Buffer.concat([this.buffer, chunk]);
    while (true) {
      const headerEnd = this.buffer.indexOf("\r\n\r\n");
      if (headerEnd < 0) {
        return;
      }
      const headerText = this.buffer.subarray(0, headerEnd).toString("ascii");
      const match = /Content-Length:\s*(\d+)/i.exec(headerText);
      if (!match) {
        this.buffer = this.buffer.subarray(headerEnd + 4);
        continue;
      }
      const contentLen = parseInt(match[1], 10);
      const totalLen = headerEnd + 4 + contentLen;
      if (this.buffer.length < totalLen) {
        return;
      }
      const bodyText = this.buffer.subarray(headerEnd + 4, totalLen).toString("utf8");
      this.buffer = this.buffer.subarray(totalLen);
      this.handleMessage(bodyText);
    }
  }

  private handleMessage(bodyText: string): void {
    let msg: { id?: number; method?: string; result?: unknown; error?: { message: string }; params?: { message?: string } };
    try {
      msg = JSON.parse(bodyText);
    } catch {
      return;
    }
    if (typeof msg.id === "number" && !msg.method) {
      const entry = this.pending.get(msg.id);
      if (!entry) {
        return;
      }
      this.pending.delete(msg.id);
      if (msg.error) {
        entry.reject(new Error(msg.error.message));
      } else {
        entry.resolve(msg.result);
      }
      return;
    }
    if (msg.method === "window/logMessage" && msg.params?.message) {
      this.output.appendLine(msg.params.message);
    }
  }

  private sendFrame(payload: unknown): void {
    if (!this.proc || !this.proc.stdin.writable) {
      return;
    }
    const body = Buffer.from(JSON.stringify(payload), "utf8");
    const header = Buffer.from(`Content-Length: ${body.length}\r\n\r\n`, "ascii");
    this.proc.stdin.write(Buffer.concat([header, body]));
  }

  async request<T = unknown>(method: string, params: unknown): Promise<T> {
    if (!this.initialized && method !== "initialize") {
      await this.start();
    }
    const id = this.nextID++;
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, {
        resolve: (val) => resolve(val as T),
        reject,
      });
      this.sendFrame({ jsonrpc: "2.0", id, method, params });
    });
  }

  notify(method: string, params: unknown): void {
    this.sendFrame({ jsonrpc: "2.0", method, params });
  }

  dispose(): void {
    if (this.proc) {
      try {
        this.notify("exit", null);
        this.proc.kill();
      } catch {
        // Ignore shutdown errors.
      }
      this.proc = null;
    }
  }
}

let activeClient: FixtureLensLSPClient | null = null;

export async function activate(context: ExtensionContext): Promise<void> {
  // eslint-disable-next-line @typescript-eslint/no-var-requires
  const vscode = require("vscode") as VSCodeModule;

  const output = vscode.window.createOutputChannel("Fixture Lens");
  const cfg = vscode.workspace.getConfiguration("fixtureLens");
  const defaultServerPath = "fixture-lens-lsp";
  const configuredPath = cfg.get<string>("serverPath", defaultServerPath).trim();
  let serverPath = defaultServerPath;
  if (configuredPath && configuredPath !== defaultServerPath) {
    if (vscode.workspace.isTrusted === true) {
      serverPath = configuredPath;
    } else {
      output.appendLine(
        `Untrusted workspace: ignoring custom fixtureLens.serverPath and using default "${defaultServerPath}".`
      );
    }
  }
  const rootUri = vscode.workspace.workspaceFolders?.[0]?.uri.toString() ?? "";

  const client = new FixtureLensLSPClient(serverPath, rootUri, output);
  activeClient = client;

  const goSelector: DocumentSelector = { language: "go", scheme: "file" };

  const syncOpenDoc = (doc: VSCodeTextDocument) => {
    if (doc.languageId !== "go" || doc.uri.scheme !== "file") {
      return;
    }
    client
      .start()
      .then(() => {
        client.notify("textDocument/didOpen", {
          textDocument: {
            uri: doc.uri.toString(),
            languageId: "go",
            version: doc.version,
            text: doc.getText(),
          },
        });
      })
      .catch((err: Error) => output.appendLine(`didOpen failed: ${err.message}`));
  };

  for (const doc of vscode.workspace.textDocuments) {
    syncOpenDoc(doc);
  }

  context.subscriptions.push(
    output,
    client,
    vscode.workspace.onDidOpenTextDocument(syncOpenDoc),
    vscode.workspace.onDidChangeTextDocument((ev) => {
      const doc = ev.document;
      if (doc.languageId !== "go" || doc.uri.scheme !== "file") {
        return;
      }
      client.notify("textDocument/didChange", {
        textDocument: { uri: doc.uri.toString(), version: doc.version },
        contentChanges: [{ text: doc.getText() }],
      });
    }),
    vscode.workspace.onDidCloseTextDocument((doc) => {
      if (doc.languageId !== "go" || doc.uri.scheme !== "file") {
        return;
      }
      client.notify("textDocument/didClose", {
        textDocument: { uri: doc.uri.toString() },
      });
    }),
    vscode.languages.registerHoverProvider(goSelector, {
      async provideHover(doc, pos) {
        try {
          const res = await client.request<LSPHoverResult | null>("textDocument/hover", {
            textDocument: { uri: doc.uri.toString() },
            position: { line: pos.line, character: pos.character },
          });
          if (!res?.contents?.value) {
            return null;
          }
          const md = new vscode.MarkdownString(res.contents.value);
          md.isTrusted = false;
          const rng = res.range
            ? new vscode.Range(
                new vscode.Position(res.range.start.line, res.range.start.character),
                new vscode.Position(res.range.end.line, res.range.end.character)
              )
            : undefined;
          return new vscode.Hover(md, rng);
        } catch (err) {
          output.appendLine(`provideHover failed: ${err instanceof Error ? err.message : String(err)}`);
          return null;
        }
      },
    }),
    vscode.languages.registerDefinitionProvider(goSelector, {
      async provideDefinition(doc, pos) {
        try {
          const res = await client.request<LSPLocation | LSPLocation[] | null>("textDocument/definition", {
            textDocument: { uri: doc.uri.toString() },
            position: { line: pos.line, character: pos.character },
          });
          if (!res) {
            return null;
          }
          const list = Array.isArray(res) ? res : [res];
          return list.map(
            (loc) =>
              new vscode.Location(
                vscode.Uri.parse(loc.uri),
                new vscode.Range(
                  new vscode.Position(loc.range.start.line, loc.range.start.character),
                  new vscode.Position(loc.range.end.line, loc.range.end.character)
                )
              )
          );
        } catch (err) {
          output.appendLine(`provideDefinition failed: ${err instanceof Error ? err.message : String(err)}`);
          return null;
        }
      },
    }),
    vscode.languages.registerInlayHintsProvider(goSelector, {
      async provideInlayHints(doc, range) {
        try {
          const res = await client.request<LSPInlayHintResult[] | null>("textDocument/inlayHint", {
            textDocument: { uri: doc.uri.toString() },
            range: {
              start: { line: range.start.line, character: range.start.character },
              end: { line: range.end.line, character: range.end.character },
            },
          });
          if (!res || res.length === 0) {
            return [];
          }
          return res.map((h) => {
            const hint = new vscode.InlayHint(
              new vscode.Position(h.position.line, h.position.character),
              h.label
            );
            hint.paddingLeft = h.paddingLeft ?? true;
            hint.paddingRight = h.paddingRight ?? false;
            return hint;
          });
        } catch (err) {
          output.appendLine(`provideInlayHints failed: ${err instanceof Error ? err.message : String(err)}`);
          return [];
        }
      },
    })
  );
}

export function deactivate(): void {
  activeClient?.dispose();
  activeClient = null;
}
