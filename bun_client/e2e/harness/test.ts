// Playwright fixtures shared by every spec:
//
//   backend — drives the fake `crs` through the bridge's generic /api/rpc
//             endpoint: reset state, inspect the RPCs the UI sent, inject
//             failures. Auto-used, so every test starts from the fixtures.
//   lsp     — reads what the fake language servers received.
//
// Import `test` and `expect` from here instead of @playwright/test.

import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import {
    test as base,
    expect,
    type APIRequestContext,
    type Locator,
    type Page,
} from '@playwright/test';
import { stateDirFor } from './config';

export interface RpcCall {
    method: string;
    params: Record<string, any>;
    /** Remote bridge only: the policy error the fake answered the call with. */
    refused?: string;
}

/** An Authenticate or RegisterUser the remote bridge's fake crs answered. */
export interface AuthCall {
    method: 'RPCHandler.Authenticate' | 'RPCHandler.RegisterUser';
    params: Record<string, any>;
    reply: Record<string, any>;
}

class Backend {
    constructor(private request: APIRequestContext) {}

    async rpc<T = any>(method: string, params: Record<string, unknown> = {}): Promise<T> {
        const res = await this.request.post('/api/rpc', { data: { method, params: [params] } });
        const body = await res.json();
        if (body.error) throw new Error(`${method}: ${JSON.stringify(body.error)}`);
        return body.result as T;
    }

    reset() {
        return this.rpc('E2E.Reset');
    }

    /** Every non-E2E RPC the bridge forwarded since the last reset, oldest first. */
    async calls(method?: string): Promise<RpcCall[]> {
        const { calls } = await this.rpc<{ calls: RpcCall[] }>('E2E.Calls');
        const full = method && !method.includes('.') ? `RPCHandler.${method}` : method;
        return full ? calls.filter(c => c.method === full) : calls;
    }

    /** Fail the next call to `method` (e.g. "GetAllReviews") with `message`. */
    failNext(method: string, message = 'injected failure') {
        return this.rpc('E2E.FailNext', { method: `RPCHandler.${method}`, message });
    }

    /**
     * Leave the next call to `method` unanswered until `release(method)`, to
     * look at the UI while it waits on the backend.
     */
    holdNext(method: string) {
        return this.rpc('E2E.HoldNext', { method: `RPCHandler.${method}` });
    }

    /** Answer the call `holdNext(method)` held. */
    release(method: string) {
        return this.rpc('E2E.Release', { method: `RPCHandler.${method}` });
    }

    /**
     * Remote bridge: carry out the next call to `method`, then hang up on the
     * bridge instead of answering, as a connection lost mid-call would.
     */
    dropNext(method: string) {
        return this.rpc('E2E.DropNext', { method: `RPCHandler.${method}` });
    }

    setSyncUpdated(updated: boolean) {
        return this.rpc('E2E.SetSyncUpdated', { updated });
    }

    setAIEnabled(enabled: boolean) {
        return this.rpc('E2E.SetAIEnabled', { enabled });
    }

    /** Turn review-ease on or off; while it is off the backend serves no ratings. */
    setReviewEase(enabled: boolean) {
        return this.rpc('E2E.SetReviewEase', { enabled });
    }

    /**
     * Hold background runs (plugin re-runs, AI runs) short of landing, or,
     * with `false`, land every run held.
     */
    holdRuns(held: boolean) {
        return this.rpc('E2E.HoldRuns', { held });
    }

    /** Run a plugin for a PR as the server does on its own, announcing each step. */
    runPlugin(plugin: string, pr: { owner: string; repo: string; number: number } = PR42) {
        return this.rpc('E2E.RunPlugin', {
            Owner: pr.owner,
            Repo: pr.repo,
            Number: pr.number,
            Plugin: plugin,
        });
    }

    /** Run an AI feature for a PR as the server does on its own, announcing each step. */
    runAIFeature(feature: string, pr: { owner: string; repo: string; number: number } = PR42) {
        return this.rpc('E2E.RunAIFeature', {
            Owner: pr.owner,
            Repo: pr.repo,
            Number: pr.number,
            Feature: feature,
        });
    }

    /** Make the chat's Claude backend available or not. */
    setChatAvailable(available: boolean) {
        return this.rpc('E2E.SetChatAvailable', { available });
    }

    /** Offer these chat agents ("claude", the default, and "hermes"). */
    setChatAgents(ids: string[]) {
        return this.rpc('E2E.SetChatAgents', { ids });
    }

    /** Stop or resume the backend's heartbeats. */
    setHeartbeat(beating: boolean) {
        return this.rpc('E2E.SetHeartbeat', { beating });
    }

    /** Turn change-diagram on or off, optionally serving `mermaid` as its diagram. */
    setDiagram(enabled: boolean, mermaid?: string) {
        return this.rpc('E2E.SetDiagram', { enabled, mermaid });
    }

    /**
     * Change a PR as a webhook delivery would, and push the Server.PRUpdated
     * notification the server sends for it.
     */
    updatePR(pr: { owner: string; repo: string; number: number }, update: PRUpdateFields) {
        return this.rpc('E2E.UpdatePR', {
            Owner: pr.owner,
            Repo: pr.repo,
            Number: pr.number,
            ...update,
        });
    }

    /**
     * Remote bridge: every Authenticate / RegisterUser the fake answered since
     * it started, oldest first. E2E.Reset doesn't clear it.
     */
    async authLog(): Promise<AuthCall[]> {
        const { calls } = await this.rpc<{ calls: AuthCall[] }>('E2E.AuthLog');
        return calls;
    }

    /**
     * Remote bridge: run a workflow cycle, which builds every registered
     * user's dashboard. Until one runs — after every reset, and after a
     * user registers — a user's dashboard is empty, as on the real server.
     */
    runCycle() {
        return this.rpc('E2E.RunCycle');
    }

    /**
     * Remote bridge: let the server link GitHub accounts (off after every
     * reset), handing out `interval` seconds between polls (1 unless set).
     */
    setGitHubLinkAvailable(available: boolean, interval?: number) {
        return this.rpc('E2E.SetGitHubLinkAvailable', { available, interval });
    }

    /** Remote bridge: end `login`'s pending GitHub link as GitHub would. */
    endGitHubLink(
        login: string,
        outcome: 'linked' | 'denied' | 'expired' | 'mismatch' | 'error',
        extra: { GitHubLogin?: string; Message?: string } = {}
    ) {
        return this.rpc('E2E.EndGitHubLink', { Login: login, Outcome: outcome, ...extra });
    }

    /** Remote bridge: link `login`'s GitHub account without a device flow. */
    linkGitHub(login: string) {
        return this.rpc('E2E.LinkGitHub', { Login: login });
    }

    /** Remote bridge: revoke `login`'s link on GitHub, or make it unreadable to the server. */
    breakGitHubLink(login: string, how: 'revoked' | 'unreadable') {
        return this.rpc('E2E.BreakGitHubLink', { Login: login, How: how });
    }

    /** Remote bridge: `login`'s link flow (with its user code) and stored link. */
    gitHubLink(login: string) {
        return this.rpc<{
            flow: { status: string; user_code: string; message: string } | null;
            link: { githubLogin: string; linkedAt: string } | null;
        }>('E2E.GitHubLink', { Login: login });
    }

    /** Replace a PR's description, until the next reset. */
    setPRBody(pr: { owner: string; repo: string; number: number }, body: string) {
        return this.rpc('E2E.SetPRBody', {
            Owner: pr.owner,
            Repo: pr.repo,
            Number: pr.number,
            Body: body,
        });
    }
}

export interface PRUpdateFields {
    Title?: string;
    Comment?: { author: string; body: string };
    /** Swap the first text for the second in the PR's diff. */
    ReplaceInDiff?: [string, string];
    Event?: string;
    Changes?: string[];
    Actor?: string;
    Own?: boolean;
    Summary?: string;
}

export interface LspMessage {
    jsonrpc: string;
    id?: number | string;
    method?: string;
    params?: any;
    result?: any;
    error?: any;
}

export interface LspLogEntry {
    pid: number;
    event: 'spawn' | 'recv';
    argv?: string[];
    header?: Record<string, string>;
    tempfile?: string;
    error?: string;
    msg?: LspMessage;
}

type Role = 'diff' | 'file';

export class LspLog {
    constructor(private stateDir: string) {}

    private path(role: Role) {
        return join(this.stateDir, `lsp-${role}.jsonl`);
    }

    clear() {
        for (const role of ['diff', 'file'] as const) writeFileSync(this.path(role), '');
    }

    entries(role: Role): LspLogEntry[] {
        const path = this.path(role);
        if (!existsSync(path)) return [];
        return readFileSync(path, 'utf-8')
            .split('\n')
            .filter(Boolean)
            .map(line => JSON.parse(line));
    }

    spawns(role: Role) {
        return this.entries(role).filter(e => e.event === 'spawn');
    }

    /** Answers the server got to requests it made, oldest first. */
    responses(role: Role): LspMessage[] {
        return this.entries(role)
            .filter(e => e.event === 'recv' && e.msg && e.msg.method === undefined)
            .map(e => e.msg!);
    }

    /** Messages with `method` received by the server, oldest first. */
    received(role: Role, method: string): LspMessage[] {
        return this.entries(role)
            .filter(e => e.event === 'recv' && e.msg?.method === method)
            .map(e => e.msg!);
    }

    /**
     * Resolves once a server has received textDocument/didOpen — the point
     * where the frontend's useLsp marks itself connected and starts querying.
     */
    async waitForDidOpen(role: Role): Promise<LspMessage> {
        let open: LspMessage | undefined;
        await expect
            .poll(
                () => {
                    open = this.received(role, 'textDocument/didOpen').at(-1);
                    return !!open;
                },
                { message: `${role} language server never received didOpen` }
            )
            .toBe(true);
        return open!;
    }
}

export const test = base.extend<{ backend: Backend; lsp: LspLog }>({
    backend: [
        async ({ request }, use) => {
            const backend = new Backend(request);
            await backend.reset();
            await use(backend);
        },
        { auto: true },
    ],
    lsp: [
        async ({ baseURL }, use) => {
            const port = parseInt(new URL(baseURL!).port, 10);
            const log = new LspLog(stateDirFor(port));
            log.clear();
            await use(log);
        },
        { auto: true },
    ],
});

export { expect };

export const PR42 = { owner: 'acme', repo: 'widgets', number: 42 } as const;

/** The screenshot the fake crs serves from its image cache (GetImage). */
export const SCREENSHOT_URL = 'https://github.com/user-attachments/assets/e2e-screenshot';

/** Open the review view for a PR straight from its deep link. */
export async function openReview(
    page: Page,
    pr: { owner: string; repo: string; number: number } = PR42,
    title = 'Add greeting helper'
) {
    await page.goto(`/?owner=${pr.owner}&repo=${pr.repo}&number=${pr.number}`);
    await expect(page.getByRole('heading', { name: title })).toBeVisible();
}

/** A clickable diff row (file header or code line of the PR's diff) by its text. */
export function diffRow(page: Page, text: string) {
    return page.locator('.hover-line').filter({ hasText: text });
}

/** The comment tray down the review's right edge. */
export function tray(page: Page) {
    return page.getByRole('complementary', { name: 'Comments' });
}

/** A thread's card in the comment tray, by text it holds. */
export function trayThread(page: Page, text: string) {
    return tray(page).locator('article').filter({ hasText: text });
}

/**
 * The design system's Modal by its title. It renders no dialog role, so this
 * walks up from the title heading: <modal><header><h2>.
 */
export function modal(page: Page, title: string) {
    return page.getByRole('heading', { name: title, level: 2, exact: true }).locator('xpath=../..');
}

/**
 * Click the middle of the `nth` occurrence of `word` in `container`'s text,
 * wherever syntax highlighting happened to split it into spans. This is how
 * a reviewer asks for LSP info: the click position becomes the column.
 */
export async function clickWord(
    container: Locator,
    word: string,
    nth = 0,
    modifiers: ('Control' | 'Meta' | 'Alt' | 'Shift')[] = []
) {
    await container.scrollIntoViewIfNeeded();
    const point = await container.evaluate(
        (el, { word, nth }) => {
            const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
            const nodes: Text[] = [];
            let text = '';
            while (walker.nextNode()) {
                nodes.push(walker.currentNode as Text);
                text += walker.currentNode.textContent;
            }
            let at = -1;
            for (let i = 0; i <= nth; i++) at = text.indexOf(word, at + 1);
            if (at === -1) return null;
            // Middle character of the word, as a 1-char range.
            let target = at + Math.floor(word.length / 2);
            for (const node of nodes) {
                const len = node.textContent!.length;
                if (target < len) {
                    const range = document.createRange();
                    range.setStart(node, target);
                    range.setEnd(node, target + 1);
                    const r = range.getBoundingClientRect();
                    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
                }
                target -= len;
            }
            return null;
        },
        { word, nth }
    );
    if (!point) throw new Error(`"${word}" not found in ${container}`);
    const { keyboard, mouse } = container.page();
    for (const key of modifiers) await keyboard.down(key);
    await mouse.click(point.x, point.y);
    for (const key of modifiers) await keyboard.up(key);
}
