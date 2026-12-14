// Times the review view on large PRs, against the fake backend serving
// e2e/fixtures/bench.ts (real diffs from this repository's history):
//
//   bun --filter frontend build    # once, the bridge serves frontend/dist
//   bun e2e/bench.ts [--runs 5] [--cpu 4] [--json out.json]
//
// What it measures, on each PR:
//
//   open        page load to the PR's diff on screen
//   settled     page load to the whole diff drawn and the main thread quiet
//   blocked     main-thread time in long tasks (>50 ms) while opening
//   next PR     the toolbar's Next PR to the next PR's diff on screen
//   next settled  ... to its whole diff drawn and the main thread quiet
//   keystroke   a key typed in an inline comment to the next frame (p50, max)
//   tray        the Comments toggle to the next frame
//   collapse    Collapse All / Expand All to the next frame
//   heartbeat   main-thread time a server heartbeat costs an open review
//               (one arrives every 10 s; the page should barely notice)
//   DOM nodes   elements on the page once open
//
// Interaction times run from the event's timestamp to a task after the next
// animation frame, so they cover handlers, React's render and commit, style,
// layout and paint. `--cpu N` slows Chromium's CPU N times, for a laptop on
// battery or a phone. Set CHROMIUM_PATH to use another Chromium.

import { chromium, type Page } from '@playwright/test';
import { resolve } from 'node:path';
import { buildFixtures } from './fixtures/bench';

const args = process.argv.slice(2);
const flag = (name: string, fallback: string) => {
    const i = args.indexOf(`--${name}`);
    return i >= 0 && args[i + 1] ? args[i + 1] : fallback;
};
const RUNS = parseInt(flag('runs', '5'), 10);
const CPU = parseFloat(flag('cpu', '1'));
const JSON_OUT = flag('json', '');

const PORT = parseInt(process.env.CRS_BENCH_PORT || '5198', 10);
const BASE = `http://127.0.0.1:${PORT}`;

const server = Bun.spawn(
    [
        process.execPath,
        resolve(import.meta.dirname, 'harness/start_server.ts'),
        String(PORT),
        'none',
    ],
    {
        // Heartbeats at the server's default pace (server/notify.go).
        env: {
            ...process.env,
            CRS_E2E_FIXTURES: 'bench',
            CRS_E2E_GIT: Bun.which('git') ?? 'git',
            CRS_E2E_HEARTBEAT_SECONDS: '10',
        },
        stdout: 'ignore',
        stderr: 'inherit',
    }
);

async function waitForBridge() {
    for (let i = 0; i < 60; i++) {
        try {
            if ((await fetch(`${BASE}/api/prs`)).ok) return;
        } catch {
            // not up yet
        }
        await Bun.sleep(500);
    }
    throw new Error('the bridge never came up');
}

const median = (xs: number[]) => {
    const s = [...xs].sort((a, b) => a - b);
    return s.length ? s[Math.floor((s.length - 1) / 2)] : NaN;
};
const max = (xs: number[]) => Math.max(...xs);

// Installed before the page's own scripts: long tasks, and a probe that
// times an event to a task after the next frame.
const INIT = () => {
    const w = window as any;
    w.__longTasks = [];
    new PerformanceObserver(list => {
        for (const e of list.getEntries()) w.__longTasks.push([e.startTime, e.duration]);
    }).observe({ type: 'longtask', buffered: true });
    w.__latencies = [];
    const probe = (e: Event) => {
        const start = e.timeStamp;
        requestAnimationFrame(() =>
            setTimeout(() => w.__latencies.push(performance.now() - start), 0)
        );
    };
    for (const type of ['keydown', 'click']) document.addEventListener(type, probe, true);
};

/** Waits for the page to paint a frame and run a task after it. */
const nextFrame = (page: Page) =>
    page.evaluate(
        () => new Promise<void>(r => requestAnimationFrame(() => setTimeout(() => r(), 0)))
    );

/** The latency the probe recorded for the interaction `act` makes. */
async function interaction(page: Page, act: () => Promise<void>): Promise<number> {
    await page.evaluate(() => ((window as any).__latencies = []));
    await act();
    await page.waitForFunction(() => (window as any).__latencies.length > 0);
    // A slow render can make a second frame before the probe's task runs;
    // let it all land.
    await nextFrame(page);
    return page.evaluate(() => (window as any).__latencies[0] as number);
}

/** Long-task time since `since` (ms on the page's clock), and when the last ended. */
const blocking = (page: Page, since: number) =>
    page.evaluate(s => {
        const tasks = ((window as any).__longTasks as [number, number][]).filter(
            ([start]) => start >= s
        );
        return {
            total: tasks.reduce((sum, [, d]) => sum + d, 0),
            lastEnd: tasks.reduce((end, [start, d]) => Math.max(end, start + d), 0),
        };
    }, since);

/**
 * Waits for the whole diff to be drawn (no row left waiting under a
 * placeholder: DiffView draws a large diff progressively) and the page to go
 * quiet: no long task in the last 300 ms. Returns when (on the page's clock)
 * the last row was drawn.
 */
async function waitForQuiet(page: Page): Promise<number> {
    const drawn = await page.waitForFunction(
        () => (document.querySelector('[data-diff-pending]') ? 0 : performance.now()),
        undefined,
        { polling: 'raf', timeout: 120_000 }
    );
    const drawnAt = (await drawn.jsonValue()) as number;
    await nextFrame(page);
    for (const deadline = Date.now() + 30_000; Date.now() < deadline; ) {
        const quiet = await page.evaluate(() => {
            const tasks = (window as any).__longTasks as [number, number][];
            const lastEnd = tasks.reduce((end, [start, d]) => Math.max(end, start + d), 0);
            return performance.now() - lastEnd > 300;
        });
        if (quiet) break;
        await page.waitForTimeout(50);
    }
    return drawnAt;
}

/**
 * When (on the page's clock) the review shows `title`'s PR: the review sets
 * the document title from the metadata that arrives with its diff, in the
 * same render. Polled each frame.
 */
async function shownAt(page: Page, title: string): Promise<number> {
    const handle = await page.waitForFunction(
        t => (document.title === t ? performance.now() : 0),
        title,
        { polling: 'raf', timeout: 120_000 }
    );
    return (await handle.jsonValue()) as number;
}

interface Result {
    pr: string;
    files: number;
    diffLines: number;
    openMs: number;
    settledMs: number;
    blockedMs: number;
    nextPrMs: number;
    nextSettledMs: number;
    keystrokeP50: number;
    keystrokeMax: number;
    trayMs: number;
    collapseMs: number;
    expandMs: number;
    heartbeatMs: number;
    domNodes: number;
}

async function benchPR(
    page: Page,
    pr: { number: number; title: string },
    next: { number: number; title: string }
) {
    const url = `/?owner=acme&repo=code-review-server&number=${pr.number}`;
    const opens: number[] = [];
    const settles: number[] = [];
    const blocked: number[] = [];
    const nexts: number[] = [];
    const nextSettles: number[] = [];
    const keys: number[] = [];
    const trays: number[] = [];
    const collapses: number[] = [];
    const expands: number[] = [];
    let domNodes = 0;
    let heartbeatMs = 0;
    const log = (what: string) => console.error(`[bench] #${pr.number} run ${run + 1}: ${what}`);
    let run = 0;

    for (run = 0; run < RUNS; run++) {
        // Open, from a page load: the page's clock starts at navigation.
        await page.goto('about:blank');
        await page.goto(url);
        const shown = await shownAt(page, `${pr.title} (#${pr.number})`);
        const drawnAt = await waitForQuiet(page);
        const { total, lastEnd } = await blocking(page, 0);
        opens.push(shown);
        settles.push(Math.max(shown, drawnAt, lastEnd));
        blocked.push(total);
        domNodes = await page.evaluate(() => document.getElementsByTagName('*').length);
        log(`open ${Math.round(shown)} ms, settled ${Math.round(settles[run])} ms`);

        // An open review left alone across a heartbeat: what it costs the page.
        if (run === 0) {
            const idleFrom = await page.evaluate(() => performance.now());
            await page.waitForTimeout(10_500);
            heartbeatMs = (await blocking(page, idleFrom)).total;
            log(`heartbeat ${Math.round(heartbeatMs)} ms`);
        }

        // Type in an inline comment on the first commentable line.
        await page.locator('[title^="Add comment to "]').first().click();
        const box = page.getByPlaceholder('Write a comment...');
        await box.waitFor();
        await box.focus();
        for (const ch of 'Looks good, one nit') {
            keys.push(await interaction(page, () => page.keyboard.type(ch)));
        }
        await page.keyboard.press('Escape');
        await nextFrame(page);
        log(`keystrokes p50 ${Math.round(median(keys))} ms`);

        // The comment tray, open and closed.
        const tray = page.getByRole('button', { name: /💬 Comments/ });
        trays.push(await interaction(page, () => tray.click()));
        trays.push(await interaction(page, () => tray.click()));

        // Collapse every file, then expand them again.
        collapses.push(
            await interaction(page, () =>
                page.getByRole('button', { name: /Collapse All/ }).click()
            )
        );
        expands.push(
            await interaction(page, () => page.getByRole('button', { name: /Expand All/ }).click())
        );
        await waitForQuiet(page);

        // On to the next PR from the toolbar. Clicked from the page itself:
        // resolving a role locator walks every element's accessible name,
        // which on a large diff takes Playwright longer than the app takes.
        await page.evaluate(() => window.scrollTo(0, 0));
        const before = await page.evaluate(() => {
            const at = performance.now();
            document.querySelector<HTMLButtonElement>('button[title="Next PR"]')!.click();
            return at;
        });
        const nextShown = await shownAt(page, `${next.title} (#${next.number})`);
        const nextDrawnAt = await waitForQuiet(page);
        const after = await blocking(page, before);
        nexts.push(nextShown - before);
        nextSettles.push(Math.max(nextShown, nextDrawnAt, after.lastEnd) - before);
        log(`next PR ${Math.round(nexts[run])} ms, settled ${Math.round(nextSettles[run])} ms`);
    }

    return {
        openMs: median(opens),
        settledMs: median(settles),
        blockedMs: median(blocked),
        nextPrMs: median(nexts),
        nextSettledMs: median(nextSettles),
        keystrokeP50: median(keys),
        keystrokeMax: max(keys),
        trayMs: median(trays),
        collapseMs: median(collapses),
        expandMs: median(expands),
        heartbeatMs,
        domNodes,
    };
}

try {
    await waitForBridge();
    const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
    const context = await browser.newContext({
        baseURL: BASE,
        viewport: { width: 1440, height: 900 },
    });
    await context.addInitScript(INIT);
    const page = await context.newPage();
    if (CPU > 1) {
        const cdp = await context.newCDPSession(page);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: CPU });
    }

    const prs = buildFixtures();
    const results: Result[] = [];
    for (let i = 0; i < prs.length; i++) {
        const pr = prs[i];
        const next = prs[(i + 1) % prs.length];
        const r = await benchPR(
            page,
            { number: pr.item.number, title: pr.item.title },
            { number: next.item.number, title: next.item.title }
        );
        results.push({
            pr: `#${pr.item.number}`,
            files: (pr.diff.match(/^diff --git /gm) || []).length,
            diffLines: pr.diff.split('\n').length,
            ...r,
        });
    }
    await browser.close();

    const ms = (n: number) => `${Math.round(n)} ms`;
    console.log(`\nReview view, median of ${RUNS} runs${CPU > 1 ? `, CPU ×${CPU} slower` : ''}\n`);
    console.table(
        Object.fromEntries(
            results.map(r => [
                `${r.pr} (${r.files} files, ${r.diffLines} lines)`,
                {
                    open: ms(r.openMs),
                    settled: ms(r.settledMs),
                    blocked: ms(r.blockedMs),
                    'next PR': ms(r.nextPrMs),
                    'next settled': ms(r.nextSettledMs),
                    'keystroke p50': ms(r.keystrokeP50),
                    'keystroke max': ms(r.keystrokeMax),
                    tray: ms(r.trayMs),
                    collapse: ms(r.collapseMs),
                    expand: ms(r.expandMs),
                    heartbeat: ms(r.heartbeatMs),
                    'DOM nodes': r.domNodes,
                },
            ])
        )
    );
    if (JSON_OUT)
        await Bun.write(JSON_OUT, JSON.stringify({ runs: RUNS, cpu: CPU, results }, null, 2));
} finally {
    server.kill();
}
