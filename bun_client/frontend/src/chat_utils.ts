// The review chat: a conversation with an agent about the PR under review,
// held by the server. The preferred agent is the server's built-in one, which
// also reads the PR's plugins and AI features and adds pending comments; the
// agents installed on the machine (Claude Code, Antigravity, any ACP agent)
// are fallbacks. The server config defines the agents and names the default
// ([Chat] Agent, else the first available, built-in first), which a new
// session starts with; the reviewer can pick another, and one of its models
// (the built-in agent's can be on Gemini and OpenRouter both), or carry a
// session over to either by forking it. A message
// can attach images — pasted, dropped or picked — which the agent sees with
// it. See docs/protocol.md#review-chat for the RPCs these types mirror.

import { API_BASE } from './api';

/** A model a backend offers; `id` empty means "whatever the agent defaults to". */
export interface ChatModel {
    id: string;
    name: string;
    /**
     * The LLM API it is on ("Gemini", "OpenRouter"), for the built-in agent,
     * which can offer models of both; absent for an agent that reaches its
     * models itself.
     */
    provider?: string;
    /** Why it can't run on the server (its provider's API key isn't set, say); absent when it can. */
    unavailable?: string;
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
    /**
     * True for the server's built-in agent, the preferred one; the others are
     * fallbacks. Absent from a server older than it.
     */
    builtin?: boolean;
    /** True when the server's config turned it off: the reviewer chose not to use it. */
    disabled?: boolean;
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
    /** The images a reviewer's message attached. */
    images?: ChatImage[];
}

/** An image a reviewer's message attached, as the server keeps it. */
export interface ChatImage {
    /** Where it is in the chat's working directory: `images/<hash>.png`. */
    file: string;
    /** What the reviewer called it; absent for one pasted. */
    name?: string;
    mime_type: string;
    size: number;
}

/** An image as StartChat and SendChatMessage take one: its name and its bytes in base64. */
export interface ChatImageArg {
    Name: string;
    Data: string;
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
    /**
     * Its name, marked "(recommended)" for the built-in agent, "(default)" for
     * the default and "(unavailable)" for one that can't run.
     */
    label: string;
    available: boolean;
    /** True for the built-in agent; the others are fallbacks. */
    builtin: boolean;
}

/**
 * The agents to pick from for a new session, in the server's order (the
 * built-in agent first): every one it lists, the ones that can't run marked
 * (picking one says why).
 */
export function agentOptions(agents: ChatAgents): AgentOption[] {
    const defaultId = agentBackend(agents)?.id;
    const many = agents.backends.length > 1;
    return agents.backends.map(b => ({
        id: b.id,
        label:
            b.name +
            (b.builtin && many ? ' (recommended)' : '') +
            (b.id === defaultId && many ? ' (default)' : '') +
            (b.available ? '' : ' (unavailable)'),
        available: b.available,
        builtin: b.builtin === true,
    }));
}

/** The server's built-in agent among `backends`, if it lists one. */
export function builtinAgent(backends: ChatBackendInfo[] | null): ChatBackendInfo | null {
    return backends?.find(b => b.builtin) ?? null;
}

/**
 * What the panel says when a new session would talk to a fallback agent
 * while the server has a built-in one: that the built-in one is recommended,
 * and why it can't run when it can't. Null otherwise, and when the reviewer
 * chose the fallback in the server's config: the built-in agent turned off
 * there, or the fallback named as the default (`defaultAgent`) although the
 * built-in one could run.
 */
export function fallbackNote(
    backends: ChatBackendInfo[] | null,
    selected: ChatBackendInfo | null,
    defaultAgent = ''
): string | null {
    const builtin = builtinAgent(backends);
    if (!builtin || !selected || selected.builtin || builtin.disabled) return null;
    if (builtin.available && selected.id === defaultAgent) return null;
    if (!builtin.available) {
        const reason = (builtin.reason ?? '').trim().replace(/\.$/, '');
        return `${selected.name} is a fallback: the built-in agent, which is recommended, isn't available${reason ? `: ${reason}` : ''}.`;
    }
    return `${selected.name} is a fallback: the built-in agent is recommended. It can also read the PR's plugins and AI features, and add pending comments.`;
}

/** The agents a session talking to `current` can be carried over to: the others that can run. */
export function otherAgents(
    backends: ChatBackendInfo[] | null,
    current: string
): ChatBackendInfo[] {
    return (backends ?? []).filter(b => b.available && b.id !== current);
}

/**
 * The models of `backend` a session on `current` can be carried over to: the
 * others that can run. An empty ID, a session's or the agent's own default's,
 * stands for `default_model`, unless the agent's own default can't run: then
 * `default_model` is what new sessions get in its place, and a session on the
 * default can be carried over to it.
 */
export function otherModels(backend: ChatBackendInfo | undefined, current: string): ChatModel[] {
    if (!backend?.available) return [];
    const ownDefaultRuns = !backend.models.find(m => !m.id)?.unavailable;
    const runs = (id: string) => id || (ownDefaultRuns ? backend.default_model : '');
    return backend.models.filter(m => !m.unavailable && runs(m.id) !== runs(current));
}

/** An agent's models as a picker lists them. */
export interface ModelGroups {
    /** Listed first, outside any group: the agent's default, or every model when all are on one provider. */
    top: ChatModel[];
    /** The rest by provider, in the order the agent lists them. */
    groups: { provider: string; models: ChatModel[] }[];
}

/** `models` grouped by the provider they are on, when they are on more than one. */
export function modelGroups(models: ChatModel[]): ModelGroups {
    if (new Set(models.map(m => m.provider ?? '')).size < 2) return { top: models, groups: [] };
    const out: ModelGroups = { top: models.filter(m => !m.id), groups: [] };
    for (const m of models) {
        if (!m.id) continue;
        const provider = m.provider || 'Other';
        const group = out.groups.find(g => g.provider === provider);
        if (group) group.models.push(m);
        else out.groups.push({ provider, models: [m] });
    }
    return out;
}

/** Why some of an agent's models can't be picked, each reason once with its models; '' when all can. */
export function unavailableModelsNote(models: ChatModel[]): string {
    const byReason = new Map<string, string[]>();
    for (const m of models) {
        if (!m.unavailable) continue;
        byReason.set(m.unavailable, [...(byReason.get(m.unavailable) ?? []), m.name]);
    }
    return [...byReason]
        .map(([reason, names]) => `Unavailable: ${names.join(', ')} (${reason})`)
        .join('\n');
}

/**
 * The model to preselect for `backend`: the remembered one if it offers it and
 * can run it, else its default.
 */
export function pickModel(backend: ChatBackendInfo | null, remembered: string | null): string {
    if (!backend) return '';
    if (remembered !== null && backend.models.some(m => m.id === remembered && !m.unavailable))
        return remembered;
    return backend.default_model;
}

/** What a fork talks to instead of the forked session's agent and model. */
export interface ForkTarget {
    /** The agent's ID. */
    agent: string;
    /** One of its models (empty: its default); absent for the one last chosen for that agent. */
    model?: string;
}

/** How a chat's model reads: its name in the backend's list, else the ID as asked for. */
export function modelLabel(backend: ChatBackendInfo | undefined, model: string): string {
    const found = backend?.models.find(m => m.id === model);
    if (found) return found.name;
    return model || 'Default';
}

/**
 * The model an agent is fixed to when it offers no choice to pick from and its
 * sole entry names an actual model (as the built-in agent's
 * "Default (gemini-flash-latest)" does) rather than an opaque "Default".
 * Null when the agent offers several models to pick from, or none named.
 */
export function fixedModelLabel(backend: ChatBackendInfo | null): string | null {
    if (!backend || backend.models.length !== 1) return null;
    const only = backend.models[0];
    const label = only.name.trim();
    if (!label || (!only.id && label === 'Default')) return null;
    return label;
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
 * dragging or resizing it, or a message half written (words or images).
 */
export function shouldCloseOnLeave(state: {
    pinned: boolean;
    focusInside: boolean;
    draft: string;
    /** How many images the message being written attaches. */
    images?: number;
    /** True while the reviewer is dragging or resizing the panel. */
    interacting?: boolean;
}): boolean {
    return (
        !state.pinned &&
        !state.focusInside &&
        !state.interacting &&
        state.draft.trim() === '' &&
        !state.images
    );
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

/** Distance from the bottom (in px) within which the chat keeps following new output. */
export const CHAT_SCROLL_THRESHOLD_PX = 24;

export interface ScrollMetrics {
    scrollHeight: number;
    scrollTop: number;
    clientHeight: number;
}

/** Whether there is conversation content below the current scroll position. */
export function hasChatContentBelow(el: ScrollMetrics): boolean {
    return el.scrollHeight - el.scrollTop - el.clientHeight >= CHAT_SCROLL_THRESHOLD_PX;
}

/** The kinds of image a message can attach: the ones the models read. */
export const CHAT_IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'];
/** The most a message can attach, as the server has it. */
export const MAX_CHAT_IMAGES = 10;
export const MAX_CHAT_IMAGE_BYTES = 20 * 1024 * 1024;
export const MAX_CHAT_IMAGES_BYTES = 40 * 1024 * 1024;

/** An image attached to the message being written, not sent yet. */
export interface PendingImage {
    id: string;
    /** The file's name; empty for an image pasted from the clipboard. */
    name: string;
    file: Blob;
    /** An object URL for its thumbnail, revoked once it is sent or removed. */
    url: string;
}

/** A file, as a paste, a drop or a file picker hands one over. */
interface ImageFile {
    name: string;
    type: string;
    size: number;
}

/**
 * "12 MB", "20.1 MB", "340 KB", "800 bytes". Rounded up to a tenth, so a size
 * just over a limit never reads as the limit itself.
 */
export function byteSize(n: number): string {
    if (n < 1024) return `${n} bytes`;
    const [unit, name] = n >= 1024 * 1024 ? [1024 * 1024, 'MB'] : [1024, 'KB'];
    const tenths = Math.ceil((n * 10) / unit);
    return tenths % 10 === 0
        ? `${tenths / 10} ${name}`
        : `${Math.floor(tenths / 10)}.${tenths % 10} ${name}`;
}

/**
 * The kind of image `head`, a file's first bytes, says it is, of those a
 * message can attach (`CHAT_IMAGE_TYPES`); '' for none. The signatures the
 * server tells them by.
 */
export function sniffImageType(head: Uint8Array): string {
    const at = (offset: number, text: string) =>
        [...text].every((c, i) => head[offset + i] === c.charCodeAt(0));
    if (at(0, '\x89PNG\r\n\x1a\n')) return 'image/png';
    if (at(0, '\xff\xd8\xff')) return 'image/jpeg';
    if (at(0, 'GIF87a') || at(0, 'GIF89a')) return 'image/gif';
    if (at(0, 'RIFF') && at(8, 'WEBPVP')) return 'image/webp';
    return '';
}

/**
 * The kind of image `file` is, of those a message can attach: the browser's
 * word for it when that is one, else what its first bytes say, as the server
 * tells (a screenshot saved without an extension comes with no type); '' for
 * none.
 */
export async function imageTypeOf(file: Blob): Promise<string> {
    if (CHAT_IMAGE_TYPES.includes(file.type)) return file.type;
    try {
        return sniffImageType(new Uint8Array(await file.slice(0, 16).arrayBuffer()));
    } catch {
        return '';
    }
}

/**
 * Which of `files` the message being written can attach, beside the images it
 * has (`pending`): those the server will take, while they fit. `error` says
 * why the others can't. Each file's `type` is the kind of image it is
 * (`imageTypeOf`), which a browser doesn't always say.
 */
export function acceptImages<F extends ImageFile>(
    pending: { file: { size: number } }[],
    files: F[]
): { accepted: F[]; error: string | null } {
    const accepted: F[] = [];
    let error: string | null = null;
    let count = pending.length;
    let total = pending.reduce((sum, p) => sum + p.file.size, 0);
    for (const f of files) {
        const label = f.name || 'The image';
        if (!CHAT_IMAGE_TYPES.includes(f.type)) {
            error = `${label} isn't a PNG, JPEG, GIF or WebP image.`;
        } else if (f.size === 0) {
            error = `${label} is empty.`;
        } else if (f.size > MAX_CHAT_IMAGE_BYTES) {
            error = `${label} is ${byteSize(f.size)}; an image can be at most ${byteSize(MAX_CHAT_IMAGE_BYTES)}.`;
        } else if (count >= MAX_CHAT_IMAGES) {
            error = `A message can attach at most ${MAX_CHAT_IMAGES} images.`;
        } else if (total + f.size > MAX_CHAT_IMAGES_BYTES) {
            error = `A message's images can come to at most ${byteSize(MAX_CHAT_IMAGES_BYTES)}.`;
        } else {
            accepted.push(f);
            count++;
            total += f.size;
        }
    }
    return { accepted, error };
}

/** What a paste or a drop carries, as much of a DataTransfer as is read here. */
interface Transfer {
    types: readonly string[];
    files?: ArrayLike<File> | null;
    items?: ArrayLike<{ kind: string; type: string; getAsFile(): File | null }> | null;
}

/** The images a paste or a drop carries: its files that are images. */
export function transferImages(data: Transfer | null | undefined): File[] {
    if (!data) return [];
    const out: File[] = [];
    const files = Array.from(data.files ?? []);
    if (files.length > 0) {
        for (const f of files) if (f.type.startsWith('image/')) out.push(f);
        return out;
    }
    // Some browsers hand a pasted screenshot over only as an item.
    for (const item of Array.from(data.items ?? [])) {
        if (item.kind !== 'file' || !item.type.startsWith('image/')) continue;
        const f = item.getAsFile();
        if (f) out.push(f);
    }
    return out;
}

/** Whether a paste carries text too, which then pastes into the message as usual. */
export function transferHasText(data: Transfer | null | undefined): boolean {
    return !!data && data.types.includes('text/plain');
}

/** Whether a drag carries files, which the panel takes when they are images. */
export function transferHasFiles(data: Transfer | null | undefined): boolean {
    return !!data && data.types.includes('Files');
}

/** How an attached image is labelled: its name, else "Image 2". */
export function imageLabel(image: { name?: string }, index: number): string {
    return image.name || `Image ${index + 1}`;
}

/** Where the page loads one of a chat's images: the bridge, which asks the server. */
export function chatImageUrl(chatId: string, file: string): string {
    const params = new URLSearchParams({ chat: chatId, file });
    return `${API_BASE}/api/chat-image?${params}`;
}

/** Bytes in base64, as StartChat and SendChatMessage take an image's. */
export function toBase64(bytes: Uint8Array): string {
    let binary = '';
    // In pieces: String.fromCharCode takes only so many arguments.
    for (let i = 0; i < bytes.length; i += 0x8000) {
        binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
    }
    return btoa(binary);
}

/** The images of the message being written, as the RPCs take them. */
export async function encodeImages(images: PendingImage[]): Promise<ChatImageArg[]> {
    return Promise.all(
        images.map(async img => ({
            Name: img.name,
            Data: toBase64(new Uint8Array(await img.file.arrayBuffer())),
        }))
    );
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

/** The chat panel's position and size in viewport pixels, once moved or resized. */
export interface ChatBounds {
    x: number;
    y: number;
    width: number;
    height: number;
}

export interface ViewportSize {
    width: number;
    height: number;
}

/** Which edge or corner of the chat panel is being dragged to resize it. */
export type ChatResizeEdge = 'n' | 's' | 'e' | 'w' | 'ne' | 'nw' | 'se' | 'sw';

export const CHAT_RESIZE_EDGES: readonly ChatResizeEdge[] = [
    'n',
    's',
    'e',
    'w',
    'ne',
    'nw',
    'se',
    'sw',
];

export const CHAT_MIN_WIDTH = 360;
export const CHAT_MIN_HEIGHT = 260;
export const CHAT_VIEWPORT_MARGIN = 8;

/** How long the pointer leaves before a hover-opened panel closes. */
export const CHAT_CLOSE_DELAY_MS = 400;
/** Extra grace period when the panel sits away from the bottom-left button so the pointer can cross the gap. */
export const CHAT_MOVED_CLOSE_DELAY_MS = 1500;

export function closeDelayMs(positioned: boolean): number {
    return positioned ? CHAT_MOVED_CLOSE_DELAY_MS : CHAT_CLOSE_DELAY_MS;
}

const BOUNDS_KEY = 'crs.chat.bounds';

function clamp(value: number, min: number, max: number): number {
    if (max < min) return min;
    return Math.min(Math.max(value, min), max);
}

/** Keep the chat panel at least its minimum size and wholly inside `viewport`. */
export function clampChatBounds(bounds: ChatBounds, viewport: ViewportSize): ChatBounds {
    const margin = CHAT_VIEWPORT_MARGIN;
    const availWidth = Math.max(0, viewport.width - margin * 2);
    const availHeight = Math.max(0, viewport.height - margin * 2);
    const minWidth = Math.min(CHAT_MIN_WIDTH, availWidth);
    const minHeight = Math.min(CHAT_MIN_HEIGHT, availHeight);
    const width = Math.round(clamp(bounds.width, minWidth, availWidth));
    const height = Math.round(clamp(bounds.height, minHeight, availHeight));
    const maxX = Math.max(margin, viewport.width - width - margin);
    const maxY = Math.max(margin, viewport.height - height - margin);
    const x = Math.round(clamp(bounds.x, margin, maxX));
    const y = Math.round(clamp(bounds.y, margin, maxY));
    return { x, y, width, height };
}

/** Shift `origin` by `(dx, dy)` while keeping it inside `viewport`. */
export function moveChatBounds(
    origin: ChatBounds,
    dx: number,
    dy: number,
    viewport: ViewportSize
): ChatBounds {
    return clampChatBounds(
        {
            x: origin.x + dx,
            y: origin.y + dy,
            width: origin.width,
            height: origin.height,
        },
        viewport
    );
}

/**
 * Resize `origin` by dragging `edge` by `(dx, dy)`, keeping the opposite edge
 * anchored, respecting minimum dimensions, and staying inside `viewport`.
 */
export function resizeChatBounds(
    origin: ChatBounds,
    edge: ChatResizeEdge,
    dx: number,
    dy: number,
    viewport: ViewportSize
): ChatBounds {
    const margin = CHAT_VIEWPORT_MARGIN;
    const start = clampChatBounds(origin, viewport);
    const availWidth = Math.max(0, viewport.width - margin * 2);
    const availHeight = Math.max(0, viewport.height - margin * 2);
    const minWidth = Math.min(CHAT_MIN_WIDTH, availWidth);
    const minHeight = Math.min(CHAT_MIN_HEIGHT, availHeight);

    let left = start.x;
    let right = start.x + start.width;
    let top = start.y;
    let bottom = start.y + start.height;

    if (edge.includes('e')) {
        right = Math.round(clamp(right + dx, left + minWidth, viewport.width - margin));
    }
    if (edge.includes('w')) {
        left = Math.round(clamp(left + dx, margin, right - minWidth));
    }
    if (edge.includes('s')) {
        bottom = Math.round(clamp(bottom + dy, top + minHeight, viewport.height - margin));
    }
    if (edge.includes('n')) {
        top = Math.round(clamp(top + dy, margin, bottom - minHeight));
    }

    return {
        x: left,
        y: top,
        width: right - left,
        height: bottom - top,
    };
}

/** Parse persisted chat panel bounds from JSON, or null when missing/corrupt. */
export function parseChatBounds(raw: string | null): ChatBounds | null {
    if (!raw) return null;
    try {
        const parsed: unknown = JSON.parse(raw);
        if (typeof parsed !== 'object' || parsed === null) return null;
        const { x, y, width, height } = parsed as Record<string, unknown>;
        if (
            typeof x !== 'number' ||
            typeof y !== 'number' ||
            typeof width !== 'number' ||
            typeof height !== 'number' ||
            !Number.isFinite(x) ||
            !Number.isFinite(y) ||
            !Number.isFinite(width) ||
            !Number.isFinite(height) ||
            width <= 0 ||
            height <= 0
        ) {
            return null;
        }
        return { x, y, width, height };
    } catch {
        return null;
    }
}

/** The panel position and size last chosen by the reviewer, or null for the default. */
export function loadChatBounds(): ChatBounds | null {
    try {
        return parseChatBounds(localStorage.getItem(BOUNDS_KEY));
    } catch {
        return null;
    }
}

export function saveChatBounds(bounds: ChatBounds): void {
    try {
        localStorage.setItem(
            BOUNDS_KEY,
            JSON.stringify({
                x: Math.round(bounds.x),
                y: Math.round(bounds.y),
                width: Math.round(bounds.width),
                height: Math.round(bounds.height),
            })
        );
    } catch {
        // Private mode or storage off: the panel just forgets its position across reloads.
    }
}
