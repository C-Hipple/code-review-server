import { useCallback, useEffect, useRef, useState } from 'react';
import {
    deleteChat as deleteChatRpc,
    forkChat as forkChatRpc,
    getChat,
    listChatBackends,
    listChats,
    renameChat as renameChatRpc,
    rpcErrorMessage,
    sendChatMessage,
    startChat,
    stopChat,
} from '../api';
import {
    agentBackend,
    CHAT_CHANGED_EVENT,
    encodeImages,
    findAgent,
    loadChatModel,
    parseChatChanged,
    pickModel,
    saveChatModel,
    type Chat,
    type ChatAgents,
    type ChatBackendInfo,
    type ChatSummary,
    type PendingImage,
} from '../chat_utils';
import { isChangeFor, serverEvents, type ServerEvents } from '../server_events';
import { useServerChanges } from './useServerChanges';

interface UseChatOptions {
    owner: string;
    repo: string;
    number: number;
    events?: ServerEvents;
}

export interface ChatState {
    /** Null until the server has said which agents it has. */
    backends: ChatBackendInfo[] | null;
    /** The ID of the server's default agent ([Chat] Agent); empty until known. */
    defaultAgent: string;
    /**
     * The agent the next new chat talks to: the server's default until the
     * reviewer picks another; null until known.
     */
    agent: ChatBackendInfo | null;
    /** Picks the agent the next new chat talks to, with the model last chosen for it. */
    selectAgent: (id: string) => void;
    /** The model the next new chat asks for. */
    model: string;
    selectModel: (id: string) => void;
    /** The PR's chats (sessions), the most recently active first. */
    chats: ChatSummary[];
    /** The chat on screen; null for a new one not yet started. */
    chat: Chat | null;
    /** A request failed, or the server refused a message. */
    error: string | null;
    /** Clears `error`, for a newer one of the page's own to show in its place. */
    clearError: () => void;
    /** A message is on its way to the server. */
    sending: boolean;
    /**
     * Sends a message, with the images it attaches: starts a chat when none is
     * open, else continues it. Resolves true once the server took it.
     */
    send: (message: string, images?: PendingImage[]) => Promise<boolean>;
    stop: () => void;
    /** Leaves the open chat for a new one: a fresh context. The old one stays in `chats`. */
    newChat: () => void;
    openChat: (id: string) => void;
    /**
     * Forks the open chat into a new session carrying its messages, and opens
     * it; the agent starts afresh with the next message. With `agentId`, the
     * fork talks to that agent (which new chats then talk to too): how a
     * conversation moves to another. Resolves true once the server made it.
     */
    forkChat: (agentId?: string) => Promise<boolean>;
    /** Retitles a chat. Resolves true once the server took the title. */
    renameChat: (id: string, title: string) => Promise<boolean>;
    deleteChat: (id: string) => void;
}

/**
 * The review chat for a PR. A PR holds any number of chats — sessions, each a
 * context of its own — and the reviewer switches between them, starts a new
 * one or forks the open one. Opening the PR lists its chats and reopens the
 * most recent; the chat is read again whenever the server says it changed —
 * a message landing, the reply growing, a turn ending — so an answer streams
 * in without polling.
 */
export function useChat({ owner, repo, number, events = serverEvents }: UseChatOptions): ChatState {
    const [agents, setAgents] = useState<ChatAgents | null>(null);
    const [agent, setAgent] = useState<ChatBackendInfo | null>(null);
    const [model, setModel] = useState('');
    const [chats, setChats] = useState<ChatSummary[]>([]);
    const [chat, setChat] = useState<Chat | null>(null);
    const [error, setError] = useState<string | null>(null);
    const [sending, setSending] = useState(false);
    const prKey = `${owner}/${repo}#${number}`;

    // The open chat's ID, read by the change handler and by replies landing
    // after the reviewer switched chats.
    const chatIdRef = useRef<string | null>(null);
    // Reads overlap while a reply streams in, and can come back out of order:
    // each takes a ticket, and only one newer than the last shown is shown.
    const lastTicket = useRef(0);
    const lastShown = useRef(0);
    const show = (ticket: number, next: Chat | null) => {
        if (ticket <= lastShown.current) return;
        if (next && next.id !== chatIdRef.current) return;
        lastShown.current = ticket;
        setChat(next);
    };
    const prKeyRef = useRef(prKey);

    const refreshList = useCallback(async () => {
        const key = prKey;
        const list = await listChats({ Owner: owner, Repo: repo, Number: number });
        if (prKeyRef.current === key) setChats(list);
        return list;
    }, [owner, repo, number, prKey]);

    const load = useCallback(async (id: string) => {
        const ticket = ++lastTicket.current;
        const next = await getChat(id);
        show(ticket, next);
    }, []);

    useEffect(() => {
        prKeyRef.current = prKey;
        chatIdRef.current = null;
        setChat(null);
        setChats([]);
        setError(null);
        let cancelled = false;
        (async () => {
            try {
                const [found, list] = await Promise.all([
                    listChatBackends(),
                    listChats({ Owner: owner, Repo: repo, Number: number }),
                ]);
                if (cancelled) return;
                setAgents(found);
                // The server's default; a pick made on another PR doesn't carry over.
                const picked = agentBackend(found);
                setAgent(picked);
                setModel(pickModel(picked, picked ? loadChatModel(picked.id) : null));
                setChats(list);
                if (list.length > 0) {
                    chatIdRef.current = list[0].id;
                    await load(list[0].id);
                }
            } catch (e) {
                if (!cancelled) {
                    setAgents(prev => prev ?? { backends: [], agent: '' });
                    setError(rpcErrorMessage(e));
                }
            }
        })();
        return () => {
            cancelled = true;
        };
    }, [owner, repo, number]);

    useServerChanges(
        CHAT_CHANGED_EVENT,
        data => {
            const change = parseChatChanged(data);
            return !!change && isChangeFor(change, { owner, repo, number });
        },
        async () => {
            const id = chatIdRef.current;
            const list = await refreshList();
            if (!id) return;
            if (!list.some(c => c.id === id)) {
                // Deleted elsewhere.
                chatIdRef.current = null;
                setChat(null);
                return;
            }
            await load(id);
        },
        { key: prKey, events }
    );

    const send = async (message: string, images: PendingImage[] = []): Promise<boolean> => {
        const text = message.trim();
        if ((!text && images.length === 0) || sending) return false;
        setSending(true);
        setError(null);
        const starting = !chatIdRef.current;
        try {
            const encoded = await encodeImages(images);
            const reply = chatIdRef.current
                ? await sendChatMessage(chatIdRef.current, text, encoded)
                : await startChat({
                      Owner: owner,
                      Repo: repo,
                      Number: number,
                      Agent: agent?.id ?? '',
                      Model: model,
                      Message: text,
                      ...(encoded.length > 0 ? { Images: encoded } : {}),
                  });
            if (reply.chat) {
                chatIdRef.current = reply.chat.id;
                show(++lastTicket.current, reply.chat);
                void refreshList().catch(() => {});
            }
            if (!reply.okay) {
                setError(reply.message || 'The server refused the message.');
                return false;
            }
            if (starting && agent) saveChatModel(agent.id, model);
            return true;
        } catch (e) {
            setError(rpcErrorMessage(e));
            return false;
        } finally {
            setSending(false);
        }
    };

    const selectAgent = (id: string) => {
        if (!agents) return;
        const picked = findAgent(agents, id);
        setAgent(picked);
        setModel(pickModel(picked, picked ? loadChatModel(picked.id) : null));
    };

    const forkChat = async (agentId?: string): Promise<boolean> => {
        const id = chatIdRef.current;
        if (!id || sending) return false;
        // Another agent starts with the model last chosen for it; the same
        // one keeps the session's (the server's choice when none is sent).
        const switching = !!agentId && agentId !== chat?.backend;
        const to = switching ? (agents?.backends.find(b => b.id === agentId) ?? null) : null;
        const toModel = to ? pickModel(to, loadChatModel(to.id)) : '';
        setSending(true);
        setError(null);
        try {
            const reply = await forkChatRpc(id, switching ? agentId : '', toModel);
            if (!reply.okay || !reply.chat) {
                setError(reply.message || 'The server refused to fork the session.');
                return false;
            }
            if (to) {
                setAgent(to);
                setModel(toModel);
            }
            chatIdRef.current = reply.chat.id;
            show(++lastTicket.current, reply.chat);
            void refreshList().catch(() => {});
            return true;
        } catch (e) {
            setError(rpcErrorMessage(e));
            return false;
        } finally {
            setSending(false);
        }
    };

    const renameChat = async (id: string, title: string): Promise<boolean> => {
        setError(null);
        try {
            const reply = await renameChatRpc(id, title);
            if (reply.chat && reply.chat.id === chatIdRef.current) {
                show(++lastTicket.current, reply.chat);
            }
            void refreshList().catch(() => {});
            if (!reply.okay) {
                setError(reply.message || 'The server refused the title.');
                return false;
            }
            return true;
        } catch (e) {
            setError(rpcErrorMessage(e));
            return false;
        }
    };

    return {
        backends: agents?.backends ?? null,
        defaultAgent: agents ? (agentBackend(agents)?.id ?? '') : '',
        agent,
        selectAgent,
        model,
        selectModel: setModel,
        chats,
        chat,
        error,
        clearError: () => setError(null),
        sending,
        send,
        stop: () => {
            const id = chatIdRef.current;
            if (id) stopChat(id).catch(e => setError(rpcErrorMessage(e)));
        },
        newChat: () => {
            chatIdRef.current = null;
            lastShown.current = ++lastTicket.current;
            setChat(null);
            setError(null);
        },
        openChat: (id: string) => {
            chatIdRef.current = id;
            setError(null);
            load(id).catch(e => setError(rpcErrorMessage(e)));
        },
        forkChat,
        renameChat,
        deleteChat: (id: string) => {
            deleteChatRpc(id)
                .then(() => {
                    if (chatIdRef.current === id) {
                        chatIdRef.current = null;
                        setChat(null);
                    }
                    return refreshList();
                })
                .catch(e => setError(rpcErrorMessage(e)));
        },
    };
}
