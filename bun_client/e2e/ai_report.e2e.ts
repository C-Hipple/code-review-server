import { readFileSync } from 'node:fs';
import type { Page } from '@playwright/test';
import { expect, modal, openReview, test, trayThread } from './harness/test';

// The fake backend enables comments-addressed and serves a canned report for
// acme/widgets#42: bob's thread on src/greet.ts is unresolved, with alice's
// reply after the latest commit. A run reads "pending" until it lands a moment
// later (or until a spec lifts backend.holdRuns), announcing both.

const button = /Comments addressed\?/;

/**
 * Opens the report of a feature that never ran for the PR. Its toolbar
 * button generates it in the background, and opens it once it has landed.
 */
async function generateAndOpen(page: Page, name: string) {
    const toolbarButton = page.getByRole('button', { name: `✦ ${name}` });
    await toolbarButton.click();
    await expect(page.getByRole('status')).toHaveText(`✦ ${name} is ready`);
    await toolbarButton.click();
    return modal(page, name);
}

test.describe('AI report', () => {
    test('generates a report that never ran in the background, then opens it', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        const toolbarButton = page.getByRole('button', { name: button });
        await expect(toolbarButton).toBeEnabled();

        // Held, the run stays in flight until it's released.
        await backend.holdRuns(true);
        await toolbarButton.click();

        // Never run for this PR: the click asks for a run, and the button
        // spins until it lands rather than opening an empty report.
        await expect(toolbarButton).toBeDisabled();
        await expect(modal(page, 'Comments addressed?')).toHaveCount(0);
        const runs = await backend.calls('RunAIFeature');
        expect(runs.map(c => c.params)).toEqual([
            {
                Owner: 'acme',
                Repo: 'widgets',
                Number: 42,
                Feature: 'comments-addressed',
                Force: false,
            },
        ]);

        // Nothing is asked of the server while the run is in flight: it says
        // when the run lands.
        await page.waitForTimeout(500);
        const reads = (await backend.calls('GetAIOutput')).length;
        await page.waitForTimeout(3000);
        expect(await backend.calls('GetAIOutput')).toHaveLength(reads);
        await expect(toolbarButton).toBeDisabled();

        // Once it lands, the toolbar says so and counts what needs attention.
        await backend.holdRuns(false);
        await expect(page.getByRole('status')).toHaveText('✦ Comments addressed? is ready');
        const counted = page.getByRole('button', { name: /Comments addressed\? \(1\)/ });
        await expect(counted).toBeEnabled();
        await expect(modal(page, 'Comments addressed?')).toHaveCount(0);

        // Now there is a current report to open, which doesn't run it again.
        await counted.click();
        const dialog = modal(page, 'Comments addressed?');
        await expect(dialog.getByText('1 outstanding of 1 item(s); 0 addressed.')).toBeVisible();
        await expect(dialog.getByText('Needs attention (1)')).toBeVisible();
        await expect(dialog.getByText('Should punctuation have a default?')).toBeVisible();
        await expect(
            dialog.getByText(
                'Unresolved on GitHub, and alice (the author) replied after the latest commit.'
            )
        ).toBeVisible();
        expect(await backend.calls('RunAIFeature')).toHaveLength(1);

        // Jumping closes the report and opens the thread in the comment tray.
        await dialog.getByRole('button', { name: 'src/greet.ts:3' }).click();
        await expect(dialog).toHaveCount(0);
        await expect(trayThread(page, 'Should punctuation have a default?')).toHaveAttribute(
            'aria-current',
            'true'
        );
    });

    test('counts a run the server started on its own', async ({ page, backend }) => {
        await openReview(page);
        await expect(page.getByRole('button', { name: button })).toBeEnabled();

        // An automatic run: nothing on the page asked for it.
        await backend.runAIFeature('comments-addressed');
        await expect(
            page.getByRole('button', { name: /Comments addressed\? \(1\)/ })
        ).toBeEnabled();
        expect(await backend.calls('RunAIFeature')).toHaveLength(0);
    });

    test('says so when the run cannot start', async ({ page, backend }) => {
        await openReview(page);
        const toolbarButton = page.getByRole('button', { name: button });
        await backend.failNext('RunAIFeature', 'no API key');
        await toolbarButton.click();

        await expect(page.getByRole('status')).toHaveText(
            'Could not start Comments addressed?: no API key'
        );
        await expect(toolbarButton).toBeEnabled();
        await expect(modal(page, 'Comments addressed?')).toHaveCount(0);
    });

    test('re-run forces a fresh run', async ({ page, backend }) => {
        await openReview(page);
        const dialog = await generateAndOpen(page, 'Comments addressed?');
        await expect(dialog.getByText('Needs attention (1)')).toBeVisible();

        await dialog.getByRole('button', { name: '↻ Re-run' }).click();
        await expect
            .poll(async () => (await backend.calls('RunAIFeature')).map(c => c.params.Force))
            .toEqual([false, true]);
        await expect(dialog.getByText('Needs attention (1)')).toBeVisible();
    });

    test('reopening a current report does not run it again', async ({ page, backend }) => {
        await openReview(page);
        const dialog = await generateAndOpen(page, 'Comments addressed?');
        await expect(dialog.getByText('Needs attention (1)')).toBeVisible();
        await dialog.getByRole('button', { name: 'Close', exact: true }).click();

        await page.getByRole('button', { name: button }).click();
        await expect(
            modal(page, 'Comments addressed?').getByText('Needs attention (1)')
        ).toBeVisible();
        expect(await backend.calls('RunAIFeature')).toHaveLength(1);
    });

    test('no AI buttons when the server enables no feature', async ({ page, backend }) => {
        await backend.setAIEnabled(false);
        await openReview(page);

        await expect(page.getByRole('button', { name: '↻ Sync' })).toBeVisible();
        await expect(page.getByRole('button', { name: button })).toHaveCount(0);
        // Nor for the applied features the backend lists as enabled: their
        // results show in the diff and the list, not as a report.
        await expect(page.getByRole('button', { name: /^✦/ })).toHaveCount(0);
        expect(await backend.calls('RunAIFeature')).toHaveLength(0);
    });
});

// A report moved out of its modal into the review's split view, beside the code.
test.describe('AI report beside the code', () => {
    async function pin(page: Page, name: string) {
        const dialog = await generateAndOpen(page, name);
        await dialog.getByRole('button', { name: '◫ Pin beside code' }).click();
        await expect(dialog).toHaveCount(0);
        const pane = page.getByTestId('ai-report-pane');
        await expect(pane).toBeVisible();
        return pane;
    }

    test('pins the report in a pane beside the diff', async ({ page, backend }) => {
        await openReview(page);
        const pane = await pin(page, 'Comments addressed?');
        await expect(pane.getByText('Needs attention (1)')).toBeVisible();
        await expect(pane.getByText('Should punctuation have a default?')).toBeVisible();

        // The view split: the diff on the left, the report on the right.
        const diff = page.locator('.diff-section');
        await expect(diff).toHaveCount(1);
        await expect(diff).toBeVisible();
        const diffBox = (await diff.boundingBox())!;
        const paneBox = (await pane.boundingBox())!;
        expect(paneBox.x).toBeGreaterThanOrEqual(diffBox.x + diffBox.width);
        expect(paneBox.width).toBeGreaterThan(500);
        await expect(page.getByTitle('Close split view')).toBeVisible();

        // Moving it there ran nothing again.
        expect(await backend.calls('RunAIFeature')).toHaveLength(1);

        // Its toolbar button brings the pane to the front, not the modal.
        await page.getByRole('button', { name: /Comments addressed\? \(1\)/ }).click();
        await expect(modal(page, 'Comments addressed?')).toHaveCount(0);
        await expect(pane).toBeVisible();

        // Jumping opens the thread in the comment tray, and the report stays put.
        await pane.getByRole('button', { name: 'src/greet.ts:3' }).click();
        await expect(trayThread(page, 'Should punctuation have a default?')).toHaveAttribute(
            'aria-current',
            'true'
        );
        await expect(pane).toBeVisible();
        await page.getByRole('button', { name: 'Close comments' }).click();

        // Re-run works from the pane too.
        await pane.getByRole('button', { name: '↻ Re-run' }).click();
        await expect
            .poll(async () => (await backend.calls('RunAIFeature')).map(c => c.params.Force))
            .toEqual([false, true]);
        await expect(pane.getByText('Needs attention (1)')).toBeVisible();

        // Closing its tab closes the split the pin opened.
        await page.getByTitle('Close tab').click();
        await expect(pane).toHaveCount(0);
        await expect(page.getByTitle('Close split view')).toHaveCount(0);
        await expect(page.getByTitle('Split view vertically')).toHaveCount(0);
        await expect(diff).toHaveCount(1);
    });

    test('goes back into its modal', async ({ page }) => {
        await openReview(page);
        const pane = await pin(page, 'Comments addressed?');

        await pane.getByRole('button', { name: 'Open in a dialog' }).click();
        await expect(pane).toHaveCount(0);
        const dialog = modal(page, 'Comments addressed?');
        await expect(dialog.getByText('Needs attention (1)')).toBeVisible();
        await expect(page.getByTitle('Close split view')).toHaveCount(0);
    });

    test('draws the change diagram fitted to the pane', async ({ page, backend }) => {
        await backend.setDiagram(true);
        await openReview(page);
        const pane = await pin(page, 'Change diagram');

        const svg = pane.locator('.mermaid-canvas svg');
        await expect(svg).toContainText('src/greet.ts: greet');
        const paneBox = (await pane.boundingBox())!;
        const svgBox = (await svg.boundingBox())!;
        expect(svgBox.width).toBeLessThanOrEqual(paneBox.width);
        expect(svgBox.y + svgBox.height).toBeLessThanOrEqual(paneBox.y + paneBox.height);
    });

    test("a pinned diagram's node goes to its code beside it", async ({ page, backend }) => {
        await backend.setDiagram(true);
        await openReview(page);
        const pane = await pin(page, 'Change diagram');

        await pane.locator('g.node', { hasText: 'src/greet.ts: punctuation' }).click();
        // The pane stays beside the diff, which shows the line.
        await expect(pane).toBeVisible();
        const row = page.locator('[data-file="src/greet.ts"][data-new-line="5"]');
        await expect(row).toHaveClass(/source-flash/);
        await expect(row).toBeInViewport();
    });

    test('on a phone, pins it as a tab of the single panel', async ({ page }) => {
        await page.setViewportSize({ width: 400, height: 800 });
        await openReview(page);
        const pane = await pin(page, 'Comments addressed?');
        // No split on a phone: the report takes the panel, the review a tab away.
        await expect(page.locator('.diff-section')).toHaveCount(0);

        // Jumping brings the review forward and opens the thread in the
        // comment tray, which takes the screen on a phone.
        await pane.getByRole('button', { name: 'src/greet.ts:3' }).click();
        const thread = trayThread(page, 'Should punctuation have a default?');
        await expect(thread).toBeVisible();
        await expect(thread).toHaveAttribute('aria-current', 'true');
        await expect(pane).toBeHidden();
    });
});

// The full-page view the list's AI button opens: one card per enabled feature.
test.describe('AI view', () => {
    const aiView = '/?owner=acme&repo=widgets&number=42&view=ai';

    test('runs comments-addressed on open and shows it once it lands', async ({
        page,
        backend,
    }) => {
        await page.goto(aiView);

        await expect(page).toHaveTitle('AI acme/widgets::42');
        await expect(
            page.getByRole('heading', { name: 'AI Reports for acme/widgets #42' })
        ).toBeVisible();
        await expect(page.getByText('1 outstanding of 1 item(s); 0 addressed.')).toBeVisible();
        await expect(page.getByText('Should punctuation have a default?')).toBeVisible();
        // The open thread shows the code it was left on.
        await expect(page.getByTestId('ai-item-code')).toContainText('+    punctuation: string;');

        // Never run for this PR, so opening the page asked for a run, and read
        // the result once the server announced it.
        const runs = await backend.calls('RunAIFeature');
        expect(runs.map(c => c.params)).toEqual([
            {
                Owner: 'acme',
                Repo: 'widgets',
                Number: 42,
                Feature: 'comments-addressed',
                Force: false,
            },
        ]);
        expect((await backend.calls('GetAIOutput')).length).toBeGreaterThanOrEqual(2);

        // There is no diff here to jump into, so the location is plain text.
        await expect(page.getByText('src/greet.ts:3')).toBeVisible();
        await expect(page.getByRole('button', { name: 'src/greet.ts:3' })).toHaveCount(0);
    });

    test('re-run forces a fresh run', async ({ page, backend }) => {
        await page.goto(aiView);
        await expect(page.getByText('Needs attention (1)')).toBeVisible();

        await page.getByRole('button', { name: '↻ Re-run' }).click();
        await expect
            .poll(async () => (await backend.calls('RunAIFeature')).map(c => c.params.Force))
            .toEqual([false, true]);
        await expect(page.getByText('Needs attention (1)')).toBeVisible();
    });

    test('opens the review, and comes back, without running again', async ({ page, backend }) => {
        await page.goto(aiView);
        await expect(page.getByText('Needs attention (1)')).toBeVisible();

        await page.getByRole('button', { name: 'Open review' }).click();
        await expect(page).toHaveURL(/\?owner=acme&repo=widgets&number=42$/);
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        // The review's toolbar reads the result the AI view stored.
        await expect(
            page.getByRole('button', { name: /Comments addressed\? \(1\)/ })
        ).toBeVisible();

        await page.goBack();
        await expect(page).toHaveURL(/view=ai/);
        await expect(page.getByText('Needs attention (1)')).toBeVisible();
        expect(await backend.calls('RunAIFeature')).toHaveLength(1);
    });

    test('Escape goes back to the list', async ({ page }) => {
        await page.goto(aiView);
        await expect(page.getByText('Needs attention (1)')).toBeVisible();

        await page.keyboard.press('Escape');
        await expect(page).toHaveURL(/\/$/);
        await expect(page.getByText('4 reviews tracked')).toBeVisible();
    });

    test('says so when the server enables no feature', async ({ page, backend }) => {
        await backend.setAIEnabled(false);
        await page.goto(aiView);

        await expect(page.getByText('No AI features are enabled.')).toBeVisible();
        expect(await backend.calls('RunAIFeature')).toHaveLength(0);
    });
});

// change-diagram: the report is raw Mermaid, drawn by the mermaid library.
test.describe('Change diagram', () => {
    test('draws the diagram in a modal that takes most of the screen', async ({
        page,
        backend,
    }) => {
        await backend.setDiagram(true);
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        const svg = dialog.locator('.mermaid-canvas svg');
        await expect(svg).toBeVisible();
        await expect(svg).toContainText('src/greet.ts: greet');
        await expect(svg).toContainText('src/main.ts: main');
        await expect(dialog.getByText('Added', { exact: true })).toBeVisible();

        // Never run for this PR, so its button asked for a run.
        const runs = await backend.calls('RunAIFeature');
        expect(runs.map(c => c.params)).toEqual([
            { Owner: 'acme', Repo: 'widgets', Number: 42, Feature: 'change-diagram', Force: false },
        ]);

        // Most of the 1400×900 viewport.
        const box = (await dialog.boundingBox())!;
        expect(box.width).toBeGreaterThan(1300);
        expect(box.height).toBeGreaterThan(800);

        // Zoom steps from the fitted scale; 1:1 draws it at its natural size.
        const zoom = dialog.getByTestId('mermaid-zoom');
        const fitted = await zoom.textContent();
        const fittedWidth = (await svg.boundingBox())!.width;
        await dialog.getByRole('button', { name: 'Zoom out' }).click();
        await expect(zoom).not.toHaveText(fitted!);
        expect((await svg.boundingBox())!.width).toBeLessThan(fittedWidth);
        await dialog.getByRole('button', { name: '1:1' }).click();
        await expect(zoom).toHaveText('100%');

        // The wheel zooms too, around the pointer: up in, down out.
        const percent = async () => parseInt((await zoom.textContent())!, 10);
        const canvas = dialog.locator('.mermaid-canvas');
        const cbox = (await canvas.boundingBox())!;
        await page.mouse.move(cbox.x + cbox.width / 2, cbox.y + cbox.height / 2);
        await page.mouse.wheel(0, -100);
        await expect.poll(percent).toBeGreaterThan(100);
        await page.mouse.wheel(0, 300);
        await expect.poll(percent).toBeLessThan(100);
        await dialog.getByRole('button', { name: '1:1' }).click();
        await expect(zoom).toHaveText('100%');

        // The raw source is a click away.
        await dialog.getByRole('button', { name: 'Source', exact: true }).click();
        await expect(dialog.getByTestId('mermaid-source')).toContainText('flowchart TD');
        await expect(svg).toHaveCount(0);
        await dialog.getByRole('button', { name: 'Diagram' }).click();
        await expect(svg).toBeVisible();

        await page.keyboard.press('Escape');
        await expect(dialog).toHaveCount(0);
    });

    test('shows the source when mermaid cannot draw it', async ({ page, backend }) => {
        await backend.setDiagram(true, 'flowchart TD\n    a[unclosed --> b');
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        await expect(dialog.getByRole('alert')).toContainText(
            'Mermaid could not draw this diagram'
        );
        await expect(dialog.getByTestId('mermaid-source')).toContainText('a[unclosed --> b');
        await expect(dialog.locator('.mermaid-canvas')).toHaveCount(0);
    });

    test("shows a node's code on hover, and goes to it in the diff on a click", async ({
        page,
        backend,
    }) => {
        await backend.setDiagram(true);
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        const greet = dialog.locator('.mermaid-canvas g.node', { hasText: 'src/greet.ts: greet' });
        await greet.hover();
        const tooltip = page.getByTestId('diagram-source-tooltip');
        await expect(tooltip).toBeVisible();
        await expect(tooltip.getByTestId('diagram-source-location')).toHaveText(
            'src/greet.ts:8–10'
        );
        await expect(tooltip).toContainText('export function formatGreeting');
        await expect(tooltip).toContainText('${greeting.punctuation}');
        await expect(tooltip).toContainText('Click to go to it in the diff');
        // Named for screen readers too.
        await expect(greet).toHaveAttribute('aria-label', 'src/greet.ts: greet: src/greet.ts:8–10');

        // Off the node, the code goes.
        const canvas = (await dialog.locator('.mermaid-canvas').boundingBox())!;
        await page.mouse.move(canvas.x + 4, canvas.y + 4);
        await expect(tooltip).toHaveCount(0);

        // A click closes the report and takes the diff to the node's lines,
        // from formatGreeting's head line 8 through 10.
        await greet.click();
        await expect(dialog).toHaveCount(0);
        const first = page.locator('[data-file="src/greet.ts"][data-new-line="8"]');
        await expect(first).toBeInViewport();
        await expect(first).toHaveClass(/source-flash/);
        // Lines 8–10 with the removed line among them.
        await expect(page.locator('.source-flash')).toHaveCount(4);
        await expect(page.locator('.source-flash').nth(1)).toContainText(
            'Hello, ${greeting.name}!'
        );
    });

    test('a node of removed code goes to the line it removes', async ({ page, backend }) => {
        await backend.setDiagram(true);
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        const main = dialog.locator('.mermaid-canvas g.node', { hasText: 'src/main.ts: main' });
        await main.hover();
        await expect(page.getByTestId('diagram-source-location')).toHaveText('src/main.ts:L3–R4');

        await main.click();
        await expect(dialog).toHaveCount(0);
        const removed = page.locator('[data-file="src/main.ts"][data-old-line="3"]');
        await expect(removed).toHaveClass(/source-flash/);
        await expect(removed).toContainText("console.log('hello')");
        await expect(page.locator('.source-flash')).toHaveCount(3);
    });

    test('the keyboard reaches a node and its code', async ({ page, backend }) => {
        await backend.setDiagram(true);
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        const punct = dialog.locator('.mermaid-canvas g.node', {
            hasText: 'src/greet.ts: punctuation',
        });
        await punct.focus();
        const tooltip = page.getByTestId('diagram-source-tooltip');
        await expect(tooltip).toContainText('punctuation: string;');

        // Escape hides the code and leaves the report open; a second closes it.
        await page.keyboard.press('Escape');
        await expect(tooltip).toHaveCount(0);
        await expect(dialog).toBeVisible();

        await punct.focus();
        await page.keyboard.press('Enter');
        await expect(dialog).toHaveCount(0);
        await expect(page.locator('[data-file="src/greet.ts"][data-new-line="5"]')).toHaveClass(
            /source-flash/
        );
    });

    test.describe('on a touch screen', () => {
        test.use({ hasTouch: true });

        test("a first tap shows a node's code and a second goes to it", async ({
            page,
            backend,
        }) => {
            await backend.setDiagram(true);
            await openReview(page);

            const dialog = await generateAndOpen(page, 'Change diagram');
            const greet = dialog.locator('.mermaid-canvas g.node', {
                hasText: 'src/greet.ts: greet',
            });
            // The tap focuses the node too, which mustn't make it a hover.
            await greet.tap();
            const tooltip = page.getByTestId('diagram-source-tooltip');
            await expect(tooltip).toContainText('Tap again to go to it in the diff');
            await expect(dialog).toBeVisible();

            await greet.tap();
            await expect(dialog).toHaveCount(0);
            await expect(page.locator('[data-file="src/greet.ts"][data-new-line="8"]')).toHaveClass(
                /source-flash/
            );
        });
    });

    test('a diagram without sources draws as before', async ({ page, backend }) => {
        await backend.setDiagram(
            true,
            'flowchart TD\n    a["src/main.ts: main"] --> b["src/greet.ts: greet"]'
        );
        await openReview(page);

        const dialog = await generateAndOpen(page, 'Change diagram');
        const node = dialog.locator('.mermaid-canvas g.node', { hasText: 'src/greet.ts: greet' });
        await node.hover();
        await expect(dialog.locator('[data-crs-node]')).toHaveCount(0);
        await expect(page.getByTestId('diagram-source-tooltip')).toHaveCount(0);
        await node.click();
        await expect(dialog).toBeVisible();
    });

    test('the AI view draws it inline', async ({ page, backend }) => {
        await backend.setDiagram(true);
        await page.goto('/?owner=acme&repo=widgets&number=42&view=ai');

        await expect(page.locator('.mermaid-canvas svg')).toContainText('src/greet.ts: greet');
        // Beside comments-addressed, which runs as before.
        await expect(page.getByText('Needs attention (1)')).toBeVisible();

        const downloading = page.waitForEvent('download');
        await page.getByRole('button', { name: 'Download image' }).click();
        expect((await downloading).suggestedFilename()).toBe('acme-widgets-42-change-diagram.png');
    });
});

// Copy image and Download image: a PNG of the diagram as drawn.
test.describe('Change diagram image', () => {
    // The fills of the fixture's added and changed nodes, and of the legend's
    // swatches for them, which are far smaller.
    const ADDED = '#dcfce7';
    const CHANGED = '#fef3c7';
    // The fixture's diagram with a non-breaking space in a label, which
    // mermaid writes as &nbsp; — no entity in the XML an SVG image is read as.
    const NBSP_SOURCE = `flowchart TD
    main["src/main.ts: main"]:::changed --> greet["src/greet.ts: greet"]:::added
    greet --> punct["src/greet.ts:&nbsp;punctuation"]:::added
    classDef added fill:${ADDED},stroke:#16a34a,color:#14532d
    classDef changed fill:${CHANGED},stroke:#d97706,color:#78350f`;

    async function openDiagram(page: Page) {
        await openReview(page);
        const dialog = await generateAndOpen(page, 'Change diagram');
        await expect(dialog.locator('.mermaid-canvas svg')).toBeVisible();
        return dialog;
    }

    async function downloadImage(page: Page, dialog: ReturnType<typeof modal>) {
        const downloading = page.waitForEvent('download');
        await dialog.getByRole('button', { name: 'Download image' }).click();
        return downloading;
    }

    test('downloads and copies the diagram as a PNG', async ({ page, backend, context }) => {
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        await backend.setDiagram(true, NBSP_SOURCE);
        const dialog = await openDiagram(page);
        await expect(dialog.locator('.mermaid-canvas svg')).toContainText(
            'src/greet.ts: punctuation'
        );
        const viewBox = await dialog.locator('.mermaid-canvas svg').getAttribute('viewBox');
        const [, , width, height] = viewBox!.split(/[\s,]+/).map(Number);
        // As #rrggbb, however the stylesheet spells it: the minifier may
        // shorten #ffffff to #fff.
        const background = await page.evaluate(() => {
            const ctx = new OffscreenCanvas(1, 1).getContext('2d')!;
            ctx.fillStyle = getComputedStyle(document.documentElement)
                .getPropertyValue('--bg-primary')
                .trim();
            return ctx.fillStyle;
        });

        // Named for the PR: the diagram at twice its size, on the app's
        // background, with the legend below it.
        const download = await downloadImage(page, dialog);
        expect(download.suggestedFilename()).toBe('acme-widgets-42-change-diagram.png');
        const saved = await readPng(page, readFileSync(await download.path()), [ADDED, CHANGED]);
        expect(saved.width).toBeGreaterThanOrEqual(2 * width);
        expect(saved.height).toBeGreaterThan(2 * height);
        expect(saved.corner).toBe(background);
        // The nodes were drawn, not just the legend.
        expect(saved.counts[ADDED]).toBeGreaterThan(5000);
        expect(saved.counts[CHANGED]).toBeGreaterThan(2000);

        await dialog.getByRole('button', { name: 'Copy image' }).click();
        await expect(dialog.getByRole('button', { name: '✓ Copied' })).toBeVisible();
        const copied = await page.evaluate(async () => {
            const [item] = await navigator.clipboard.read();
            const png = await item.getType('image/png');
            return Array.from(new Uint8Array(await png.arrayBuffer()));
        });
        expect(await readPng(page, Buffer.from(copied), [ADDED, CHANGED])).toEqual(saved);
        await expect(dialog.getByRole('alert')).toHaveCount(0);
    });

    test('makes the image in the background, once for both buttons', async ({
        page,
        backend,
        context,
    }) => {
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        const drawnSvgs = await watchSvgImages(page);
        await backend.setDiagram(true);
        const dialog = await openDiagram(page);
        // Drawn once the page is idle, before anyone asks for it.
        await expect.poll(drawnSvgs).toEqual([true]);

        await downloadImage(page, dialog);
        await dialog.getByRole('button', { name: 'Copy image' }).click();
        await expect(dialog.getByRole('button', { name: '✓ Copied' })).toBeVisible();
        expect(await drawnSvgs()).toEqual([true]);
    });

    test('draws the image on a canvas kept in memory, not on the GPU', async ({
        page,
        backend,
    }) => {
        // Notes, for each canvas read back, whether it was made to be read.
        await page.addInitScript(() => {
            const readBack: (boolean | undefined)[] = [];
            Object.assign(window, { readBack });
            const toBlob = HTMLCanvasElement.prototype.toBlob;
            HTMLCanvasElement.prototype.toBlob = function (this: HTMLCanvasElement, ...args) {
                readBack.push(this.getContext('2d')?.getContextAttributes().willReadFrequently);
                return toBlob.apply(this, args);
            };
        });
        await backend.setDiagram(true);
        const dialog = await openDiagram(page);

        await downloadImage(page, dialog);
        expect(
            await page.evaluate(() => (window as unknown as { readBack: boolean[] }).readBack)
        ).toEqual([true]);
    });

    test("draws the labels as SVG text where the browser won't read back HTML ones", async ({
        page,
        backend,
    }) => {
        const drawnSvgs = await watchSvgImages(page, { viaBlob: true });
        await backend.setDiagram(true);
        const dialog = await openDiagram(page);

        const download = await downloadImage(page, dialog);
        const saved = await readPng(page, readFileSync(await download.path()), [ADDED]);
        expect(saved.counts[ADDED]).toBeGreaterThan(5000);
        // The drawing with HTML labels was refused, so it was drawn again without.
        expect(await drawnSvgs()).toEqual([true, false]);
        await expect(dialog.getByRole('alert')).toHaveCount(0);
    });

    test("says so when the browser can't copy an image", async ({ page, backend }) => {
        // As in a browser without ClipboardItem.
        await page.addInitScript(() => Reflect.deleteProperty(window, 'ClipboardItem'));
        await backend.setDiagram(true);
        const dialog = await openDiagram(page);

        await dialog.getByRole('button', { name: 'Copy image' }).click();
        await expect(dialog.getByRole('alert')).toHaveText(
            "Could not copy the image: this browser can't copy an image here; use Download image instead"
        );

        // Gone once an image is made.
        await downloadImage(page, dialog);
        await expect(dialog.getByRole('alert')).toHaveCount(0);
    });
});

/**
 * Notes, in order, whether each SVG the page loads as an image (as the
 * diagram's PNG is drawn) has a <foreignObject>, and returns what reads the
 * notes. With `viaBlob`, it loads each from a blob: URL instead of its data:
 * one: Safari won't let a canvas be read back once an SVG with a
 * <foreignObject> (mermaid's HTML labels) has been drawn on it, and Chromium
 * won't either when the SVG comes from a blob: URL.
 */
async function watchSvgImages(page: Page, { viaBlob = false } = {}) {
    await page.addInitScript(viaBlob => {
        const src = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, 'src')!;
        const prefix = 'data:image/svg+xml;charset=utf-8,';
        const drawn: boolean[] = [];
        Object.assign(window, { drawnSvgs: drawn });
        Object.defineProperty(HTMLImageElement.prototype, 'src', {
            ...src,
            set(this: HTMLImageElement, url: string) {
                if (url.startsWith(prefix)) {
                    const svg = decodeURIComponent(url.slice(prefix.length));
                    drawn.push(svg.includes('<foreignObject'));
                    if (viaBlob) {
                        url = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
                    }
                }
                src.set!.call(this, url);
            },
        });
    }, viaBlob);
    return () => page.evaluate(() => (window as unknown as { drawnSvgs: boolean[] }).drawnSvgs);
}

/**
 * A PNG's size, its top left pixel's color, and how many of its pixels are
 * each of `colors` (#rrggbb), as the browser decodes it.
 */
async function readPng(page: Page, png: Buffer, colors: string[]) {
    return page.evaluate(
        async ({ base64, colors }) => {
            const bytes = Uint8Array.from(atob(base64), c => c.charCodeAt(0));
            const bitmap = await createImageBitmap(new Blob([bytes], { type: 'image/png' }));
            const ctx = new OffscreenCanvas(bitmap.width, bitmap.height).getContext('2d')!;
            ctx.drawImage(bitmap, 0, 0);
            const { data } = ctx.getImageData(0, 0, bitmap.width, bitmap.height);
            const hex = (i: number) =>
                '#' +
                [data[i], data[i + 1], data[i + 2]]
                    .map(v => v.toString(16).padStart(2, '0'))
                    .join('');
            const counts: Record<string, number> = Object.fromEntries(colors.map(c => [c, 0]));
            for (let i = 0; i < data.length; i += 4) {
                const color = hex(i);
                if (color in counts) counts[color]++;
            }
            return { width: bitmap.width, height: bitmap.height, corner: hex(0), counts };
        },
        { base64: png.toString('base64'), colors }
    );
}
