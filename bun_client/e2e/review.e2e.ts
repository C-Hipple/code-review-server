import type { Locator } from '@playwright/test';
import { diffRow, expect, modal, openReview, PR42, test, tray, trayThread } from './harness/test';

test.describe('review view', () => {
    test('renders the PR overview, its timeline and the diff', async ({ page, backend }) => {
        await openReview(page);

        await expect(page).toHaveTitle('Add greeting helper (#42)');
        await expect(page.getByText('#42', { exact: true })).toBeVisible();
        await expect(page.getByText('Closes #12.')).toBeVisible();

        // The description leads the overview, apart from the timeline.
        const description = page.getByRole('region', { name: 'Description' });
        await expect(description).toContainText('Adds a formatGreeting helper');
        await expect(description).toContainText('Closes #12.');

        // The Conversation starts open: the PR being opened, then the
        // commits, then bob's review with the thread it opened, oldest first.
        const conversation = page.getByRole('button', { name: /^Conversation/ });
        await expect(conversation).toHaveAttribute('aria-expanded', 'true');
        await expect(conversation).toContainText('2 commits');
        await expect(conversation).toContainText('1 unresolved thread');
        const timeline = page.getByRole('list', { name: 'Timeline' });
        const events = timeline.locator(':scope > li');
        await expect(events.nth(0)).toContainText('opened this pull request');
        await expect(timeline).not.toContainText('Closes #12.');
        await expect(events.nth(1)).toContainText('Add formatGreeting');
        await expect(events.nth(1)).toContainText('Use formatGreeting from the CLI');
        await expect(events.nth(2)).toContainText('A couple of questions.');
        await expect(events.nth(2)).toContainText('Should punctuation have a default?');
        await expect(events.nth(2)).toContainText('Callers always pass one today, so no.');

        // The sidebar lists each reviewer once.
        const details = page.getByRole('complementary', { name: 'Pull request details' });
        await expect(details).toContainText('bob');

        // Every file in the diff gets a header row, in diff order.
        const files = page.locator('.diff-file-row');
        await expect(files).toHaveCount(3);
        await expect(files.nth(0)).toContainText('README.md');
        await expect(files.nth(1)).toContainText('src/greet.ts');
        await expect(files.nth(2)).toContainText('src/main.ts');

        await expect(diffRow(page, "console.log('hello');")).toBeVisible();
        await expect(diffRow(page, 'const message = formatGreeting(')).toBeVisible();

        const [getPR] = await backend.calls('GetPR');
        expect(getPR.params).toEqual({ Owner: 'acme', Repo: 'widgets', Number: 42 });
    });

    test('lists each reviewer under every team they are on', async ({ page }) => {
        await openReview(page);

        const reviewers = page
            .getByRole('complementary', { name: 'Pull request details' })
            .getByRole('list', { name: 'Reviewers', exact: true });
        // The teams first, alphabetically, each with its reviewers under it;
        // then those on no team.
        const rows = reviewers.locator(':scope > li');
        await expect(rows).toHaveText([/^⚇\s*Docs/, /^⚇\s*Frontend/, /^⚇\s*Platform/, /erin/]);

        // bob is on two of the teams, and under both.
        const docs = reviewers.getByRole('list', { name: 'Reviewers on Docs' });
        await expect(docs.getByRole('listitem')).toHaveText([/bob/]);
        const frontend = reviewers.getByRole('list', { name: 'Reviewers on Frontend' });
        await expect(frontend.getByRole('listitem')).toHaveText([/bob/, /carol/]);
        await expect(
            frontend
                .getByRole('listitem')
                .filter({ hasText: 'carol' })
                .getByLabel(/Review requested/)
        ).toBeVisible();
        // Nobody reviewing is on Platform: its row stands alone, still asked.
        await expect(reviewers.getByRole('list', { name: 'Reviewers on Platform' })).toHaveCount(0);
        await expect(rows.nth(2).getByLabel(/awaiting a member's review/)).toBeVisible();
        // Docs's request was taken off by bob's comment.
        await expect(
            rows
                .nth(0)
                .getByLabel(/^Reviewed/)
                .first()
        ).toBeVisible();
    });

    test('puts the toolbar down the sidebar while it is low in the window or below it', async ({
        page,
        backend,
    }) => {
        await backend.setAutoApprove(true);
        await backend.runAIFeature('auto-approve');
        // A short window: the overview fills it, and the toolbar starts below.
        await page.setViewportSize({ width: 1400, height: 500 });
        await openReview(page);

        const actions = page.getByRole('region', { name: 'Review actions' });
        await expect(actions).toBeVisible();
        await expect(actions.getByRole('button', { name: /Sync/ })).toBeVisible();
        await expect(actions.getByRole('button', { name: 'Submit Review' })).toBeVisible();
        await expect(actions.getByRole('button', { name: /Plugins/ })).toBeVisible();

        // The sidebar fits the window, scrolling within itself, so its last
        // action can be reached while the toolbar is still below the fold.
        // Only the sidebar is scrolled here (and buttons clicked without
        // Playwright scrolling the page), since scrolling the page can bring
        // the toolbar itself into view, which takes the sidebar's copy away.
        const side = page.getByRole('complementary', { name: 'Pull request details' });
        const sideBox = (await side.boundingBox())!;
        expect(sideBox.height).toBeLessThanOrEqual(500);
        const revealInSide = async (target: Locator) => {
            const handle = await target.elementHandle();
            await side.evaluate((aside, el) => {
                const over =
                    el!.getBoundingClientRect().bottom - aside.getBoundingClientRect().bottom;
                if (over > 0) aside.scrollTop += over;
            }, handle);
            const box = (await target.boundingBox())!;
            const now = (await side.boundingBox())!;
            expect(box.y).toBeGreaterThanOrEqual(now.y);
            expect(box.y + box.height).toBeLessThanOrEqual(now.y + now.height + 1);
            expect(box.x).toBeGreaterThanOrEqual(now.x);
            expect(box.x + box.width).toBeLessThanOrEqual(now.x + now.width + 1);
        };
        await revealInSide(actions.locator('.pro-side-actions > *').last());
        expect(await page.evaluate(() => window.scrollY)).toBe(0);
        await expect(actions).toBeVisible();

        // The auto-approve badge's details open within the column, not
        // clipped by it, with their actions in reach.
        const badge = actions.locator('button.crs-auto-approve-button');
        await badge.dispatchEvent('click');
        const details = actions.getByRole('dialog', { name: 'Auto-approve' });
        await expect(details).toContainText('Yes — direct approve');
        await revealInSide(details);
        await badge.dispatchEvent('click');
        await expect(details).toHaveCount(0);

        // Its buttons work from there.
        await actions.getByRole('button', { name: /^💬 Comments/ }).dispatchEvent('click');
        await expect(tray(page)).toBeVisible();

        // In view but only in the window's bottom quarter, the toolbar still
        // has its actions in the sidebar, and only there; once it rises past
        // that, they come back to it.
        const toolbar = page.locator('.toolbar');
        const scrollToolbarTo = (fraction: number) =>
            toolbar.evaluate(
                (el, f) =>
                    window.scrollBy(0, el.getBoundingClientRect().top - window.innerHeight * f),
                fraction
            );
        await scrollToolbarTo(0.8);
        await expect(toolbar).toBeInViewport();
        await expect(actions).toBeVisible();
        await expect(toolbar.getByText('Submit Review')).toBeHidden();
        await expect(toolbar.getByRole('group', { name: 'Pull requests' })).toBeVisible();
        // Too narrow for a sidebar beside the page, the toolbar keeps them.
        await page.setViewportSize({ width: 900, height: 500 });
        await expect(toolbar.getByText('Submit Review')).toBeVisible();
        await page.setViewportSize({ width: 1400, height: 500 });
        await scrollToolbarTo(0.5);
        await expect(actions).toHaveCount(0);
        await expect(toolbar.getByText('Submit Review')).toBeVisible();
        await scrollToolbarTo(0.8);
        await expect(actions).toBeVisible();

        // A window tall enough for the toolbar never shows it.
        await page.setViewportSize({ width: 1400, height: 2400 });
        await page.evaluate(() => window.scrollTo(0, 0));
        await expect(actions).toHaveCount(0);
    });

    test('folds the conversation away, and remembers it', async ({ page }) => {
        await openReview(page);

        const conversation = page.getByRole('button', { name: /^Conversation/ });
        await conversation.click();
        await expect(conversation).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('A couple of questions.')).toHaveCount(0);
        // Folded, the title line and the description still say what the PR is.
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        await expect(page.getByRole('region', { name: 'Description' })).toContainText(
            'Closes #12.'
        );

        await page.reload();
        await expect(page.getByRole('button', { name: /^Conversation/ })).toHaveAttribute(
            'aria-expanded',
            'false'
        );
        await expect(page.getByText('A couple of questions.')).toHaveCount(0);

        await page.getByRole('button', { name: /^Conversation/ }).click();
        await expect(page.getByText('A couple of questions.')).toBeVisible();
    });

    test('the sticky toolbar leads on to the next PR, or back to the list', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        // At the bottom of the diff, where a review is submitted, the
        // toolbar's way out is still on screen.
        await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
        const nav = page.locator('.toolbar').getByRole('group', { name: 'Pull requests' });
        await expect(nav).toBeInViewport();

        await nav.getByRole('button', { name: 'Next PR' }).click();
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(page).toHaveURL(/number=43/);
        expect(await page.evaluate(() => window.scrollY)).toBe(0);
        const [adjacent] = await backend.calls('GetAdjacentPR');
        expect(adjacent.params).toEqual({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            Previous: false,
        });

        await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
        await nav.getByRole('button', { name: 'Previous PR' }).click();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        expect(await page.evaluate(() => window.scrollY)).toBe(0);

        await nav.getByRole('button', { name: 'Back to the list' }).click();
        await expect(page.getByText('4 reviews tracked')).toBeVisible();
        await expect(page).toHaveURL(/\/$/);
    });

    test('a thread in the timeline opens in the comment tray', async ({ page }) => {
        await openReview(page);
        await expect(tray(page)).toHaveCount(0);

        await page
            .getByRole('list', { name: 'Timeline' })
            .getByRole('button', { name: 'src/greet.ts' })
            .click();
        const thread = trayThread(page, 'Should punctuation have a default?');
        await expect(thread).toHaveAttribute('aria-current', 'true');
    });

    test('opens a line’s thread in the comment tray beside the diff', async ({ page }) => {
        await openReview(page);
        await expect(tray(page)).toHaveCount(0);

        const row = diffRow(page, 'punctuation: string;').first();
        await row.getByTitle('Show comments in the side tray').click();

        // The whole conversation, on a card that names the line it is on.
        const thread = trayThread(page, 'Should punctuation have a default?');
        await expect(thread).toContainText('Callers always pass one today, so no.');
        await expect(thread).toContainText('punctuation: string;');
        await expect(thread).toHaveAttribute('aria-current', 'true');
        await expect(tray(page)).toContainText('1 thread · 1 open');

        // The tray sits beside the diff rather than over it.
        const trayBox = (await tray(page).boundingBox())!;
        const toolbarBox = (await page.locator('.toolbar').boundingBox())!;
        expect(toolbarBox.x + toolbarBox.width).toBeLessThanOrEqual(trayBox.x + 1);

        // The badge on the row says the tray is showing its thread, and
        // closes it again.
        await row.getByTitle('Close the comment tray').click();
        await expect(tray(page)).toHaveCount(0);
    });

    test('resolves and unresolves a review thread from the comment tray', async ({
        page,
        backend,
    }) => {
        await openReview(page);

        const row = diffRow(page, 'punctuation: string;').first();
        await row.getByTitle('Show comments in the side tray').click();

        const thread = trayThread(page, 'Should punctuation have a default?');
        await thread.getByRole('button', { name: 'Resolve' }).click();

        await expect(thread).toContainText('✓ Resolved');
        await expect(tray(page)).toContainText('1 thread · 0 open');
        const calls = await backend.calls('ResolveThread');
        expect(calls).toHaveLength(1);
        expect(calls[0].params).toEqual({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            ThreadID: 'PRRT_5001',
            Unresolve: false,
        });

        await thread.getByRole('button', { name: 'Unresolve' }).click();
        await expect(thread).not.toContainText('✓ Resolved');
        await expect(tray(page)).toContainText('1 thread · 1 open');
        const afterUnresolve = await backend.calls('ResolveThread');
        expect(afterUnresolve).toHaveLength(2);
        expect(afterUnresolve[1].params).toEqual({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            ThreadID: 'PRRT_5001',
            Unresolve: true,
        });
    });

    test('steps through every thread from the tray', async ({ page }) => {
        await openReview(page);

        // A second thread, after bob's in diff order (greet.ts, then main.ts).
        await page.getByTitle('Add comment to src/main.ts:4').click();
        await page.getByPlaceholder('Write a comment...').fill('Name it greeting?');
        await page.getByRole('button', { name: 'Add Comment' }).click();

        const mine = trayThread(page, 'Name it greeting?');
        const bobs = trayThread(page, 'Should punctuation have a default?');
        await expect(mine).toHaveAttribute('aria-current', 'true');
        await expect(mine).toContainText('Pending');
        await expect(tray(page)).toContainText('2/2');

        // k steps back, as in a mail reader, and the diff marks its row.
        await page.locator('body').press('k');
        await expect(bobs).toHaveAttribute('aria-current', 'true');
        await expect(tray(page)).toContainText('1/2');
        await expect(
            diffRow(page, 'punctuation: string;').first().getByTitle('Close the comment tray')
        ).toBeVisible();

        // The arrows do the same, wrapping round at either end.
        await tray(page).getByRole('button', { name: 'Next thread' }).click();
        await expect(mine).toHaveAttribute('aria-current', 'true');
        await tray(page).getByRole('button', { name: 'Next thread' }).click();
        await expect(bobs).toHaveAttribute('aria-current', 'true');

        // Filters narrow the list; nothing on this PR is resolved yet.
        await tray(page)
            .getByRole('tab', { name: /Resolved/ })
            .click();
        await expect(tray(page)).toContainText('No resolved threads.');
        await tray(page).getByRole('button', { name: 'Show all' }).click();
        await expect(tray(page).locator('article')).toHaveCount(2);
    });

    test('opens and closes the tray from the toolbar', async ({ page }) => {
        await openReview(page);

        const toggle = page.getByRole('button', { name: /Comments \(1 open\)/ });
        await toggle.click();
        await expect(trayThread(page, 'Should punctuation have a default?')).toBeVisible();
        await expect(toggle).toHaveAttribute('aria-pressed', 'true');

        await tray(page).getByRole('button', { name: 'Close comments' }).click();
        await expect(tray(page)).toHaveCount(0);
        await expect(toggle).toHaveAttribute('aria-pressed', 'false');
    });

    test('adds, edits and deletes a local inline comment', async ({ page, backend }) => {
        await openReview(page);

        // Click the +/- gutter of the new `const message` line: position 4 in
        // src/main.ts counting from its first hunk header.
        await page.getByTitle('Add comment to src/main.ts:4').click();
        await expect(page.getByText('Commenting on src/main.ts:4')).toBeVisible();
        await page.getByPlaceholder('Write a comment...').fill('Inline *message* here?');
        await page.getByRole('button', { name: 'Add Comment' }).click();

        const [add] = await backend.calls('AddComment');
        expect(add.params).toMatchObject({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            Filename: 'src/main.ts',
            Position: 4,
            Body: 'Inline *message* here?',
        });

        // A new comment opens the tray on its thread, rendered as markdown.
        const thread = trayThread(page, 'Inline message here?');
        await expect(thread.locator('em')).toHaveText('message');
        await expect(thread).toHaveAttribute('aria-current', 'true');
        await expect(thread).toContainText('You');

        // Your pending comment is edited in the tray.
        await thread.getByRole('button', { name: 'Edit' }).click();
        await thread.getByRole('textbox', { name: 'Edit your comment' }).fill('Inline it.');
        await thread.getByRole('button', { name: 'Save' }).click();
        const edited = trayThread(page, 'Inline it.');
        await expect(edited).toBeVisible();
        const [edit] = await backend.calls('EditComment');
        expect(edit.params).toMatchObject({ ID: 9001, Body: 'Inline it.' });

        await edited.getByTitle('Delete local comment').click();
        await expect(edited).toHaveCount(0);
        const [del] = await backend.calls('DeleteComment');
        expect(del.params).toMatchObject({ ID: 9001 });
    });

    test('replies to a GitHub comment thread', async ({ page, backend }) => {
        await openReview(page);

        await page.getByRole('button', { name: /Comments \(1 open\)/ }).click();
        const thread = trayThread(page, 'Should punctuation have a default?');
        await thread.getByRole('button', { name: 'Reply…' }).click();
        await thread.getByRole('textbox', { name: 'Write a reply' }).fill('Fair enough.');
        await thread.getByRole('button', { name: 'Reply', exact: true }).click();

        // The reply joins the conversation, which stays one thread.
        await expect(thread).toContainText('Fair enough.');
        await expect(tray(page).locator('article')).toHaveCount(1);
        // Replies target the latest comment in the conversation.
        const [reply] = await backend.calls('AddComment');
        expect(reply.params).toMatchObject({
            Filename: 'src/greet.ts',
            Position: 3,
            ReplyToID: 5002,
            Body: 'Fair enough.',
        });
    });

    test('deletes every local comment from the top of the tray', async ({ page, backend }) => {
        await openReview(page);
        await page.getByRole('button', { name: /Comments \(1 open\)/ }).click();
        const deleteAll = tray(page).getByRole('button', { name: /^Delete local/ });
        // Nothing of yours yet, so nothing to delete.
        await expect(deleteAll).toHaveCount(0);

        const thread = trayThread(page, 'Should punctuation have a default?');
        await thread.getByRole('button', { name: 'Reply…' }).click();
        await thread.getByRole('textbox', { name: 'Write a reply' }).fill('Fair enough.');
        await thread.getByRole('button', { name: 'Reply', exact: true }).click();
        await page.getByTitle('Add comment to src/main.ts:4').click();
        await page.getByPlaceholder('Write a comment...').fill('Why here?');
        await page.getByRole('button', { name: 'Add Comment' }).click();
        await expect(trayThread(page, 'Why here?')).toBeVisible();
        await expect(deleteAll).toHaveText('Delete local (2)');

        page.once('dialog', d => d.dismiss());
        await deleteAll.click();
        expect(await backend.calls('RemovePRComments')).toHaveLength(0);

        page.once('dialog', d => d.accept());
        await deleteAll.click();
        await expect(trayThread(page, 'Why here?')).toHaveCount(0);
        await expect(thread).toBeVisible();
        await expect(thread).not.toContainText('Fair enough.');
        await expect(deleteAll).toHaveCount(0);
        const calls = await backend.calls('RemovePRComments');
        expect(calls).toHaveLength(1);
        expect(calls[0].params).toMatchObject({ Owner: 'acme', Repo: 'widgets', Number: 42 });
    });

    test('deleting local comments leaves the PR moved on to alone', async ({ page, backend }) => {
        await openReview(page);
        await page.getByTitle('Add comment to src/main.ts:4').click();
        await page.getByPlaceholder('Write a comment...').fill('Why here?');
        await page.getByRole('button', { name: 'Add Comment' }).click();

        await backend.holdNext('RemovePRComments');
        page.once('dialog', d => d.accept());
        await tray(page)
            .getByRole('button', { name: /^Delete local/ })
            .click();
        await page.getByRole('button', { name: 'Next PR →' }).click();
        await expect(page).not.toHaveURL(/number=42/);
        await expect(trayThread(page, 'Why here?')).toHaveCount(0);
        await backend.release('RemovePRComments');

        // The reply is the first PR's; only its toast shows here.
        await expect(
            page.getByText('Deleted your local comments on acme/widgets#42')
        ).toBeVisible();
        await expect(trayThread(page, 'Should punctuation have a default?')).toHaveCount(0);
    });

    test('replies, edits and deletes a comment from the Discussion panel', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await expect(tray(page)).toHaveCount(0);

        const thread = page
            .getByRole('list', { name: 'Timeline' })
            .locator('.tl-thread', { hasText: 'Should punctuation have a default?' });

        // Escape closes the composer without sending anything.
        await thread.getByRole('button', { name: 'Reply…' }).click();
        const box = thread.getByRole('textbox', { name: 'Write a reply' });
        await box.fill('Never mind');
        await box.press('Escape');
        await expect(box).toHaveCount(0);
        expect(await backend.calls('AddComment')).toHaveLength(0);

        // Posting a reply keeps it in the Discussion thread without opening the tray.
        await thread.getByRole('button', { name: 'Reply…' }).click();
        await thread.getByRole('textbox', { name: 'Write a reply' }).fill('Fair enough.');
        await thread.getByRole('button', { name: 'Reply', exact: true }).click();

        await expect(thread).toContainText('Fair enough.');
        await expect(thread).toContainText('You');
        await expect(thread).toContainText('Pending');
        await expect(tray(page)).toHaveCount(0);

        const [reply] = await backend.calls('AddComment');
        expect(reply.params).toMatchObject({
            Filename: 'src/greet.ts',
            Position: 3,
            ReplyToID: 5002,
            Body: 'Fair enough.',
        });

        // The pending reply can be edited and deleted right in the Discussion panel.
        await thread.getByRole('button', { name: 'Edit' }).click();
        await thread.getByRole('textbox', { name: 'Edit your comment' }).fill('Sounds good.');
        await thread.getByRole('button', { name: 'Save' }).click();
        await expect(thread).toContainText('Sounds good.');
        const [edit] = await backend.calls('EditComment');
        expect(edit.params).toMatchObject({ ID: 9001, Body: 'Sounds good.' });

        await thread.getByTitle('Delete local comment').click();
        await expect(thread).not.toContainText('Sounds good.');
        await expect(thread).not.toContainText('Pending');
        const [del] = await backend.calls('DeleteComment');
        expect(del.params).toMatchObject({ ID: 9001 });
    });

    test('cancelling an inline comment sends nothing', async ({ page, backend }) => {
        await openReview(page);

        await page.getByTitle('Add comment to src/main.ts:5').click();
        await page.getByPlaceholder('Write a comment...').fill('never mind');
        await page.getByRole('button', { name: 'Cancel' }).click();

        await expect(page.getByPlaceholder('Write a comment...')).toHaveCount(0);
        expect(await backend.calls('AddComment')).toHaveLength(0);
    });

    test('copies the GitHub link to a line from its line numbers', async ({ page, context }) => {
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        await openReview(page);
        const prFiles = 'https://github.com/acme/widgets/pull/42/files';
        // sha256('src/main.ts'), the anchor GitHub names the file by.
        const mainTs = 'diff-4fab5baaca5c14d2de62d8d2fceef376ddddcc8e9509d86cfa5643f51b89ce3d';

        // The new line's number links the head side...
        const row = diffRow(page, 'const message = formatGreeting(');
        const head = row.getByTitle(/^Copy GitHub link to src\/main\.ts:R\d+$/);
        const n = (await head.textContent())!.trim();
        await head.click();
        await expect(page.getByText(`Copied GitHub link to src/main.ts:R${n}`)).toBeVisible();
        expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
            `${prFiles}#${mainTs}R${n}`
        );
        // ...and an old line number the base side.
        const base = page.getByTitle(/^Copy GitHub link to src\/main\.ts:L\d+$/).first();
        const m = (await base.textContent())!.trim();
        await base.click();
        expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
            `${prFiles}#${mainTs}L${m}`
        );
    });

    test('submits a review with its pending comments', async ({ page, backend }) => {
        await openReview(page);

        await page.getByTitle('Add comment to src/main.ts:4').click();
        await page.getByPlaceholder('Write a comment...').fill('Nice helper.');
        await page.getByRole('button', { name: 'Add Comment' }).click();
        await expect(trayThread(page, 'Nice helper.')).toBeVisible();

        await page.getByRole('button', { name: 'Submit Review', exact: true }).click();
        const dialog = modal(page, 'Submit Review');
        // The preview lists the pending comment it will post.
        await expect(dialog.getByText('Nice helper.')).toBeVisible();

        await dialog.getByRole('button', { name: 'Approve' }).click();
        await dialog.getByPlaceholder('Review Body (Optional)').fill('LGTM');
        await backend.holdNext('SubmitReview');
        await dialog.getByRole('button', { name: 'Submit', exact: true }).click();

        // The modal closes without waiting on the backend; the toolbar shows
        // the submit is still going, and nothing has landed yet.
        await expect(dialog).toHaveCount(0);
        await expect(page.getByRole('button', { name: 'Submitting Review...' })).toBeDisabled();
        await expect.poll(async () => (await backend.calls('SubmitReview')).length).toBe(1);
        await expect(page.getByTitle('Delete local comment')).toHaveCount(1);

        const [submit] = await backend.calls('SubmitReview');
        expect(submit.params).toMatchObject({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            Event: 'APPROVE',
            Body: 'LGTM',
        });

        await backend.release('SubmitReview');
        await expect(page.getByRole('status')).toHaveText('Approved acme/widgets#42');
        await expect(
            page.getByRole('button', { name: 'Submit Review', exact: true })
        ).toBeEnabled();

        // The reply is the refreshed PR: the review is in the timeline and
        // the comment now belongs to the reviewer rather than being local.
        await expect(page.getByRole('list', { name: 'Timeline' })).toContainText('LGTM');
        await expect(trayThread(page, 'Nice helper.')).toContainText('e2e-reviewer');
        await expect(trayThread(page, 'Nice helper.')).not.toContainText('Pending');
        await expect(page.getByTitle('Delete local comment')).toHaveCount(0);
    });

    test('a submit that fails hands the draft back for a retry', async ({ page, backend }) => {
        await openReview(page);

        await page.getByRole('button', { name: 'Submit Review', exact: true }).click();
        const dialog = modal(page, 'Submit Review');
        await dialog.getByRole('button', { name: 'Request Changes' }).click();
        await dialog.getByPlaceholder('Review Body (Optional)').fill('Needs a test.');
        await backend.failNext('SubmitReview', 'GitHub is down');
        await dialog.getByRole('button', { name: 'Submit', exact: true }).click();

        await expect(page.getByRole('status')).toHaveText(
            'Review on acme/widgets#42 was not submitted: GitHub is down'
        );
        // Back in the modal, the draft as it was when Submit was clicked.
        await expect(dialog.getByPlaceholder('Review Body (Optional)')).toHaveValue(
            'Needs a test.'
        );

        await dialog.getByRole('button', { name: 'Submit', exact: true }).click();
        await expect(page.getByRole('status')).toHaveText('Requested changes on acme/widgets#42');
        await expect(dialog).toHaveCount(0);

        const submits = await backend.calls('SubmitReview');
        expect(submits).toHaveLength(2);
        expect(submits[1].params).toMatchObject({
            Event: 'REQUEST_CHANGES',
            Body: 'Needs a test.',
        });
    });

    test('a submit still reports after moving on to the next PR', async ({ page, backend }) => {
        await openReview(page);

        await page.getByRole('button', { name: 'Submit Review', exact: true }).click();
        const dialog = modal(page, 'Submit Review');
        await dialog.getByPlaceholder('Review Body (Optional)').fill('Looks fine.');
        await backend.holdNext('SubmitReview');
        await dialog.getByRole('button', { name: 'Submit', exact: true }).click();
        await expect.poll(async () => (await backend.calls('SubmitReview')).length).toBe(1);

        // #43 has nothing in flight, so it is free to review.
        await page.getByRole('button', { name: 'Next PR →' }).click();
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(
            page.getByRole('button', { name: 'Submit Review', exact: true })
        ).toBeEnabled();

        await backend.release('SubmitReview');
        await expect(page.getByRole('status')).toHaveText('Review submitted on acme/widgets#42');
        // #42's refreshed payload — its description, its reviews — stays out
        // of #43's view.
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(page.getByText('Work in progress.')).toBeVisible();
        await expect(page.getByText('Closes #12.')).toHaveCount(0);
        await expect(page.getByText('A couple of questions.')).toHaveCount(0);
    });

    test('syncs and reports whether anything changed', async ({ page, backend }) => {
        await openReview(page);

        await page.getByRole('button', { name: '↻ Sync' }).click();
        await expect(page.getByText('Synced — already up to date')).toBeVisible();

        await backend.setSyncUpdated(true);
        await page.getByRole('button', { name: '↻ Sync' }).click();
        await expect(
            page.getByText('Synced — new commits, comments, or reviews pulled in')
        ).toBeVisible();

        await backend.failNext('SyncPR');
        await page.getByRole('button', { name: '↻ Sync' }).click();
        await expect(page.getByText('Sync failed — see console for details')).toBeVisible();

        expect(await backend.calls('SyncPR')).toHaveLength(3);
    });

    test('collapses and expands files', async ({ page }) => {
        await openReview(page);
        const code = diffRow(page, 'const message = formatGreeting(');

        const mainHeader = page.locator('.diff-file-row').filter({ hasText: 'src/main.ts' });
        await mainHeader.getByTitle('Collapse file').click();
        await expect(code).toHaveCount(0);
        await mainHeader.getByTitle('Expand file').click();
        await expect(code).toBeVisible();

        // Clicking anywhere on the header toggles the file too, and opens no
        // comment form.
        await mainHeader.getByText('src/main.ts').click();
        await expect(code).toHaveCount(0);
        await expect(page.getByPlaceholder('Write a comment...')).toHaveCount(0);
        await mainHeader.getByText('src/main.ts').click();
        await expect(code).toBeVisible();

        await page.getByRole('button', { name: '◀ Collapse All' }).click();
        await expect(diffRow(page, 'A tiny example project.')).toHaveCount(0);
        await expect(code).toHaveCount(0);
        await page.getByRole('button', { name: '▼ Expand All' }).click();
        await expect(code).toBeVisible();
    });

    test('expands hunk context from the checkout', async ({ page, backend }) => {
        await openReview(page);
        const fileOnly = page.getByText('// Greeting helpers used by the CLI entry point.');
        await expect(fileOnly).toHaveCount(0);

        // src/greet.ts's hunk starts at line 3; the two lines above it are
        // only in the file.
        const hunk = page.locator('.diff-hunk-row').filter({ hasText: '@@ -3,7 +3,8 @@' });
        await hunk.getByTitle('Expand 20 lines before this hunk').click();

        await expect(fileOnly).toBeVisible();
        await expect(
            page.locator('.diff-hunk-row').filter({ hasText: '@@ -1,9 +1,10 @@' })
        ).toBeVisible();

        const [ctx] = await backend.calls('GetHunkContext');
        expect(ctx.params).toMatchObject({
            Filename: 'src/greet.ts',
            Direction: 'before',
            AnchorLine: 3,
            NewStart: 3,
            NewLength: 8,
        });
    });

    test('joins a hunk an expansion runs into, keeping its positions', async ({
        page,
        backend,
    }) => {
        await openReview(page, { owner: 'acme', repo: 'widgets', number: 40 }, 'Bump dependencies');
        const hunks = page.locator('.diff-hunk-row');
        await expect(hunks).toHaveCount(2);
        await expect(page.getByTitle('Add comment to deps.txt:14')).toHaveCount(1);

        // Only lines 10–16 of deps.txt lie between its hunks, so growing the
        // first one down asks for those and no more: the second hunk's lines
        // don't show up again as context above it.
        await hunks
            .filter({ hasText: '@@ -3,7 +3,7 @@' })
            .getByTitle('Expand 20 lines after this hunk')
            .click();
        await expect(page.getByText('fast-glob 3.3.2')).toBeVisible();
        const [first] = await backend.calls('GetHunkContext');
        expect(first.params).toMatchObject({
            Filename: 'deps.txt',
            Direction: 'after',
            AnchorLine: 9,
            Count: 7,
        });
        await expect(page.getByText('minimatch 10.0.1')).toHaveCount(1);

        // With nothing between them, the two read as one hunk.
        await expect(hunks).toHaveCount(1);
        await expect(hunks).toContainText('@@ -3,21 +3,21 @@');

        // Growing that one down grows its second part, to the end of the file.
        await hunks.getByTitle('Expand 20 lines after this hunk').click();
        await expect(page.getByText('zod 3.23.8')).toBeVisible();
        await expect(hunks).toContainText('@@ -3,28 +3,28 @@');
        const [, second] = await backend.calls('GetHunkContext');
        expect(second.params).toMatchObject({
            Direction: 'after',
            AnchorLine: 23,
            Count: 20,
            NewStart: 17,
            NewLength: 7,
        });

        // The second hunk's header still counts toward positions, so a
        // comment below it lands where GitHub has that line.
        await page.getByTitle('Add comment to deps.txt:14').click();
        await page.getByPlaceholder('Write a comment...').fill('Changelog?');
        await page.getByRole('button', { name: 'Add Comment' }).click();
        const [add] = await backend.calls('AddComment');
        expect(add.params).toMatchObject({ Filename: 'deps.txt', Position: 14 });
    });

    test("a PR still loading when the reviewer moves on doesn't land over the next one", async ({
        page,
        backend,
    }) => {
        // #42's GetPR is slow; the reviewer goes on to #43, which opens on the
        // payload Next PR already fetched.
        await backend.holdNext('GetPR');
        await page.goto(`/?owner=${PR42.owner}&repo=${PR42.repo}&number=${PR42.number}`);
        await expect(page.getByText('Loading PR...')).toBeVisible();
        await page.getByRole('button', { name: 'Next PR →' }).click();
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(page.getByRole('button', { name: '↻ Sync' })).toBeEnabled();

        // #42's reply arrives after all, and is dropped.
        const late = page.waitForResponse(r => r.url().endsWith('/api/get-pr'));
        await backend.release('GetPR');
        await late;
        await page.evaluate(() => new Promise(r => requestAnimationFrame(() => setTimeout(r, 0))));
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(page).toHaveTitle('Refactor build scripts (#43)');
        await expect(page.getByText('Closes #12.')).toHaveCount(0);
        await expect(page.getByRole('button', { name: '↻ Sync' })).toBeEnabled();
    });

    test('moves between PRs in list order', async ({ page }) => {
        await openReview(page);

        await page.getByRole('button', { name: 'Next PR →' }).click();
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
        await expect(page).toHaveURL(/number=43/);

        await page.getByRole('button', { name: '← Prev PR' }).click();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();

        // Browser history walks back through the reviews too.
        await page.goBack();
        await expect(page.getByRole('heading', { name: 'Refactor build scripts' })).toBeVisible();
    });

    test('shows plugin output in the plugins panel', async ({ page }) => {
        await openReview(page);

        await page.getByRole('button', { name: /^Plugins/ }).click();
        await expect(page.getByText('summarize').first()).toBeVisible();
    });

    test("collapses a plugin's output from its name", async ({ page }) => {
        await openReview(page);
        await page.getByRole('button', { name: /^Plugins/ }).click();

        // Short output starts expanded.
        const summarize = page.getByRole('button', { name: /^summarize/ });
        await expect(summarize).toHaveAttribute('aria-expanded', 'true');
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toBeVisible();

        await summarize.click();
        await expect(summarize).toHaveAttribute('aria-expanded', 'false');
        await expect(summarize).toContainText('3 lines');
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toHaveCount(0);

        await summarize.click();
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toBeVisible();
    });

    test('refreshes a re-run plugin in the open panel once it lands', async ({ page, backend }) => {
        await openReview(page);
        await page.getByRole('button', { name: /^Plugins/ }).click();
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toBeVisible();

        await page.getByRole('button', { name: 'Re-run' }).click();
        await expect(page.getByText('PENDING', { exact: true })).toBeVisible();
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toHaveCount(0);

        // Shown once the server announces it landed, without closing and
        // reopening the panel.
        await expect(page.getByText('summarize ran again.')).toBeVisible();
        await expect(page.getByText('PENDING', { exact: true })).toHaveCount(0);
        const [rerun] = await backend.calls('RerunPlugins');
        expect(rerun.params).toMatchObject({ Plugins: ['summarize'] });
    });

    test('shows a plugin run the server started on its own', async ({ page, backend }) => {
        await openReview(page);
        await page.getByRole('button', { name: /^Plugins/ }).click();
        await expect(page.getByRole('heading', { name: 'Summary', exact: true })).toBeVisible();

        // A push, say: nothing on the page asked for this run.
        await backend.runPlugin('summarize');
        await expect(page.getByText('summarize ran again.')).toBeVisible();
        expect(await backend.calls('RerunPlugins')).toHaveLength(0);
    });

    test('starts every plugin collapsed when the output is over 300 lines', async ({ page }) => {
        await openReview(
            page,
            { owner: 'acme', repo: 'widgets', number: 43 },
            'Refactor build scripts'
        );
        await page.getByRole('button', { name: /^Plugins/ }).click();

        const lint = page.getByRole('button', { name: /^lint/ });
        const security = page.getByRole('button', { name: /^security/ });
        await expect(lint).toHaveAttribute('aria-expanded', 'false');
        await expect(lint).toContainText('201 lines');
        await expect(security).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('Lint finding 1', { exact: true })).toHaveCount(0);

        // Expanding one leaves the other collapsed.
        await lint.click();
        await expect(page.getByText('Lint finding 1', { exact: true })).toBeVisible();
        await expect(security).toHaveAttribute('aria-expanded', 'false');
        await expect(page.getByText('Security finding 1', { exact: true })).toHaveCount(0);
    });

    test('saves the review feedback draft and pre-fills the submit body', async ({
        page,
        backend,
    }) => {
        await openReview(page);

        await page.getByRole('button', { name: /Review Feedback Draft/ }).click();
        await page.getByPlaceholder(/Write your overall review feedback here/).fill('Solid work.');
        await page.getByRole('button', { name: 'Save Draft' }).click();
        await expect
            .poll(async () => (await backend.calls('SetFeedback')).map(c => c.params.Body))
            .toEqual(['Solid work.']);

        await page.getByRole('button', { name: 'Submit Review', exact: true }).click();
        await expect(
            modal(page, 'Submit Review').getByPlaceholder('Review Body (Optional)')
        ).toHaveValue('Solid work.');

        // The draft is stored server-side, so it comes back on reload.
        await page.reload();
        await page.getByRole('button', { name: /Review Feedback Draft/ }).click();
        await expect(page.getByPlaceholder(/Write your overall review feedback here/)).toHaveValue(
            'Solid work.'
        );
    });

    // Known gap: Review sets its content to "Error loading PR." when GetPR
    // fails but never renders `content`, so a PR that cannot be loaded shows
    // an empty review. Remove test.fail() once the view surfaces the error.
    test('reports a PR the backend cannot load', async ({ page }) => {
        test.fail();
        await page.goto('/?owner=acme&repo=widgets&number=999');
        await expect(page.getByText('Error loading PR.')).toBeVisible({ timeout: 3_000 });
    });
});

// The review beside a docked tab, each half the window: overflow.go's last
// line is far wider than that.
test.describe('split view', () => {
    const LONG = 'A line much wider than a split panel';

    test('long lines scroll inside the Review panel, or wrap in it', async ({ page }) => {
        await openReview(
            page,
            { owner: 'acme', repo: 'gadgets', number: 7 },
            'Fix gadget overflow'
        );
        // Dock overflow.go's diff as a tab, then split: the docked diff on the
        // left, the Review tab on the right.
        await page.getByTitle('Open in tab').click();
        await page.getByTitle('Split view vertically').click();
        await expect(page.getByTitle('Close split view')).toBeVisible();

        const section = page.locator('.diff-section');
        const row = section.locator('.hover-line').filter({ hasText: LONG });
        await expect(row).toBeVisible();
        const sectionBox = (await section.boundingBox())!;
        const viewport = page.viewportSize()!;
        expect(sectionBox.x).toBeGreaterThan(viewport.width / 3);

        // Unwrapped, the diff scrolls sideways within the panel: the panel
        // shows its left part, and scrolling brings the line's end into view.
        const scroller = section.getByTestId('diff-scroller');
        const scrollerBox = (await scroller.boundingBox())!;
        expect(scrollerBox.x + scrollerBox.width).toBeLessThanOrEqual(
            sectionBox.x + sectionBox.width + 1
        );
        const widths = await scroller.evaluate(el => [el.scrollWidth, el.clientWidth]);
        expect(widths[0]).toBeGreaterThan(widths[1]);
        await scroller.evaluate(el => {
            el.scrollLeft = el.scrollWidth;
        });
        await expect
            .poll(async () => {
                const text = row.getByText(LONG, { exact: false }).last();
                const box = (await text.boundingBox())!;
                return box.x + box.width <= sectionBox.x + sectionBox.width + 1;
            })
            .toBe(true);

        // Wrapped, the line breaks at the panel's edge instead.
        await page.getByRole('button', { name: '↩ Wrap' }).click();
        await expect(section.getByTestId('diff-scroller')).toHaveCount(0);
        await expect.poll(async () => (await row.boundingBox())!.height).toBeGreaterThan(40);
        const wrapped = (await row.boundingBox())!;
        expect(wrapped.x + wrapped.width).toBeLessThanOrEqual(sectionBox.x + sectionBox.width + 1);
    });
});

test.describe('filtered diffs', () => {
    const range = (page: import('@playwright/test').Page) =>
        page.getByRole('combobox', { name: 'Diff range' });
    const banner = (page: import('@playwright/test').Page) =>
        page.getByTestId('filtered-diff-banner');

    test('switches the review to the changes since the last review and back', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await expect(page.locator('.diff-file-row')).toHaveCount(3);

        await range(page).selectOption({ label: 'Since my last review' });
        await expect(banner(page)).toContainText(
            'Since my last review: changes since your comment review'
        );
        await expect(banner(page)).toContainText('1 new commit');
        // Only what changed since then is left: README.md is gone.
        const files = page.locator('.diff-file-row');
        await expect(files).toHaveCount(2);
        await expect(files.nth(0)).toContainText('src/greet.ts');
        await expect(files.nth(1)).toContainText('src/main.ts');
        await expect(diffRow(page, "console.log('hi');")).toBeVisible();

        const [call] = await backend.calls('GetFilteredDiff');
        expect(call.params).toEqual({
            Owner: 'acme',
            Repo: 'widgets',
            Number: 42,
            Filter: 'since-last-review',
        });

        await banner(page).getByRole('button', { name: 'Show full diff' }).click();
        await expect(banner(page)).toHaveCount(0);
        await expect(files).toHaveCount(3);
        await expect(range(page)).toHaveValue('');
        await expect(diffRow(page, "console.log('hi');")).toHaveCount(0);
    });

    test('comments on a filtered diff land at the PR diff position', async ({ page, backend }) => {
        await openReview(page);
        await range(page).selectOption({ label: 'Since my last review' });
        await expect(page.locator('.diff-file-row')).toHaveCount(2);

        // `const message` is row 3 of main.ts here, and row 4 of the PR's diff.
        await page.getByTitle('Add comment to src/main.ts:3').click();
        await page.getByPlaceholder('Write a comment...').fill('Name it greeting?');
        await page.getByRole('button', { name: 'Add Comment' }).click();
        const [add] = await backend.calls('AddComment');
        expect(add.params).toMatchObject({ Filename: 'src/main.ts', Position: 4 });

        // It shows on the filtered diff, on the line it was left on...
        const thread = trayThread(page, 'Name it greeting?');
        await expect(thread).toBeVisible();
        await expect(
            diffRow(page, 'const message = formatGreeting(').getByTitle('Close the comment tray')
        ).toBeVisible();

        // ...and on the full diff, on the same line.
        await banner(page).getByRole('button', { name: 'Show full diff' }).click();
        await expect(page.locator('.diff-file-row')).toHaveCount(3);
        await expect(thread).toBeVisible();
        await expect(
            diffRow(page, 'const message = formatGreeting(').getByTitle('Close the comment tray')
        ).toBeVisible();
    });

    test('a line the PR diff does not show takes no comment', async ({ page, backend }) => {
        await openReview(page);
        await range(page).selectOption({ label: 'Since my last review' });

        // The line removed since the review is not in the PR's diff at all.
        await page.getByTitle('Add comment to src/main.ts:2').click();
        await expect(page.getByText("This line isn't in the PR's diff")).toBeVisible();
        await expect(page.getByPlaceholder('Write a comment...')).toHaveCount(0);
        expect(await backend.calls('AddComment')).toHaveLength(0);
    });

    test('shows existing threads on the lines it shows', async ({ page }) => {
        await openReview(page);
        await range(page).selectOption({ label: 'Since my last review' });

        // Bob's thread is on `punctuation`, row 3 of greet.ts in the PR's diff
        // and row 2 here.
        const row = diffRow(page, 'punctuation: string;').first();
        await row.getByTitle('Show comments in the side tray').click();
        const thread = trayThread(page, 'Should punctuation have a default?');
        await expect(thread).toHaveAttribute('aria-current', 'true');
    });

    test('keeps the full diff when the filter has nothing to start from', async ({ page }) => {
        await openReview(page);

        await range(page).selectOption({ label: 'Since my last interaction' });
        await expect(banner(page)).toContainText(
            "You haven't reviewed or commented on this PR yet. Showing the full diff."
        );
        await expect(page.locator('.diff-file-row')).toHaveCount(3);
    });

    test('a filter the backend fails on falls back to the full diff', async ({ page, backend }) => {
        await openReview(page);

        await backend.failNext('GetFilteredDiff', 'compare exploded');
        await range(page).selectOption({ label: 'Since my last review' });
        await expect(
            page.getByText("Couldn't load the filtered diff: compare exploded")
        ).toBeVisible();
        await expect(range(page)).toHaveValue('');
        await expect(page.locator('.diff-file-row')).toHaveCount(3);
    });

    test('asks again after a sync', async ({ page, backend }) => {
        await openReview(page);
        await range(page).selectOption({ label: 'Since my last review' });
        await expect(page.locator('.diff-file-row')).toHaveCount(2);

        await page.getByRole('button', { name: '↻ Sync' }).click();
        await expect(page.getByText('Synced — already up to date')).toBeVisible();
        await expect.poll(async () => (await backend.calls('GetFilteredDiff')).length).toBe(2);
        await expect(page.locator('.diff-file-row')).toHaveCount(2);
    });
});

test.describe('preferences', () => {
    test('switching theme applies and persists it', async ({ page }) => {
        await openReview(page, PR42);

        await page.getByTitle('Preferences').click();
        const dialog = modal(page, 'Preferences');
        const themeSelect = dialog.getByRole('combobox').first();
        const current = await page.evaluate(() =>
            document.documentElement.getAttribute('data-theme')
        );
        const next = current === 'light' ? 'dark' : 'light';
        await themeSelect.selectOption(next);
        await expect(page.locator('html')).toHaveAttribute('data-theme', next);
        await dialog.getByRole('button', { name: 'Close', exact: true }).click();

        await page.reload();
        await expect(page.locator('html')).toHaveAttribute('data-theme', next);
    });

    test('server configuration tab loads the backend config', async ({ page, backend }) => {
        await page.goto('/');
        await page.getByTitle('Preferences').click();
        await page.getByRole('button', { name: 'Server Configuration' }).click();

        await expect(modal(page, 'Preferences').getByText('acme/widgets')).toBeVisible();
        expect(await backend.calls('GetConfig')).not.toHaveLength(0);
    });
});
