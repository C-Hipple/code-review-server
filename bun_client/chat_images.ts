/**
 * Parameter checking for the bridge's chat image route.
 *
 * The images a reviewer attaches to a review chat message live in the chat's
 * working directory on the Go server's machine (`$CRS_HOME/chats/<id>/images/`).
 * The page names one by its chat and its `file`, as GetChat lists it, and the
 * bridge asks `RPCHandler.GetChatImage` where it is and serves that file. The
 * server is the one that decides what may be served; this only turns away an
 * obviously wrong request before it costs a round trip.
 */

/** The reply shape of the Go server's RPCHandler.GetChatImage. */
export interface GetChatImageReply {
    okay: boolean;
    path: string;
    content_type: string;
    error?: string;
}

/** The form of an image's `file`: `images/<content hash>.<ext>`. */
const IMAGE_FILE = /^images\/[0-9a-f]{16,64}\.(png|jpg|gif|webp)$/;

/** The chat and file `/api/chat-image?chat=&file=` names, or null when they aren't one. */
export function parseChatImageParams(
    params: URLSearchParams
): { chat: string; file: string } | null {
    const chat = params.get('chat') ?? '';
    const file = params.get('file') ?? '';
    if (!chat || chat.length > 100 || !IMAGE_FILE.test(file)) return null;
    return { chat, file };
}
