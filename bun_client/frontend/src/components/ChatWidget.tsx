import {
    useEffect,
    useLayoutEffect,
    useRef,
    useState,
    type ClipboardEvent,
    type DragEvent,
    type KeyboardEvent,
    type PointerEvent as ReactPointerEvent,
} from 'react';
import {
    acceptImages,
    agentOptions,
    anySessionRunning,
    attachedLabel,
    byteSize,
    CHAT_IMAGE_TYPES,
    CHAT_RESIZE_EDGES,
    chatImageUrl,
    chatIsStale,
    clampChatBounds,
    closeDelayMs,
    elapsedLabel,
    fallbackNote,
    fixedModelLabel,
    formatCost,
    hasChatContentBelow,
    imageLabel,
    imageTypeOf,
    isSendKey,
    loadChatBounds,
    modelGroups,
    modelLabel,
    moveChatBounds,
    otherAgents,
    otherModels,
    resizeChatBounds,
    saveChatBounds,
    sessionDetail,
    shouldCloseOnLeave,
    transferHasFiles,
    transferHasText,
    transferImages,
    unavailableModelsNote,
    type AgentOption,
    type ChatBackendInfo,
    type ChatBounds,
    type ChatMessage,
    type ChatModel,
    type ChatResizeEdge,
    type ChatSummary,
    type ForkTarget,
    type PendingImage,
    type ViewportSize,
} from '../chat_utils';
import { useChat, type ChatState } from '../hooks/useChat';
import { isEditableElement, useEscape } from '../hooks/useEscape';
import { useIsMobile } from '../hooks/useMediaQuery';
import GitHubMarkdown from './GitHubMarkdown';

function readViewport(): ViewportSize {
    if (typeof window === 'undefined') return { width: 1400, height: 900 };
    return { width: window.innerWidth, height: window.innerHeight };
}

function applyBoundsToDom(el: HTMLDivElement, bounds: ChatBounds): void {
    el.classList.add('crs-chat-panel--positioned');
    el.style.left = `${bounds.x}px`;
    el.style.top = `${bounds.y}px`;
    el.style.width = `${bounds.width}px`;
    el.style.height = `${bounds.height}px`;
}

interface ChatWidgetProps {
    owner: string;
    repo: string;
    number: number;
    /** Lifts the button above a bar fixed to the bottom of the screen (the mobile review bar). */
    raised?: boolean;
}

/** How long the pointer rests on the button before the panel opens. */
const OPEN_DELAY_MS = 120;

/**
 * The review chat: a small floating button in the bottom-left corner that
 * opens a chat with a local agent about the PR when hovered (or clicked, which
 * also keeps it open). The panel stays open while the reviewer is working in
 * it — focus inside, or a message half written — and closes once the pointer
 * leaves otherwise. The conversation itself lives on the server (useChat).
 *
 * A PR can hold several sessions, each a context of its own: the header names
 * the open one and lists them all, to switch to, rename or delete; New session
 * clears the context and Fork carries the open one into a fresh context. A
 * new session talks to the server's default agent unless the reviewer picks
 * another, and an open one can be carried over to another agent or model (a
 * fork).
 *
 * A message can attach images: pasted into the box (a screenshot, Ctrl+V),
 * dropped on the panel, or picked with the attach button. They wait under
 * the box as thumbnails until the message is sent.
 */
export default function ChatWidget({ owner, repo, number, raised = false }: ChatWidgetProps) {
    const state = useChat({ owner, repo, number });
    const isMobile = useIsMobile();
    const [open, setOpen] = useState(false);
    const [pinned, setPinned] = useState(false);
    const [bounds, setBounds] = useState<ChatBounds | null>(loadChatBounds);
    const [viewport, setViewport] = useState<ViewportSize>(readViewport);
    const [input, setInput] = useState('');
    const [images, setImages] = useState<PendingImage[]>([]);
    const [attachError, setAttachError] = useState<string | null>(null);
    const rootRef = useRef<HTMLDivElement>(null);
    const textareaRef = useRef<HTMLTextAreaElement>(null);
    const hovering = useRef(false);
    const interactingRef = useRef(false);
    const openTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    const closeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);

    const hasBounds = bounds !== null;
    useEffect(() => {
        if (!hasBounds || typeof window === 'undefined') return;
        const onResize = () => setViewport(readViewport());
        onResize();
        window.addEventListener('resize', onResize);
        return () => window.removeEventListener('resize', onResize);
    }, [hasBounds]);

    const panelBounds = !isMobile && bounds ? clampChatBounds(bounds, viewport) : null;

    const clearTimers = () => {
        if (openTimer.current) clearTimeout(openTimer.current);
        if (closeTimer.current) clearTimeout(closeTimer.current);
        openTimer.current = closeTimer.current = null;
    };
    useEffect(() => clearTimers, []);

    // The thumbnails' object URLs go with the widget.
    const imagesRef = useRef(images);
    imagesRef.current = images;
    useEffect(() => () => imagesRef.current.forEach(img => URL.revokeObjectURL(img.url)), []);

    // Read when a close timer fires, so it sees the state as it is then.
    const closeState = useRef({ pinned, input, images: images.length });
    closeState.current = { pinned, input, images: images.length };
    const maybeClose = () => {
        const focusInside = !!rootRef.current?.contains(document.activeElement);
        if (
            !hovering.current &&
            shouldCloseOnLeave({
                ...closeState.current,
                draft: closeState.current.input,
                focusInside,
                interacting: interactingRef.current,
            })
        ) {
            setOpen(false);
        }
    };

    const onPointerEnter = () => {
        hovering.current = true;
        if (closeTimer.current) clearTimeout(closeTimer.current);
        closeTimer.current = null;
        if (!open && !openTimer.current) {
            openTimer.current = setTimeout(() => {
                openTimer.current = null;
                if (hovering.current) setOpen(true);
            }, OPEN_DELAY_MS);
        }
    };
    const onPointerLeave = () => {
        hovering.current = false;
        if (openTimer.current) clearTimeout(openTimer.current);
        openTimer.current = null;
        if (open) {
            if (closeTimer.current) clearTimeout(closeTimer.current);
            closeTimer.current = setTimeout(maybeClose, closeDelayMs(panelBounds !== null));
        }
    };

    const close = () => {
        clearTimers();
        setOpen(false);
        setPinned(false);
    };
    const toggleFromButton = () => {
        clearTimers();
        if (open && pinned) {
            close();
            return;
        }
        setOpen(true);
        setPinned(true);
        // The panel renders on this click; focus once it has.
        setTimeout(() => textareaRef.current?.focus(), 0);
    };

    // Pasted (`pasted`), dropped or picked files join the message being
    // written, the ones the server would refuse left out with a word why.
    // Each is judged by what its bytes say it is when the browser has no word
    // for it, as the server judges it.
    const attach = async (files: File[], pasted: boolean) => {
        const typed = await Promise.all(
            files.map(async file => ({
                file,
                name: file.name,
                size: file.size,
                type: await imageTypeOf(file),
            }))
        );
        const { accepted, error } = acceptImages(imagesRef.current, typed);
        setAttachError(error);
        // The newest error is the one shown: this one, over the server's.
        if (error) state.clearError();
        if (accepted.length === 0) return;
        const added = accepted.map(({ file }) => ({
            id: `${Date.now()}-${Math.random()}`,
            // A browser names a pasted screenshot image.png, which says nothing.
            name: pasted && /^image\.(png|jpe?g|gif|webp)$/i.test(file.name) ? '' : file.name,
            file,
            url: URL.createObjectURL(file),
        }));
        setImages(prev => [...prev, ...added]);
    };
    // ...and the server's, once it comes after one about attaching.
    useEffect(() => {
        if (state.error) setAttachError(null);
    }, [state.error]);
    const removeImage = (id: string) => {
        setAttachError(null);
        setImages(prev =>
            prev.filter(img => {
                if (img.id !== id) return true;
                URL.revokeObjectURL(img.url);
                return false;
            })
        );
    };

    const submit = async () => {
        const text = input;
        const sent = images;
        if (!text.trim() && sent.length === 0) return;
        if (await state.send(text, sent)) {
            setInput('');
            setAttachError(null);
            sent.forEach(img => URL.revokeObjectURL(img.url));
            setImages(prev => prev.filter(img => !sent.includes(img)));
        }
    };

    const running = anySessionRunning(state.chats, state.chat);

    return (
        <div
            ref={rootRef}
            className={`crs-chat${raised ? ' crs-chat--raised' : ''}`}
            onMouseEnter={onPointerEnter}
            onMouseLeave={onPointerLeave}
            onBlur={() => {
                // Focus leaving the panel with the pointer already gone
                // closes it, as the pointer leaving would have.
                setTimeout(maybeClose, 0);
            }}
        >
            {open && (
                <ChatPanel
                    state={state}
                    input={input}
                    onInput={setInput}
                    images={images}
                    onAttach={attach}
                    onRemoveImage={removeImage}
                    attachError={attachError}
                    onSubmit={submit}
                    pinned={pinned}
                    onTogglePin={() => setPinned(p => !p)}
                    onClose={close}
                    textareaRef={textareaRef}
                    bounds={panelBounds}
                    movable={!isMobile}
                    onBoundsCommit={(next, pin) => {
                        setBounds(next);
                        if (pin) setPinned(true);
                        saveChatBounds(next);
                    }}
                    onInteractingChange={active => {
                        interactingRef.current = active;
                    }}
                />
            )}
            <button
                type="button"
                className={`crs-chat-button${open ? ' crs-chat-button--open' : ''}`}
                aria-label="Chat with an agent about this PR"
                aria-expanded={open}
                aria-haspopup="dialog"
                title="Chat about this PR"
                onClick={toggleFromButton}
            >
                <ChatIcon />
                {running && <span className="crs-chat-button-dot" aria-hidden="true" />}
            </button>
        </div>
    );
}

interface ChatPanelProps {
    state: ChatState;
    input: string;
    onInput: (value: string) => void;
    /** The images the message being written attaches. */
    images: PendingImage[];
    /** Files pasted (`pasted`), dropped or picked, to attach. */
    onAttach: (files: File[], pasted: boolean) => void;
    onRemoveImage: (id: string) => void;
    /** Why files weren't attached, when some weren't. */
    attachError: string | null;
    onSubmit: () => void;
    pinned: boolean;
    onTogglePin: () => void;
    onClose: () => void;
    textareaRef: React.RefObject<HTMLTextAreaElement | null>;
    /** Custom position and size in viewport pixels; null uses the default CSS placement. */
    bounds?: ChatBounds | null;
    /** Whether dragging to move and resizing edges are enabled (disabled on mobile). */
    movable?: boolean;
    onBoundsCommit?: (bounds: ChatBounds, pin: boolean) => void;
    onInteractingChange?: (interacting: boolean) => void;
}

/** The chat itself: its header, the conversation, and the box to write in. */
export function ChatPanel({
    state,
    input,
    onInput,
    images,
    onAttach,
    onRemoveImage,
    attachError,
    onSubmit,
    pinned,
    onTogglePin,
    onClose,
    textareaRef,
    bounds = null,
    movable = true,
    onBoundsCommit,
    onInteractingChange,
}: ChatPanelProps) {
    const { chat, backends, chats } = state;
    const running = chat?.status === 'running';
    const selected = state.agent ?? undefined;
    const chatBackend = chat ? backends?.find(b => b.id === chat.backend) : selected;
    const agentName = chatBackend?.name ?? 'the agent';
    const unavailable = !chat && selected && !selected.available ? selected : null;
    const noBackends = backends !== null && !selected;

    // While the agent works, tick once a second for the elapsed time.
    const [now, setNow] = useState(() => Date.now());
    useEffect(() => {
        if (!running) return;
        const timer = setInterval(() => setNow(Date.now()), 1000);
        return () => clearInterval(timer);
    }, [running]);

    const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
        if (isSendKey(e)) {
            e.preventDefault();
            if (!running) onSubmit();
        }
    };

    const cost = chat ? formatCost(chat.cost_usd) : null;
    const chatMeta = chat
        ? [agentName, modelLabel(chatBackend, chat.model), cost].filter(Boolean).join(' · ')
        : '';
    const disabled = !!unavailable || noBackends || backends === null;

    // Images come pasted into the box, dropped anywhere on the panel, or
    // picked with the attach button.
    const fileInputRef = useRef<HTMLInputElement>(null);
    const [dropping, setDropping] = useState(false);
    const onPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
        const files = transferImages(e.clipboardData);
        if (files.length === 0 || disabled) return;
        // Copied with text too (an image on a web page), the text pastes as usual.
        if (!transferHasText(e.clipboardData)) e.preventDefault();
        onAttach(files, true);
    };
    const onDragOver = (e: DragEvent<HTMLDivElement>) => {
        if (disabled || !transferHasFiles(e.dataTransfer)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'copy';
        setDropping(true);
    };
    const onDragLeave = (e: DragEvent<HTMLDivElement>) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropping(false);
    };
    const onDrop = (e: DragEvent<HTMLDivElement>) => {
        setDropping(false);
        if (disabled || !transferHasFiles(e.dataTransfer)) return;
        e.preventDefault();
        const files = Array.from(e.dataTransfer.files);
        if (files.length > 0) onAttach(files, false);
        textareaRef.current?.focus();
    };
    const canSend = !disabled && !state.sending && (!!input.trim() || images.length > 0);

    // The list of the PR's sessions, shown in place of the conversation.
    const [listOpen, setListOpen] = useState(false);
    const panelRef = useRef<HTMLDivElement>(null);

    // Dragging the header moves the panel; dragging any edge or corner resizes it.
    // In-progress bounds are applied directly to the panel DOM node via rAF so
    // dragging a long Markdown conversation never triggers React re-renders per
    // pointer event; React state and localStorage update once when the gesture ends.
    const [dragMode, setDragMode] = useState<'move' | ChatResizeEdge | null>(null);
    const liveBoundsRef = useRef<ChatBounds | null>(null);
    const cleanupDragRef = useRef<(() => void) | null>(null);
    useEffect(() => () => cleanupDragRef.current?.(), []);
    useLayoutEffect(() => {
        if (liveBoundsRef.current && panelRef.current) {
            applyBoundsToDom(panelRef.current, liveBoundsRef.current);
        }
    });

    const beginInteraction = (
        e: ReactPointerEvent<HTMLDivElement>,
        mode: 'move' | ChatResizeEdge
    ) => {
        if (!movable || e.button !== 0 || !panelRef.current) return;
        if (
            mode === 'move' &&
            e.target instanceof Element &&
            e.target.closest('button, input, select, textarea, a')
        ) {
            return;
        }
        e.preventDefault();
        cleanupDragRef.current?.();

        const panel = panelRef.current;
        const rect = panel.getBoundingClientRect();
        const origin: ChatBounds = {
            x: rect.left,
            y: rect.top,
            width: rect.width,
            height: rect.height,
        };
        const startX = e.clientX;
        const startY = e.clientY;
        const handle = e.currentTarget;
        const pointerId = e.pointerId;
        try {
            handle.setPointerCapture(pointerId);
        } catch {
            // Synthetic events in tests may not have an active pointer to capture.
        }

        let moved = false;
        let latest: ChatBounds | null = null;
        let frameId: number | null = null;
        setDragMode(mode);
        onInteractingChange?.(true);

        const onPointerMove = (ev: PointerEvent) => {
            const dx = ev.clientX - startX;
            const dy = ev.clientY - startY;
            if (!moved) {
                const threshold = mode === 'move' ? 3 : 1;
                if (Math.abs(dx) < threshold && Math.abs(dy) < threshold) return;
                moved = true;
            }
            const vp = readViewport();
            latest =
                mode === 'move'
                    ? moveChatBounds(origin, dx, dy, vp)
                    : resizeChatBounds(origin, mode, dx, dy, vp);
            liveBoundsRef.current = latest;
            if (frameId === null) {
                frameId = requestAnimationFrame(() => {
                    frameId = null;
                    if (liveBoundsRef.current && panelRef.current) {
                        applyBoundsToDom(panelRef.current, liveBoundsRef.current);
                    }
                });
            }
        };

        const finish = (commit: boolean) => {
            window.removeEventListener('pointermove', onPointerMove);
            window.removeEventListener('pointerup', onPointerUp);
            window.removeEventListener('pointercancel', onPointerCancel);
            cleanupDragRef.current = null;
            if (frameId !== null) {
                cancelAnimationFrame(frameId);
                frameId = null;
            }
            liveBoundsRef.current = null;
            try {
                if (handle.hasPointerCapture?.(pointerId)) {
                    handle.releasePointerCapture(pointerId);
                }
            } catch {
                // Ignore if already detached or released.
            }
            if (latest) {
                if (commit && panelRef.current) {
                    applyBoundsToDom(panelRef.current, latest);
                }
                onBoundsCommit?.(latest, commit);
            }
            if (commit) {
                setDragMode(null);
            }
            onInteractingChange?.(false);
        };

        const onPointerUp = () => finish(true);
        const onPointerCancel = () => finish(true);

        cleanupDragRef.current = () => finish(false);
        window.addEventListener('pointermove', onPointerMove);
        window.addEventListener('pointerup', onPointerUp);
        window.addEventListener('pointercancel', onPointerCancel);
    };

    // Pressing Escape while the chat is open hides it (closing the session
    // list first when it is open) without stopping a running session. Uses the
    // shared LIFO Escape stack so modals/overlays opened above a pinned chat
    // take Escape first, and declines Escape when focus is in an editable
    // control or another dialog outside the chat.
    useEscape(e => {
        const target = e.target instanceof Element ? e.target : null;
        const insideChat = !!target && !!panelRef.current?.contains(target);
        if (
            target &&
            !insideChat &&
            (isEditableElement(target) || !!target.closest('[role="dialog"]'))
        ) {
            return false;
        }
        if (listOpen) {
            setListOpen(false);
        } else {
            onClose();
        }
    });
    const newSession = () => {
        setListOpen(false);
        state.newChat();
        textareaRef.current?.focus();
    };
    const fork = async (to?: ForkTarget) => {
        setListOpen(false);
        if (await state.forkChat(to)) textareaRef.current?.focus();
    };
    const canFork = !!chat && !running && !state.sending;

    const panelClass =
        'crs-chat-panel' +
        (dropping ? ' crs-chat-panel--dropping' : '') +
        (bounds ? ' crs-chat-panel--positioned' : '') +
        (dragMode ? ' crs-chat-panel--interacting' : '');

    return (
        <div
            ref={panelRef}
            className={panelClass}
            style={
                bounds
                    ? {
                          left: `${bounds.x}px`,
                          top: `${bounds.y}px`,
                          width: `${bounds.width}px`,
                          height: `${bounds.height}px`,
                      }
                    : undefined
            }
            role="dialog"
            aria-label="Review chat"
            onDragOver={onDragOver}
            onDragLeave={onDragLeave}
            onDrop={onDrop}
        >
            {movable &&
                CHAT_RESIZE_EDGES.map(edge => (
                    <div
                        key={edge}
                        className={`crs-chat-resize crs-chat-resize--${edge}${dragMode === edge ? ' crs-chat-resize--active' : ''}`}
                        data-resize-edge={edge}
                        aria-hidden="true"
                        onPointerDown={e => beginInteraction(e, edge)}
                    />
                ))}
            {dropping && (
                <div className="crs-chat-drop" aria-hidden="true">
                    Drop images to attach them
                </div>
            )}
            <div
                className={`crs-chat-header${movable ? ' crs-chat-header--movable' : ''}${dragMode === 'move' ? ' crs-chat-header--dragging' : ''}`}
                onPointerDown={movable ? e => beginInteraction(e, 'move') : undefined}
            >
                <span className="crs-chat-title">Chat</span>
                <button
                    type="button"
                    className={`crs-chat-sessions-toggle${listOpen ? ' crs-chat-sessions-toggle--open' : ''}`}
                    aria-label={`Sessions: ${chat ? chat.title || 'Untitled session' : 'New session'}`}
                    aria-expanded={listOpen}
                    title="The PR's sessions: switch to one, rename or delete it"
                    onClick={() => setListOpen(o => !o)}
                >
                    <span className="crs-chat-sessions-current">
                        {chat ? chat.title || 'Untitled session' : 'New session'}
                    </span>
                    {chats.length > 0 && (
                        <span className="crs-chat-sessions-count">{chats.length}</span>
                    )}
                    <span aria-hidden="true">▾</span>
                </button>
                <span className="crs-chat-header-spacer" />
                <button
                    type="button"
                    className="crs-chat-text-button"
                    title="Clear the context: start a new session, the agent getting the PR's latest diff. This one stays under Sessions."
                    aria-label="New session"
                    disabled={!chat}
                    onClick={newSession}
                >
                    + New<span className="crs-chat-wide-only"> session</span>
                </button>
                <button
                    type="button"
                    className="crs-chat-text-button"
                    title="Continue in a new session: the agent starts afresh with this conversation and the PR's latest diff. This one stays under Sessions."
                    aria-label="Fork session"
                    disabled={!canFork}
                    onClick={() => void fork()}
                >
                    Fork
                </button>
                <button
                    type="button"
                    className={`crs-chat-icon-button${pinned ? ' crs-chat-icon-button--on' : ''}`}
                    title={pinned ? 'Unpin: close when the pointer leaves' : 'Keep open'}
                    aria-label={pinned ? 'Unpin chat' : 'Pin chat open'}
                    aria-pressed={pinned}
                    onClick={onTogglePin}
                >
                    📌
                </button>
                <button
                    type="button"
                    className="crs-chat-icon-button"
                    title="Close"
                    aria-label="Close chat"
                    onClick={onClose}
                >
                    ×
                </button>
            </div>

            {listOpen ? (
                <SessionList
                    state={state}
                    onOpen={id => {
                        setListOpen(false);
                        if (id !== chat?.id) state.openChat(id);
                    }}
                    onNew={newSession}
                    onClose={() => setListOpen(false)}
                />
            ) : (
                <>
                    {chat ? (
                        <div className="crs-chat-meta">
                            <span className="crs-chat-meta-text" title={chatMeta}>
                                {chatMeta}
                            </span>
                            <span className="crs-chat-meta-actions">
                                <ContinueWith
                                    state={state}
                                    disabled={!canFork}
                                    onPick={to => void fork(to)}
                                />
                                <button
                                    type="button"
                                    className="crs-chat-link-button crs-chat-link-button--danger"
                                    title="Delete this session"
                                    onClick={() => {
                                        if (window.confirm('Delete this session?'))
                                            state.deleteChat(chat.id);
                                    }}
                                >
                                    Delete
                                </button>
                            </span>
                        </div>
                    ) : (
                        <AgentLine state={state} />
                    )}
                    <Conversation
                        state={state}
                        agentName={agentName}
                        selected={selected}
                        unavailable={unavailable}
                        noBackends={noBackends}
                        now={now}
                        canFork={canFork}
                        onFork={() => void fork()}
                        onNew={newSession}
                    />
                </>
            )}

            {(state.error || attachError) && (
                <div className="crs-chat-error" role="alert">
                    {state.error || attachError}
                </div>
            )}

            <form
                className="crs-chat-compose"
                onSubmit={e => {
                    e.preventDefault();
                    if (!running) onSubmit();
                }}
            >
                {images.length > 0 && (
                    <ul className="crs-chat-pending" aria-label="Images to send">
                        {images.map((img, i) => {
                            const label = imageLabel(img, i);
                            return (
                                <li key={img.id} className="crs-chat-pending-image">
                                    <img
                                        src={img.url}
                                        alt={label}
                                        title={`${label} · ${byteSize(img.file.size)}`}
                                    />
                                    <button
                                        type="button"
                                        className="crs-chat-pending-remove"
                                        aria-label={`Remove ${label}`}
                                        title="Remove"
                                        onClick={() => onRemoveImage(img.id)}
                                    >
                                        ×
                                    </button>
                                </li>
                            );
                        })}
                    </ul>
                )}
                <div className="crs-chat-compose-row">
                    <button
                        type="button"
                        className="crs-chat-attach"
                        aria-label="Attach images"
                        title="Attach images: pick them, or paste (Ctrl+V) or drop them here"
                        disabled={disabled}
                        onClick={() => fileInputRef.current?.click()}
                    >
                        <ImageIcon />
                    </button>
                    <input
                        ref={fileInputRef}
                        className="crs-chat-file-input"
                        type="file"
                        accept={CHAT_IMAGE_TYPES.join(',')}
                        multiple
                        hidden
                        aria-hidden="true"
                        tabIndex={-1}
                        onChange={e => {
                            const files = Array.from(e.target.files ?? []);
                            // So picking the same file again still counts.
                            e.target.value = '';
                            if (files.length > 0) onAttach(files, false);
                            textareaRef.current?.focus();
                        }}
                    />
                    <textarea
                        ref={textareaRef}
                        className="crs-chat-input"
                        aria-label="Message"
                        placeholder={
                            chat ? 'Reply… (Enter to send)' : 'Ask about this PR… (Enter to send)'
                        }
                        rows={2}
                        value={input}
                        disabled={disabled}
                        onChange={e => onInput(e.target.value)}
                        onKeyDown={onKeyDown}
                        onPaste={onPaste}
                    />
                    {running ? (
                        <button
                            type="button"
                            className="crs-chat-send crs-chat-send--stop"
                            onClick={state.stop}
                        >
                            Stop
                        </button>
                    ) : (
                        <button type="submit" className="crs-chat-send" disabled={!canSend}>
                            {state.sending ? '…' : 'Send'}
                        </button>
                    )}
                </div>
            </form>
        </div>
    );
}

interface ConversationProps {
    state: ChatState;
    agentName: string;
    selected: ChatBackendInfo | undefined;
    unavailable: ChatBackendInfo | null | undefined;
    noBackends: boolean;
    now: number;
    canFork: boolean;
    onFork: () => void;
    onNew: () => void;
}

/** The open session's messages, or what a new one says before it starts. */
function Conversation({
    state,
    agentName,
    selected,
    unavailable,
    noBackends,
    now,
    canFork,
    onFork,
    onNew,
}: ConversationProps) {
    const { chat } = state;
    const running = chat?.status === 'running';
    const fallback = fallbackNote(state.backends, selected ?? null, state.defaultAgent);

    // Follow the conversation as it grows, unless the reviewer scrolled up to read.
    const listRef = useRef<HTMLDivElement>(null);
    const stick = useRef(true);
    const prevChatId = useRef(chat?.id);
    const [showScrollDown, setShowScrollDown] = useState(false);

    const syncScroll = (el: HTMLDivElement) => {
        if (stick.current) {
            el.scrollTop = el.scrollHeight;
            setShowScrollDown(false);
        } else {
            setShowScrollDown(hasChatContentBelow(el));
        }
    };

    useLayoutEffect(() => {
        if (prevChatId.current !== chat?.id) {
            prevChatId.current = chat?.id;
            stick.current = true;
        }
        const el = listRef.current;
        if (el) syncScroll(el);
    }, [chat?.id, chat?.messages, chat?.draft, running]);

    useEffect(() => {
        const el = listRef.current;
        if (!el || typeof ResizeObserver === 'undefined') return;
        const ro = new ResizeObserver(() => syncScroll(el));
        ro.observe(el);
        return () => ro.disconnect();
    }, []);

    const scrollToBottom = () => {
        const el = listRef.current;
        if (!el) return;
        stick.current = true;
        el.scrollTop = el.scrollHeight;
        setShowScrollDown(false);
    };

    return (
        <div className="crs-chat-messages-wrap">
            <div
                className="crs-chat-messages"
                ref={listRef}
                onScroll={e => {
                    const below = hasChatContentBelow(e.currentTarget);
                    stick.current = !below;
                    setShowScrollDown(below);
                }}
                onLoadCapture={() => {
                    const el = listRef.current;
                    if (el) syncScroll(el);
                }}
                aria-live="polite"
            >
                {chat && chatIsStale(chat) && (
                    <div className="crs-chat-banner">
                        The PR has new commits since this session attached its diff.{' '}
                        {canFork ? (
                            <>
                                <button
                                    type="button"
                                    className="crs-chat-inline-button"
                                    onClick={onFork}
                                >
                                    Fork it
                                </button>{' '}
                                to carry this conversation to the latest diff, or{' '}
                            </>
                        ) : (
                            'Fork it once the agent is done, or '
                        )}
                        <button type="button" className="crs-chat-inline-button" onClick={onNew}>
                            start a new session
                        </button>
                        .
                    </div>
                )}
                {!chat && (
                    <div className="crs-chat-empty">
                        {noBackends ? (
                            'The server offers no chat agents.'
                        ) : unavailable ? (
                            <>
                                <strong>{unavailable.name} isn't available.</strong>{' '}
                                {unavailable.reason}
                            </>
                        ) : selected?.builtin ? (
                            <>
                                Ask {selected.name} about this PR. Your first message goes with the
                                PR's description and diff. It can read the repository, the PR's
                                plugins and AI features, run a plugin, and add pending comments for
                                you to submit, but not change the code or post to GitHub.
                            </>
                        ) : (
                            <>
                                Ask {selected?.name ?? 'an agent'} about this PR. Your first message
                                goes with the PR's description and diff, and it can read the
                                repository, but not change anything.
                                {fallback && (
                                    <div className="crs-chat-fallback-note">{fallback}</div>
                                )}
                            </>
                        )}
                    </div>
                )}
                {chat?.messages.map(m => (
                    <MessageView key={m.id} message={m} chatId={chat.id} />
                ))}
                {running &&
                    (chat?.draft ? (
                        <div className="crs-chat-message crs-chat-message--assistant crs-chat-message--streaming">
                            <div className="markdown-content">
                                <GitHubMarkdown>{chat.draft}</GitHubMarkdown>
                            </div>
                        </div>
                    ) : (
                        <div className="crs-chat-thinking">
                            <span className="crs-chat-spinner" aria-hidden="true" />
                            {agentName} is working… {elapsedLabel(chat?.started_at, now)}
                        </div>
                    ))}
            </div>
            {showScrollDown && (
                <button
                    type="button"
                    className="crs-chat-scroll-bottom"
                    aria-label="Scroll to bottom"
                    title="Scroll to bottom"
                    onClick={scrollToBottom}
                >
                    <ScrollDownIcon />
                </button>
            )}
        </div>
    );
}

interface SessionListProps {
    state: ChatState;
    onOpen: (id: string) => void;
    onNew: () => void;
    onClose: () => void;
}

/**
 * The PR's sessions, the most recently active first: a new one to start, and
 * each to open, rename or delete. Escape closes the list, not the panel.
 */
export function SessionList({ state, onOpen, onNew, onClose }: SessionListProps) {
    const { chats, chat, backends } = state;
    const now = Date.now();
    return (
        <div
            className="crs-chat-sessions"
            role="region"
            aria-label="Sessions on this PR"
            onKeyDown={e => {
                if (e.key === 'Escape') {
                    e.stopPropagation();
                    onClose();
                }
            }}
        >
            <button
                type="button"
                className={`crs-chat-session-open crs-chat-session-new${chat ? '' : ' crs-chat-session-open--current'}`}
                onClick={onNew}
            >
                <span className="crs-chat-session-title">+ New session</span>
                <span className="crs-chat-session-preview">
                    A fresh context: the agent starts over with the PR's latest diff. The sessions
                    below stay, to come back to.
                </span>
            </button>
            {chats.length === 0 ? (
                <div className="crs-chat-empty">No sessions on this PR yet.</div>
            ) : (
                <ul className="crs-chat-session-list">
                    {chats.map(c => (
                        <SessionRow
                            key={c.id}
                            session={c}
                            current={c.id === chat?.id}
                            detail={sessionDetail(c, backends, now)}
                            onOpen={() => onOpen(c.id)}
                            onRename={title => state.renameChat(c.id, title)}
                            onDelete={() => state.deleteChat(c.id)}
                        />
                    ))}
                </ul>
            )}
        </div>
    );
}

interface SessionRowProps {
    session: ChatSummary;
    current: boolean;
    detail: string;
    onOpen: () => void;
    onRename: (title: string) => Promise<boolean>;
    onDelete: () => void;
}

function SessionRow({ session, current, detail, onOpen, onRename, onDelete }: SessionRowProps) {
    const [editing, setEditing] = useState(false);
    const title = session.title || 'Untitled session';
    const save = async (value: string) => {
        setEditing(false);
        const next = value.trim();
        if (next && next !== session.title) await onRename(next);
    };
    return (
        <li className={`crs-chat-session${current ? ' crs-chat-session--current' : ''}`}>
            {editing ? (
                <input
                    className="crs-chat-rename"
                    aria-label="Session title"
                    defaultValue={session.title}
                    autoFocus
                    onFocus={e => e.currentTarget.select()}
                    onKeyDown={e => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            void save(e.currentTarget.value);
                        } else if (e.key === 'Escape') {
                            e.stopPropagation();
                            setEditing(false);
                        }
                    }}
                    onBlur={e => void save(e.currentTarget.value)}
                />
            ) : (
                <button
                    type="button"
                    className={`crs-chat-session-open${current ? ' crs-chat-session-open--current' : ''}`}
                    aria-current={current ? 'true' : undefined}
                    onClick={onOpen}
                >
                    <span className="crs-chat-session-title">
                        {session.status === 'running' && (
                            <span
                                className="crs-chat-session-dot"
                                title="The agent is answering"
                                aria-label="answering"
                            />
                        )}
                        <span className="crs-chat-session-name">{title}</span>
                        {session.forked_from && <span className="crs-chat-session-tag">fork</span>}
                    </span>
                    <span className="crs-chat-session-detail">{detail}</span>
                    {session.preview && (
                        <span className="crs-chat-session-preview">{session.preview}</span>
                    )}
                </button>
            )}
            <span className="crs-chat-session-actions">
                <button
                    type="button"
                    className="crs-chat-link-button"
                    aria-label={`Rename ${title}`}
                    onClick={() => setEditing(true)}
                >
                    Rename
                </button>
                <button
                    type="button"
                    className="crs-chat-link-button crs-chat-link-button--danger"
                    aria-label={`Delete ${title}`}
                    onClick={() => {
                        if (window.confirm(`Delete the session "${title}"?`)) onDelete();
                    }}
                >
                    Delete
                </button>
            </span>
        </li>
    );
}

/**
 * The agent a new chat talks to — the server config's default until the
 * reviewer picks another, when it has more than one — and the model it asks
 * for: a picker when the agent offers more than its default (under their
 * providers when they are on more than one), else the configured model's name
 * when the agent names it (as the built-in agent does).
 */
function AgentLine({ state }: { state: ChatState }) {
    const agent: ChatBackendInfo | null = state.agent;
    if (!agent) return null;
    const backends = state.backends ?? [];
    const options = agentOptions({ backends, agent: state.defaultAgent });
    // A default the server names but doesn't list stays the one shown, so the
    // panel can say why it can't run, with the others to pick instead.
    if (!backends.some(b => b.id === agent.id)) {
        options.unshift({
            id: agent.id,
            label: `${agent.name} (unavailable)`,
            available: false,
            builtin: false,
        });
    }
    // The built-in agent is the one to use; the rest are fallbacks.
    const grouped = options.some(o => o.builtin) && options.some(o => !o.builtin);
    const fixedModel = fixedModelLabel(agent);
    const models = modelGroups(agent.models);
    return (
        <div className="crs-chat-picker">
            {options.length > 1 ? (
                <label>
                    <span>Agent</span>
                    <select
                        className="crs-chat-select"
                        aria-label="Agent"
                        title="The agent this session talks to; the server's config names the default"
                        value={agent.id}
                        onChange={e => state.selectAgent(e.target.value)}
                    >
                        {grouped ? (
                            <>
                                <optgroup label="Recommended">
                                    {options.filter(o => o.builtin).map(agentOption)}
                                </optgroup>
                                <optgroup label="Fallbacks: agents on this machine">
                                    {options.filter(o => !o.builtin).map(agentOption)}
                                </optgroup>
                            </>
                        ) : (
                            options.map(agentOption)
                        )}
                    </select>
                </label>
            ) : (
                <span className="crs-chat-agent" title="The server's config names the chat agent">
                    {agent.name}
                </span>
            )}
            {agent.models.length > 1 ? (
                <label>
                    <span>Model</span>
                    <select
                        className="crs-chat-select"
                        aria-label="Model"
                        title={unavailableModelsNote(agent.models) || undefined}
                        value={state.model}
                        disabled={!agent.available}
                        onChange={e => state.selectModel(e.target.value)}
                    >
                        {models.top.map(modelOption)}
                        {models.groups.map(g => (
                            <optgroup key={g.provider} label={g.provider}>
                                {g.models.map(modelOption)}
                            </optgroup>
                        ))}
                    </select>
                </label>
            ) : (
                fixedModel && (
                    <span className="crs-chat-model" title={`Configured model: ${fixedModel}`}>
                        <span className="crs-chat-model-label">Model</span>
                        <span className="crs-chat-model-name">{fixedModel}</span>
                    </span>
                )
            )}
        </div>
    );
}

function agentOption(o: AgentOption) {
    return (
        <option key={o.id} value={o.id}>
            {o.label}
        </option>
    );
}

/** A model as a picker offers it: one that can't run is listed, but can't be picked. */
function modelOption(m: ChatModel) {
    return (
        <option key={m.id} value={m.id} disabled={!!m.unavailable} title={m.unavailable}>
            {m.name}
            {m.unavailable ? ' (unavailable)' : ''}
        </option>
    );
}

interface ContinueWithProps {
    state: ChatState;
    disabled: boolean;
    onPick: (to: ForkTarget) => void;
}

/**
 * Carries the open session over to another of its agent's models, or to
 * another agent: picking one forks the session to it, the agent getting the
 * conversation so far with the next message. Nothing shows when there is no
 * other that can run.
 */
function ContinueWith({ state, disabled, onPick }: ContinueWithProps) {
    const { chat } = state;
    if (!chat) return null;
    const models = otherModels(
        state.backends?.find(b => b.id === chat.backend),
        chat.model
    ).map(m => ({ to: { agent: chat.backend, model: m.id }, label: m.name }));
    const agents = otherAgents(state.backends, chat.backend).map(b => ({
        to: { agent: b.id },
        label: b.name + (b.builtin ? ' (recommended)' : ''),
    }));
    // An option's value is its place here.
    const choices: { to: ForkTarget; label: string }[] = [...models, ...agents];
    if (choices.length === 0) return null;
    const option = (label: string, i: number) => (
        <option key={i} value={String(i)}>
            {label}
        </option>
    );
    const agentChoices = agents.map((a, i) => option(a.label, models.length + i));
    return (
        <select
            className="crs-chat-select crs-chat-continue"
            aria-label="Continue with another model or agent"
            title="Continue in a new session with another model or agent: it gets this conversation and the PR's latest diff. This one stays under Sessions."
            value=""
            disabled={disabled}
            onChange={e => {
                const choice = e.target.value && choices[Number(e.target.value)];
                if (choice) onPick(choice.to);
            }}
        >
            <option value="" disabled>
                Continue with…
            </option>
            {models.length > 0 ? (
                <>
                    <optgroup label="Another model">
                        {models.map((m, i) => option(m.label, i))}
                    </optgroup>
                    {agentChoices.length > 0 && (
                        <optgroup label="Another agent">{agentChoices}</optgroup>
                    )}
                </>
            ) : (
                agentChoices
            )}
        </select>
    );
}

function MessageView({ message, chatId }: { message: ChatMessage; chatId: string }) {
    switch (message.role) {
        case 'user': {
            const attached = attachedLabel(message);
            const images = message.images ?? [];
            return (
                <div className="crs-chat-message crs-chat-message--user">
                    {message.content && <div className="crs-chat-user-text">{message.content}</div>}
                    {images.length > 0 && (
                        <div className="crs-chat-images">
                            {images.map((img, i) => {
                                const url = chatImageUrl(chatId, img.file);
                                const label = imageLabel(img, i);
                                return (
                                    <a
                                        key={`${img.file}-${i}`}
                                        className="crs-chat-image"
                                        href={url}
                                        target="_blank"
                                        rel="noreferrer"
                                        title={`${label} · ${byteSize(img.size)}`}
                                    >
                                        <img src={url} alt={label} loading="lazy" />
                                    </a>
                                );
                            })}
                        </div>
                    )}
                    {attached && <div className="crs-chat-attached">📎 {attached}</div>}
                </div>
            );
        }
        case 'assistant':
            return (
                <div className="crs-chat-message crs-chat-message--assistant">
                    <div className="markdown-content">
                        <GitHubMarkdown>{message.content}</GitHubMarkdown>
                    </div>
                </div>
            );
        case 'tool': {
            const status = message.tool_status ?? 'done';
            const mark = status === 'running' ? '…' : status === 'error' ? '✗' : '✓';
            return (
                <div className={`crs-chat-tool crs-chat-tool--${status}`}>
                    <span className="crs-chat-tool-mark" aria-label={status}>
                        {mark}
                    </span>
                    <span className="crs-chat-tool-name">{message.tool}</span>
                    {message.content && (
                        <span className="crs-chat-tool-detail">{message.content}</span>
                    )}
                </div>
            );
        }
        case 'error':
            return (
                <div className="crs-chat-message crs-chat-message--error">{message.content}</div>
            );
        default:
            return <div className="crs-chat-notice">{message.content}</div>;
    }
}

function ScrollDownIcon() {
    return (
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
                d="M12 5v14m0 0-6-6m6 6 6-6"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
            />
        </svg>
    );
}

function ImageIcon() {
    return (
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <rect
                x="3.5"
                y="4.5"
                width="17"
                height="15"
                rx="2.5"
                stroke="currentColor"
                strokeWidth="1.8"
            />
            <circle cx="9" cy="10" r="1.7" fill="currentColor" />
            <path
                d="m5 18 4.5-4.5 3 3 2.5-2.5L20 19"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinejoin="round"
            />
        </svg>
    );
}

function ChatIcon() {
    return (
        <svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
                d="M4 5.5A2.5 2.5 0 0 1 6.5 3h11A2.5 2.5 0 0 1 20 5.5v8a2.5 2.5 0 0 1-2.5 2.5H10l-4.2 3.6c-.5.4-1.3.1-1.3-.6V16A2.5 2.5 0 0 1 4 13.5v-8Z"
                stroke="currentColor"
                strokeWidth="1.8"
                strokeLinejoin="round"
            />
            <circle cx="8.5" cy="9.5" r="1.1" fill="currentColor" />
            <circle cx="12" cy="9.5" r="1.1" fill="currentColor" />
            <circle cx="15.5" cy="9.5" r="1.1" fill="currentColor" />
        </svg>
    );
}
