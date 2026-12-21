import { expect, test } from './harness/test';

test.describe('PR list', () => {
    test('loads tracked reviews grouped by section', async ({ page, backend }) => {
        await page.goto('/');

        await expect(page).toHaveTitle('Code Review');
        await expect(page.getByText('4 reviews tracked')).toBeVisible();

        // Each test gets a fresh browser context, so the list opens on its
        // default "Open" bucket: two open PRs in two sections.
        const nav = page.getByRole('navigation', { name: 'Filter by state' });
        await expect(nav.getByRole('button', { name: /Open\s*2/ })).toHaveAttribute(
            'aria-pressed',
            'true'
        );
        await expect(nav.getByRole('button', { name: /Draft\s*1/ })).toHaveAttribute(
            'aria-pressed',
            'false'
        );
        await expect(nav.getByRole('button', { name: /Merged\s*1/ })).toBeVisible();
        await expect(nav.getByRole('button', { name: /Everything\s*4/ })).toHaveAttribute(
            'aria-pressed',
            'false'
        );

        await expect(page.getByRole('button', { name: /Needs Review\s*1/ })).toBeVisible();
        await expect(page.getByRole('button', { name: /My PRs\s*1/ })).toBeVisible();
        await expect(page.getByText('Add greeting helper')).toBeVisible();
        await expect(page.getByText('Fix gadget overflow')).toBeVisible();
        await expect(page.getByText('Refactor build scripts')).toHaveCount(0);
        await expect(page.getByText('2 of 4')).toBeVisible();

        // The list warms plugin output for every PR it shows.
        await expect
            .poll(async () => (await backend.calls('GetPluginOutput')).length)
            .toBeGreaterThanOrEqual(4);
    });

    test('filters by one or multiple lifecycle states', async ({ page }) => {
        await page.goto('/');
        const nav = page.getByRole('navigation', { name: 'Filter by state' });
        const openBtn = nav.getByRole('button', { name: /Open/ });
        const draftBtn = nav.getByRole('button', { name: /Draft/ });
        const mergedBtn = nav.getByRole('button', { name: /Merged/ });
        const everythingBtn = nav.getByRole('button', { name: /Everything/ });

        // Clicking Draft adds it alongside Open so both open and draft PRs show.
        await draftBtn.click();
        await expect(openBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(draftBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(everythingBtn).toHaveAttribute('aria-pressed', 'false');
        await expect(page.getByText('3 of 4')).toBeVisible();
        await expect(page.getByText('Add greeting helper')).toBeVisible();
        await expect(page.getByText('Refactor build scripts')).toBeVisible();
        await expect(page.getByText('Bump dependencies')).toHaveCount(0);

        // Multi-state selection survives a reload.
        await page.reload();
        await expect(openBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(draftBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(page.getByText('3 of 4')).toBeVisible();

        // Toggling Open off leaves only Draft selected.
        await openBtn.click();
        await expect(openBtn).toHaveAttribute('aria-pressed', 'false');
        await expect(draftBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(page.getByText('Refactor build scripts')).toBeVisible();
        await expect(page.getByText('Add greeting helper')).toHaveCount(0);

        // Deselecting the last state falls back to Everything.
        await draftBtn.click();
        await expect(everythingBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(page.getByText('4 of 4')).toBeVisible();

        // Clicking Merged from Everything narrows to just Merged.
        await mergedBtn.click();
        await expect(mergedBtn).toHaveAttribute('aria-pressed', 'true');
        await expect(everythingBtn).toHaveAttribute('aria-pressed', 'false');
        await expect(page.getByText('Bump dependencies')).toBeVisible();
        await expect(page.getByRole('button', { name: /Recently Merged/ })).toBeVisible();

        await everythingBtn.click();
        await expect(page.getByText('4 of 4')).toBeVisible();

        // Everything survives a reload too.
        await page.reload();
        await expect(everythingBtn).toHaveAttribute('aria-pressed', 'true');
    });

    test('narrows by text, repo and author', async ({ page }) => {
        await page.goto('/');
        await page
            .getByRole('navigation', { name: 'Filter by state' })
            .getByRole('button', { name: /Everything/ })
            .click();

        const search = page.getByRole('textbox', { name: 'Filter reviews' });
        await search.fill('gadget');
        await expect(page.getByText('1 of 4')).toBeVisible();
        await expect(page.getByText('Fix gadget overflow')).toBeVisible();

        await search.fill('no such pr');
        await expect(page.getByText(/No\s+PRs match the current filters/)).toBeVisible();
        await page.getByRole('button', { name: 'Clear filters' }).click();
        await expect(page.getByText('4 of 4')).toBeVisible();

        await page.getByRole('combobox', { name: 'Filter by repo' }).selectOption('gadgets');
        await expect(page.getByText('1 of 4')).toBeVisible();
        await page.getByRole('combobox', { name: 'Filter by repo' }).selectOption('');

        await page.getByRole('combobox', { name: 'Filter by author' }).selectOption('dave');
        await expect(page.getByText('Refactor build scripts')).toBeVisible();
        await expect(page.getByText('1 of 4')).toBeVisible();
    });

    test('links each repo in the sidebar to its GitHub page', async ({ page, context }) => {
        // Stand in for GitHub, so following the link never leaves the machine.
        await context.route('https://github.com/**', route =>
            route.fulfill({ contentType: 'text/html', body: '<title>GitHub</title>' })
        );
        await page.goto('/');

        const widgets = page.getByRole('link', { name: 'Open widgets on GitHub' });
        await expect(widgets).toHaveAttribute('href', 'https://github.com/acme/widgets');
        await expect(page.getByRole('link', { name: 'Open gadgets on GitHub' })).toHaveAttribute(
            'href',
            'https://github.com/acme/gadgets'
        );

        // A new tab, and the repo filter beside it is left alone.
        const [tab] = await Promise.all([page.waitForEvent('popup'), widgets.click()]);
        await expect(tab).toHaveURL('https://github.com/acme/widgets');
        await expect(page.getByRole('checkbox', { name: /^widgets/ })).not.toBeChecked();
        await expect(page.getByText('2 of 4')).toBeVisible();
    });

    test('narrows by review ease', async ({ page }) => {
        await page.goto('/');
        const nav = page.getByRole('navigation', { name: 'Filter by state' });
        const level = (label: string) =>
            page.getByRole('checkbox', { name: new RegExp(`^${label}`) });

        await expect(
            page
                .locator('.crs-row')
                .filter({ hasText: 'Add greeting helper' })
                .locator('.crs-ease-pill')
        ).toHaveText('EASY');
        // Easiest first, each level with its open-PR count: the medium PR is a draft.
        await expect(
            page.locator('.crs-facet-item').filter({ has: page.locator('.crs-ease-pill') })
        ).toHaveText([/EASY\s*1/, /MEDIUM\s*0/, /HARD\s*1/]);

        await level('EASY').check();
        await expect(page.getByText('1 of 4')).toBeVisible();
        await expect(page.getByText('Add greeting helper')).toBeVisible();
        await expect(page.getByText('Fix gadget overflow')).toHaveCount(0);
        // Like the other narrowing, it applies before the state counts.
        await expect(nav.getByRole('button', { name: /Open\s*1/ })).toBeVisible();
        await expect(nav.getByRole('button', { name: /Draft\s*0/ })).toBeVisible();

        // Levels OR together, and a PR with no rating matches none of them.
        await level('MEDIUM').check();
        await level('HARD').check();
        await nav.getByRole('button', { name: /Everything/ }).click();
        await expect(page.getByText('3 of 4')).toBeVisible();
        await expect(page.getByText('Bump dependencies')).toHaveCount(0);

        // Clearing the filters clears the levels too.
        await page.getByRole('textbox', { name: 'Filter reviews' }).fill('no such pr');
        await page.getByRole('button', { name: 'Clear filters' }).click();
        await expect(page.getByText('4 of 4')).toBeVisible();
        await expect(level('EASY')).not.toBeChecked();
    });

    test('offers no review-ease filter while no PR is rated', async ({ page, backend }) => {
        await backend.setReviewEase(false);
        await page.goto('/');

        await expect(page.getByText('Add greeting helper')).toBeVisible();
        await expect(page.locator('.crs-ease-pill')).toHaveCount(0);
        await expect(page.getByText('Review ease', { exact: true })).toHaveCount(0);
    });

    test('keeps a checked review-ease level after the ratings go', async ({ page, backend }) => {
        await page.goto('/');
        const easy = page.getByRole('checkbox', { name: /^EASY/ });
        await easy.check();
        await expect(page.getByText('1 of 4')).toBeVisible();

        // Nothing is rated now, so nothing matches, but the level stays to be unchecked.
        await backend.setReviewEase(false);
        await page.getByRole('button', { name: 'Refresh' }).click();
        await expect(page.getByText(/No\s+Open\s+PRs match the current filters/)).toBeVisible();
        await expect(easy).toBeChecked();
        // A click, not uncheck(): unchecking takes the whole list, checkbox and all.
        await easy.click();
        await expect(page.getByText('2 of 4')).toBeVisible();
        await expect(page.getByText('Review ease', { exact: true })).toHaveCount(0);
    });

    test('shows how many comments each PR has', async ({ page }) => {
        await page.goto('/');

        const discussed = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        await expect(discussed.getByRole('img', { name: '2 comments' })).toHaveText('2');

        // Like GitHub's list, a PR nobody has commented on shows no count.
        const quiet = page.locator('.crs-row').filter({ hasText: 'Fix gadget overflow' });
        await expect(quiet).toBeVisible();
        await expect(quiet.getByRole('img', { name: /comment/ })).toHaveCount(0);
    });

    test('flags PRs that conflict with their base branch', async ({ page }) => {
        await page.goto('/');

        const conflicted = page.locator('.crs-row').filter({ hasText: 'Fix gadget overflow' });
        await expect(conflicted.locator('.crs-conflict-pill')).toHaveText('Conflicts');
        // Beside its review-ease pill, not in place of it.
        await expect(conflicted.locator('.crs-ease-pill')).toHaveText('HARD');

        const clean = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        await expect(clean).toBeVisible();
        await expect(clean.locator('.crs-conflict-pill')).toHaveCount(0);
    });

    test('flags PRs whose CI is failing, naming the failed checks', async ({ page }) => {
        await page.goto('/');

        const failing = page.locator('.crs-row').filter({ hasText: 'Fix gadget overflow' });
        const pill = failing.locator('.crs-ci-pill');
        await expect(pill).toHaveText('CI failing');
        await expect(pill).toHaveAttribute('title', 'CI failing: lint, unit tests');
        // Beside the conflicts and review-ease pills, not in place of them.
        await expect(failing.locator('.crs-conflict-pill')).toHaveText('Conflicts');
        await expect(failing.locator('.crs-ease-pill')).toHaveText('HARD');

        // Passing CI shows nothing.
        const passing = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });
        await expect(passing).toBeVisible();
        await expect(passing.locator('.crs-ci-pill')).toHaveCount(0);
    });

    test('collapses and expands sections', async ({ page }) => {
        await page.goto('/');
        const section = page.getByRole('button', { name: /Needs Review/ });

        await section.click();
        await expect(section).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('Add greeting helper')).toHaveCount(0);

        await section.click();
        await expect(page.getByText('Add greeting helper')).toBeVisible();

        await page.getByRole('button', { name: 'Collapse all sections' }).click();
        await expect(page.getByText('Add greeting helper')).toHaveCount(0);
        await expect(page.getByText('Fix gadget overflow')).toHaveCount(0);
        await page.getByRole('button', { name: 'Expand all sections' }).click();
        await expect(page.getByText('Fix gadget overflow')).toBeVisible();
    });

    test('persists filters and collapsed sections across navigation and reloads', async ({
        page,
    }) => {
        await page.goto('/');

        // Collapse one section, narrow by repo + review ease + search query.
        const myPRs = page.getByRole('button', { name: /My PRs/ });
        await myPRs.click();
        await expect(myPRs).toHaveAttribute('aria-expanded', 'false');

        await page.getByRole('combobox', { name: 'Filter by repo' }).selectOption('widgets');
        await page.getByRole('checkbox', { name: /^EASY/ }).check();
        await page.getByRole('textbox', { name: 'Filter reviews' }).fill('greeting');
        await expect(page.getByText('1 of 4')).toBeVisible();
        await expect(page.getByText('Add greeting helper')).toBeVisible();

        // Opening a PR and returning keeps the filters intact.
        await page.getByText('Add greeting helper').click();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        await page.getByRole('button', { name: '← Back to List' }).click();

        await expect(page.getByRole('textbox', { name: 'Filter reviews' })).toHaveValue('greeting');
        await expect(page.getByRole('combobox', { name: 'Filter by repo' })).toHaveValue('widgets');
        await expect(page.getByRole('checkbox', { name: /^EASY/ })).toBeChecked();
        await expect(page.getByText('1 of 4')).toBeVisible();

        // Reloading the page also preserves both filters and collapsed sections.
        await page.reload();
        await expect(page.getByRole('textbox', { name: 'Filter reviews' })).toHaveValue('greeting');
        await expect(page.getByRole('combobox', { name: 'Filter by repo' })).toHaveValue('widgets');
        await expect(page.getByRole('checkbox', { name: /^EASY/ })).toBeChecked();
        await expect(page.getByText('1 of 4')).toBeVisible();

        // Clearing filters restores all open PRs, while the previously collapsed
        // section remains collapsed across reload.
        await page.getByRole('button', { name: 'clear' }).first().click();
        await expect(page.getByText('2 of 4')).toBeVisible();
        await expect(myPRs).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('Fix gadget overflow')).toHaveCount(0);

        await page.reload();
        await expect(page.getByRole('textbox', { name: 'Filter reviews' })).toHaveValue('');
        await expect(page.getByRole('combobox', { name: 'Filter by repo' })).toHaveValue('');
        await expect(page.getByRole('checkbox', { name: /^EASY/ })).not.toBeChecked();
        await expect(myPRs).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('Fix gadget overflow')).toHaveCount(0);
    });

    test('shows an error with a working retry when the backend fails', async ({
        page,
        backend,
    }) => {
        await backend.failNext('GetAllReviews', 'database is locked');
        await page.goto('/');

        await expect(page.getByText("Couldn't load reviews.")).toBeVisible();
        await page.getByRole('button', { name: 'Retry' }).click();
        await expect(page.getByText('Add greeting helper')).toBeVisible();
    });

    test('opens a review from a row', async ({ page }) => {
        await page.goto('/');
        await page.getByText('Add greeting helper').click();

        await expect(page).toHaveURL(/\?owner=acme&repo=widgets&number=42$/);
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();

        await page.getByRole('button', { name: '← Back to List' }).click();
        await expect(page).toHaveURL(/\/$/);
        await expect(page.getByText('4 reviews tracked')).toBeVisible();
    });

    test('opens a review from a pasted GitHub URL', async ({ page }) => {
        await page.goto('/');
        await page
            .getByRole('textbox', { name: 'Filter reviews' })
            .fill('https://github.com/acme/gadgets/pull/7');

        await expect(page).toHaveURL(/owner=acme&repo=gadgets&number=7/);
        await expect(page.getByRole('heading', { name: 'Fix gadget overflow' })).toBeVisible();
    });

    test('opens a review by number', async ({ page }) => {
        await page.goto('/');
        await page.getByText('Open a PR by number').click();
        await page.getByRole('textbox', { name: 'Owner' }).fill('acme');
        await page.getByRole('textbox', { name: 'Repo' }).fill('widgets');
        await page.getByRole('spinbutton', { name: 'PR number' }).fill('43');
        await page.getByRole('button', { name: 'Open PR' }).click();

        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
    });

    test('opens plugin output from a row', async ({ page }) => {
        await page.goto('/');
        await page
            .locator('.crs-row')
            .filter({ hasText: 'Add greeting helper' })
            .getByRole('button', { name: 'Plugins' })
            .click();

        await expect(page).toHaveURL(/view=plugins/);
        await expect(page.getByRole('heading', { name: 'Summary' })).toBeVisible();
        await expect(page.getByText('greeting helper', { exact: true })).toBeVisible();

        // Each plugin's output collapses from its name.
        await page.getByRole('button', { name: /^summarize/ }).click();
        await expect(page.getByRole('heading', { name: 'Summary' })).toHaveCount(0);
    });

    test('shows a re-run plugin pending, then its new output', async ({ page, backend }) => {
        await page.goto('/?owner=acme&repo=widgets&number=42&view=plugins');
        await expect(page.getByRole('heading', { name: 'Summary' })).toBeVisible();

        await page.getByRole('button', { name: 'Re-run' }).click();
        await expect(page.getByText('pending', { exact: true })).toBeVisible();
        await expect(page.getByRole('heading', { name: 'Summary' })).toHaveCount(0);

        // Shown once the server announces it landed, with nothing reloaded by hand.
        await expect(page.getByText('summarize ran again.')).toBeVisible();
        await expect(page.getByText('pending', { exact: true })).toHaveCount(0);
        const [rerun] = await backend.calls('RerunPlugins');
        expect(rerun.params).toMatchObject({ Plugins: ['summarize'] });
    });

    test('waits on the server to announce a plugin landing rather than polling', async ({
        page,
        backend,
    }) => {
        await page.goto('/?owner=acme&repo=widgets&number=42&view=plugins');
        await expect(page.getByRole('heading', { name: 'Summary' })).toBeVisible();

        await backend.holdRuns(true);
        await page.getByRole('button', { name: 'Re-run' }).click();
        await expect(page.getByText('pending', { exact: true })).toBeVisible();
        // Past the step that marks it pending, the run sits there, and the
        // page asks for nothing while it does.
        await page.waitForTimeout(1000);
        const reads = (await backend.calls('GetPluginOutput')).length;
        await page.waitForTimeout(3000);
        expect(await backend.calls('GetPluginOutput')).toHaveLength(reads);

        await backend.holdRuns(false);
        await expect(page.getByText('summarize ran again.')).toBeVisible();
        await expect(page.getByText('pending', { exact: true })).toHaveCount(0);
    });

    test('opens AI reports from a row', async ({ page }) => {
        await page.goto('/');
        await page
            .locator('.crs-row')
            .filter({ hasText: 'Add greeting helper' })
            .getByRole('button', { name: 'AI', exact: true })
            .click();

        await expect(page).toHaveURL(/view=ai/);
        await expect(page).toHaveTitle('AI acme/widgets::42');
        await expect(page.getByRole('heading', { name: 'Comments addressed?' })).toBeVisible();
        await expect(page.getByText('1 outstanding of 1 item(s); 0 addressed.')).toBeVisible();
    });

    test('offers no AI button when the server enables no feature', async ({ page, backend }) => {
        await backend.setAIEnabled(false);
        await page.goto('/');
        const row = page.locator('.crs-row').filter({ hasText: 'Add greeting helper' });

        await expect(row.getByRole('button', { name: 'Plugins' })).toBeAttached();
        await expect
            .poll(async () => (await backend.calls('ListAIFeatures')).length)
            .toBeGreaterThan(0);
        await expect(row.getByRole('button', { name: 'AI', exact: true })).toHaveCount(0);
    });

    test('serves the list as JSON to other local tools', async ({ request, backend }) => {
        const res = await request.get('/api/prs');

        expect(res.status()).toBe(200);
        expect(res.headers()['content-type']).toContain('application/json');
        const body = await res.json();
        // The items alone: no `result` wrapper, no org-mode `content`.
        expect(Object.keys(body)).toEqual(['items']);
        expect(
            body.items.map((i: { owner: string; repo: string; number: number }) =>
                [i.owner, i.repo, i.number].join(' ')
            )
        ).toEqual(['acme widgets 42', 'acme widgets 43', 'acme gadgets 7', 'acme widgets 40']);
        expect(body.items[0]).toMatchObject({
            section: 'Needs Review',
            title: 'Add greeting helper',
            url: expect.stringContaining('/acme/widgets/pull/42'),
        });
        // A peek: a tool's read doesn't move the baseline the server measures
        // Server.ReviewsChanged from for a page showing the list.
        expect(await backend.calls('GetAllReviews')).toEqual([
            { method: 'RPCHandler.GetAllReviews', params: { Peek: true } },
        ]);
    });

    test('answers a tool with the error when the list fails to load', async ({
        request,
        backend,
    }) => {
        await backend.failNext('GetAllReviews', 'database is locked');

        const res = await request.get('/api/prs');

        expect(res.status()).toBe(500);
        expect(await res.json()).toEqual({ error: 'database is locked' });
    });

    test('re-runs a single section from its header button without collapsing it', async ({
        page,
        backend,
    }) => {
        await page.goto('/');
        const section = page.getByRole('region', { name: 'Needs Review' });
        const toggle = section.getByRole('button', { name: /Needs Review/ });
        const rerun = section.getByRole('button', { name: 'Re-run section' });

        await expect(toggle).toHaveAttribute('aria-expanded', 'true');
        await expect(rerun).toBeVisible();

        // Hold the RPC so we can verify the button disables while in flight.
        await backend.holdNext('RerunSection');
        await rerun.click();
        await expect(rerun).toBeDisabled();
        await expect(toggle).toHaveAttribute('aria-expanded', 'true');

        await backend.release('RerunSection');
        await expect(rerun).toBeEnabled();
        await expect(page.getByText('Re-ran Needs Review (2 updated)')).toBeVisible();

        expect(await backend.calls('RerunSection')).toEqual([
            { method: 'RPCHandler.RerunSection', params: { Section: 'Needs Review' } },
        ]);
        // Section stayed expanded and its PR is still shown.
        await expect(toggle).toHaveAttribute('aria-expanded', 'true');
        await expect(page.getByText('Add greeting helper')).toBeVisible();

        // A failure reports the server's error in a toast and re-enables the button.
        await backend.failNext(
            'RerunSection',
            'no workflows configured for section "Needs Review"'
        );
        await rerun.click();
        await expect(
            page.getByText(
                'Couldn\'t re-run Needs Review: no workflows configured for section "Needs Review"'
            )
        ).toBeVisible();
        await expect(rerun).toBeEnabled();
    });

    test('pins and unpins PRs in a top "pinned" section', async ({ page, request }) => {
        await page.goto('/');

        // Pin "Fix gadget overflow" from the PR list.
        const gadgetRow = page.locator('.crs-row').filter({ hasText: 'Fix gadget overflow' });
        await gadgetRow.hover();
        await gadgetRow.getByRole('button', { name: 'Pin' }).click();

        // The "pinned" section appears first, strictly above "Needs Review".
        const headers = page.locator('.crs-section-header');
        await expect(headers.first()).toContainText('pinned');
        await expect(headers.nth(1)).toContainText('Needs Review');

        const pinnedSection = page.locator('.crs-section').first();
        await expect(pinnedSection).toContainText('Fix gadget overflow');

        // Pinning survives a reload (held in server state).
        await page.reload();
        await expect(page.locator('.crs-section-header').first()).toContainText('pinned');

        // Pin a PR not in any workflow section; it still shows up in "pinned".
        await request.post('/api/rpc', {
            data: {
                method: 'RPCHandler.PinPR',
                params: [{ Owner: 'acme', Repo: 'unlisted', Number: 909 }],
                id: 99,
            },
        });
        await page.reload();
        await expect(page.locator('.crs-section').first()).toContainText('acme/unlisted #909');

        // Open a merged PR and pin it from the review view; it stays visible in
        // "pinned" even under the default Open state filter.
        await page.goto('/?owner=acme&repo=widgets&number=40');
        const pinBtn = page.getByRole('button', { name: /Pin/ });
        await expect(pinBtn).toHaveAttribute('aria-pressed', 'false');
        await pinBtn.click();
        await expect(page.getByRole('button', { name: /Pinned/ })).toHaveAttribute(
            'aria-pressed',
            'true'
        );

        await page.goto('/');
        await expect(page.locator('.crs-section').first()).toContainText('Bump dependencies');

        // Unpin all pinned PRs from the "pinned" section; the section disappears.
        for (const text of ['Fix gadget overflow', 'acme/unlisted #909', 'Bump dependencies']) {
            const row = page.locator('.crs-section').first().locator('.crs-row').filter({
                hasText: text,
            });
            await row.hover();
            await row.getByRole('button', { name: 'Unpin' }).click();
        }
        await expect(page.locator('.crs-section-header').first()).toContainText('Needs Review');
    });
});
