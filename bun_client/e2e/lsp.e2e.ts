// LSP integration: the bridge's WebSocket <-> stdio relay, the diff-lsp
// tempfile handshake, and the review UI's use of both language server modes
// (diff-lsp for the diff, a per-language server for the code viewer, which
// navigates the checkout like an editor would).

import { readFileSync } from 'node:fs';
import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { FIXTURE_REPO, WIDGETS_DIFF } from './fixtures/prs';
import { NO_LSP_PORT, urlFor } from './harness/config';
import {
    clickWord,
    diffRow,
    expect,
    openReview,
    PR42,
    test,
    type LspLog,
    type LspMessage,
} from './harness/test';

const DIFF_LINES = WIDGETS_DIFF.split('\n');
const lineIndex = (prefix: string) => DIFF_LINES.findIndex(l => l.startsWith(prefix));

/** Minimal LSP-over-WebSocket client, the same protocol the frontend speaks. */
async function connect(url: string) {
    const ws = new WebSocket(url);
    const pending = new Map<number, (msg: any) => void>();
    const notifications: LspMessage[] = [];
    ws.onmessage = event => {
        const msg = JSON.parse(String(event.data));
        if (msg.id !== undefined && pending.has(msg.id)) {
            pending.get(msg.id)!(msg);
            pending.delete(msg.id);
        } else {
            notifications.push(msg);
        }
    };
    await new Promise<void>((resolve, reject) => {
        ws.onopen = () => resolve();
        ws.onerror = () => reject(new Error(`could not connect to ${url}`));
    });
    let nextId = 1;
    return {
        ws,
        notifications,
        request(method: string, params: unknown = {}): Promise<any> {
            const id = nextId++;
            return new Promise(resolve => {
                pending.set(id, resolve);
                ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
            });
        },
        notify(method: string, params: unknown = {}) {
            ws.send(JSON.stringify({ jsonrpc: '2.0', method, params }));
        },
        close() {
            ws.close();
        },
    };
}

const wsUrl = (baseURL: string, path: string) => `${baseURL.replace(/^http/, 'ws')}${path}`;

function isAlive(pid: number) {
    try {
        process.kill(pid, 0);
        return true;
    } catch {
        return false;
    }
}

/**
 * Write a diff-lsp init tempfile through the bridge. The bridge pools one
 * diff-lsp per root + worktree + languages, so passing a fresh `worktree`
 * (diff-lsp falls back to the root when it doesn't exist) guarantees a new
 * server rather than one an earlier test left running.
 */
async function prepareTempfile(request: APIRequestContext, worktree = '') {
    const res = await request.post('/api/prepare-diff-lsp', {
        data: {
            project: 'widgets',
            root: FIXTURE_REPO,
            buffer: 'PR #42',
            type: 'code-review',
            content: WIDGETS_DIFF,
            worktree,
        },
    });
    expect(res.ok()).toBe(true);
    return (await res.json()).path as string;
}

/** The floating LSP popover anchored to a diff row or code viewer line. */
function popover(page: Page) {
    return page.getByRole('button', { name: 'Close', exact: true }).locator('..');
}

/** One titled section of an LSP popover: "Definition", "References (3)", ... */
function section(container: Locator, title: string) {
    return container.getByText(title, { exact: true }).locator('..');
}

/**
 * A section's locations as "<path shown>:<line>", in display order. Rows are
 * grouped under a header naming the file relative to the repo.
 */
function locations(sec: Locator): Promise<string[]> {
    return sec.evaluate(el =>
        [...el.querySelectorAll('.lsp-location-row')].map(
            row =>
                `${row.parentElement!.firstElementChild!.textContent}:${row.firstElementChild!.textContent}`
        )
    );
}

/** The row in a section pointing at the line containing `code`. */
function locationRow(sec: Locator, code: string) {
    return sec.locator('.lsp-location-row').filter({ hasText: code });
}

test.describe('LSP bridge', () => {
    test('reports which language servers are on PATH', async ({ request }) => {
        expect(await (await request.get('/api/check-lsp')).json()).toEqual({ available: true });
        for (const lang of ['typescript', 'tsx', 'javascript', 'go']) {
            const res = await request.get(`/api/check-lsp-file?lang=${lang}`);
            expect(await res.json(), lang).toEqual({ available: true });
        }
        for (const lang of ['rust', 'python', 'toString', '']) {
            const res = await request.get(`/api/check-lsp-file?lang=${lang}`);
            expect(await res.json(), lang).toEqual({ available: false });
        }
        const refused = await request.get('/api/lsp-file?lang=rust');
        expect(refused.status()).toBe(404);
    });

    test('tells the code viewer which server a file gets, and where it is rooted', async ({
        request,
    }) => {
        const workspace = async (file: string) => {
            const res = await request.post('/api/lsp-workspace', {
                data: { checkout: FIXTURE_REPO, file },
            });
            expect(res.ok(), file).toBe(true);
            return res.json();
        };
        // The fixture repo has no package.json or go.mod, so its servers are
        // rooted at the checkout.
        expect(await workspace('src/greet.ts')).toEqual({
            available: true,
            lang: 'typescript',
            languageId: 'typescript',
            root: FIXTURE_REPO,
            server: 'typescript-language-server',
            outside: false,
        });
        expect(await workspace('web/App.tsx')).toMatchObject({
            lang: 'typescript',
            languageId: 'typescriptreact',
        });
        expect(await workspace(`${FIXTURE_REPO}/cmd/tool/main.go`)).toMatchObject({
            available: true,
            lang: 'go',
            server: 'gopls',
            root: FIXTURE_REPO,
        });
        // The standard library, reached through a definition.
        expect(await workspace('/usr/lib/go/src/fmt/print.go')).toMatchObject({
            available: true,
            lang: 'go',
            outside: true,
        });
        expect(await workspace('src/lib.rs')).toMatchObject({
            available: false,
            lang: 'rust',
            server: 'rust-analyzer',
        });
        expect(await workspace('app/main.py')).toMatchObject({
            available: false,
            lang: 'python',
            server: 'pyright-langserver',
        });
        expect(await workspace('README.md')).toMatchObject({ available: false, lang: '' });
        const missing = await request.post('/api/lsp-workspace', { data: { file: 'a.go' } });
        expect(missing.status()).toBe(400);
    });

    test('starts the Go server for a Go workspace', async ({ lsp, baseURL }) => {
        // A root of its own, so no server an earlier run left idle answers.
        const root = `/nonexistent/${crypto.randomUUID()}`;
        const client = await connect(
            wsUrl(baseURL!, `/api/lsp-file?lang=go&root=${encodeURIComponent(root)}`)
        );
        await client.request('initialize', { processId: null, rootUri: `file://${root}` });
        // gopls is started as `gopls serve`.
        expect(lsp.spawns('file').map(s => s.argv)).toEqual([['file', 'serve']]);
        client.close();
    });

    test("answers the server's own requests, and relays its progress", async ({ lsp, baseURL }) => {
        const root = `/nonexistent/${crypto.randomUUID()}`;
        const client = await connect(
            wsUrl(baseURL!, `/api/lsp-file?lang=typescript&root=${encodeURIComponent(root)}`)
        );
        await client.request('initialize', { processId: null, rootUri: `file://${root}` });
        client.notify('initialized');

        // The fake asks for its configuration once initialized, as pyright
        // does, under an id the client's initialize also used.
        await expect
            .poll(() => lsp.responses('file'))
            .toContainEqual({
                jsonrpc: '2.0',
                id: 1,
                result: [null],
            });

        await client.request('e2e/progress', {
            token: 'job',
            value: { kind: 'begin', title: 'Indexing', percentage: 10 },
        });
        await expect
            .poll(() => lsp.responses('file'))
            .toContainEqual({
                jsonrpc: '2.0',
                id: 'create-job',
                result: null,
            });
        await expect
            .poll(() => client.notifications.filter(n => n.method === '$/progress'))
            .toHaveLength(1);
        // The client heard the progress, never the requests the bridge answered.
        expect(client.notifications.filter(n => n.id !== undefined)).toEqual([]);

        await client.request('e2e/progress', { token: 'job', value: { kind: 'end' } });
        client.close();
    });

    test('writes the 5-line tempfile header diff-lsp parses', async ({ request }) => {
        const path = await prepareTempfile(request);
        expect(path).toMatch(/^\/tmp\/diff_lsp_[A-Za-z0-9-]+$/);

        const lines = readFileSync(path, 'utf-8').split('\n');
        expect(lines.slice(0, 5)).toEqual([
            'Project: widgets',
            `Root: ${FIXTURE_REPO}`,
            // No worktree: an empty value, never the string "undefined".
            'Worktree: ',
            'Buffer: PR #42',
            'Type: code-review',
        ]);
        expect(lines.slice(5).join('\n')).toBe(WIDGETS_DIFF);
    });

    test('relays framed LSP messages both ways over the WebSocket', async ({
        request,
        lsp,
        baseURL,
    }) => {
        const tempfile = await prepareTempfile(request, `/nonexistent/${crypto.randomUUID()}`);
        const client = await connect(
            wsUrl(baseURL!, `/api/lsp?tempfile=${encodeURIComponent(tempfile)}`)
        );

        const init = await client.request('initialize', { processId: null, rootUri: null });
        expect(init.result.capabilities).toMatchObject({
            hoverProvider: true,
            definitionProvider: true,
            referencesProvider: true,
        });
        client.notify('initialized');
        await expect
            .poll(() => client.notifications.map(n => n.method))
            .toContain('window/logMessage');

        // The bridge pinned diff-lsp to the tempfile it was handed.
        const [spawn] = lsp.spawns('diff');
        expect(spawn.argv).toEqual(['diff', tempfile]);
        expect(spawn.header).toMatchObject({ Root: FIXTURE_REPO, Type: 'code-review' });

        // Content-Length counts bytes: multi-byte text must survive both
        // directions, including a reply that arrives split mid-character.
        const payload = { text: 'héllo ✓ 世界 🚀', big: 'x'.repeat(200_000) };
        const echo = await client.request('e2e/echo', payload);
        expect(echo.result).toEqual({ echo: payload, split: true });

        // Several requests in flight come back matched to their ids. Positions
        // are 1-indexed tempfile lines (5 header lines, then the diff) and raw
        // diff columns.
        const i = lineIndex('+const message');
        const at = {
            textDocument: { uri: `file://${tempfile}` },
            position: { line: i + 6, character: DIFF_LINES[i].indexOf('formatGreeting') + 3 },
        };
        const [hover, defs, refs] = await Promise.all([
            client.request('textDocument/hover', at),
            client.request('textDocument/definition', at),
            client.request('textDocument/references', {
                ...at,
                context: { includeDeclaration: true },
            }),
        ]);
        expect(hover.result.contents.value).toContain('hovered `formatGreeting` at src/main.ts:3');
        expect(defs.result[0].uri).toBe(`file://${FIXTURE_REPO}/src/greet.ts`);
        expect(refs.result).toHaveLength(3);

        client.close();
    });

    test('shares one diff-lsp between sockets for the same workspace', async ({
        request,
        lsp,
        baseURL,
    }) => {
        const worktree = `/nonexistent/${crypto.randomUUID()}`;
        const first = await prepareTempfile(request, worktree);
        const second = await prepareTempfile(request, worktree);
        const a = await connect(wsUrl(baseURL!, `/api/lsp?tempfile=${encodeURIComponent(first)}`));
        const b = await connect(wsUrl(baseURL!, `/api/lsp?tempfile=${encodeURIComponent(second)}`));

        // One process; the second initialize is answered from the first.
        const [initA, initB] = [await a.request('initialize'), await b.request('initialize')];
        expect(initB.result).toEqual(initA.result);
        expect(lsp.spawns('diff')).toHaveLength(1);
        expect(lsp.received('diff', 'initialize')).toHaveLength(1);
        a.notify('initialized');
        b.notify('initialized');
        await expect.poll(() => lsp.received('diff', 'initialized').length).toBe(1);

        // Both clients number their requests from 1; each gets its own answer,
        // resolved against its own document.
        for (const [client, tempfile] of [
            [a, first],
            [b, second],
        ] as const) {
            client.notify('textDocument/didOpen', {
                textDocument: {
                    uri: `file://${tempfile}`,
                    languageId: 'diff',
                    version: 1,
                    text: '',
                },
            });
        }
        const i = lineIndex('+const message');
        const at = (tempfile: string, word: string) => ({
            textDocument: { uri: `file://${tempfile}` },
            position: { line: i + 6, character: DIFF_LINES[i].indexOf(word) + 2 },
        });
        const [hoverA, hoverB] = await Promise.all([
            a.request('textDocument/hover', at(first, 'formatGreeting')),
            b.request('textDocument/hover', at(second, 'message')),
        ]);
        expect(hoverA.result.contents.value).toContain('hovered `formatGreeting`');
        expect(hoverB.result.contents.value).toContain('hovered `message`');

        // A socket leaving closes its documents but leaves the server up for
        // the next review of this workspace.
        const { pid } = lsp.spawns('diff')[0];
        a.close();
        await expect
            .poll(() =>
                lsp.received('diff', 'textDocument/didClose').map(m => m.params.textDocument.uri)
            )
            .toEqual([`file://${first}`]);
        b.close();
        await expect.poll(() => lsp.received('diff', 'textDocument/didClose').length).toBe(2);
        expect(isAlive(pid)).toBe(true);
        expect(lsp.received('diff', 'shutdown')).toHaveLength(0);
    });

    test('refuses a diff-lsp socket without a valid tempfile', async ({ request, lsp }) => {
        const bad = await request.get(`/api/lsp?tempfile=${encodeURIComponent('/etc/passwd')}`);
        expect(bad.status()).toBe(400);
        expect((await request.get('/api/lsp')).status()).toBe(400);
        const missing = await request.get('/api/lsp?tempfile=/tmp/diff_lsp_does-not-exist');
        expect(missing.status()).toBe(404);
        expect(lsp.spawns('diff')).toHaveLength(0);
    });

    test('spawns the per-language server for the code viewer', async ({ lsp, baseURL }) => {
        // Without a root the bridge can't tell which workspace this is, so
        // it never shares: a fresh server every time.
        const client = await connect(wsUrl(baseURL!, '/api/lsp-file?lang=typescript'));
        const init = await client.request('initialize', {
            processId: null,
            rootUri: `file://${FIXTURE_REPO}`,
        });
        expect(init.result.serverInfo.name).toBe('crs-e2e-fake-file');
        expect(lsp.spawns('file')).toHaveLength(1);
        client.close();
    });
});

test.describe('LSP in the review diff', () => {
    async function openAndConnect(page: Page, lsp: LspLog) {
        await openReview(page);
        return lsp.waitForDidOpen('diff');
    }

    test('hands diff-lsp the PR diff it is showing', async ({ page, lsp }) => {
        const open = await openAndConnect(page, lsp);

        // The document is the init tempfile: header, then the diff.
        const { uri } = open.params.textDocument;
        const tempfile = uri.replace('file://', '');
        expect(tempfile).toMatch(/^\/tmp\/diff_lsp_/);
        expect(open.params.textDocument).toMatchObject({ languageId: 'diff', text: WIDGETS_DIFF });
        const lines = readFileSync(tempfile, 'utf-8').split('\n');
        expect(lines.slice(0, 5)).toEqual([
            'Project: widgets',
            `Root: ${FIXTURE_REPO}`,
            'Worktree: ',
            'Buffer: PR #42',
            'Type: code-review',
        ]);
        expect(lines.slice(5).join('\n')).toBe(WIDGETS_DIFF);
    });

    test("keeps a new file's mode from passing for its name", async ({ page, backend, lsp }) => {
        // As the server sends a new file: diff-lsp would read "new file mode
        // 100644" as Magit's "new file   <name>".
        const header = 'diff --git a/README.md b/README.md\n';
        const mode = 'new file mode 100644\n';
        await backend.updatePR(PR42, { ReplaceInDiff: [header, header + mode] });
        const open = await openAndConnect(page, lsp);

        // The line is blank, and still there: positions count it.
        const text = WIDGETS_DIFF.replace(header, `${header}\n`);
        expect(open.params.textDocument.text).toBe(text);
        const tempfile = open.params.textDocument.uri.replace('file://', '');
        expect(readFileSync(tempfile, 'utf-8').split('\n').slice(5).join('\n')).toBe(text);
        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await expect(popover(page)).toContainText('hovered formatGreeting at src/main.ts:3');
    });

    test('reopening a review reuses the running diff-lsp', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);
        const running = lsp.spawns('diff').length;

        await page.reload();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        await expect.poll(() => lsp.received('diff', 'textDocument/didOpen').length).toBe(2);
        expect(lsp.spawns('diff')).toHaveLength(running);
        // The reload's socket closed the first page's document for it.
        expect(lsp.received('diff', 'textDocument/didClose')).toHaveLength(1);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await expect(page.getByText('References (3)')).toBeVisible();
    });

    test('shows hover, definition, type and references for a clicked symbol', async ({
        page,
        lsp,
    }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');

        const info = popover(page);
        await expect(info.locator('code').first()).toHaveText(
            'export function formatGreeting(greeting: Greeting): string'
        );
        await expect(info).toContainText('hovered formatGreeting at src/main.ts:3');
        await expect(page.getByText('References (3)')).toBeVisible();
        expect(await locations(section(info, 'Definition'))).toEqual(['src/greet.ts:8']);
        expect(await locations(section(info, 'Type Definition'))).toEqual(['src/greet.ts:3']);
        expect(await locations(section(info, 'References (3)'))).toEqual([
            'src/greet.ts:8',
            'src/main.ts:1',
            'src/main.ts:3',
        ]);
        // Each location shows its line of code, read from the checkout, with
        // the symbol marked.
        const declaration = locationRow(section(info, 'Definition'), 'export function');
        await expect(declaration).toContainText(
            'export function formatGreeting(greeting: Greeting): string {'
        );
        await expect(declaration.locator('mark')).toHaveText('formatGreeting');

        // All four queries went out for the same position: the diff line's
        // index + 6 (5 header lines, 1-indexed) and the column + 1 (the +/-
        // prefix), landing inside the word that was clicked.
        const hover = lsp.received('diff', 'textDocument/hover').at(-1)!;
        const { line, character } = hover.params.position;
        expect(line).toBe(lineIndex('+const message') + 6);
        const raw = DIFF_LINES[line - 6];
        const start = raw.indexOf('formatGreeting');
        expect(character).toBeGreaterThanOrEqual(start);
        expect(character).toBeLessThan(start + 'formatGreeting'.length);
        for (const method of ['references', 'definition', 'typeDefinition']) {
            const req = lsp.received('diff', `textDocument/${method}`).at(-1)!;
            expect(req.params.position, method).toEqual(hover.params.position);
        }
    });

    test('maps context lines in other files too', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'export interface Greeting {'), 'Greeting');
        const info = popover(page);
        await expect(info.locator('code').first()).toHaveText('export interface Greeting');
        await expect(info).toContainText('hovered Greeting at src/greet.ts:3');
        await expect(info.getByText('References (3)')).toBeVisible();
    });

    test('shows nothing for a word the server knows nothing about', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'console.log(message);'), 'console');
        await expect.poll(() => lsp.received('diff', 'textDocument/references').length).toBe(1);
        await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
        await expect(page.getByText(/^References/)).toHaveCount(0);
    });

    test('clicking the symbol again or pressing Escape dismisses the popover', async ({
        page,
        lsp,
    }) => {
        await openAndConnect(page, lsp);
        const row = diffRow(page, 'const message = formatGreeting(');
        const refs = page.getByText('References (3)');

        await clickWord(row, 'formatGreeting');
        await expect(refs).toBeVisible();
        await clickWord(row, 'formatGreeting');
        await expect(refs).toHaveCount(0);

        await clickWord(row, 'formatGreeting');
        await expect(refs).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(refs).toHaveCount(0);

        // Dismissing only clears the display; the next click queries afresh.
        await clickWord(row, 'formatGreeting');
        await expect(refs).toBeVisible();
        expect(lsp.received('diff', 'textDocument/hover')).toHaveLength(3);
    });

    // The x sits over the next diff row. The popover is a child of its row, so
    // hovering it hovers the row: a row hover style that makes a stacking
    // context (a `filter`, as .hover-line once had) sinks the popover under
    // the rows that follow, and the click queries the next line instead.
    test('the close button dismisses the popover', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await expect(page.getByText('References (3)')).toBeVisible();
        await page.getByRole('button', { name: 'Close', exact: true }).click({ timeout: 3_000 });
        await expect(page.getByText('References (3)')).toHaveCount(0, { timeout: 3_000 });
        expect(lsp.received('diff', 'textDocument/hover')).toHaveLength(1);
    });

    test('keeps LSP info open while a comment is written', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        const refs = page.getByText('References (3)');
        await expect(refs).toBeVisible();

        // A line comment leaves the floating popover up beside the form.
        await page.getByTitle('Add comment to src/main.ts:4').click();
        await expect(page.getByText('Commenting on src/main.ts:4')).toBeVisible();
        await expect(refs).toBeVisible();
    });

    test('opens a definition in the code viewer, backed by its own language server', async ({
        page,
        lsp,
    }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await locationRow(section(popover(page), 'Definition'), 'export function').click();

        // The viewer reads the file from the checkout and starts the
        // TypeScript server rooted at the repo.
        await expect(page.getByText('(line 8)')).toBeVisible();
        await expect(page.getByTitle('Language server connected')).toBeVisible();
        await expect(page.locator('[data-line="8"]')).toContainText(
            'export function formatGreeting(greeting: Greeting): string {'
        );

        // The server is pooled per repo, so it may already be initialized.
        for (const init of lsp.received('file', 'initialize')) {
            expect(init.params.rootUri).toBe(`file://${FIXTURE_REPO}`);
        }
        const open = await lsp.waitForDidOpen('file');
        expect(open.params.textDocument).toMatchObject({
            uri: `file://${FIXTURE_REPO}/src/greet.ts`,
            languageId: 'typescript',
            text: readFileSync(`${FIXTURE_REPO}/src/greet.ts`, 'utf-8'),
        });

        // Clicking in the viewer queries the file server with plain 0-indexed
        // positions.
        await clickWord(page.locator('[data-line="8"]'), 'Greeting', 1);
        await expect(page.getByText('hovered Greeting at src/greet.ts:8')).toBeVisible();
        const hover = lsp.received('file', 'textDocument/hover').at(-1)!;
        expect(hover.params.textDocument.uri).toBe(`file://${FIXTURE_REPO}/src/greet.ts`);
        expect(hover.params.position.line).toBe(7);
    });

    test('follows a reference to another file inside the code viewer', async ({ page, lsp }) => {
        await openAndConnect(page, lsp);

        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await locationRow(section(popover(page), 'Definition'), 'export function').click();
        await expect(page.getByTitle('Language server connected')).toBeVisible();
        await lsp.waitForDidOpen('file');

        // The diff's popover stays open underneath; the viewer's renders last.
        await clickWord(page.locator('[data-line="8"]'), 'formatGreeting');
        await expect(page.getByText('hovered formatGreeting at src/greet.ts:8')).toBeVisible();
        const viewerRefs = section(page.locator('body'), 'References (3)').last();
        await locationRow(viewerRefs, 'const message').click();

        // The viewer switches files and opens the new one with its server.
        await expect(page.locator('[data-line="3"]')).toContainText(
            "const message = formatGreeting({ name: 'world', punctuation: '!' });"
        );
        await expect
            .poll(() =>
                lsp
                    .received('file', 'textDocument/didOpen')
                    .map(m => m.params.textDocument.uri as string)
            )
            .toContain(`file://${FIXTURE_REPO}/src/main.ts`);
    });
});

test.describe('LSP disabled', () => {
    test('a PR whose repo is not cloned never starts diff-lsp', async ({ page, lsp }) => {
        await openReview(
            page,
            { owner: 'acme', repo: 'gadgets', number: 7 },
            'Fix gadget overflow'
        );

        await expect(page.getByText('Repo not found locally. LSP disabled.')).toBeVisible();
        await clickWord(diffRow(page, 'const MaxWidth = 120'), 'MaxWidth');
        await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
        expect(lsp.spawns('diff')).toHaveLength(0);
    });

    test.describe('without diff-lsp installed', () => {
        test.use({ baseURL: urlFor(NO_LSP_PORT) });

        test('the bridge reports nothing available', async ({ request }) => {
            expect(await (await request.get('/api/check-lsp')).json()).toEqual({
                available: false,
            });
            expect(await (await request.get('/api/check-lsp-file?lang=typescript')).json()).toEqual(
                { available: false }
            );
        });

        test('the review warns and code clicks do nothing', async ({ page, lsp }) => {
            await openReview(page);

            await expect(page.getByText('LSP not active')).toBeVisible();
            await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
            await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
            expect(lsp.spawns('diff')).toHaveLength(0);

            // Commenting still works without LSP.
            await page.getByTitle('Add comment to src/main.ts:4').click();
            await expect(page.getByText('Commenting on src/main.ts:4')).toBeVisible();
            await expect(page.getByText('LSP Info')).toHaveCount(0);
        });

        test('refuses LSP sockets', async ({ request }) => {
            const tempfile = await prepareTempfile(request);
            const diff = await request.get(`/api/lsp?tempfile=${encodeURIComponent(tempfile)}`);
            expect(diff.status()).toBe(404);
            expect((await request.get('/api/lsp-file?lang=typescript')).status()).toBe(404);
        });
    });
});

test.describe('Code viewer navigation', () => {
    /** Opens formatGreeting's declaration (src/greet.ts:8) from the diff, as a reviewer would. */
    async function openViewer(page: Page, lsp: LspLog) {
        await openReview(page);
        await lsp.waitForDidOpen('diff');
        await clickWord(diffRow(page, 'const message = formatGreeting('), 'formatGreeting');
        await locationRow(section(popover(page), 'Definition'), 'export function').click();
        await expect(page.getByText('(line 8)')).toBeVisible();
        await expect(page.getByTitle('Language server connected')).toBeVisible();
        await lsp.waitForDidOpen('file');
    }

    const line = (page: Page, n: number) => page.locator(`[data-line="${n}"]`);
    const back = (page: Page) => page.getByRole('button', { name: 'Back', exact: true });
    const forward = (page: Page) => page.getByRole('button', { name: 'Forward', exact: true });

    test('Ctrl+click goes straight to a definition; Back and Forward retrace it', async ({
        page,
        lsp,
    }) => {
        await openViewer(page, lsp);
        await expect(back(page)).toBeDisabled();

        // The `Greeting` type annotation, declared at line 3 of the same file.
        await clickWord(line(page, 8), 'Greeting', 1, ['Control']);
        await expect(page.getByText('(line 3)')).toBeVisible();
        expect(lsp.received('file', 'textDocument/hover')).toHaveLength(0);
        const definition = lsp.received('file', 'textDocument/definition').at(-1)!;
        expect(definition.params.position.line).toBe(7);

        await back(page).click();
        await expect(page.getByText('(line 8)')).toBeVisible();
        await forward(page).click();
        await expect(page.getByText('(line 3)')).toBeVisible();
        await expect(forward(page)).toBeDisabled();

        // Alt+← does what Back does while the viewer has focus.
        await line(page, 3).click({ position: { x: 2, y: 5 } });
        await page.keyboard.press('Alt+ArrowLeft');
        await expect(page.getByText('(line 8)')).toBeVisible();
    });

    test('a word with no definition says so and stays put', async ({ page, lsp }) => {
        await openViewer(page, lsp);
        await clickWord(line(page, 9), 'Hello', 0, ['Control']);
        await expect(page.getByText('No definition found', { exact: true })).toBeVisible();
        await expect(page.getByText('(line 8)')).toBeVisible();
        await expect(back(page)).toBeDisabled();
    });

    test("lists an interface's implementations", async ({ page, lsp }) => {
        await openViewer(page, lsp);
        await clickWord(line(page, 3), 'Greeting');
        const viewerPopover = popover(page).filter({ hasText: 'Implementations' });
        await expect(
            locationRow(section(viewerPopover, 'Implementations'), 'export function formatGreeting')
        ).toBeVisible();
    });

    test("Symbols lists the file's declarations and searches the workspace", async ({
        page,
        lsp,
    }) => {
        await openViewer(page, lsp);
        await page.getByRole('button', { name: 'Symbols', exact: true }).click();

        const inFile = page.getByRole('list', { name: 'Symbols in this file' });
        await expect(inFile.getByRole('listitem')).toHaveText([
            /^Greeting\s*interface$/,
            /^formatGreeting\s*function$/,
        ]);
        await inFile
            .getByRole('listitem')
            .filter({ hasText: /^Greeting/ })
            .click();
        await expect(page.getByText('(line 3)')).toBeVisible();

        // Typing filters this file's list and, past two letters, asks the
        // server for matches anywhere in the workspace.
        await page.getByRole('searchbox', { name: 'Search symbols' }).fill('message');
        await expect(page.getByText('No matches.')).toBeVisible();
        const inWorkspace = page.getByRole('list', { name: 'Symbols in the workspace' });
        await expect(inWorkspace.getByRole('listitem')).toHaveCount(1);
        await expect(inWorkspace.getByRole('listitem')).toContainText('src/main.ts:3');
        expect(lsp.received('file', 'workspace/symbol').at(-1)!.params).toEqual({
            query: 'message',
        });

        await inWorkspace.getByRole('listitem').click();
        await expect(line(page, 3)).toContainText(
            "const message = formatGreeting({ name: 'world', punctuation: '!' });"
        );
        await expect
            .poll(() =>
                lsp
                    .received('file', 'textDocument/didOpen')
                    .map(m => m.params.textDocument.uri as string)
            )
            .toContain(`file://${FIXTURE_REPO}/src/main.ts`);
        // The same server reads the new file: the viewer closed the old one on it.
        expect(
            lsp
                .received('file', 'textDocument/didClose')
                .map(m => m.params.textDocument.uri as string)
        ).toContain(`file://${FIXTURE_REPO}/src/greet.ts`);

        // And from there, Ctrl+click follows the call back into greet.ts.
        await clickWord(line(page, 3), 'formatGreeting', 0, ['Control']);
        await expect(line(page, 8)).toContainText('export function formatGreeting');
        await back(page).click();
        await expect(line(page, 3)).toContainText('const message');
        await back(page).click();
        await back(page).click();
        await expect(page.getByText('(line 8)')).toBeVisible();
    });

    test("shows the server's progress, also to a viewer opened while it runs", async ({
        page,
        lsp,
        baseURL,
    }) => {
        await openViewer(page, lsp);
        const badge = page.getByTitle('Language server connected');
        await expect(badge).toHaveText('typescript-language-server');

        // Another client of the viewer's server, to make it report work: the
        // bridge shares one server per workspace root.
        const client = await connect(
            wsUrl(
                baseURL!,
                `/api/lsp-file?lang=typescript&root=${encodeURIComponent(FIXTURE_REPO)}`
            )
        );
        await client.request('initialize', { processId: null, rootUri: `file://${FIXTURE_REPO}` });
        const progress = (value: object) =>
            client.request('e2e/progress', { token: 'e2e-index', value });
        try {
            await progress({ kind: 'begin', title: 'Indexing', percentage: 10 });
            await progress({ kind: 'report', percentage: 40 });
            await expect(badge).toHaveText('typescript-language-server · Indexing 40%');

            // A viewer opened now hears that the server is still at it.
            await page.getByRole('button', { name: 'Close viewer' }).click();
            await expect(badge).toHaveCount(0);
            await locationRow(section(popover(page), 'Definition'), 'export function').click();
            await expect(badge).toHaveText('typescript-language-server · Indexing 40%');
        } finally {
            await progress({ kind: 'end' });
        }
        await expect(badge).toHaveText('typescript-language-server');
        client.close();
    });
});
