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
            .getByRole('combobox', { name: 'Continue with another agent' })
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
});
