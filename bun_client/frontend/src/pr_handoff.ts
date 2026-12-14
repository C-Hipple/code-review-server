// A PR payload one view already has, handed to the review it opens so the
// review doesn't ask the server for it again. GetAdjacentPR (the review's
// Previous / Next PR) answers with the whole payload GetPR would: the review
// used to throw it away and ask again, a second round trip — and a second
// round of the server's post-open hooks — on every step through the list.

interface Handed<T> {
    payload: T;
    at: number;
}

// One at a time: only the PR being navigated to.
let handed: { key: string; entry: Handed<unknown> } | null = null;

/** Payloads older than this are fetched afresh instead. */
export const HANDOFF_MAX_AGE_MS = 15_000;

const keyOf = (owner: string, repo: string, number: number) => `${owner}/${repo}#${number}`;

/** Hands `payload`, the PR's as the server just sent it, to the review about to open it. */
export function handOffPR<T>(
    owner: string,
    repo: string,
    number: number,
    payload: T,
    now = Date.now()
) {
    handed = { key: keyOf(owner, repo, number), entry: { payload, at: now } };
}

/**
 * The payload handed off for this PR, once: a second call, another PR or a
 * stale payload gets null, and the review fetches it.
 */
export function takeHandedPR<T>(
    owner: string,
    repo: string,
    number: number,
    now = Date.now()
): T | null {
    const h = handed;
    handed = null;
    if (!h || h.key !== keyOf(owner, repo, number) || now - h.entry.at > HANDOFF_MAX_AGE_MS) {
        return null;
    }
    return h.entry.payload as T;
}
