import { describe, expect, test } from 'bun:test';
import { createRef } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import type { Chat, ChatBackendInfo, ChatSummary, PendingImage } from './chat_utils';
import ChatWidget, { ChatPanel, SessionList } from './components/ChatWidget';
import type { ChatState } from './hooks/useChat';

const claude: ChatBackendInfo = {
    id: 'claude',
    name: 'Claude Code',
    available: true,
    models: [
        { id: '', name: 'Default' },
        { id: 'sonnet', name: 'Sonnet' },
    ],
    default_model: '',
};

const chat: Chat = {
    id: 'c1',
    owner: 'acme',
    repo: 'widgets',
    number: 42,
    backend: 'claude',
    model: 'sonnet',
    title: 'Why the new field?',
    head_sha: 'sha-1',
    current_sha: 'sha-1',
    cost_usd: 0.04,
    status: 'idle',
    created_at: '',
    updated_at: '',
    draft: '',
    messages: [
        {
            id: 1,
            role: 'user',
            content: 'Why the new field?',
            created_at: '',
            attached: ['description', 'diff'],
            head_sha: 'sha-1',
        },
        {
            id: 2,
            role: 'tool',
            content: 'pr.diff',
            tool: 'Read',
            tool_status: 'done',
            created_at: '',
        },
        { id: 3, role: 'assistant', content: 'It adds **punctuation**.', created_at: '' },
        { id: 4, role: 'error', content: 'claude failed: boom', created_at: '' },
        { id: 5, role: 'notice', content: 'Stopped.', created_at: '' },
    ],
};

const gemini: ChatBackendInfo = {
    id: 'gemini',
    name: 'Gemini CLI',
    available: true,
    models: [{ id: '', name: 'Default' }],
    default_model: '',
};

const builtin: ChatBackendInfo = {
    id: 'builtin',
    name: 'Built-in agent',
    available: true,
    models: [{ id: '', name: 'Default (gemini-flash-latest)' }],
    default_model: '',
    builtin: true,
};

function state(fields: Partial<ChatState> = {}): ChatState {
    return {
        backends: [claude],
        defaultAgent: 'claude',
        agent: claude,
        selectAgent: () => {},
        model: '',
        selectModel: () => {},
        chats: [],
        chat: null,
        error: null,
        clearError: () => {},
        sending: false,
        send: async () => true,
        stop: () => {},
        newChat: () => {},
        openChat: () => {},
        forkChat: async () => true,
        renameChat: async () => true,
        deleteChat: () => {},
        ...fields,
    };
}

function panel(
    fields: Partial<ChatState> = {},
    input = '',
    images: PendingImage[] = [],
    attachError: string | null = null
) {
    return renderToStaticMarkup(
        <ChatPanel
            state={state(fields)}
            input={input}
            onInput={() => {}}
            images={images}
            onAttach={() => {}}
            onRemoveImage={() => {}}
            attachError={attachError}
            onSubmit={() => {}}
            pinned={false}
            onTogglePin={() => {}}
            onClose={() => {}}
            textareaRef={createRef()}
        />
    );
}

describe('ChatWidget', () => {
    test('starts as just the button', () => {
        const html = renderToStaticMarkup(<ChatWidget owner="acme" repo="widgets" number={42} />);
        expect(html).toContain('aria-label="Chat with an agent about this PR"');
        expect(html).toContain('aria-expanded="false"');
        expect(html).not.toContain('crs-chat-panel');
        expect(html).not.toContain('crs-chat--raised');
    });

    test('sits above the mobile review bar when raised', () => {
        const html = renderToStaticMarkup(
            <ChatWidget owner="acme" repo="widgets" number={42} raised />
        );
        expect(html).toContain('crs-chat--raised');
    });
});

describe('ChatPanel', () => {
    test('offers to attach images, and shows the ones waiting to be sent', () => {
        const html = panel();
        expect(html).toContain('aria-label="Attach images"');
        expect(html).toContain('type="file"');
        expect(html).toContain('accept="image/png,image/jpeg,image/gif,image/webp"');
        expect(html).not.toContain('crs-chat-pending');

        const file = new Blob([new Uint8Array(2048)], { type: 'image/png' });
        const waiting = panel({}, '', [
            { id: '1', name: 'shot.png', file, url: 'blob:one' },
            { id: '2', name: '', file, url: 'blob:two' },
        ]);
        expect(waiting).toContain('aria-label="Images to send"');
        expect(waiting).toContain('src="blob:one" alt="shot.png" title="shot.png · 2 KB"');
        expect(waiting).toContain('alt="Image 2"');
        expect(waiting).toContain('aria-label="Remove shot.png"');
        // Images alone are a message to send.
        expect(waiting).not.toMatch(/<button type="submit" class="crs-chat-send" disabled=""/);
    });

    test('says why an image wasn’t attached', () => {
        const html = panel({}, '', [], "logo.svg isn't a PNG, JPEG, GIF or WebP image.");
        expect(html).toContain('role="alert"');
        expect(html).toContain('logo.svg isn&#x27;t a PNG, JPEG, GIF or WebP image.');
    });

    test('a message shows the images it attached', () => {
        const withImages: Chat = {
            ...chat,
            messages: [
                {
                    id: 1,
                    role: 'user',
                    content: 'What is wrong here?',
                    created_at: '',
                    images: [
                        {
                            file: 'images/0123456789abcdef.png',
                            name: 'login.png',
                            mime_type: 'image/png',
                            size: 4096,
                        },
                        { file: 'images/fedcba9876543210.jpg', mime_type: 'image/jpeg', size: 10 },
                    ],
                },
                { id: 2, role: 'user', content: '', created_at: '', images: [] },
            ],
        };
        const html = panel({ chat: withImages });
        expect(html).toContain(
            'href="/api/chat-image?chat=c1&amp;file=images%2F0123456789abcdef.png"'
        );
        expect(html).toContain('alt="login.png"');
        expect(html).toContain('title="login.png · 4 KB"');
        expect(html).toContain('alt="Image 2"');
        // A message of images alone draws no empty text.
        expect(html.match(/crs-chat-user-text/g)).toHaveLength(1);
    });

    test('a new chat names the agent, offers its models, and says what goes with the message', () => {
        const html = panel();
        // The server's only agent: it is named, with nothing to pick.
        expect(html).toContain('<span class="crs-chat-agent"');
        expect(html).toContain('>Claude Code</span>');
        expect(html).not.toContain('aria-label="Agent"');
        expect(html).toContain('>Sonnet</option>');
        expect(html).toContain('Ask Claude Code about this PR');
        expect(html).toContain('description and diff');
        expect(html).toContain('Ask about this PR');
        // Nothing typed yet.
        expect(html).toMatch(/<button type="submit" class="crs-chat-send" disabled=""/);
        // The header names the new session; there is nothing to fork or clear yet.
        expect(html).toContain('aria-label="Sessions: New session"');
        expect(html).not.toContain('crs-chat-sessions-count');
        expect(html).toMatch(/aria-label="New session" disabled=""/);
        expect(html).toMatch(/aria-label="Fork session" disabled=""/);
    });

    test('an agent with only its default model offers no model to pick', () => {
        const html = panel({ backends: [gemini], defaultAgent: 'gemini', agent: gemini });
        expect(html).toContain('>Gemini CLI</span>');
        expect(html).not.toContain('aria-label="Model"');
        expect(html).not.toContain('crs-chat-model');
        expect(html).toContain('Ask Gemini CLI about this PR');
    });

    test('the built-in agent shows its configured model before a chat starts, and the model in use once started', () => {
        const html = panel({ backends: [builtin], defaultAgent: 'builtin', agent: builtin });
        expect(html).toContain('>Built-in agent</span>');
        expect(html).not.toContain('aria-label="Model"');
        expect(html).toContain('class="crs-chat-model"');
        expect(html).toContain('title="Configured model: Default (gemini-flash-latest)"');
        expect(html).toContain('>Default (gemini-flash-latest)</span>');

        // Alongside fallback agents, it still shows its configured model beside the agent picker.
        const withFallbacks = panel({
            backends: [builtin, claude],
            defaultAgent: 'builtin',
            agent: builtin,
        });
        expect(withFallbacks).toContain('aria-label="Agent"');
        expect(withFallbacks).not.toContain('aria-label="Model"');
        expect(withFallbacks).toContain('>Default (gemini-flash-latest)</span>');

        // With extra configured models, it shows the model picker instead of static text.
        const multiModel: ChatBackendInfo = {
            ...builtin,
            models: [
                { id: '', name: 'Default (gemini-2.5-pro)' },
                { id: 'gemini-flash-latest', name: 'gemini-flash-latest' },
            ],
        };
        const withPicker = panel({
            backends: [multiModel],
            defaultAgent: 'builtin',
            agent: multiModel,
        });
        expect(withPicker).toContain('aria-label="Model"');
        expect(withPicker).toContain('>Default (gemini-2.5-pro)</option>');
        expect(withPicker).toContain('>gemini-flash-latest</option>');
        expect(withPicker).not.toContain('class="crs-chat-model"');

        // Models on more than one provider are listed under them, the default
        // first; one whose provider has no key is there, but can't be picked.
        const bothProviders: ChatBackendInfo = {
            ...builtin,
            models: [
                { id: '', name: 'Default (gemini-flash-latest)', provider: 'Gemini' },
                { id: 'gemini-2.5-pro', name: 'gemini-2.5-pro', provider: 'Gemini' },
                {
                    id: 'openrouter:vendor/m',
                    name: 'vendor/m',
                    provider: 'OpenRouter',
                    unavailable: "OPENROUTER_API_KEY isn't set",
                },
            ],
        };
        const grouped = panel({
            backends: [bothProviders],
            defaultAgent: 'builtin',
            agent: bothProviders,
        });
        expect(grouped).toMatch(
            /<option value="" selected="">Default \(gemini-flash-latest\)<\/option><optgroup label="Gemini"><option value="gemini-2.5-pro">gemini-2.5-pro<\/option><\/optgroup><optgroup label="OpenRouter"><option value="openrouter:vendor\/m" disabled=""/
        );
        expect(grouped).toContain('vendor/m (unavailable)</option>');
        expect(grouped).toContain('Unavailable: vendor/m (OPENROUTER_API_KEY isn&#x27;t set)');

        // Once a chat is open, the meta bar names the agent and the model being used.
        const builtinChat: Chat = { ...chat, backend: 'builtin', model: '', cost_usd: 0 };
        const open = panel({
            backends: [builtin],
            defaultAgent: 'builtin',
            agent: builtin,
            chat: builtinChat,
            chats: [builtinChat],
        });
        expect(open).toContain(
            'title="Built-in agent · Default (gemini-flash-latest)">Built-in agent · Default (gemini-flash-latest)</span>'
        );
    });

    test('a new chat offers every agent, the default preselected', () => {
        const codex = {
            ...gemini,
            id: 'codex',
            name: 'Codex',
            available: false,
            reason: 'not installed',
        };
        const html = panel({ backends: [claude, gemini, codex] });
        expect(html).toContain('aria-label="Agent"');
        expect(html).toContain('<option value="claude" selected="">Claude Code (default)</option>');
        expect(html).toContain('<option value="gemini">Gemini CLI</option>');
        expect(html).toContain('<option value="codex">Codex (unavailable)</option>');
        expect(html).not.toContain('<span class="crs-chat-agent"');
        // The default's models.
        expect(html).toContain('>Sonnet</option>');
        expect(html).toContain('Ask Claude Code about this PR');

        // Another picked: its name, and no models when it offers only its default.
        const picked = panel({ backends: [claude, gemini, codex], agent: gemini });
        expect(picked).toContain('<option value="gemini" selected="">Gemini CLI</option>');
        expect(picked).not.toContain('aria-label="Model"');
        expect(picked).toContain('Ask Gemini CLI about this PR');

        // A default the server names but doesn't list is shown, the others offered.
        const missing = {
            ...gemini,
            id: 'codex',
            name: 'codex',
            available: false,
            reason: 'not defined',
        };
        const undefinedDefault = panel({
            backends: [claude, gemini],
            defaultAgent: 'codex',
            agent: missing,
        });
        expect(undefinedDefault).toContain(
            '<option value="codex" selected="">codex (unavailable)</option>'
        );
        expect(undefinedDefault).toContain('<option value="gemini">Gemini CLI</option>');
        expect(undefinedDefault).toContain('codex isn&#x27;t available.');

        // One that can't run says why, and can't be written to.
        const unavailable = panel({ backends: [claude, gemini, codex], agent: codex });
        expect(unavailable).toContain('Codex isn&#x27;t available.');
        expect(unavailable).toContain('not installed');
        expect(unavailable).toMatch(/<textarea[^>]*disabled=""/);
    });

    test('an unavailable agent says why and can’t be written to', () => {
        const unavailable = { ...claude, available: false, reason: 'claude isn’t installed' };
        const html = panel({ backends: [unavailable], agent: unavailable });
        expect(html).toContain('Claude Code isn&#x27;t available.');
        expect(html).toContain('claude isn’t installed');
        expect(html).toMatch(/<textarea[^>]*disabled=""/);
    });

    test('a chat shows its messages', () => {
        const html = panel({ chat, chats: [chat] }, 'next question');
        expect(html).toContain('Claude Code · Sonnet · $0.04');
        expect(html).toContain('Why the new field?');
        expect(html).toContain('PR description and diff attached at sha-1');
        expect(html).toContain('crs-chat-tool--done');
        expect(html).toContain('pr.diff');
        expect(html).toContain('<strong>punctuation</strong>');
        expect(html).toContain('claude failed: boom');
        expect(html).toContain('Stopped.');
        // The header names the open session and counts the PR's sessions.
        expect(html).toContain('aria-label="Sessions: Why the new field?"');
        expect(html).toContain('<span class="crs-chat-sessions-count">1</span>');
        expect(html).not.toMatch(/aria-label="New session" disabled=""/);
        expect(html).not.toMatch(/aria-label="Fork session" disabled=""/);
        expect(html).not.toContain('crs-chat-picker');
        expect(html).toContain('>Send</button>');
        // With no other agent, it can still move to another of its models.
        expect(html).toContain(
            '<optgroup label="Another model"><option value="0">Default</option>'
        );
        expect(html).not.toContain('Another agent');
        // With neither, there is nothing to carry it over to.
        const only = { ...claude, models: [{ id: 'sonnet', name: 'Sonnet' }] };
        expect(panel({ backends: [only], chat, chats: [chat] })).not.toContain('Continue with');
    });

    test('a chat can be carried over to another agent that can run', () => {
        const codex = { ...gemini, id: 'codex', name: 'Codex', available: false };
        const html = panel({ backends: [claude, gemini, codex], chat, chats: [chat] });
        expect(html).toContain('aria-label="Continue with another model or agent"');
        expect(html).toContain(
            '<optgroup label="Another agent"><option value="1">Gemini CLI</option></optgroup>'
        );
        // Not to its own agent and model, nor an agent that can't run.
        expect(html).not.toContain('>Claude Code</option>');
        expect(html).not.toContain('>Sonnet</option>');
        expect(html).not.toContain('>Codex</option>');
        // The agent is named in the meta line, not picked: the session keeps it.
        expect(html).not.toContain('aria-label="Agent"');
        expect(html).toContain('Claude Code · Sonnet · $0.04');

        // Not while the agent is answering.
        const running = panel({ backends: [claude, gemini], chat: { ...chat, status: 'running' } });
        expect(running).toMatch(
            /<select[^>]*aria-label="Continue with another model or agent"[^>]*disabled=""/
        );
    });

    test('a running chat streams its draft and offers Stop', () => {
        const html = panel({ chat: { ...chat, status: 'running', draft: 'Looking at `greet`' } });
        expect(html).toContain('<code>greet</code>');
        expect(html).toContain('>Stop</button>');
        expect(html).not.toContain('>Send</button>');

        const thinking = panel({ chat: { ...chat, status: 'running', draft: '' } });
        expect(thinking).toContain('Claude Code is working…');
        // A session can't be forked while its agent is answering.
        expect(html).toMatch(/aria-label="Fork session" disabled=""/);
    });

    test('a chat about an older head offers to fork it or start afresh', () => {
        const html = panel({ chat: { ...chat, current_sha: 'sha-2' } });
        expect(html).toContain('The PR has new commits since this session attached its diff');
        expect(html).toContain('>Fork it</button>');
        expect(html).toContain('>start a new session</button>');

        const running = panel({ chat: { ...chat, current_sha: 'sha-2', status: 'running' } });
        expect(running).not.toContain('>Fork it</button>');
        expect(running).toContain('Fork it once the agent is done');
    });

    test('an error shows', () => {
        expect(panel({ error: 'the agent is still answering' })).toContain(
            'role="alert">the agent is still answering'
        );
    });

    test('renders all eight resize handles and draggable header when movable, and omits them on mobile', () => {
        const html = panel();
        expect(html).toContain('crs-chat-header--movable');
        for (const edge of ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']) {
            expect(html).toContain(`data-resize-edge="${edge}"`);
        }

        const mobileHtml = renderToStaticMarkup(
            <ChatPanel
                state={state()}
                input=""
                onInput={() => {}}
                images={[]}
                onAttach={() => {}}
                onRemoveImage={() => {}}
                attachError={null}
                onSubmit={() => {}}
                pinned={false}
                onTogglePin={() => {}}
                onClose={() => {}}
                textareaRef={createRef()}
                movable={false}
            />
        );
        expect(mobileHtml).not.toContain('crs-chat-header--movable');
        expect(mobileHtml).not.toContain('data-resize-edge=');
    });

    test('applies custom bounds when positioned', () => {
        const html = renderToStaticMarkup(
            <ChatPanel
                state={state()}
                input=""
                onInput={() => {}}
                images={[]}
                onAttach={() => {}}
                onRemoveImage={() => {}}
                attachError={null}
                onSubmit={() => {}}
                pinned={true}
                onTogglePin={() => {}}
                onClose={() => {}}
                textareaRef={createRef()}
                bounds={{ x: 240, y: 90, width: 620, height: 410 }}
            />
        );
        expect(html).toContain('crs-chat-panel--positioned');
        expect(html).toContain('left:240px;top:90px;width:620px;height:410px');
    });
});

describe('SessionList', () => {
    const summary = (fields: Partial<ChatSummary>): ChatSummary => ({
        id: 'c1',
        owner: 'acme',
        repo: 'widgets',
        number: 42,
        backend: 'claude',
        model: '',
        title: 'Why the new field?',
        head_sha: 'sha-1',
        cost_usd: 0,
        status: 'idle',
        created_at: '',
        updated_at: '',
        ...fields,
    });
    const sessions = [
        summary({
            id: 'c2',
            title: 'Fork: Why the new field?',
            forked_from: 'c1',
            status: 'running',
            turns: 1,
            backend: 'gemini',
            model: '',
            preview: 'Reading the diff again',
        }),
        summary({ turns: 2, cost_usd: 0.04, preview: 'It adds **punctuation**.' }),
        summary({ id: 'c0', title: '', turns: 0 }),
    ];
    const list = (fields: Partial<ChatState> = {}) =>
        renderToStaticMarkup(
            <SessionList
                state={state({ backends: [claude, gemini], chats: sessions, ...fields })}
                onOpen={() => {}}
                onNew={() => {}}
                onClose={() => {}}
            />
        );

    test('lists every session to open, rename or delete, after a new one', () => {
        const html = list({ chat: { ...chat, id: 'c1' } });
        expect(html).toContain('aria-label="Sessions on this PR"');
        expect(html.indexOf('+ New session')).toBeLessThan(
            html.indexOf('Fork: Why the new field?')
        );
        expect(html).toContain('<span class="crs-chat-session-name">Why the new field?</span>');
        expect(html).toContain('<span class="crs-chat-session-name">Untitled session</span>');
        // The running fork is marked and tagged; the details and preview read.
        expect(html).toContain('class="crs-chat-session-dot"');
        expect(html).toContain('<span class="crs-chat-session-tag">fork</span>');
        // Each names its agent: a PR's sessions may talk to different ones.
        expect(html).toContain('1 turn · Gemini CLI · Default');
        expect(html).toContain('2 turns · Claude Code · Default · $0.04');
        expect(html).toContain('0 turns');
        expect(html).toContain('Reading the diff again');
        // The open session is marked as current.
        expect(html.match(/aria-current="true"/g)).toHaveLength(1);
        expect(html).toMatch(/aria-current="true">.*?Why the new field\?<\/span>/);
        expect(html).toContain('aria-label="Rename Why the new field?"');
        expect(html).toContain('aria-label="Delete Untitled session"');
    });

    test('a new session is the current one when none is open', () => {
        const html = list();
        expect(html).toContain('crs-chat-session-new crs-chat-session-open--current');
        expect(html).not.toContain('aria-current="true"');
    });

    test('a PR with no sessions says so', () => {
        expect(list({ chats: [] })).toContain('No sessions on this PR yet.');
    });
});
