import type { Page } from '@playwright/test';
import { expect, openReview, test } from './harness/test';

// The review chat: a floating button in the bottom-left corner that opens a
// chat with a local agent when hovered. The fake backend offers one agent
// (a stand-in for Claude Code), and Hermes beside it on backend.setChatAgents;
// turns run in the background: the reply is drafted, it reads pr.diff, then
// the reply lands, each step announced with a Server.ChatChanged.
// backend.holdRuns keeps a turn short of its reply.

const chatButton = (page: Page) =>
    page.getByRole('button', { name: 'Chat with an agent about this PR' });
const panel = (page: Page) => page.getByRole('dialog', { name: 'Review chat' });
const messageBox = (page: Page) => panel(page).getByRole('textbox', { name: 'Message' });
const sessionList = (page: Page) =>
    panel(page).getByRole('region', { name: 'Sessions on this PR' });

// The panel spans 80% of the 1400px-wide viewport from the left edge, so the
// pointer leaves it by moving right of that.
const moveAway = (page: Page) => page.mouse.move(1300, 300);

async function hoverOpen(page: Page) {
    await chatButton(page).hover();
    await expect(panel(page)).toBeVisible();
}

test.describe('Review chat', () => {
    test('opens on hover and closes when the pointer leaves', async ({ page }) => {
        await openReview(page);
        const button = chatButton(page);
        await expect(button).toBeVisible();
        const box = await button.boundingBox();
        expect(box!.x).toBeLessThan(40);
        expect(box!.y + box!.height).toBeGreaterThan(900 - 40);

        await expect(panel(page)).toHaveCount(0);
        await hoverOpen(page);
        await expect(panel(page)).toContainText('Ask Claude Code about this PR');
        const panelBox = await panel(page).boundingBox();
        expect(panelBox!.width).toBeCloseTo(1400 * 0.8, 0);

        await moveAway(page);
        await expect(panel(page)).toHaveCount(0);
    });

    test('stays open while the reviewer is writing', async ({ page }) => {
        await openReview(page);
        await hoverOpen(page);
        await messageBox(page).fill('Half a thought');
        await moveAway(page);
        await page.waitForTimeout(800);
        await expect(panel(page)).toBeVisible();

        // Escape closes it all the same.
        await messageBox(page).press('Escape');
        await expect(panel(page)).toHaveCount(0);
    });

    test('Escape hides the chat even without focus inside, and lets a working session finish in the background', async ({
        page,
        backend,
    }) => {
        await openReview(page);

        // Hover-opened with focus outside the chat: Escape still hides it.
        await hoverOpen(page);
        await page.keyboard.press('Escape');
        await expect(panel(page)).toHaveCount(0);

        // Start a session and hold it mid-turn, then click outside so focus leaves the panel.
        await chatButton(page).click();
        await expect(panel(page)).toBeVisible();
        await backend.holdRuns(true);
        await messageBox(page).fill('Keep working in the background');
        await messageBox(page).press('Enter');
        await expect(panel(page).getByRole('button', { name: 'Stop' })).toBeVisible();
        await expect(chatButton(page).locator('.crs-chat-button-dot')).toHaveCount(1);

        await page.getByRole('heading', { name: 'Add greeting helper' }).click();
        await expect(panel(page)).toBeVisible();

        // Escape hides the panel, does not stop the session, and the running dot stays lit.
        await page.keyboard.press('Escape');
        await expect(panel(page)).toHaveCount(0);
        expect(await backend.calls('StopChat')).toHaveLength(0);
        await expect(chatButton(page).locator('.crs-chat-button-dot')).toHaveCount(1);

        // The session finishes in the background; reopening shows the completed answer.
        await backend.holdRuns(false);
        await expect(chatButton(page).locator('.crs-chat-button-dot')).toHaveCount(0);
        await chatButton(page).click();
        await expect(panel(page)).toContainText('to: Keep working in the background');
        await expect(panel(page).getByRole('button', { name: 'Send' })).toBeVisible();
    });

    test('Escape closes a modal opened above a pinned chat before hiding the chat', async ({
        page,
    }) => {
        await openReview(page);

        // Pin the chat open, then open the Submit Review modal on top of it.
        await chatButton(page).click();
        await expect(panel(page)).toBeVisible();
        await page.getByRole('button', { name: 'Submit Review', exact: true }).click();
        const modalHeading = page.getByRole('heading', { name: 'Submit Review' });
        await expect(modalHeading).toBeVisible();

        // First Escape closes the modal and leaves the pinned chat open.
        await page.keyboard.press('Escape');
        await expect(modalHeading).toHaveCount(0);
        await expect(panel(page)).toBeVisible();

        // Second Escape hides the chat.
        await page.keyboard.press('Escape');
        await expect(panel(page)).toHaveCount(0);
    });

    test('starts a chat with the picked model, and the answer streams in', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        // The server's only agent: named, with nothing to pick.
        await expect(dialog.locator('.crs-chat-agent')).toHaveText('Claude Code');
        await expect(dialog.getByRole('combobox', { name: 'Agent', exact: true })).toHaveCount(0);
        await dialog.getByRole('combobox', { name: 'Model' }).selectOption({ label: 'Opus' });

        await backend.holdRuns(true);
        await messageBox(page).fill('Is the greeting exported on purpose?');
        await messageBox(page).press('Enter');

        const starts = await backend.calls('StartChat');
        expect(starts.map(c => c.params)).toEqual([
            {
                Owner: 'acme',
                Repo: 'widgets',
                Number: 42,
                Agent: 'claude',
                Model: 'opus',
                Message: 'Is the greeting exported on purpose?',
            },
        ]);
        await expect(messageBox(page)).toHaveValue('');
        await expect(dialog).toContainText('Is the greeting exported on purpose?');
        await expect(dialog).toContainText('PR description and diff attached');
        await expect(dialog).toContainText('Claude Code · Opus');

        // The draft and the tool call arrive while the agent works; it can be stopped.
        await expect(dialog).toContainText('Reading the');
        await expect(dialog.locator('.crs-chat-tool')).toContainText('Readpr.diff');
        await expect(dialog.getByRole('button', { name: 'Stop' })).toBeVisible();
        await expect(chatButton(page).locator('.crs-chat-button-dot')).toHaveCount(1);

        await backend.holdRuns(false);
        await expect(dialog.locator('strong', { hasText: 'Fake answer' })).toBeVisible();
        await expect(dialog).toContainText('to: Is the greeting exported on purpose?');
        await expect(dialog.getByRole('button', { name: 'Send' })).toBeVisible();
        await expect(dialog).toContainText('$0.01');

        // The next message continues the same chat.
        await messageBox(page).fill('And the default?');
        await dialog.getByRole('button', { name: 'Send' }).click();
        const sends = await backend.calls('SendChatMessage');
        expect(sends.map(c => c.params)).toEqual([
            { ChatID: 'chat-1', Message: 'And the default?' },
        ]);
        await expect(dialog.locator('strong', { hasText: 'Fake answer' })).toHaveCount(2);
    });

    test('a reopened review comes back to its chat', async ({ page, backend }) => {
        await openReview(page);
        await hoverOpen(page);
        await messageBox(page).fill('Remember me');
        await messageBox(page).press('Enter');
        await expect(panel(page)).toContainText('to: Remember me');

        await page.reload();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        await hoverOpen(page);
        await expect(panel(page)).toContainText('to: Remember me');
        expect((await backend.calls('GetChat')).at(-1)?.params).toEqual({ ChatID: 'chat-1' });

        // A new session leaves the old one in the list.
        await panel(page).getByRole('button', { name: 'New session' }).click();
        await expect(panel(page)).toContainText('Ask Claude Code about this PR');
        await panel(page).getByRole('button', { name: 'Sessions' }).click();
        await expect(sessionList(page)).toContainText('Remember me');
    });

    test('keeps several sessions to switch between, fork, rename and delete', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        const sessions = dialog.getByRole('button', { name: 'Sessions' });

        await messageBox(page).fill('First thread');
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('to: First thread');
        await expect(sessions).toContainText('First thread');

        // Clearing the context starts a second session; the first stays.
        await dialog.getByRole('button', { name: 'New session' }).click();
        await expect(sessions).toContainText('New session');
        await messageBox(page).fill('Second thread');
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('to: Second thread');
        await expect(dialog).not.toContainText('First thread');
        await expect(sessions).toContainText('2');

        // Back to the first, from the list.
        await sessions.click();
        const list = sessionList(page);
        await expect(list.locator('.crs-chat-session')).toHaveCount(2);
        await expect(list.locator('.crs-chat-session').first()).toContainText('Second thread');
        await expect(list).toContainText('1 turn');
        await expect(list).toContainText('Fake answer to: First thread');
        await list
            .getByRole('button', { name: /First thread/ })
            .first()
            .click();
        await expect(list).toHaveCount(0);
        await expect(dialog).toContainText('to: First thread');
        await expect(dialog).not.toContainText('Second thread');
        expect((await backend.calls('GetChat')).at(-1)?.params).toEqual({ ChatID: 'chat-1' });

        // A fork carries the conversation into a new session, which the next message starts.
        await dialog.getByRole('button', { name: 'Fork session' }).click();
        expect((await backend.calls('ForkChat')).map(c => c.params)).toEqual([
            { ChatID: 'chat-1', Agent: '', Model: '' },
        ]);
        await expect(sessions).toContainText('Fork: First thread');
        await expect(dialog).toContainText('Forked from “First thread”');
        await expect(dialog).toContainText('to: First thread');
        await messageBox(page).fill('Carry on');
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('to: Carry on');
        expect((await backend.calls('SendChatMessage')).at(-1)?.params).toEqual({
            ChatID: 'chat-3',
            Message: 'Carry on',
        });
        await expect(sessions).toContainText('3');

        // Rename and delete from the list.
        await sessions.click();
        await list.getByRole('button', { name: 'Rename Second thread' }).click();
        const title = list.getByRole('textbox', { name: 'Session title' });
        await title.fill('The other idea');
        await title.press('Enter');
        expect((await backend.calls('RenameChat')).map(c => c.params)).toEqual([
            { ChatID: 'chat-2', Title: 'The other idea' },
        ]);
        await expect(list).toContainText('The other idea');
        page.once('dialog', d => d.accept());
        await list.getByRole('button', { name: 'Delete The other idea' }).click();
        await expect(list.locator('.crs-chat-session')).toHaveCount(2);
        await expect(list).not.toContainText('The other idea');

        // Escape closes the list, not the panel.
        await list.getByRole('button', { name: 'Rename Fork: First thread' }).focus();
        await page.keyboard.press('Escape');
        await expect(list).toHaveCount(0);
        await expect(dialog).toBeVisible();
        await expect(dialog).toContainText('to: Carry on');
    });

    test('talks to the agent picked, and carries a session over to another', async ({
        page,
        backend,
    }) => {
        await backend.setChatAgents(['claude', 'hermes']);
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        const agent = dialog.getByRole('combobox', { name: 'Agent', exact: true });

        // The server's default is preselected; another can be picked.
        await expect(agent.locator('option:checked')).toHaveText('Claude Code (default)');
        await expect(dialog.getByRole('combobox', { name: 'Model' })).toBeVisible();
        await agent.selectOption({ label: 'Hermes' });
        await expect(dialog).toContainText('Ask Hermes about this PR');
        // Hermes offers only its default model.
        await expect(dialog.getByRole('combobox', { name: 'Model' })).toHaveCount(0);

        await messageBox(page).fill('Hello Hermes');
        await messageBox(page).press('Enter');
        expect((await backend.calls('StartChat')).map(c => c.params)).toEqual([
            {
                Owner: 'acme',
                Repo: 'widgets',
                Number: 42,
                Agent: 'hermes',
                Model: '',
                Message: 'Hello Hermes',
            },
        ]);
        await expect(dialog).toContainText('to: Hello Hermes');
        await expect(dialog).toContainText('Hermes · Default');
        // The session keeps its agent: it is named, not picked.
        await expect(agent).toHaveCount(0);

        // Carried over to Claude Code: a fork whose next message goes there.
        await dialog
            .getByRole('combobox', { name: 'Continue with another model or agent' })
            .selectOption({ label: 'Claude Code' });
        expect((await backend.calls('ForkChat')).map(c => c.params)).toEqual([
            { ChatID: 'chat-1', Agent: 'claude', Model: '' },
        ]);
        await expect(dialog).toContainText(
            'Forked from “Hello Hermes”, a conversation with Hermes.'
        );
        await expect(dialog).toContainText('Claude Code · Default');
        await messageBox(page).fill('Over to you');
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('to: Over to you');

        // The list names each session's agent.
        await dialog.getByRole('button', { name: 'Sessions' }).click();
        const list = sessionList(page);
        await expect(list.locator('.crs-chat-session')).toHaveCount(2);
        await expect(list.locator('.crs-chat-session').first()).toContainText('Claude Code');
        await expect(list.locator('.crs-chat-session').last()).toContainText('Hermes');

        // A new session starts with the agent last picked.
        await list.getByRole('button', { name: '+ New session' }).click();
        await expect(agent.locator('option:checked')).toHaveText('Claude Code (default)');
    });

    test('picks a model of either provider, and carries a session over to another', async ({
        page,
        backend,
    }) => {
        await backend.setChatAgents(['claude', 'reviewer']);
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        await dialog.getByRole('combobox', { name: 'Agent', exact: true }).selectOption('reviewer');
        const model = dialog.getByRole('combobox', { name: 'Model' });
        await expect(model.locator('option:checked')).toHaveText('Default (gemini-flash-latest)');
        await expect(model.locator('optgroup')).toHaveCount(2);
        await expect(model.locator('optgroup[label="OpenRouter"] option')).toHaveText([
            'anthropic/claude-sonnet-4.5',
        ]);
        await expect(model.locator('option[value="anthropic/typo"]')).toHaveAttribute(
            'disabled',
            ''
        );

        await model.selectOption({ label: 'anthropic/claude-sonnet-4.5' });
        await messageBox(page).fill('Hello Claude');
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('to: Hello Claude');
        await expect(dialog).toContainText('Reviewer · anthropic/claude-sonnet-4.5');
        expect((await backend.calls('StartChat')).at(-1)?.params).toMatchObject({
            Agent: 'reviewer',
            Model: 'openrouter:anthropic/claude-sonnet-4.5',
        });

        // Back to the default on Gemini, in a fork: the agent named, no model.
        const carryOver = dialog.getByRole('combobox', {
            name: 'Continue with another model or agent',
        });
        await expect(carryOver.locator('optgroup[label="Another model"] option')).toHaveText([
            'Default (gemini-flash-latest)',
            'gemini-2.5-pro',
        ]);
        await expect(carryOver.locator('optgroup[label="Another agent"] option')).toHaveText([
            'Claude Code',
        ]);
        await carryOver.selectOption({ label: 'Default (gemini-flash-latest)' });
        await expect(dialog).toContainText('Reviewer · Default (gemini-flash-latest)');
        await carryOver.selectOption({ label: 'gemini-2.5-pro' });
        await expect(dialog).toContainText('Reviewer · gemini-2.5-pro');
        expect((await backend.calls('ForkChat')).map(c => c.params)).toEqual([
            { ChatID: 'chat-1', Agent: 'reviewer', Model: '' },
            { ChatID: 'chat-2', Agent: 'reviewer', Model: 'gemini-2.5-pro' },
        ]);

        // A new session starts with the model last chosen for the agent.
        await dialog.getByRole('button', { name: 'New session' }).click();
        await expect(model.locator('option:checked')).toHaveText('gemini-2.5-pro');
    });

    test('recommends the built-in agent and calls the others fallbacks', async ({
        page,
        backend,
    }) => {
        await backend.setChatAgents(['builtin', 'claude', 'hermes']);
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        const agent = dialog.getByRole('combobox', { name: 'Agent', exact: true });

        await expect(agent.locator('option:checked')).toHaveText(
            'Built-in agent (recommended) (default)'
        );
        await expect(agent.locator('optgroup[label="Recommended"] option')).toHaveText([
            'Built-in agent (recommended) (default)',
        ]);
        await expect(
            agent.locator('optgroup[label="Fallbacks: agents on this machine"] option')
        ).toHaveText(['Claude Code', 'Hermes']);
        await expect(dialog).toContainText('add pending comments for you to submit');
        await expect(dialog).not.toContainText('is a fallback');
        await expect(dialog.locator('.crs-chat-model')).toContainText(
            'Default (gemini-flash-latest)'
        );

        await agent.selectOption({ label: 'Hermes' });
        await expect(dialog).toContainText(
            'Hermes is a fallback: the built-in agent is recommended.'
        );
        await expect(dialog.locator('.crs-chat-model')).toHaveCount(0);

        await agent.selectOption('builtin');
        await messageBox(page).fill('Check this PR');
        await messageBox(page).press('Enter');
        await expect(dialog.locator('.crs-chat-meta-text')).toContainText(
            'Built-in agent · Default (gemini-flash-latest)'
        );
    });

    test('stops the agent', async ({ page, backend }) => {
        await openReview(page);
        await hoverOpen(page);
        await backend.holdRuns(true);
        await messageBox(page).fill('Take your time');
        await messageBox(page).press('Enter');
        const stop = panel(page).getByRole('button', { name: 'Stop' });
        await expect(stop).toBeVisible();
        await stop.click();
        await expect(panel(page)).toContainText('Stopped.');
        await expect(panel(page).getByRole('button', { name: 'Send' })).toBeVisible();
        expect(await backend.calls('StopChat')).toHaveLength(1);
    });

    test('says why the agent is unavailable', async ({ page, backend }) => {
        await backend.setChatAvailable(false);
        await openReview(page);
        await hoverOpen(page);
        await expect(panel(page)).toContainText("Claude Code isn't available.");
        await expect(panel(page)).toContainText("claude isn't installed");
        await expect(messageBox(page)).toBeDisabled();
    });

    test('shows a centered scroll-to-bottom button above the compose bar when scrolled up', async ({
        page,
    }) => {
        await openReview(page);
        await chatButton(page).click();
        const dialog = panel(page);
        const scrollDown = dialog.getByRole('button', { name: 'Scroll to bottom' });
        const messages = dialog.locator('.crs-chat-messages');
        const compose = dialog.locator('.crs-chat-compose');

        await expect(scrollDown).toHaveCount(0);

        const longMessage = Array.from({ length: 24 }, (_, i) => `Question line ${i + 1}`).join(
            '\n'
        );
        await messageBox(page).fill(longMessage);
        await messageBox(page).press('Enter');
        await expect(dialog).toContainText('Question line 24');
        await expect(dialog.getByRole('button', { name: 'Send' })).toBeVisible();

        // Auto-scrolled to the bottom: no scroll-to-bottom button yet.
        await expect(scrollDown).toHaveCount(0);

        // Scroll up to read earlier messages: the button appears centered right above the enter bar.
        await messages.evaluate(el => {
            el.scrollTop = 0;
        });
        await expect(scrollDown).toBeVisible();

        const btnBox = await scrollDown.boundingBox();
        const panelBox = await dialog.boundingBox();
        const composeBox = await compose.boundingBox();
        expect(btnBox).not.toBeNull();
        expect(panelBox).not.toBeNull();
        expect(composeBox).not.toBeNull();
        const btnCenterX = btnBox!.x + btnBox!.width / 2;
        const panelCenterX = panelBox!.x + panelBox!.width / 2;
        expect(Math.abs(btnCenterX - panelCenterX)).toBeLessThanOrEqual(2);
        expect(btnBox!.y + btnBox!.height).toBeLessThanOrEqual(composeBox!.y);
        expect(composeBox!.y - (btnBox!.y + btnBox!.height)).toBeLessThanOrEqual(24);

        // Clicking it jumps back to the bottom and hides it.
        await scrollDown.click();
        await expect(scrollDown).toHaveCount(0);
        const atBottom = await messages.evaluate(
            el => el.scrollHeight - el.scrollTop - el.clientHeight < 24
        );
        expect(atBottom).toBe(true);
    });

    test('can be resized from its edges, moved around the screen, and remembers where it was when hidden', async ({
        page,
    }) => {
        const drag = async (x: number, y: number, dx: number, dy: number) => {
            await page.mouse.move(x, y);
            await page.mouse.down();
            await page.mouse.move(x + dx, y + dy, { steps: 5 });
            await page.mouse.up();
        };

        await openReview(page);
        await chatButton(page).click();
        const dialog = panel(page);
        await expect(dialog).toBeVisible();

        // Wait for the opening animation to settle before reading the initial box.
        await page.waitForTimeout(200);
        const initial = (await dialog.boundingBox())!;

        // Resize narrower by dragging the right edge inward by 300px.
        const east = (await dialog.locator('[data-resize-edge="e"]').boundingBox())!;
        await drag(east.x + east.width / 2, east.y + east.height / 2, -300, 0);
        const afterEast = (await dialog.boundingBox())!;
        expect(afterEast.width).toBeCloseTo(initial.width - 300, 0);
        expect(afterEast.x).toBeCloseTo(initial.x, 0);

        // Resize shorter by dragging the top edge downward by 120px; bottom stays anchored.
        const north = (await dialog.locator('[data-resize-edge="n"]').boundingBox())!;
        await drag(north.x + north.width / 2, north.y + north.height / 2, 0, 120);
        const afterNorth = (await dialog.boundingBox())!;
        expect(afterNorth.height).toBeCloseTo(initial.height - 120, 0);
        expect(afterNorth.y).toBeCloseTo(initial.y + 120, 0);
        expect(afterNorth.y + afterNorth.height).toBeCloseTo(initial.y + initial.height, 0);

        // Resize from the north-west corner: drag right 100px and up 60px.
        const nw = (await dialog.locator('[data-resize-edge="nw"]').boundingBox())!;
        await drag(nw.x + nw.width / 2, nw.y + nw.height / 2, 100, -60);
        const afterNW = (await dialog.boundingBox())!;
        expect(afterNW.x).toBeCloseTo(afterNorth.x + 100, 0);
        expect(afterNW.width).toBeCloseTo(afterNorth.width - 100, 0);
        expect(afterNW.y).toBeCloseTo(afterNorth.y - 60, 0);
        expect(afterNW.height).toBeCloseTo(afterNorth.height + 60, 0);

        // Move the panel by dragging the empty spacer in the header.
        const spacer = (await dialog.locator('.crs-chat-header-spacer').boundingBox())!;
        await drag(spacer.x + spacer.width / 2, spacer.y + spacer.height / 2, 260, -140);
        const moved = (await dialog.boundingBox())!;
        expect(moved.x).toBeCloseTo(afterNW.x + 260, 0);
        expect(moved.y).toBeCloseTo(afterNW.y - 140, 0);
        expect(moved.width).toBeCloseTo(afterNW.width, 0);
        expect(moved.height).toBeCloseTo(afterNW.height, 0);

        // Hide the chat via the Close button and reopen it: position and size are remembered.
        await dialog.getByRole('button', { name: 'Close chat' }).click();
        await expect(dialog).toHaveCount(0);

        await chatButton(page).click();
        await expect(dialog).toBeVisible();
        await expect
            .poll(async () => {
                const box = await dialog.boundingBox();
                return box
                    ? {
                          x: Math.round(box.x),
                          y: Math.round(box.y),
                          width: Math.round(box.width),
                          height: Math.round(box.height),
                      }
                    : null;
            })
            .toEqual({
                x: Math.round(moved.x),
                y: Math.round(moved.y),
                width: Math.round(moved.width),
                height: Math.round(moved.height),
            });

        // Hide with Escape, reload the page, and reopen: position and size survive reload too.
        await page.keyboard.press('Escape');
        await expect(dialog).toHaveCount(0);

        await page.reload();
        await expect(page.getByRole('heading', { name: 'Add greeting helper' })).toBeVisible();
        await chatButton(page).click();
        await expect(dialog).toBeVisible();
        await expect
            .poll(async () => {
                const box = await dialog.boundingBox();
                return box
                    ? {
                          x: Math.round(box.x),
                          y: Math.round(box.y),
                          width: Math.round(box.width),
                          height: Math.round(box.height),
                      }
                    : null;
            })
            .toEqual({
                x: Math.round(moved.x),
                y: Math.round(moved.y),
                width: Math.round(moved.width),
                height: Math.round(moved.height),
            });

        // Shrinking the viewport keeps the remembered panel inside the screen.
        await page.setViewportSize({ width: 900, height: 600 });
        await expect
            .poll(async () => {
                const box = await dialog.boundingBox();
                return (
                    !!box &&
                    box.x >= 0 &&
                    box.y >= 0 &&
                    box.x + box.width <= 900 &&
                    box.y + box.height <= 600
                );
            })
            .toBe(true);
    });
});

test.describe('Review chat images', () => {
    // A 1×1 PNG, and a different one: each a real image the browser draws.
    const PNG_A =
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
    const PNG_B =
        'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGOQs3kGAAG8AUHQWggsAAAAAElFTkSuQmCC';

    /**
     * Pastes an image into the message box, as Ctrl+V with a screenshot on the
     * clipboard does. Resolves false when the page kept the paste from
     * pasting as usual.
     */
    async function pasteImage(page: Page, base64: string, withText = ''): Promise<boolean> {
        return messageBox(page).evaluate(
            (el, { base64, withText }) => {
                const bytes = Uint8Array.from(atob(base64), c => c.charCodeAt(0));
                const data = new DataTransfer();
                data.items.add(new File([bytes], 'image.png', { type: 'image/png' }));
                if (withText) data.setData('text/plain', withText);
                return el.dispatchEvent(
                    new ClipboardEvent('paste', {
                        clipboardData: data,
                        bubbles: true,
                        cancelable: true,
                    })
                );
            },
            { base64, withText }
        );
    }

    /** Drops files on the chat panel, as dragging them from the desktop does. */
    async function dropFiles(page: Page, files: { name: string; type: string; base64: string }[]) {
        const data = await page.evaluateHandle(files => {
            const data = new DataTransfer();
            for (const f of files) {
                const bytes = Uint8Array.from(atob(f.base64), c => c.charCodeAt(0));
                data.items.add(new File([bytes], f.name, { type: f.type }));
            }
            return data;
        }, files);
        await panel(page).dispatchEvent('dragover', { dataTransfer: data });
        await expect(panel(page).locator('.crs-chat-drop')).toBeVisible();
        await panel(page).dispatchEvent('drop', { dataTransfer: data });
        await expect(panel(page).locator('.crs-chat-drop')).toHaveCount(0);
    }

    test('pastes, drops and picks images, and sends them with the message', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        const pending = dialog.getByRole('list', { name: 'Images to send' });

        // Ctrl+V with a screenshot on the clipboard: attached, and nothing else pasted.
        expect(await pasteImage(page, PNG_A)).toBe(false);
        await expect(pending.locator('img')).toHaveCount(1);
        await expect(pending.getByRole('img', { name: 'Image 1' })).toBeVisible();
        await expect(messageBox(page)).toHaveValue('');

        // A file dropped on the panel; one that isn't an image is turned away.
        await dropFiles(page, [
            { name: 'login.png', type: 'image/png', base64: PNG_B },
            { name: 'notes.txt', type: 'text/plain', base64: btoa('hello') },
        ]);
        await expect(pending.locator('img')).toHaveCount(2);
        await expect(pending.getByRole('img', { name: 'login.png' })).toBeVisible();
        await expect(dialog.getByRole('alert')).toContainText(
            "notes.txt isn't a PNG, JPEG, GIF or WebP image."
        );

        // The attach button opens the file picker.
        const chooser = page.waitForEvent('filechooser');
        await dialog.getByRole('button', { name: 'Attach images' }).click();
        await (
            await chooser
        ).setFiles({
            name: 'picked.png',
            mimeType: 'image/png',
            buffer: Buffer.from(PNG_A, 'base64'),
        });
        await expect(pending.locator('img')).toHaveCount(3);

        // One taken off again.
        await dialog.getByRole('button', { name: 'Remove picked.png' }).click();
        await expect(pending.locator('img')).toHaveCount(2);

        // The panel stays open for images waiting to be sent, as for words.
        await page.mouse.move(1300, 300);
        await page.waitForTimeout(800);
        await expect(dialog).toBeVisible();

        await messageBox(page).fill('Why does the login look like this?');
        await messageBox(page).press('Enter');
        // The images are read and encoded before the message goes.
        await expect
            .poll(async () => (await backend.calls('StartChat')).map(c => c.params))
            .toEqual([
                {
                    Owner: 'acme',
                    Repo: 'widgets',
                    Number: 42,
                    Agent: 'claude',
                    Model: '',
                    Message: 'Why does the login look like this?',
                    Images: [
                        { Name: '', Data: PNG_A },
                        { Name: 'login.png', Data: PNG_B },
                    ],
                },
            ]);
        await expect(pending).toHaveCount(0);
        await expect(dialog.getByRole('alert')).toHaveCount(0);

        // The conversation shows them, served by the bridge from the chat's directory.
        const shown = dialog.locator('.crs-chat-message--user .crs-chat-image img');
        await expect(shown).toHaveCount(2);
        await expect(shown.nth(1)).toHaveAttribute('alt', 'login.png');
        await expect
            .poll(() =>
                shown.evaluateAll(imgs => imgs.map(i => (i as HTMLImageElement).naturalWidth))
            )
            .toEqual([1, 1]);
        await expect(dialog).toContainText(
            'to: Why does the login look like this? (and 2 image(s))'
        );

        // A message of an image alone continues the chat.
        await pasteImage(page, PNG_B);
        await dialog.getByRole('button', { name: 'Send' }).click();
        await expect
            .poll(async () => (await backend.calls('SendChatMessage')).map(c => c.params))
            .toEqual([{ ChatID: 'chat-1', Message: '', Images: [{ Name: '', Data: PNG_B }] }]);
        await expect(dialog.locator('.crs-chat-message--user .crs-chat-image img')).toHaveCount(3);
    });

    test('an image with no type is told by its bytes, and the newest error shows', async ({
        page,
        backend,
    }) => {
        await openReview(page);
        await hoverOpen(page);
        const dialog = panel(page);
        const pending = dialog.getByRole('list', { name: 'Images to send' });

        // A screenshot saved without an extension, which the browser gives no type.
        await dropFiles(page, [{ name: 'Screenshot', type: '', base64: PNG_A }]);
        await expect(pending.getByRole('img', { name: 'Screenshot' })).toBeVisible();
        await expect(dialog.getByRole('alert')).toHaveCount(0);

        // The server's refusal shows...
        await backend.failNext('StartChat', 'the server is busy');
        await messageBox(page).fill('Why?');
        await messageBox(page).press('Enter');
        await expect(dialog.getByRole('alert')).toContainText('the server is busy');
        // ...until an image turned away after it says why in its place.
        await dropFiles(page, [
            { name: 'logo.svg', type: 'image/svg+xml', base64: btoa('<svg/>') },
        ]);
        await expect(dialog.getByRole('alert')).toHaveText(
            "logo.svg isn't a PNG, JPEG, GIF or WebP image."
        );
        await expect(pending.locator('img')).toHaveCount(1);
    });

    test('a paste of text with an image attaches the image and pastes the text', async ({
        page,
    }) => {
        await openReview(page);
        await hoverOpen(page);
        // Not kept from pasting as usual, which pastes the text.
        expect(await pasteImage(page, PNG_A, 'copied caption')).toBe(true);
        await expect(
            panel(page).getByRole('list', { name: 'Images to send' }).locator('img')
        ).toHaveCount(1);
    });

    test('the bridge serves only a chat’s own images', async ({ request }) => {
        for (const query of [
            'chat=chat-1&file=pr.diff',
            'chat=chat-1&file=images%2F..%2F..%2Fetc%2Fpasswd',
            'file=images%2F0123456789abcdef.png',
        ]) {
            expect((await request.get(`/api/chat-image?${query}`)).status()).toBe(400);
        }
        expect(
            (
                await request.get('/api/chat-image?chat=chat-1&file=images%2F0123456789abcdef.png')
            ).status()
        ).toBe(404);
    });
});
