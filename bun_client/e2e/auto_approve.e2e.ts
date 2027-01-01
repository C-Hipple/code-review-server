import type { Route } from '@playwright/test';
import { expect, modal, openReview, PR42, test } from './harness/test';

// With auto-approve on (backend.setAutoApprove, as a workflow's AutoApprove
// turns it on for its section), every open PR carries a verdict badge: waiting
// until the feature's run lands, then the fake's canned yes for acme/widgets#42.
// The run lands a moment after it starts, announcing itself — and, as the
// server does, a Server.PRUpdated for the row. Given checks, the section's
// decision reads them, and each only runs on demand: acme/widgets#42 has never
// had "security" run on it, so it waits for that.

test.describe('Auto-approve', () => {
    test('the review list shows each PR’s verdict, and follows it landing', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true);
        await page.goto('/');
        const row = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        const pill = row.locator('.crs-auto-approve-pill');
        await expect(pill).toHaveText('… Auto-approve');
        await expect(pill).toHaveAttribute('title', /no verdict yet/);

        // The decision lands: the list reads the row again.
        await backend.runAIFeature('auto-approve');
        await expect(pill).toHaveText('✓ Auto-approve');
        await expect(pill).toHaveAttribute('title', /Yes — direct approve \(87% confident\)/);
        await expect(pill).toHaveAttribute('title', /nothing is approved on GitHub/);

        // Without auto-approve, no row has one.
        await backend.setAutoApprove(false);
        await page.reload();
        await expect(row).toBeVisible();
        await expect(page.locator('.crs-auto-approve-pill')).toHaveCount(0);
    });

    test('the review’s badge shows what was decided, and approves only through the submit dialog', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true);
        await backend.runAIFeature('auto-approve');
        await openReview(page);

        // The verdict sits beside Submit Review; auto-approve gets no AI
        // toolbar button of its own.
        const badge = page.locator('button.crs-auto-approve-button:visible');
        await expect(badge).toHaveText('✓ Auto-approve');
        await expect(page.getByRole('button', { name: '✦ Auto-approve' })).toHaveCount(0);

        // Its details: the verdict, how sure, the checks and how they rated it.
        await badge.click();
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await expect(details).toContainText('Yes — direct approve');
        await expect(details).toContainText('87% confident');
        await expect(details.getByRole('listitem')).toHaveText([
            /^security✓ PassNo security problems found\.$/,
        ]);
        await expect(details).toContainText('nothing is approved on GitHub');

        // The report opens without asking for another decision.
        await details.getByRole('button', { name: '✦ Open report' }).click();
        const report = modal(page, 'Auto-approve');
        await expect(report.getByText('Auto-approve: Yes — direct approve.')).toBeVisible();
        expect(await backend.calls('RunAIFeature')).toHaveLength(0);
        await page.keyboard.press('Escape');
        await expect(report).toHaveCount(0);

        // Approve… opens the usual submit dialog, set to Approve; nothing is
        // submitted until the reviewer does.
        await badge.click();
        await page
            .getByRole('dialog', { name: 'Auto-approve' })
            .getByRole('button', { name: 'Approve…' })
            .click();
        const submit = modal(page, 'Submit Review');
        await expect(submit).toBeVisible();
        expect(await backend.calls('SubmitReview')).toHaveLength(0);
        await submit.getByRole('button', { name: 'Submit', exact: true }).click();
        await expect.poll(async () => (await backend.calls('SubmitReview')).length).toBe(1);
        const [sent] = await backend.calls('SubmitReview');
        expect(sent.params).toMatchObject({ ...ownerRepoNumber(PR42), Event: 'APPROVE' });
    });

    test('the badge’s details say which check held the verdict back, and why', async ({
        page,
        backend,
    }) => {
        const pr = { owner: 'acme', repo: 'widgets', number: 43 };
        await backend.setAutoApprove(true);
        await backend.runAIFeature('auto-approve', pr);
        await openReview(page, pr, 'Refactor build scripts');

        const badge = page.locator('button.crs-auto-approve-button:visible');
        await expect(badge).toHaveText('~ Once-over');
        await badge.click();
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await expect(details).toContainText('Lowered from yes: rated concerns by architecture.');
        // How sure the decision was of its yes says nothing about the maybe.
        await expect(details).not.toContainText('confident');
        await expect(details.getByRole('listitem')).toHaveText([
            /^security✓ PassNo security problems found\.$/,
            /^architecture~ Concerns · 1 annotation1 warning, build\.sh:4: a second copy/,
            // A check that rates nothing shows that it ran.
            /^lintran$/,
        ]);
    });

    test('a verdict that lands while the review is loading is shown', async ({ page, backend }) => {
        await backend.setAutoApprove(true);
        const badge = page.locator('button.crs-auto-approve-button:visible');

        // Has the page's next read of the AI outputs answered before the
        // decision lands, and the answer arrive after it. Returns when it has.
        const landDuringNextRead = async (pr: typeof PR42 | { number: number }) => {
            await backend.holdRuns(true);
            await backend.runAIFeature('auto-approve', { ...PR42, ...pr });
            const { promise, resolve } = Promise.withResolvers<void>();
            const late = async (route: Route) => {
                const answer = await route.fetch();
                await backend.holdRuns(false);
                await page.waitForTimeout(600);
                await route.fulfill({ response: answer });
                await page.waitForTimeout(200);
                resolve();
            };
            await page.route('**/api/get-ai-output', late, { times: 1 });
            return () => promise;
        };

        const arrived = await landDuringNextRead(PR42);
        await openReview(page);
        await arrived();
        await expect(badge).toHaveText('✓ Auto-approve');

        // And on the next PR, when the page is listening already.
        const nextArrived = await landDuringNextRead({ number: 43 });
        await page.getByRole('button', { name: 'Next PR →' }).click();
        await nextArrived();
        await expect(badge).toHaveText('~ Once-over');
    });

    test('the badge’s details stay open as the page scrolls from under them', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true, ['security']);
        await openReview(page);
        // At the top of the page the toolbar is below the window, and its
        // actions are in the sidebar.
        const inSidebar = page.locator('.pro-side-actions');
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await inSidebar.locator('button.crs-auto-approve-button').click();
        await expect(details).toHaveCount(1);
        await expect(details).toBeInViewport({ ratio: 1 });

        // Scrolled down, they are back in the toolbar, the details with them.
        await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
        await expect(inSidebar).toHaveCount(0);
        await expect(details).toBeVisible();
        await details.getByText('No verdict yet').click();
        await expect(details).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(details).toHaveCount(0);
    });

    test('the badge’s details fit a phone’s window', async ({ page, backend }) => {
        await backend.setAutoApprove(true);
        await backend.runAIFeature('auto-approve');
        await page.setViewportSize({ width: 390, height: 844 });
        await openReview(page);
        await page.locator('button.crs-auto-approve-button:visible').click();
        const box = await page.getByRole('dialog', { name: 'Auto-approve' }).boundingBox();
        expect(box!.x).toBeGreaterThanOrEqual(0);
        expect(box!.x + box!.width).toBeLessThanOrEqual(390);
    });

    test('a PR with no verdict says which plugin hasn’t run, and runs it from there', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true, ['security']);
        await page.goto('/');
        const row = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        const pill = row.locator('.crs-auto-approve-pill');
        await expect(pill).toHaveText('Auto-approve: 1 plugin not run');
        await expect(pill).toHaveAttribute(
            'title',
            /security hasn't run on this commit: it only runs on demand\.\nRun it on this PR, or set it to auto-run in "Needs Review"/
        );

        await row.locator('.crs-row-title').click();
        const badge = page.locator('button.crs-auto-approve-button:visible');
        await expect(badge).toHaveText('Auto-approve: 1 plugin not run');
        await badge.click();
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await expect(details).toContainText('No verdict yet');
        await expect(details).toContainText("security hasn't run on this commit");
        await expect(details).toContainText('set it to auto-run in "Needs Review"');
        // Nothing has run it on its own account.
        expect(await backend.calls('RerunPlugins')).toHaveLength(0);

        // Run from here, the details follow it: running, then the verdict.
        await backend.holdRuns(true);
        const run = details.getByRole('button', { name: 'Run it now' });
        await expect(run).toBeInViewport({ ratio: 1 });
        await run.click();
        await expect(details).toContainText('security is still running.');
        await expect(details.getByRole('button', { name: 'Run it now' })).toHaveCount(0);
        await expect(details.getByRole('button', { name: /auto-run/ })).toHaveCount(0);
        await expect(badge).toHaveText('… Auto-approve');
        const [asked, ...more] = await backend.calls('RerunPlugins');
        expect(more).toHaveLength(0);
        expect(asked.params).toMatchObject({ ...ownerRepoNumber(PR42), Plugins: ['security'] });

        await backend.holdRuns(false);
        await expect(badge).toHaveText('✓ Auto-approve');
        await expect(details).toContainText('Yes — direct approve');
        await expect(details).not.toContainText('security is still running.');

        // And the list has it too.
        await page.getByTitle('Back to list').click();
        await expect(pill).toHaveText('✓ Auto-approve');
    });

    test('Set it to auto-run… opens the configuration with the plugin ticked, to save there', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true, ['security']);
        await openReview(page);
        const badge = page.locator('button.crs-auto-approve-button:visible');
        await badge.click();
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await details.getByRole('button', { name: 'Set it to auto-run…' }).click();

        const prefs = modal(page, 'Preferences');
        await expect(
            prefs.getByText('security is ticked to auto-run on every PR in "Needs Review".')
        ).toBeVisible();
        const autoRun = prefs.getByRole('group', { name: 'Auto-run plugins' });
        const save = prefs.getByRole('button', { name: 'Save configuration' });
        // The user is taken to what would change, with the way to save it in reach.
        await expect(autoRun).toBeInViewport();
        await expect(save).toBeInViewport();
        await expect(autoRun.getByRole('checkbox', { name: 'security' })).toBeChecked();
        await expect(autoRun.getByRole('checkbox', { name: 'summarize' })).not.toBeChecked();
        await expect(prefs.getByText('Unsaved changes')).toBeVisible();
        expect(await backend.calls('UpdateConfig')).toHaveLength(0);

        await save.click();
        await expect(prefs.getByText(/Configuration saved to/)).toBeVisible();
        const [update] = await backend.calls('UpdateConfig');
        expect(update.params.Workflows).toEqual([
            expect.objectContaining({
                SectionTitle: 'Needs Review',
                AlwaysRunPlugins: ['security'],
                AutoApprovePlugins: ['security'],
            }),
        ]);

        // The review has read what the PR waits for again.
        await prefs.getByRole('button', { name: 'Close' }).click();
        await expect(badge).toHaveText('… Auto-approve');
        await badge.click();
        await expect(details).toContainText('it runs with the next sync');
        await expect(details.getByRole('button', { name: /auto-run/ })).toHaveCount(0);

        // Preferences opened for anything else start from the saved config.
        await page.keyboard.press('Escape');
        await page.getByTitle('Preferences').click();
        await expect(prefs.getByRole('button', { name: 'Save configuration' })).toBeDisabled();
        await expect(prefs.getByText(/ticked to auto-run/)).toHaveCount(0);
    });

    test('a decision asked for without a check says what it went without', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true, ['security']);
        await openReview(page);
        const badge = page.locator('button.crs-auto-approve-button:visible');
        await badge.click();
        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await details.getByRole('button', { name: '✦ Open report' }).click();
        const report = modal(page, 'Auto-approve');
        await expect(report.getByText('No verdict yet.')).toBeVisible();
        await expect(report.getByText(/set it to auto-run in "Needs Review"/)).toBeVisible();
        await page.keyboard.press('Escape');

        await badge.click();
        await details.getByRole('button', { name: '▶ Decide now' }).click();
        await expect(badge).toHaveText('~ Once-over');
        await badge.click();
        await expect(details).toContainText('Lowered from yes: not every check ran: security');
        await expect(details).toContainText("security hasn't run on this commit");
        await expect(details.getByRole('button', { name: 'Run it now' })).toBeVisible();
    });

    test('a phone’s list keeps room for the title beside the reason', async ({ page, backend }) => {
        await backend.setAutoApprove(true, ['security']);
        await page.setViewportSize({ width: 390, height: 844 });
        await page.goto('/');
        const row = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        const pill = (await row.locator('.crs-auto-approve-pill').boundingBox())!;
        const title = (await row.locator('.crs-row-title').boundingBox())!;
        expect(pill.x + pill.width).toBeLessThanOrEqual(390);
        // One line, not a word to a line.
        expect(title.height).toBeLessThan(30);
    });

    test('Decide now, then Decide again, force a fresh decision', async ({ page, backend }) => {
        await backend.setAutoApprove(true);
        await openReview(page);
        const badge = page.locator('button.crs-auto-approve-button:visible');
        await expect(badge).toHaveText('… Auto-approve');
        // Opening the review asks for no decision: the server makes it once
        // the section's checks have landed.
        expect(await backend.calls('RunAIFeature')).toHaveLength(0);

        const details = page.getByRole('dialog', { name: 'Auto-approve' });
        await badge.click();
        await details.getByRole('button', { name: '▶ Decide now' }).click();
        await expect.poll(async () => (await backend.calls('RunAIFeature')).length).toBe(1);
        await expect(badge).toHaveText('✓ Auto-approve');

        await badge.click();
        await details.getByRole('button', { name: '↻ Decide again' }).click();
        await expect.poll(async () => (await backend.calls('RunAIFeature')).length).toBe(2);
        for (const run of await backend.calls('RunAIFeature')) {
            expect(run.params).toMatchObject({ Feature: 'auto-approve', Force: true });
        }
    });
});

function ownerRepoNumber(pr: { owner: string; repo: string; number: number }) {
    return { Owner: pr.owner, Repo: pr.repo, Number: pr.number };
}
