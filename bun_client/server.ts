import { readdir, stat } from 'node:fs/promises';
import { networkInterfaces } from 'node:os';
import { join, relative, resolve } from 'node:path';
import { spawn } from 'bun';
import { type GetChatImageReply, parseChatImageParams } from './chat_images';
import { type GetImageReply, parseGitHubImageUrl } from './github_images';
import {
    commandRuns,
    LANGUAGE_SERVERS,
    LanguageServerResolver,
    lspWorkspaceFor,
    serverLanguage,
} from './lsp_languages';
import { readLocationLines } from './lsp_lines';
import {
    diffLspCheckout,
    diffLspWorkspace,
    type LspSession,
    LspSessionPool,
    startLspServer,
} from './lsp_pool';
import { lanAddresses, type NetworkInfo } from './network_addresses';
import { JsonRpcLineParser } from './rpc_framing';
import { isNotification, type JsonRpcNotification, ServerEventHub } from './server_events';
import { staticResponse } from './static_files';

let assets: Record<string, string> = {};
try {
    // @ts-expect-error
    const assetsModule = await import('./embedded_assets');
    assets = assetsModule.assets;
} catch (_e) {
    console.log('[Server] Embedded assets not found or broken, skipping...');
}

const SERVER_PATH = Bun.which('crs') || 'crs';
const DIFF_LSP_PATH = Bun.which('diff-lsp');

// The code viewer's language servers (lsp_languages.ts), looked up on PATH
// the first time a language is asked for.
const languageServers = new LanguageServerResolver({
    which: cmd => Bun.which(cmd),
    runs: argv => commandRuns(argv),
    now: () => Date.now(),
    retryMissingMs: 30_000,
});
Promise.all(Object.keys(LANGUAGE_SERVERS).map(lang => languageServers.resolve(lang))).then(
    found => {
        const names = found.filter(Boolean).map(s => `${s?.lang} (${s?.name})`);
        console.log(`[LSP] Available language servers: ${names.join(', ') || 'none'}`);
    }
);

// Resolve the project root.
// When compiled, import.meta.dir is a virtual path (/$bunfs/root).
// We must use a real path for the OS to spawn processes correctly.
function getProjectRoot() {
    const metaDir = import.meta.dir;
    if (metaDir.startsWith('/$bunfs')) {
        // If we are in bun_client directory, the project root is one level up
        const cwd = process.cwd();
        return cwd.endsWith('bun_client') ? resolve(cwd, '..') : cwd;
    }
    return resolve(metaDir, '..');
}

const PROJECT_ROOT = getProjectRoot();

// Language servers outlive the WebSocket that started them, so reopening a
// review (or expanding a hunk, which reconnects) finds its backends already
// indexed — see lsp_pool.ts. Each idle diff-lsp holds a gopls/rust-analyzer
// per language, so only a few are kept, and not for long.
const lspPool = new LspSessionPool({
    idleTimeoutMs: 20 * 60 * 1000,
    maxIdle: 4,
    start: startLspServer,
});
setInterval(() => lspPool.evictIdle(Date.now()), 60 * 1000).unref();

interface JsonRpcRequest {
    method: string;
    params: unknown[];
    id: number | string;
}

interface JsonRpcResponse {
    result?: unknown;
    error?: unknown;
    id: number | string;
}

class RpcBridge {
    private proc: ReturnType<typeof spawn>;
    private pending = new Map<
        string | number,
        { resolve: (val: unknown) => void; reject: (err: unknown) => void }
    >();
    private parser = new JsonRpcLineParser(msg => this.handleMessage(msg));
    private nextId = 1;
    /** Receives the notifications the server sends between replies. */
    public onNotification: (notification: JsonRpcNotification) => void = () => {};

    constructor() {
        console.log(`[RpcBridge] PROJECT_ROOT: ${PROJECT_ROOT}`);
        console.log(`[RpcBridge] Resolved SERVER_PATH: ${SERVER_PATH}`);

        this.proc = spawn([SERVER_PATH, '--server'], {
            cwd: PROJECT_ROOT,
            stdin: 'pipe',
            stdout: 'pipe',
            stderr: 'inherit',
            env: process.env,
        });

        this.readLoop();
    }

    private async readLoop() {
        const reader = this.proc.stdout.getReader();
        const decoder = new TextDecoder();
        try {
            while (true) {
                const { done, value } = await reader.read();
                if (done) break;
                this.parser.push(decoder.decode(value, { stream: true }));
            }
        } catch (e) {
            console.error('Error reading from server:', e);
        }
    }

    private handleMessage(msg: unknown) {
        if (isNotification(msg)) {
            this.onNotification(msg);
            return;
        }
        this.handleResponse(msg as JsonRpcResponse);
    }

    private handleResponse(res: JsonRpcResponse) {
        if (res.id !== undefined) {
            const pending = this.pending.get(res.id);
            if (pending) {
                const { resolve, reject } = pending;
                this.pending.delete(res.id);
                if (res.error) {
                    reject(res.error);
                } else {
                    resolve(res.result);
                }
            }
        }
    }

    public call(method: string, params: unknown[]): Promise<unknown> {
        // A counter, never reused while the bridge runs. The ids used to be
        // Date.now() + Math.random(), but at today's timestamps a double keeps
        // only about 12 bits of the fraction: two calls in the same
        // millisecond — opening a review fires a dozen at once — shared an id
        // one time in 4096, and one got the other's reply while the other
        // never returned.
        const id = this.nextId++;
        const req: JsonRpcRequest = { method, params, id };

        return new Promise((resolve, reject) => {
            this.pending.set(id, { resolve, reject });
            const data = JSON.stringify(req);
            // Go's jsonrpc (JSON-RPC 1.0) expects newline-delimited JSON.
            this.proc.stdin.write(`${data}\n`);
        });
    }
}

const bridge = new RpcBridge();

// Relay the server's notifications to the browser (GET /api/events), starting
// with its heartbeat. A crs too old to know Subscribe sends none; pages then
// never hear a heartbeat and show no connection status.
const serverEvents = new ServerEventHub();
bridge.onNotification = notification => serverEvents.publish(notification);
// 0 lets the server pick its default interval.
const HEARTBEAT_SECONDS = parseInt(process.env.CRS_HEARTBEAT_SECONDS || '0', 10) || 0;
bridge
    .call('RPCHandler.Subscribe', [{ IntervalSeconds: HEARTBEAT_SECONDS }])
    .then(reply => {
        const seconds = (reply as { interval_seconds?: number })?.interval_seconds;
        console.log(`[Events] Subscribed to server notifications (heartbeat every ${seconds}s)`);
    })
    .catch(err => {
        console.warn('[Events] The server did not accept a subscription; no heartbeats:', err);
    });

const CORS_HEADERS = {
    'Access-Control-Allow-Origin': '*',
    'Access-Control-Allow-Methods': 'POST, GET, OPTIONS, DELETE, PATCH',
    'Access-Control-Allow-Headers': 'Content-Type',
};

const SERVER_PORT = parseInt(process.env.CRS_PORT || '5172', 10);
// Every interface, so a phone on the same Wi-Fi can open the UI (Preferences
// shows a QR code for it). CRS_HOST=127.0.0.1 keeps it to this machine.
const SERVER_HOST = process.env.CRS_HOST || '0.0.0.0';

Bun.serve<{
    // Which session the socket can share, and how to start one if none can.
    key: string;
    langs: string[];
    argv: string[];
    /** Where a new server starts; its workspace root. */
    cwd?: string;
    session?: LspSession;
    peerId?: number;
}>({
    port: SERVER_PORT,
    hostname: SERVER_HOST,
    async fetch(req, server) {
        const url = new URL(req.url);

        if (url.pathname === '/api/lsp') {
            if (!DIFF_LSP_PATH) {
                return new Response('diff-lsp not found', { status: 404 });
            }
            // The client passes the tempfile it prepared via
            // /api/prepare-diff-lsp so diff-lsp reads exactly those init
            // params instead of whatever /tmp/diff_lsp_* file happens to be
            // newest (another tab or an emacs session may have written one).
            // Its contents also decide which running diff-lsp can serve it.
            const tempfile = url.searchParams.get('tempfile');
            if (!tempfile || !/^\/tmp\/diff_lsp_[A-Za-z0-9-]+$/.test(tempfile)) {
                return new Response('Missing or invalid tempfile', { status: 400 });
            }
            let workspace: ReturnType<typeof diffLspWorkspace>;
            try {
                workspace = diffLspWorkspace(await Bun.file(tempfile).text());
            } catch {
                return new Response('Tempfile not found', { status: 404 });
            }
            const checkout = await diffLspCheckout(workspace.root, workspace.worktree);

            const success = server.upgrade(req, {
                data: {
                    key: `${workspace.key}\0${checkout}`,
                    langs: workspace.langs,
                    argv: [DIFF_LSP_PATH, tempfile],
                },
            });
            if (success) return undefined;
            return new Response('Upgrade failed', { status: 500 });
        }

        if (url.pathname === '/api/lsp-file') {
            const lang = serverLanguage(url.searchParams.get('lang'));
            const languageServer = lang ? await languageServers.resolve(lang) : null;
            if (!languageServer) {
                return new Response('Language server not available', { status: 404 });
            }

            // One server per command and workspace root (see
            // /api/lsp-workspace): typescript and tsx files in a project
            // share a typescript-language-server. Without a root there's no
            // telling which workspace it is, so don't share.
            const root = url.searchParams.get('root');
            const argv = languageServer.argv;
            const key = root ? `${argv.join(' ')}\0${root}` : crypto.randomUUID();
            let cwd: string | undefined;
            try {
                if (root && (await stat(root)).isDirectory()) cwd = root;
            } catch {
                // Not on disk: start it wherever the bridge runs.
            }

            const success = server.upgrade(req, { data: { key, langs: [], argv, cwd } });
            if (success) return undefined;
            return new Response('Upgrade failed', { status: 500 });
        }

        // CORS
        if (req.method === 'OPTIONS') {
            return new Response(null, {
                headers: CORS_HEADERS,
            });
        }

        // Server-Sent Events: the server's notifications, as they arrive. The
        // stream is quiet between heartbeats, longer than Bun's idle timeout
        // allows, so this connection has none.
        if (url.pathname === '/api/events' && req.method === 'GET') {
            server.timeout(req, 0);
            return new Response(serverEvents.stream(), {
                headers: {
                    ...CORS_HEADERS,
                    'Content-Type': 'text/event-stream',
                    'Cache-Control': 'no-cache',
                },
            });
        }

        // Helper to handle RPC calls. `reply` shapes the body a successful
        // call answers with: `{ result }` unless an endpoint says otherwise.
        const handleRpc = async (
            method: string,
            params: unknown[],
            reply: (result: unknown) => unknown = result => ({ result })
        ) => {
            try {
                const result = await bridge.call(method, params);
                return new Response(JSON.stringify(reply(result)), {
                    headers: {
                        ...CORS_HEADERS,
                        'Content-Type': 'application/json',
                    },
                });
            } catch (err) {
                console.error(`RPC Error (${method}):`, err);
                return new Response(JSON.stringify({ error: err }), {
                    status: 500,
                    headers: {
                        ...CORS_HEADERS,
                        'Content-Type': 'application/json',
                    },
                });
            }
        };

        // Specialized Handlers for the "New JSON Format"
        if (url.pathname === '/api/get-pr' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.GetPR', [body]);
        }

        if (url.pathname === '/api/add-comment' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.AddComment', [body]);
        }

        if (url.pathname === '/api/edit-comment' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.EditComment', [body]);
        }

        if (url.pathname === '/api/delete-comment' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.DeleteComment', [body]);
        }

        if (url.pathname === '/api/resolve-thread' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.ResolveThread', [body]);
        }

        if (url.pathname === '/api/sync-pr' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.SyncPR', [body]);
        }

        if (url.pathname === '/api/get-adjacent-pr' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.GetAdjacentPR', [body]);
        }

        if (url.pathname === '/api/submit-review' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.SubmitReview', [body]);
        }

        if (url.pathname === '/api/reviews' && req.method === 'POST') {
            return handleRpc('RPCHandler.GetAllReviews', [{}]);
        }

        // The review list for other local tools (scripts, status bars,
        // editors), so they can read it from this bridge instead of starting
        // a `crs` of their own: `curl localhost:5172/api/prs`. Just the items,
        // as `{ "items": [...] }`, without the org-mode rendering.
        if (url.pathname === '/api/prs' && req.method === 'GET') {
            // Peek: a tool reading the list isn't a page showing it, so it
            // mustn't stop the server announcing changes to that page.
            return handleRpc('RPCHandler.GetAllReviews', [{ Peek: true }], result => ({
                items: (result as { items: unknown[] }).items,
            }));
        }

        if (url.pathname === '/api/set-feedback' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.SetFeedback', [body]);
        }

        if (url.pathname === '/api/remove-pr-comments' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.RemovePRComments', [body]);
        }

        if (url.pathname === '/api/get-hunk-context' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.GetHunkContext', [body]);
        }

        if (
            url.pathname === '/api/list-plugins' &&
            (req.method === 'POST' || req.method === 'GET')
        ) {
            return handleRpc('RPCHandler.ListPlugins', [{}]);
        }

        if (
            url.pathname === '/api/get-plugin-output' &&
            (req.method === 'POST' || req.method === 'GET')
        ) {
            let body: unknown;
            if (req.method === 'GET') {
                body = {
                    Owner: url.searchParams.get('owner'),
                    Repo: url.searchParams.get('repo'),
                    Number: parseInt(url.searchParams.get('number') || '0', 10),
                };
            } else {
                body = await req.json();
            }
            return handleRpc('RPCHandler.GetPluginOutput', [body]);
        }

        if (url.pathname === '/api/rerun-plugins' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.RerunPlugins', [body]);
        }

        if (url.pathname === '/api/rerun-section' && req.method === 'POST') {
            // Section workflow runs may wait on membershipMu and talk to
            // GitHub/Jira; disable Bun's idle timeout and let the Go server
            // bound execution.
            server.timeout(req, 0);
            const body = await req.json();
            return handleRpc('RPCHandler.RerunSection', [body]);
        }

        // AI features: list what the server offers, start a run (it happens in
        // the background), and poll the output while it reads "pending".
        if (
            url.pathname === '/api/list-ai-features' &&
            (req.method === 'POST' || req.method === 'GET')
        ) {
            return handleRpc('RPCHandler.ListAIFeatures', [{}]);
        }

        if (url.pathname === '/api/run-ai-feature' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.RunAIFeature', [body]);
        }

        if (
            url.pathname === '/api/get-ai-output' &&
            (req.method === 'POST' || req.method === 'GET')
        ) {
            let body: unknown;
            if (req.method === 'GET') {
                body = {
                    Owner: url.searchParams.get('owner'),
                    Repo: url.searchParams.get('repo'),
                    Number: parseInt(url.searchParams.get('number') || '0', 10),
                    Feature: url.searchParams.get('feature') || '',
                };
            } else {
                body = await req.json();
            }
            return handleRpc('RPCHandler.GetAIOutput', [body]);
        }

        // Filtered diffs: the PR's diff narrowed to the commits since a
        // baseline (the reviewer's last review, say), served from the cache.
        if (
            url.pathname === '/api/list-diff-filters' &&
            (req.method === 'POST' || req.method === 'GET')
        ) {
            return handleRpc('RPCHandler.ListDiffFilters', [{}]);
        }

        if (url.pathname === '/api/get-filtered-diff' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.GetFilteredDiff', [body]);
        }

        if (url.pathname === '/api/get-config' && (req.method === 'POST' || req.method === 'GET')) {
            return handleRpc('RPCHandler.GetConfig', [{}]);
        }

        if (url.pathname === '/api/update-config' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc('RPCHandler.UpdateConfig', [body]);
        }

        // Where another device on the network can open the UI.
        if (url.pathname === '/api/network' && req.method === 'GET') {
            const info: NetworkInfo = {
                port: server.port ?? SERVER_PORT,
                addresses: lanAddresses(networkInterfaces(), SERVER_HOST),
            };
            return new Response(JSON.stringify(info), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        if (url.pathname === '/api/check-lsp' && req.method === 'GET') {
            return new Response(JSON.stringify({ available: !!DIFF_LSP_PATH }), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        if (url.pathname === '/api/check-lsp-file' && req.method === 'GET') {
            const lang = serverLanguage(url.searchParams.get('lang'));
            const available = !!lang && !!(await languageServers.resolve(lang));
            return new Response(JSON.stringify({ available }), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        // Which language server the code viewer talks to for a file, and
        // where it's rooted (lsp_languages.ts): the project the file belongs
        // to, inside the PR's checkout.
        if (url.pathname === '/api/lsp-workspace' && req.method === 'POST') {
            const body = (await req.json()) as { checkout?: unknown; file?: unknown };
            const { checkout, file } = body ?? {};
            if (typeof checkout !== 'string' || !checkout || typeof file !== 'string' || !file) {
                return new Response(JSON.stringify({ error: 'checkout and file are required' }), {
                    status: 400,
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            }
            const workspace = await lspWorkspaceFor(languageServers, checkout, file);
            return new Response(JSON.stringify(workspace), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        // Serve a GitHub-hosted image embedded in a comment or review. The Go
        // server owns the download — it holds the token a private repo's
        // attachments require, and caching there means every client gets the
        // same images — so this hands back the file it cached.
        if (url.pathname === '/api/github-image' && req.method === 'GET') {
            const target = parseGitHubImageUrl(url.searchParams.get('url'));
            if (!target) {
                return new Response('Not a GitHub image URL', {
                    status: 400,
                    headers: CORS_HEADERS,
                });
            }
            try {
                const image = (await bridge.call('RPCHandler.GetImage', [
                    { URL: target.href },
                ])) as GetImageReply;
                if (!image?.okay || !image.path) {
                    console.error(`[Image] ${image?.error || 'no path'} for ${target.href}`);
                    return new Response('Image unavailable', {
                        status: 502,
                        headers: CORS_HEADERS,
                    });
                }
                const file = Bun.file(image.path);
                if (!(await file.exists())) {
                    console.error(`[Image] cached file is gone: ${image.path}`);
                    return new Response('Image unavailable', {
                        status: 502,
                        headers: CORS_HEADERS,
                    });
                }
                return new Response(file, {
                    headers: {
                        ...CORS_HEADERS,
                        'Content-Type': image.content_type || 'application/octet-stream',
                        // The same screenshot re-renders on every keystroke in
                        // a reply box.
                        'Cache-Control': 'private, max-age=600',
                    },
                });
            } catch (err) {
                console.error(`[Image] could not load ${target.href}:`, err);
                return new Response('Image unavailable', { status: 502, headers: CORS_HEADERS });
            }
        }

        // Serve an image a review chat message attached, from the chat's
        // working directory on this machine: the Go server says where it is.
        if (url.pathname === '/api/chat-image' && req.method === 'GET') {
            const wanted = parseChatImageParams(url.searchParams);
            if (!wanted) {
                return new Response('Not a chat image', { status: 400, headers: CORS_HEADERS });
            }
            try {
                const image = (await bridge.call('RPCHandler.GetChatImage', [
                    { ChatID: wanted.chat, File: wanted.file },
                ])) as GetChatImageReply;
                const file = image?.okay && image.path ? Bun.file(image.path) : null;
                if (!file || !(await file.exists())) {
                    return new Response(image?.error || 'No such image', {
                        status: 404,
                        headers: CORS_HEADERS,
                    });
                }
                return new Response(file, {
                    headers: {
                        ...CORS_HEADERS,
                        'Content-Type': image.content_type || 'application/octet-stream',
                        // Named by its content, so it never changes.
                        'Cache-Control': 'private, max-age=86400, immutable',
                    },
                });
            } catch (err) {
                console.error(`[Chat image] could not load ${wanted.file}:`, err);
                return new Response('Image unavailable', { status: 502, headers: CORS_HEADERS });
            }
        }

        // Read file contents from repository
        if (url.pathname === '/api/read-file' && req.method === 'POST') {
            const body = await req.json();
            const { repoPath, filePath } = body;

            if (!filePath) {
                return new Response(JSON.stringify({ error: 'filePath is required' }), {
                    status: 400,
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            }

            let resolved: string;

            // If filePath is absolute, use it directly
            if (filePath.startsWith('/')) {
                resolved = filePath;
            } else if (repoPath) {
                // Security: Ensure filePath is within repoPath
                resolved = resolve(repoPath, filePath);
                if (!resolved.startsWith(repoPath)) {
                    return new Response(JSON.stringify({ error: 'Invalid path' }), {
                        status: 400,
                        headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                    });
                }
            } else {
                return new Response(
                    JSON.stringify({
                        error: 'Either absolute filePath or repoPath is required',
                    }),
                    {
                        status: 400,
                        headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                    }
                );
            }

            const file = Bun.file(resolved);
            if (await file.exists()) {
                const content = await file.text();
                return new Response(JSON.stringify({ content }), {
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            }
            return new Response(JSON.stringify({ error: 'File not found' }), {
                status: 404,
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        // List files in repository recursively
        if (url.pathname === '/api/list-files' && req.method === 'POST') {
            const body = await req.json();
            const { repoPath } = body;

            if (!repoPath) {
                return new Response(JSON.stringify({ error: 'repoPath is required' }), {
                    status: 400,
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            }

            try {
                const listFilesRecursive = async (
                    dir: string,
                    baseDir: string
                ): Promise<string[]> => {
                    const entries = await readdir(dir, { withFileTypes: true });
                    const files: string[] = [];

                    for (const entry of entries) {
                        const name = entry.name;
                        if (
                            name === 'node_modules' ||
                            name === '.git' ||
                            name === '.next' ||
                            name === 'dist'
                        )
                            continue;

                        const res = resolve(dir, name);
                        if (entry.isDirectory()) {
                            files.push(...(await listFilesRecursive(res, baseDir)));
                        } else {
                            files.push(relative(baseDir, res));
                        }
                    }
                    return files;
                };

                const files = await listFilesRecursive(repoPath, repoPath);
                return new Response(JSON.stringify({ files }), {
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            } catch (err) {
                console.error('Error listing files:', err);
                return new Response(JSON.stringify({ error: String(err) }), {
                    status: 500,
                    headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
                });
            }
        }

        // The text on each line an LSP answer points at (see lsp_lines.ts).
        if (url.pathname === '/api/lsp-lines' && req.method === 'POST') {
            const body = (await req.json()) as { locations?: unknown };
            const locations = Array.isArray(body?.locations) ? body.locations : [];
            return new Response(JSON.stringify({ lines: await readLocationLines(locations) }), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        if (url.pathname === '/api/prepare-diff-lsp' && req.method === 'POST') {
            const body = await req.json();
            const { project, root, buffer, type, content, worktree } = body;
            // Always exactly 5 header lines — the frontend's LSP line offset
            // depends on it. A missing worktree becomes an empty value
            // (never the string "undefined"), which diff-lsp ignores.
            const header = `Project: ${project}
Root: ${root}
Worktree: ${worktree || ''}
Buffer: ${buffer}
Type: ${type}
`;
            const fullContent = header + content;
            const filename = `diff_lsp_${crypto.randomUUID()}-bun`;
            const filePath = join('/tmp', filename);
            await Bun.write(filePath, fullContent);
            return new Response(JSON.stringify({ path: filePath }), {
                headers: { ...CORS_HEADERS, 'Content-Type': 'application/json' },
            });
        }

        // Generic legacy RPC endpoint
        if (url.pathname === '/api/rpc' && req.method === 'POST') {
            const body = await req.json();
            return handleRpc(body.method, body.params);
        }

        // Serve static files
        let path = url.pathname;
        if (path === '/') path = '/index.html';

        // 0. Development proxy to Vite
        if (process.env.NODE_ENV === 'development') {
            try {
                const viteUrl = new URL(path, 'http://localhost:5173');
                const response = await fetch(viteUrl.toString());
                if (response.ok) {
                    // Forward the response with corrected headers if needed
                    return new Response(response.body, {
                        status: response.status,
                        headers: response.headers,
                    });
                }
            } catch (_e) {
                // Vite might not be up yet, continue to other fallback routes
            }
        }

        // 1. Try embedded assets (for single-binary distribution)
        if (assets[path]) {
            return staticResponse(req, assets[path], path);
        }

        // 2. Fallback to disk (for development)
        const publicPath = resolve(import.meta.dir, 'frontend/dist');
        const filePath = resolve(publicPath, path.substring(1));

        if (filePath.startsWith(publicPath)) {
            const file = Bun.file(filePath);
            if (await file.exists()) {
                return staticResponse(req, filePath, path);
            }
        }

        // 3. SPA fallback: serve index.html
        if (assets['/index.html']) {
            return staticResponse(req, assets['/index.html'], '/index.html');
        }

        const indexPath = resolve(import.meta.dir, 'frontend/dist/index.html');
        const indexFile = Bun.file(indexPath);
        if (await indexFile.exists()) {
            return staticResponse(req, indexPath, '/index.html');
        }

        return new Response('Not Found', { status: 404 });
    },
    websocket: {
        open(ws) {
            const { key, langs, argv, cwd } = ws.data;
            let session: LspSession;
            try {
                session = lspPool.acquire(key, langs, argv, cwd);
            } catch (e) {
                console.error(`[LSP] Could not start ${argv.join(' ')}:`, e);
                ws.close(1011, 'Could not start the language server');
                return;
            }
            ws.data.session = session;
            ws.data.peerId = session.attach({
                send: body => ws.send(body),
                close: (code, reason) => ws.close(code, reason),
            });
            console.log(
                `[LSP] Client attached to ${argv[0]} (${session.peerCount} attached, ${lspPool.size} running)`
            );
        },
        message(ws, message) {
            const { session, peerId } = ws.data;
            if (!session || peerId === undefined) return;
            const body = typeof message === 'string' ? message : new TextDecoder().decode(message);
            session.fromPeer(peerId, body);
        },
        close(ws) {
            const { session, peerId } = ws.data;
            if (!session || peerId === undefined) return;
            lspPool.release(session, peerId, Date.now());
        },
    },
});

console.log(`Bun server running on http://localhost:${SERVER_PORT}`);
for (const { address, interface: name } of lanAddresses(networkInterfaces(), SERVER_HOST)) {
    console.log(`  on the network: http://${address}:${SERVER_PORT}${name ? ` (${name})` : ''}`);
}
