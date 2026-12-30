import { describe, expect, test } from 'bun:test';
import {
    acceptImages,
    agentBackend,
    agentLabel,
    agentOptions,
    anySessionRunning,
    attachedLabel,
    byteSize,
    CHAT_CLOSE_DELAY_MS,
    CHAT_MIN_HEIGHT,
    CHAT_MIN_WIDTH,
    CHAT_MOVED_CLOSE_DELAY_MS,
    CHAT_SCROLL_THRESHOLD_PX,
    CHAT_VIEWPORT_MARGIN,
    chatImageUrl,
    chatIsStale,
    clampChatBounds,
    closeDelayMs,
    elapsedLabel,
    encodeImages,
    fallbackNote,
    findAgent,
    fixedModelLabel,
    formatCost,
    hasChatContentBelow,
    imageLabel,
    imageTypeOf,
    isSendKey,
    loadChatBounds,
    MAX_CHAT_IMAGE_BYTES,
    MAX_CHAT_IMAGES,
    moveChatBounds,
    parseChatBounds,
    resizeChatBounds,
    saveChatBounds,
    toBase64,
    transferHasFiles,
    transferHasText,
    transferImages,
    loadChatModel,
    modelLabel,
    otherAgents,
    parseChatChanged,
    modelGroups,
    otherModels,
    pickModel,
    relativeTime,
    saveChatModel,
    sniffImageType,
    sessionDetail,
    shouldCloseOnLeave,
    unavailableModelsNote,
    type Chat,
    type ChatBackendInfo,
    type ChatMessage,
    type ChatModel,
    type ChatSummary,
} from './chat_utils';

const claude: ChatBackendInfo = {
    id: 'claude',
    name: 'Claude Code',
    available: true,
    models: [
        { id: '', name: 'Default' },
        { id: 'opus', name: 'Opus' },
        { id: 'sonnet', name: 'Sonnet' },
    ],
    default_model: 'sonnet',
};
const codex: ChatBackendInfo = {
    id: 'codex',
    name: 'Codex',
    available: false,
    reason: 'not installed',
    models: [{ id: '', name: 'Default' }],
    default_model: '',
};
const hermes: ChatBackendInfo = {
    id: 'hermes',
    name: 'Hermes',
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

/** The built-in agent with models of both providers, OpenRouter's key missing for one test's sake. */
const reviewer: ChatBackendInfo = {
    ...builtin,
    models: [
        { id: '', name: 'Default (gemini-flash-latest)', provider: 'Gemini' },
        { id: 'gemini-2.5-pro', name: 'gemini-2.5-pro', provider: 'Gemini' },
        {
            id: 'openrouter:vendor/m',
            name: 'vendor/m',
            provider: 'OpenRouter',
            unavailable: 'no key',
        },
        {
            id: 'openrouter:vendor/n',
            name: 'vendor/n',
            provider: 'OpenRouter',
            unavailable: 'no key',
        },
    ],
};

describe('an agent with models of several providers', () => {
    test('lists them by provider, the default first', () => {
        const { top, groups } = modelGroups(reviewer.models);
        expect(top.map(m => m.id)).toEqual(['']);
        expect(groups.map(g => [g.provider, g.models.map(m => m.name)])).toEqual([
            ['Gemini', ['gemini-2.5-pro']],
            ['OpenRouter', ['vendor/m', 'vendor/n']],
        ]);
        // On one provider, or none said, there is nothing to group by.
        expect(modelGroups(reviewer.models.slice(0, 2)).groups).toEqual([]);
        expect(modelGroups(claude.models)).toEqual({ top: claude.models, groups: [] });
    });

    test('says why a model cannot be picked', () => {
        expect(unavailableModelsNote(reviewer.models)).toBe(
            'Unavailable: vendor/m, vendor/n (no key)'
        );
        expect(unavailableModelsNote(claude.models)).toBe('');
    });

    test('carries a session over to its other models that can run', () => {
        const ids = (b: ChatBackendInfo, current: string) => otherModels(b, current).map(m => m.id);
        expect(ids(reviewer, '')).toEqual(['gemini-2.5-pro']);
        expect(ids(reviewer, 'openrouter:vendor/m')).toEqual(['', 'gemini-2.5-pro']);
        // Claude's default is sonnet here, so the two are one.
        expect(ids(claude, 'sonnet')).toEqual(['opus']);
        expect(ids({ ...reviewer, available: false }, '')).toEqual([]);
        // The agent's own default can't run any more: new sessions get the
        // first model that can, which a session on the default isn't on.
        const [own, ...rest] = reviewer.models as [ChatModel, ...ChatModel[]];
        const keyless: ChatBackendInfo = {
            ...reviewer,
            models: [{ ...own, unavailable: 'no key' }, ...rest],
            default_model: 'gemini-2.5-pro',
        };
        expect(ids(keyless, '')).toEqual(['gemini-2.5-pro']);
        expect(ids(keyless, 'gemini-2.5-pro')).toEqual([]);
        expect(otherModels(undefined, '')).toEqual([]);
    });
});

describe('parseChatChanged', () => {
    test('reads a notification', () => {
        expect(
            parseChatChanged({
                owner: 'acme',
                repo: 'widgets',
                number: 42,
                chat_id: 'c1',
                status: 'running',
            })
        ).toEqual({ owner: 'acme', repo: 'widgets', number: 42, chat_id: 'c1', status: 'running' });
    });

    test('rejects one that names no chat', () => {
        expect(parseChatChanged({ owner: 'acme', repo: 'widgets', number: 42 })).toBeNull();
        expect(parseChatChanged(null)).toBeNull();
    });
});

describe('agentBackend and pickModel', () => {
    test('take the agent the server names, available or not', () => {
        expect(agentBackend({ backends: [codex, claude], agent: 'claude' })?.id).toBe('claude');
        expect(agentBackend({ backends: [codex, claude], agent: 'codex' })?.id).toBe('codex');
    });

    test('stand in for an agent the server names but does not list', () => {
        const missing = agentBackend({ backends: [claude], agent: 'gemini' });
        expect(missing?.id).toBe('gemini');
        expect(missing?.available).toBe(false);
        expect(missing?.reason).toContain("doesn't define it");
    });

    test('fall back, for a server that names none, to the first available, else the first', () => {
        expect(agentBackend({ backends: [codex, claude], agent: '' })?.id).toBe('claude');
        expect(agentBackend({ backends: [codex], agent: '' })?.id).toBe('codex');
        expect(agentBackend({ backends: [], agent: '' })).toBeNull();
    });

    test('keep a remembered model the backend offers, else its default', () => {
        expect(pickModel(claude, 'opus')).toBe('opus');
        expect(pickModel(claude, '')).toBe('');
        expect(pickModel(claude, 'gpt')).toBe('sonnet');
        expect(pickModel(claude, null)).toBe('sonnet');
        expect(pickModel(null, 'opus')).toBe('');
        // One that can't run any more gives way to the default.
        expect(pickModel(reviewer, 'gemini-2.5-pro')).toBe('gemini-2.5-pro');
        expect(pickModel(reviewer, 'openrouter:vendor/m')).toBe('');
    });

    test('find the agent picked, else the default', () => {
        const agents = { backends: [codex, claude, hermes], agent: 'claude' };
        expect(findAgent(agents, 'hermes')?.id).toBe('hermes');
        expect(findAgent(agents, 'codex')?.id).toBe('codex');
        expect(findAgent(agents, 'gone')?.id).toBe('claude');
        expect(findAgent(agents, '')?.id).toBe('claude');
        expect(findAgent(agents, null)?.id).toBe('claude');
    });

    test('offer every agent, the default and the unavailable marked', () => {
        expect(agentOptions({ backends: [claude, codex, hermes], agent: 'claude' })).toEqual([
            { id: 'claude', label: 'Claude Code (default)', available: true, builtin: false },
            { id: 'codex', label: 'Codex (unavailable)', available: false, builtin: false },
            { id: 'hermes', label: 'Hermes', available: true, builtin: false },
        ]);
        // A lone agent needs no marking as the default.
        expect(agentOptions({ backends: [claude], agent: 'claude' })[0].label).toBe('Claude Code');
        // An older server names no default: its first available one is.
        expect(agentOptions({ backends: [codex, hermes], agent: '' })[1].label).toBe(
            'Hermes (default)'
        );
    });

    test('recommend the built-in agent, available or not', () => {
        expect(
            agentOptions({ backends: [builtin, claude], agent: 'builtin' }).map(o => o.label)
        ).toEqual(['Built-in agent (recommended) (default)', 'Claude Code']);
        const down = { ...builtin, available: false, reason: "GEMINI_API_KEY isn't set" };
        expect(agentOptions({ backends: [down, claude], agent: 'claude' })).toEqual([
            {
                id: 'builtin',
                label: 'Built-in agent (recommended) (unavailable)',
                available: false,
                builtin: true,
            },
            { id: 'claude', label: 'Claude Code (default)', available: true, builtin: false },
        ]);
        // Alone, it needs no recommending.
        expect(agentOptions({ backends: [builtin], agent: 'builtin' })[0].label).toBe(
            'Built-in agent'
        );
    });

    test('say a fallback agent is one, and why the built-in agent is not used', () => {
        expect(fallbackNote([builtin, claude], claude)).toBe(
            "Claude Code is a fallback: the built-in agent is recommended. It can also read the PR's plugins and AI features, and add pending comments."
        );
        const down = { ...builtin, available: false, reason: "GEMINI_API_KEY isn't set." };
        expect(fallbackNote([down, claude], claude)).toBe(
            "Claude Code is a fallback: the built-in agent, which is recommended, isn't available: GEMINI_API_KEY isn't set."
        );
        expect(fallbackNote([{ ...down, reason: undefined }, claude], claude)).toBe(
            "Claude Code is a fallback: the built-in agent, which is recommended, isn't available."
        );
        expect(fallbackNote([builtin, claude], builtin)).toBeNull();
        // An older server lists no built-in agent: nothing to recommend.
        expect(fallbackNote([claude, hermes], claude)).toBeNull();
        expect(fallbackNote(null, claude)).toBeNull();
        expect(fallbackNote([builtin, claude], null)).toBeNull();
        // Nor when the reviewer chose the fallback in the config: the built-in
        // agent turned off, or the fallback named the default while the
        // built-in one could run.
        const off = { ...down, reason: 'it is disabled in the config', disabled: true };
        expect(fallbackNote([off, claude], claude, 'claude')).toBeNull();
        expect(fallbackNote([off, claude], claude)).toBeNull();
        expect(fallbackNote([builtin, claude], claude, 'claude')).toBeNull();
        // Picking a fallback that isn't the default still gets the note, as
        // does the default when the built-in agent can't run.
        expect(fallbackNote([builtin, claude, hermes], hermes, 'claude')).toContain(
            'Hermes is a fallback: the built-in agent is recommended.'
        );
        expect(fallbackNote([down, claude], claude, 'claude')).toContain("isn't available");
    });

    test('carry a session over only to another agent that can run', () => {
        expect(otherAgents([claude, codex, hermes], 'claude').map(b => b.id)).toEqual(['hermes']);
        expect(otherAgents([claude, codex, hermes], 'hermes').map(b => b.id)).toEqual(['claude']);
        expect(otherAgents([claude], 'claude')).toEqual([]);
        expect(otherAgents(null, 'claude')).toEqual([]);
    });

    test('name an agent, or by its ID when the server no longer lists it', () => {
        expect(agentLabel([claude, hermes], 'hermes')).toBe('Hermes');
        expect(agentLabel([claude], 'gone')).toBe('gone');
        expect(agentLabel(null, 'claude')).toBe('claude');
    });

    test('remember the model per agent, falling back to the one last chosen for any', () => {
        const store = new Map<string, string>();
        const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
        Object.defineProperty(globalThis, 'localStorage', {
            configurable: true,
            value: {
                getItem: (k: string) => store.get(k) ?? null,
                setItem: (k: string, v: string) => void store.set(k, v),
            },
        });
        try {
            expect(loadChatModel('claude')).toBeNull();
            store.set('crs.chat.model', 'opus'); // what an older page remembered
            expect(loadChatModel('claude')).toBe('opus');
            saveChatModel('hermes', 'nous-4');
            saveChatModel('claude', 'sonnet');
            expect(loadChatModel('hermes')).toBe('nous-4');
            expect(loadChatModel('claude')).toBe('sonnet');
            expect(loadChatModel('gemini')).toBe('opus');
        } finally {
            if (original) Object.defineProperty(globalThis, 'localStorage', original);
            else delete (globalThis as { localStorage?: unknown }).localStorage;
        }
    });

    test('label a model by the backend’s name for it', () => {
        expect(modelLabel(claude, 'opus')).toBe('Opus');
        expect(modelLabel(claude, '')).toBe('Default');
        expect(modelLabel(builtin, '')).toBe('Default (gemini-flash-latest)');
        expect(modelLabel(claude, 'claude-x-1')).toBe('claude-x-1');
        expect(modelLabel(undefined, '')).toBe('Default');
    });

    test('report a single named model when the agent offers no picker', () => {
        expect(fixedModelLabel(builtin)).toBe('Default (gemini-flash-latest)');
        expect(
            fixedModelLabel({
                ...builtin,
                models: [{ id: '', name: 'Default (anthropic/claude-sonnet-4.5)' }],
            })
        ).toBe('Default (anthropic/claude-sonnet-4.5)');
        // Multiple models use the picker instead.
        expect(fixedModelLabel(claude)).toBeNull();
        expect(
            fixedModelLabel({
                ...builtin,
                models: [
                    { id: '', name: 'Default (gemini-flash-latest)' },
                    { id: 'gemini-2.5-pro', name: 'gemini-2.5-pro' },
                ],
            })
        ).toBeNull();
        // An opaque "Default" with no model name is not shown.
        expect(fixedModelLabel(hermes)).toBeNull();
        expect(fixedModelLabel({ ...builtin, models: [] })).toBeNull();
        expect(fixedModelLabel(null)).toBeNull();
    });
});

describe('chat details', () => {
    test('a chat goes stale when the PR moves on', () => {
        expect(chatIsStale({ head_sha: 'a', current_sha: 'b' })).toBe(true);
        expect(chatIsStale({ head_sha: 'a', current_sha: 'a' })).toBe(false);
        expect(chatIsStale({ head_sha: '', current_sha: 'b' })).toBe(false);
    });

    test('costs', () => {
        expect(formatCost(0)).toBeNull();
        expect(formatCost(0.004)).toBe('<$0.01');
        expect(formatCost(0.256)).toBe('$0.26');
    });

    test('elapsed time', () => {
        const start = '2026-11-12T10:00:00Z';
        const at = (s: number) => Date.parse(start) + s * 1000;
        expect(elapsedLabel(start, at(12))).toBe('12s');
        expect(elapsedLabel(start, at(185))).toBe('3m 05s');
        expect(elapsedLabel(undefined, at(1))).toBe('');
        expect(elapsedLabel('nonsense', at(1))).toBe('');
    });

    test('what a message attached', () => {
        const message: ChatMessage = {
            id: 1,
            role: 'user',
            content: 'hi',
            created_at: '',
            attached: ['description', 'diff'],
            head_sha: '0123456789abcdef',
        };
        expect(attachedLabel(message)).toBe('PR description and diff attached at 0123456');
        expect(attachedLabel({ ...message, diff_truncated: true, head_sha: '' })).toBe(
            'PR description and diff (cut to fit) attached'
        );
        expect(attachedLabel({ ...message, attached: undefined })).toBeNull();
    });
});

describe('panel behavior', () => {
    test('a hover-opened panel closes when the reviewer is not working in it', () => {
        expect(shouldCloseOnLeave({ pinned: false, focusInside: false, draft: '' })).toBe(true);
        expect(shouldCloseOnLeave({ pinned: false, focusInside: false, draft: '  ' })).toBe(true);
        expect(shouldCloseOnLeave({ pinned: true, focusInside: false, draft: '' })).toBe(false);
        expect(shouldCloseOnLeave({ pinned: false, focusInside: true, draft: '' })).toBe(false);
        expect(shouldCloseOnLeave({ pinned: false, focusInside: false, draft: 'Why' })).toBe(false);
        // Images waiting to be sent are a message half written too.
        expect(
            shouldCloseOnLeave({ pinned: false, focusInside: false, draft: '', images: 1 })
        ).toBe(false);
        expect(
            shouldCloseOnLeave({ pinned: false, focusInside: false, draft: '', images: 0 })
        ).toBe(true);
        // Moving or resizing the panel keeps it open even if the pointer slips outside.
        expect(
            shouldCloseOnLeave({ pinned: false, focusInside: false, draft: '', interacting: true })
        ).toBe(false);
        // A moved panel gets a longer leave grace period so the pointer can cross from the button.
        expect(closeDelayMs(false)).toBe(CHAT_CLOSE_DELAY_MS);
        expect(closeDelayMs(true)).toBe(CHAT_MOVED_CLOSE_DELAY_MS);
        expect(CHAT_MOVED_CLOSE_DELAY_MS).toBeGreaterThan(CHAT_CLOSE_DELAY_MS);
    });

    test('Enter sends; Shift+Enter and composing do not', () => {
        expect(isSendKey({ key: 'Enter', shiftKey: false })).toBe(true);
        expect(isSendKey({ key: 'Enter', shiftKey: true })).toBe(false);
        expect(
            isSendKey({ key: 'Enter', shiftKey: false, nativeEvent: { isComposing: true } })
        ).toBe(false);
        expect(isSendKey({ key: 'a', shiftKey: false })).toBe(false);
    });
});

describe('sessions', () => {
    const now = Date.parse('2026-11-24T12:00:00Z');
    const session: ChatSummary = {
        id: 'c1',
        owner: 'acme',
        repo: 'widgets',
        number: 42,
        backend: 'claude',
        model: 'opus',
        title: 'Why?',
        head_sha: 'sha-1',
        cost_usd: 0.04,
        status: 'idle',
        created_at: '2026-11-24T10:00:00Z',
        updated_at: '2026-11-24T11:55:00Z',
        turns: 3,
    };

    test('when a session was last active', () => {
        expect(relativeTime('2026-11-24T11:59:30Z', now)).toBe('just now');
        expect(relativeTime('2026-11-24T11:55:00Z', now)).toBe('5m ago');
        expect(relativeTime('2026-11-24T09:00:00Z', now)).toBe('3h ago');
        expect(relativeTime('2026-11-22T12:00:00Z', now)).toBe('2d ago');
        expect(relativeTime('2026-10-01T12:00:00Z', now)).toBe('2026-10-01');
        expect(relativeTime('', now)).toBe('');
        expect(relativeTime('not a time', now)).toBe('');
    });

    test('what a session list says about one', () => {
        expect(sessionDetail(session, [claude], now)).toBe(
            '3 turns · 5m ago · Claude Code · Opus · $0.04'
        );
        expect(sessionDetail({ ...session, turns: 1, cost_usd: 0, model: '' }, [claude], now)).toBe(
            '1 turn · 5m ago · Claude Code · Default'
        );
        expect(
            sessionDetail(
                { ...session, backend: 'hermes', model: '', cost_usd: 0 },
                [claude, hermes],
                now
            )
        ).toBe('3 turns · 5m ago · Hermes · Default');
        // An older server that doesn't count turns, and an agent no longer offered.
        expect(sessionDetail({ ...session, turns: undefined, backend: 'gone' }, null, now)).toBe(
            '0 turns · 5m ago · gone · opus · $0.04'
        );
    });

    test('whether any session is answering', () => {
        const open = { ...session, status: 'running' } as Chat;
        expect(anySessionRunning([session], null)).toBe(false);
        expect(
            anySessionRunning([session, { ...session, id: 'c2', status: 'running' }], null)
        ).toBe(true);
        expect(anySessionRunning([session], open)).toBe(true);
    });
});

describe('chat images', () => {
    const png = (name: string, size = 100) => ({ name, type: 'image/png', size });

    test('acceptImages takes the images the server would, and says why not the rest', () => {
        expect(acceptImages([], [png('a.png'), png('b.png')])).toEqual({
            accepted: [png('a.png'), png('b.png')],
            error: null,
        });
        const svg = { name: 'logo.svg', type: 'image/svg+xml', size: 10 };
        expect(acceptImages([], [svg, png('a.png')])).toEqual({
            accepted: [png('a.png')],
            error: "logo.svg isn't a PNG, JPEG, GIF or WebP image.",
        });
        for (const type of ['image/jpeg', 'image/gif', 'image/webp']) {
            expect(acceptImages([], [{ name: 'x', type, size: 1 }]).accepted).toHaveLength(1);
        }
        expect(acceptImages([], [png('', 0)]).error).toBe('The image is empty.');
        expect(acceptImages([], [png('huge.png', MAX_CHAT_IMAGE_BYTES + 1)]).error).toBe(
            'huge.png is 20.1 MB; an image can be at most 20 MB.'
        );
        // Counted with the ones already attached.
        const pending = Array.from({ length: MAX_CHAT_IMAGES - 1 }, () => ({ file: { size: 1 } }));
        const full = acceptImages(pending, [png('a.png'), png('b.png')]);
        expect(full.accepted).toEqual([png('a.png')]);
        expect(full.error).toBe('A message can attach at most 10 images.');
        const heavy = [{ file: { size: 15 * 1024 * 1024 } }, { file: { size: 15 * 1024 * 1024 } }];
        expect(acceptImages(heavy, [png('c.png', 15 * 1024 * 1024)]).error).toBe(
            "A message's images can come to at most 40 MB."
        );
    });

    test('an image is told by its bytes when the browser gives it no type', async () => {
        const bytes = (text: string) => Uint8Array.from(text, c => c.charCodeAt(0));
        expect(sniffImageType(bytes('\x89PNG\r\n\x1a\n\0\0\0\rIHDR'))).toBe('image/png');
        expect(sniffImageType(bytes('\xff\xd8\xff\xe0\0\x10JFIF'))).toBe('image/jpeg');
        expect(sniffImageType(bytes('GIF89a\x01\0'))).toBe('image/gif');
        expect(sniffImageType(bytes('RIFF\x24\0\0\0WEBPVP8 '))).toBe('image/webp');
        expect(sniffImageType(bytes("<svg xmlns='http://www.w3.org/2000/svg'/>"))).toBe('');
        expect(sniffImageType(bytes('RIFF\x24\0\0\0WAVEfmt '))).toBe('');
        expect(sniffImageType(new Uint8Array())).toBe('');

        const shot = bytes('\x89PNG\r\n\x1a\n\0\0\0\rIHDR');
        // Saved without an extension: no type, but a PNG all the same.
        expect(await imageTypeOf(new File([shot], 'Screenshot', { type: '' }))).toBe('image/png');
        expect(
            await imageTypeOf(new File([shot], 'shot.bin', { type: 'application/octet-stream' }))
        ).toBe('image/png');
        // A type the browser gives is taken as it is; the server checks the bytes.
        expect(await imageTypeOf(new File(['x'], 'a.jpg', { type: 'image/jpeg' }))).toBe(
            'image/jpeg'
        );
        expect(await imageTypeOf(new File(['hello'], 'notes', { type: '' }))).toBe('');
        expect(await imageTypeOf(new File(['<svg/>'], 'logo.svg', { type: 'image/svg+xml' }))).toBe(
            ''
        );
    });

    test('transferImages finds the images a paste or drop carries', () => {
        const file = (name: string, type: string) => new File(['x'], name, { type });
        const shot = file('image.png', 'image/png');
        const notes = file('notes.txt', 'text/plain');
        expect(transferImages({ types: ['Files'], files: [shot, notes] })).toEqual([shot]);
        // A paste that hands it over as an item only.
        expect(
            transferImages({
                types: ['Files'],
                files: [],
                items: [
                    { kind: 'string', type: 'text/plain', getAsFile: () => null },
                    { kind: 'file', type: 'image/png', getAsFile: () => shot },
                ],
            })
        ).toEqual([shot]);
        expect(transferImages({ types: ['text/plain'], files: [] })).toEqual([]);
        expect(transferImages(null)).toEqual([]);

        expect(transferHasText({ types: ['Files', 'text/plain'] })).toBe(true);
        expect(transferHasText({ types: ['Files'] })).toBe(false);
        expect(transferHasFiles({ types: ['Files'] })).toBe(true);
        expect(transferHasFiles({ types: ['text/plain'] })).toBe(false);
    });

    test('images are labelled, sized and loaded through the bridge', () => {
        expect(imageLabel({ name: 'shot.png' }, 0)).toBe('shot.png');
        expect(imageLabel({}, 1)).toBe('Image 2');
        expect(byteSize(800)).toBe('800 bytes');
        expect(byteSize(340 * 1024)).toBe('340 KB');
        expect(byteSize(12 * 1024 * 1024)).toBe('12 MB');
        // Rounded up to a tenth: just over a limit never reads as the limit.
        expect(byteSize(340 * 1024 + 1)).toBe('340.1 KB');
        expect(byteSize(13.5 * 1024 * 1024)).toBe('13.5 MB');
        expect(byteSize(MAX_CHAT_IMAGE_BYTES)).toBe('20 MB');
        expect(byteSize(MAX_CHAT_IMAGE_BYTES + 1)).toBe('20.1 MB');
        expect(chatImageUrl('c 1', 'images/ab.png')).toBe(
            '/api/chat-image?chat=c+1&file=images%2Fab.png'
        );
    });

    test('images are sent as base64', async () => {
        expect(toBase64(new Uint8Array([0x89, 0x50, 0x4e, 0x47]))).toBe('iVBORw==');
        // Large enough to need more than one piece.
        const big = new Uint8Array(100_000).map((_, i) => i % 251);
        expect(toBase64(big)).toBe(Buffer.from(big).toString('base64'));
        const file = new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' });
        expect(await encodeImages([{ id: '1', name: 'a.png', file, url: '' }])).toEqual([
            { Name: 'a.png', Data: 'AQID' },
        ]);
    });
});

describe('hasChatContentBelow', () => {
    test('is false when there is no overflow or already near the bottom', () => {
        expect(hasChatContentBelow({ scrollHeight: 400, scrollTop: 0, clientHeight: 400 })).toBe(
            false
        );
        expect(hasChatContentBelow({ scrollHeight: 1000, scrollTop: 600, clientHeight: 400 })).toBe(
            false
        );
        expect(
            hasChatContentBelow({
                scrollHeight: 1000,
                scrollTop: 1000 - 400 - (CHAT_SCROLL_THRESHOLD_PX - 1),
                clientHeight: 400,
            })
        ).toBe(false);
    });

    test('is true when scrollable content sits below the visible area', () => {
        expect(
            hasChatContentBelow({
                scrollHeight: 1000,
                scrollTop: 1000 - 400 - CHAT_SCROLL_THRESHOLD_PX,
                clientHeight: 400,
            })
        ).toBe(true);
        expect(hasChatContentBelow({ scrollHeight: 1000, scrollTop: 0, clientHeight: 400 })).toBe(
            true
        );
    });
});

describe('chat panel geometry', () => {
    const viewport = { width: 1400, height: 900 };
    const m = CHAT_VIEWPORT_MARGIN;

    test('clampChatBounds enforces minimum size and keeps the panel inside the viewport', () => {
        expect(clampChatBounds({ x: 200, y: 100, width: 600, height: 400 }, viewport)).toEqual({
            x: 200,
            y: 100,
            width: 600,
            height: 400,
        });
        // Too small and off the top-left edge.
        expect(clampChatBounds({ x: -50, y: -20, width: 100, height: 100 }, viewport)).toEqual({
            x: m,
            y: m,
            width: CHAT_MIN_WIDTH,
            height: CHAT_MIN_HEIGHT,
        });
        // Saved on a larger display, reopened on a smaller one.
        expect(
            clampChatBounds(
                { x: 1200, y: 700, width: 1500, height: 1000 },
                { width: 1000, height: 600 }
            )
        ).toEqual({
            x: m,
            y: m,
            width: 1000 - m * 2,
            height: 600 - m * 2,
        });
        // Viewport narrower than CHAT_MIN_WIDTH still fits cleanly.
        expect(
            clampChatBounds({ x: 50, y: 50, width: 400, height: 400 }, { width: 300, height: 200 })
        ).toEqual({
            x: m,
            y: m,
            width: 300 - m * 2,
            height: 200 - m * 2,
        });
    });

    test('moveChatBounds shifts the panel and clamps to viewport edges', () => {
        const origin = { x: 100, y: 200, width: 500, height: 400 };
        expect(moveChatBounds(origin, 150, -50, viewport)).toEqual({
            x: 250,
            y: 150,
            width: 500,
            height: 400,
        });
        expect(moveChatBounds(origin, -500, -500, viewport)).toEqual({
            x: m,
            y: m,
            width: 500,
            height: 400,
        });
        expect(moveChatBounds(origin, 2000, 2000, viewport)).toEqual({
            x: viewport.width - 500 - m,
            y: viewport.height - 400 - m,
            width: 500,
            height: 400,
        });
    });

    test('resizeChatBounds resizes from every edge and corner while anchoring the opposite side', () => {
        const origin = { x: 200, y: 150, width: 500, height: 400 };

        // East and south grow/shrink from top-left anchor.
        expect(resizeChatBounds(origin, 'e', 120, 0, viewport)).toEqual({
            x: 200,
            y: 150,
            width: 620,
            height: 400,
        });
        expect(resizeChatBounds(origin, 's', 0, -80, viewport)).toEqual({
            x: 200,
            y: 150,
            width: 500,
            height: 320,
        });

        // West and north keep right (700) and bottom (550) fixed.
        expect(resizeChatBounds(origin, 'w', -100, 0, viewport)).toEqual({
            x: 100,
            y: 150,
            width: 600,
            height: 400,
        });
        expect(resizeChatBounds(origin, 'n', 0, 50, viewport)).toEqual({
            x: 200,
            y: 200,
            width: 500,
            height: 350,
        });

        // Shrinking past min size from west/north snaps cleanly to min size without moving the opposite edge.
        expect(resizeChatBounds(origin, 'nw', 400, 400, viewport)).toEqual({
            x: 700 - CHAT_MIN_WIDTH,
            y: 550 - CHAT_MIN_HEIGHT,
            width: CHAT_MIN_WIDTH,
            height: CHAT_MIN_HEIGHT,
        });

        // Expanding past viewport edges clamps at margin while preserving the opposite edge.
        expect(resizeChatBounds(origin, 'nw', -1000, -1000, viewport)).toEqual({
            x: m,
            y: m,
            width: 700 - m,
            height: 550 - m,
        });
        expect(resizeChatBounds(origin, 'se', 2000, 2000, viewport)).toEqual({
            x: 200,
            y: 150,
            width: viewport.width - m - 200,
            height: viewport.height - m - 150,
        });

        // Remaining diagonal corners.
        expect(resizeChatBounds(origin, 'ne', 60, -40, viewport)).toEqual({
            x: 200,
            y: 110,
            width: 560,
            height: 440,
        });
        expect(resizeChatBounds(origin, 'sw', -50, 70, viewport)).toEqual({
            x: 150,
            y: 150,
            width: 550,
            height: 470,
        });
    });

    test('parseChatBounds rejects invalid values and load/save persist to localStorage', () => {
        expect(parseChatBounds(null)).toBeNull();
        expect(parseChatBounds('not json')).toBeNull();
        expect(parseChatBounds('{}')).toBeNull();
        expect(parseChatBounds('{"x":10,"y":20,"width":0,"height":300}')).toBeNull();
        expect(parseChatBounds('{"x":10,"y":20,"width":400,"height":-5}')).toBeNull();
        expect(parseChatBounds('{"x":10,"y":20,"width":"400","height":300}')).toBeNull();
        expect(parseChatBounds('{"x":10,"y":20,"width":400,"height":300}')).toEqual({
            x: 10,
            y: 20,
            width: 400,
            height: 300,
        });

        const store = new Map<string, string>();
        const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
        Object.defineProperty(globalThis, 'localStorage', {
            configurable: true,
            value: {
                getItem: (k: string) => store.get(k) ?? null,
                setItem: (k: string, v: string) => void store.set(k, v),
            },
        });
        try {
            expect(loadChatBounds()).toBeNull();
            saveChatBounds({ x: 120.4, y: 80.6, width: 640.2, height: 420.8 });
            expect(loadChatBounds()).toEqual({ x: 120, y: 81, width: 640, height: 421 });
        } finally {
            if (original) Object.defineProperty(globalThis, 'localStorage', original);
            else delete (globalThis as { localStorage?: unknown }).localStorage;
        }
    });
});
