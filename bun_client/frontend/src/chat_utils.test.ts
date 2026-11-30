import { describe, expect, test } from 'bun:test';
import {
    agentBackend,
    agentLabel,
    agentOptions,
    anySessionRunning,
    attachedLabel,
    chatIsStale,
    elapsedLabel,
    findAgent,
    formatCost,
    isSendKey,
    loadChatModel,
    modelLabel,
    otherAgents,
    parseChatChanged,
    pickModel,
    relativeTime,
    saveChatModel,
    sessionDetail,
    shouldCloseOnLeave,
    type Chat,
    type ChatBackendInfo,
    type ChatMessage,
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
            { id: 'claude', label: 'Claude Code (default)', available: true },
            { id: 'codex', label: 'Codex (unavailable)', available: false },
            { id: 'hermes', label: 'Hermes', available: true },
        ]);
        // A lone agent needs no marking as the default.
        expect(agentOptions({ backends: [claude], agent: 'claude' })[0].label).toBe('Claude Code');
        // An older server names no default: its first available one is.
        expect(agentOptions({ backends: [codex, hermes], agent: '' })[1].label).toBe(
            'Hermes (default)'
        );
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
        expect(modelLabel(claude, 'claude-x-1')).toBe('claude-x-1');
        expect(modelLabel(undefined, '')).toBe('Default');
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
