// The review chat: a conversation with a local agent about the PR under
// review, held by the server. The server config defines the agents and names
// the default ([Chat] Agent), which a new session starts with; the reviewer
// can pick another, or carry a session over to one by forking it. See
// docs/protocol.md#review-chat for the RPCs these types mirror.

/** A model a backend offers; `id` empty means "whatever the agent defaults to". */
export interface ChatModel {
    id: string;
    name: string;
}

/** What ListChatBackends says: every agent, and the default. */
export interface ChatAgents {
    backends: ChatBackendInfo[];
    /** The ID of the default agent; empty from a server that doesn't say. */
    agent: string;
}

/** An agent the server can chat through. */
export interface ChatBackendInfo {
    id: string;
    name: string;
    /** False when it can't run on the server's machine; `reason` says why. */
    available: boolean;
    reason?: string;
    /** The backend's own default first. */
    models: ChatModel[];
    default_model: string;
}

export type ChatStatus = 'idle' | 'running';

/**
 * A chat as the list of a PR's chats shows it. Each chat is a session: a
 * conversation with the agent of its own, so starting another clears the
 * context, and going back to an older one picks it up again.
 */
export interface ChatSummary {
    id: string;
    owner: string;
    repo: string;
    number: number;
    backend: string;
    /** The model asked for; empty for the backend's default. */
    model: string;
    title: string;
    /** The PR head whose description and diff the chat attached. */
    head_sha: string;
    cost_usd: number;
    status: ChatStatus;
    created_at: string;
    updated_at: string;
    /** The session this one was forked from; absent for one started afresh. */
    forked_from?: string;
    /** How many messages the reviewer sent. */
    turns?: number;
    /** The start of the agent's last reply (else the reviewer's last message), on one line. */
    preview?: string;
}

export type ChatRole = 'user' | 'assistant' | 'tool' | 'error' | 'notice';

export interface ChatMessage {
    id: number;
    role: ChatRole;
    /** Markdown for a reply; what a tool was used on for a tool. */
    content: string;
    created_at: string;
    tool?: string;
    tool_status?: 'running' | 'done' | 'error';
    /** What a reviewer's message carried besides their words: "description", "diff". */
    attached?: string[];
    diff_truncated?: boolean;
    head_sha?: string;
}

export interface Chat extends ChatSummary {
    messages: ChatMessage[];
    /** The reply being written right now; empty between replies. */
    draft: string;
    /** When the running turn started (RFC 3339). */
    started_at?: string;
    /** The PR's head now; differs from `head_sha` once the PR has moved on. */
    current_sha: string;
}

/** StartChat's and SendChatMessage's reply. */
export interface ChatReply {
    /** False when the message was refused; `message` says why. */
    okay: boolean;
    message: string;
    chat: Chat | null;
}

/** Sent as a chat changes: a message lands, the reply grows, a turn starts or ends. */
export const CHAT_CHANGED_EVENT = 'Server.ChatChanged';

export interface ChatChanged {
    owner: string;
    repo: string;
    number: number;
    chat_id: string;
    status: string;
}

export function parseChatChanged(data: unknown): ChatChanged | null {
    if (typeof data !== 'object' || data === null) return null;
    const { owner, repo, number, chat_id, status } = data as Record<string, unknown>;
    if (
        typeof owner !== 'string' ||
        typeof repo !== 'string' ||
        typeof number !== 'number' ||
        typeof chat_id !== 'string'
    ) {
        return null;
    }
    return { owner, repo, number, chat_id, status: typeof status === 'string' ? status : '' };
}

/**
 * The default agent, which a new session starts with: the one the server
 * names. One it names but doesn't list stands in as unavailable, so the panel
 * says why; a server that names none (an older one) talks to its first
 * available agent.
 */
export function agentBackend(agents: ChatAgents): ChatBackendInfo | null {
    const { backends, agent } = agents;
    if (!agent) return backends.find(b => b.available) ?? backends[0] ?? null;
    return (
        backends.find(b => b.id === agent) ?? {
            id: agent,
            name: agent,
            available: false,
            reason: "the server's config names it as the chat agent, but doesn't define it.",
            models: [],
            default_model: '',
        }
    );
}

/** The agent called `id` among `backends`, else the default (`agentBackend`). */
export function findAgent(
    agents: ChatAgents,
    id: string | null | undefined
): ChatBackendInfo | null {
    return (id ? agents.backends.find(b => b.id === id) : undefined) ?? agentBackend(agents);
}

/** An agent as a picker offers it. */
export interface AgentOption {
    id: string;
    /** Its name, marked "(default)" for the default and "(unavailable)" for one that can't run. */
    label: string;
    available: boolean;
}

/**
 * The agents to pick from for a new session, in the server's order: every
 * one it lists, the ones that can't run marked (picking one says why).
 */
export function agentOptions(agents: ChatAgents): AgentOption[] {
    const defaultId = agentBackend(agents)?.id;
    return agents.backends.map(b => ({
        id: b.id,
        label:
            b.name +
            (b.id === defaultId && agents.backends.length > 1 ? ' (default)' : '') +
            (b.available ? '' : ' (unavailable)'),
        available: b.available,
    }));
}

/** The agents a session talking to `current` can be carried over to: the others that can run. */
export function otherAgents(
    backends: ChatBackendInfo[] | null,
    current: string
): ChatBackendInfo[] {
    return (backends ?? []).filter(b => b.available && b.id !== current);
}

/** The model to preselect for `backend`: the remembered one if it offers it, else its default. */
export function pickModel(backend: ChatBackendInfo | null, remembered: string | null): string {
    if (!backend) return '';
    if (remembered !== null && backend.models.some(m => m.id === remembered)) return remembered;
    return backend.default_model;
}

/** How a chat's model reads: its name in the backend's list, else the ID as asked for. */
export function modelLabel(backend: ChatBackendInfo | undefined, model: string): string {
    const found = backend?.models.find(m => m.id === model);
    if (found) return found.name;
    return model || 'Default';
}

/** The PR has moved on since the chat attached its diff. */
export function chatIsStale(chat: Pick<Chat, 'head_sha' | 'current_sha'>): boolean {
    return !!chat.head_sha && !!chat.current_sha && chat.head_sha !== chat.current_sha;
}

/** "just now", "5m ago", "3h ago", "2d ago", else the date: when a session was last active. */
export function relativeTime(iso: string | undefined, now: number): string {
    if (!iso) return '';
    const then = Date.parse(iso);
    if (Number.isNaN(then)) return '';
    const seconds = Math.max(0, Math.floor((now - then) / 1000));
    if (seconds < 45) return 'just now';
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes}m ago`;
    const hours = Math.round(minutes / 60);
    if (hours < 24) return `${hours}h ago`;
    const days = Math.round(hours / 24);
    if (days < 7) return `${days}d ago`;
    return iso.slice(0, 10);
}

/** What a chat's agent is called: its name as the server lists it, else its ID. */
export function agentLabel(backends: ChatBackendInfo[] | null, id: string): string {
    return backends?.find(b => b.id === id)?.name ?? id;
}

/**
 * What a session list says about a session besides its title:
 * "2 turns · 5m ago · Claude Code · Sonnet · $0.04".
 */
export function sessionDetail(
    session: ChatSummary,
    backends: ChatBackendInfo[] | null,
    now: number
): string {
    const turns = session.turns ?? 0;
    const parts = [
        turns === 1 ? '1 turn' : `${turns} turns`,
        relativeTime(session.updated_at, now),
        session.backend ? agentLabel(backends, session.backend) : null,
        modelLabel(
            backends?.find(b => b.id === session.backend),
            session.model
        ),
        formatCost(session.cost_usd),
    ];
    return parts.filter(Boolean).join(' · ');
}

/** Whether any of the PR's sessions has its agent answering, the open one included. */
export function anySessionRunning(chats: ChatSummary[], open: Chat | null): boolean {
    return open?.status === 'running' || chats.some(c => c.status === 'running');
}

/** A cost worth showing, or null: nothing for a chat that cost nothing yet. */
export function formatCost(usd: number): string | null {
    if (!usd || usd <= 0) return null;
    if (usd < 0.01) return '<$0.01';
    return `$${usd.toFixed(2)}`;
}

/** "12s", "3m 05s": how long the agent has been at it. */
export function elapsedLabel(startedAt: string | undefined, now: number): string {
    if (!startedAt) return '';
    const started = Date.parse(startedAt);
    if (Number.isNaN(started)) return '';
    const seconds = Math.max(0, Math.floor((now - started) / 1000));
    if (seconds < 60) return `${seconds}s`;
    return `${Math.floor(seconds / 60)}m ${String(seconds % 60).padStart(2, '0')}s`;
}

/** What a reviewer's message attached, in words; null when it attached nothing. */
export function attachedLabel(message: ChatMessage): string | null {
    const attached = message.attached ?? [];
    if (attached.length === 0) return null;
    const parts: string[] = [];
    if (attached.includes('description')) parts.push('description');
    if (attached.includes('diff'))
        parts.push(message.diff_truncated ? 'diff (cut to fit)' : 'diff');
    const sha = message.head_sha ? ` at ${message.head_sha.slice(0, 7)}` : '';
    return `PR ${parts.join(' and ')} attached${sha}`;
}

/**
 * Whether the hover-opened panel should close now the pointer has left it.
 * It stays while the reviewer is working in it: pinned open, focus inside it,
 * or a message half written.
 */
export function shouldCloseOnLeave(state: {
    pinned: boolean;
    focusInside: boolean;
    draft: string;
}): boolean {
    return !state.pinned && !state.focusInside && state.draft.trim() === '';
}

/** The send keystroke: Enter alone sends; Shift+Enter (or an IME composing) is a newline. */
export function isSendKey(e: {
    key: string;
    shiftKey: boolean;
    isComposing?: boolean;
    nativeEvent?: { isComposing?: boolean };
}): boolean {
    return e.key === 'Enter' && !e.shiftKey && !e.isComposing && !e.nativeEvent?.isComposing;
}

const MODEL_KEY = 'crs.chat.model';

/**
 * The model last chosen for `agent`, remembered per browser; before any was
 * for it, the one last chosen for any agent (which `pickModel` keeps only if
 * the agent offers it).
 */
export function loadChatModel(agent: string): string | null {
    try {
        return localStorage.getItem(`${MODEL_KEY}.${agent}`) ?? localStorage.getItem(MODEL_KEY);
    } catch {
        return null;
    }
}

export function saveChatModel(agent: string, model: string): void {
    try {
        localStorage.setItem(`${MODEL_KEY}.${agent}`, model);
    } catch {
        // Private mode or storage off: the picker just starts at the default.
    }
}
