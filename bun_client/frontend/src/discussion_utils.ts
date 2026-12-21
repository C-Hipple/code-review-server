import type { Comment } from './components/review/types';

// Pure helpers for turning the server's flat comment list into something you
// can actually follow: threads and real reply trees. The PR's timeline built
// from them is pr_timeline.ts.

/** A comment plus the replies made to it, recursively. */
export interface ThreadNode {
    comment: Comment;
    replies: ThreadNode[];
    /** How deep this node sits under the thread root (root itself is 0). */
    depth: number;
}

const parseId = (id: string): number => parseInt(id, 10);

/**
 * Group comments into threads, where a thread is a root comment plus every
 * comment that descends from it — directly or through another reply.
 *
 * The previous grouping only collected direct children of the root, so a reply
 * to a reply vanished from the UI entirely. Local comments genuinely nest that
 * way, because replying to a thread targets its *last* comment.
 *
 * A reply whose parent isn't in the input (deleted, filtered, or paginated
 * away) starts its own thread rather than disappearing.
 *
 * Threads come back in the order their roots appear in `comments`; within a
 * thread, comments stay in input order.
 */
export function groupIntoThreads(comments: Comment[]): Comment[][] {
    const byId = new Map<number, Comment>();
    for (const c of comments) byId.set(parseId(c.id), c);

    // Walk up parent links to the thread root. Guard against cycles and against
    // a comment that claims itself as its own parent.
    const rootIdFor = (c: Comment): number => {
        const seen = new Set<number>();
        let cur = c;
        while (cur.in_reply_to) {
            const id = parseId(cur.id);
            if (seen.has(id)) break;
            seen.add(id);
            const parent = byId.get(cur.in_reply_to);
            if (!parent) break;
            cur = parent;
        }
        return parseId(cur.id);
    };

    const threads = new Map<number, Comment[]>();
    const order: number[] = [];
    for (const c of comments) {
        const rootId = rootIdFor(c);
        let bucket = threads.get(rootId);
        if (!bucket) {
            bucket = [];
            threads.set(rootId, bucket);
            order.push(rootId);
        }
        bucket.push(c);
    }

    // Put each thread's root first; the rest keep their input (chronological)
    // order. A thread whose root was filtered out keeps its earliest comment
    // in front, which is already the case from input order.
    return order.map(rootId => {
        const bucket = threads.get(rootId)!;
        const rootIdx = bucket.findIndex(c => parseId(c.id) === rootId);
        if (rootIdx > 0) {
            const [root] = bucket.splice(rootIdx, 1);
            bucket.unshift(root);
        }
        return bucket;
    });
}

/**
 * Turn one thread (root first, as produced by `groupIntoThreads`) into a tree
 * of replies so the UI can indent each reply under what it actually answered.
 *
 * Replies whose parent is missing from the thread hang off the root, which is
 * what GitHub does when it flattens a thread.
 */
export function buildReplyTree(thread: Comment[]): ThreadNode[] {
    if (thread.length === 0) return [];

    const nodes = new Map<number, ThreadNode>();
    for (const c of thread) {
        nodes.set(parseId(c.id), { comment: c, replies: [], depth: 0 });
    }

    const roots: ThreadNode[] = [];
    for (const c of thread) {
        const node = nodes.get(parseId(c.id))!;
        const parent = c.in_reply_to ? nodes.get(c.in_reply_to) : undefined;
        if (parent && parent !== node) {
            parent.replies.push(node);
        } else {
            roots.push(node);
        }
    }

    // Assign depth after the shape is known. Iterative so a pathologically deep
    // thread can't blow the stack, and `seen` keeps a parent cycle from looping.
    const seen = new Set<ThreadNode>();
    const stack: ThreadNode[] = roots.map(n => {
        n.depth = 0;
        return n;
    });
    while (stack.length > 0) {
        const node = stack.pop()!;
        if (seen.has(node)) continue;
        seen.add(node);
        for (const reply of node.replies) {
            reply.depth = node.depth + 1;
            stack.push(reply);
        }
    }

    return roots;
}

/**
 * The comment a new reply to `thread` should answer.
 *
 * Replies target the end of the conversation so a back-and-forth keeps
 * nesting, but the target has to be something GitHub can resolve. A local
 * comment's id is a row id in the server's database: answering one sends that
 * id as `in_reply_to`, GitHub rejects it, and the reply is dropped when the
 * review goes out. So skip back over the pending local comments to the last one
 * GitHub already knows about.
 *
 * A thread that is local all the way down (a comment left this sitting, being
 * replied to) has no such comment; it returns the last one anyway, and the
 * server resolves the local chain when the review is submitted.
 */
export function replyTargetFor(thread: Comment[]): Comment | undefined {
    if (thread.length === 0) return undefined;
    for (let i = thread.length - 1; i >= 0; i--) {
        if (thread[i].author !== 'local') return thread[i];
    }
    return thread[thread.length - 1];
}

/** Flatten a reply tree back into render order (parent, then its replies). */
export function flattenReplyTree(nodes: ThreadNode[]): ThreadNode[] {
    const out: ThreadNode[] = [];
    const visit = (list: ThreadNode[]) => {
        for (const n of list) {
            out.push(n);
            visit(n.replies);
        }
    };
    visit(nodes);
    return out;
}

/** Roll-up of a thread's state, for the summary line on a collapsed thread. */
export interface ThreadSummary {
    rootId: string;
    /** GitHub GraphQL review-thread node ID, empty when not a GitHub review thread. */
    threadId: string;
    path: string;
    /** Every comment in the thread, root first. */
    comments: Comment[];
    /** True when GitHub reports the conversation as resolved. */
    resolved: boolean;
    /** Who resolved it, when known. */
    resolvedBy: string;
    /** True when the thread's lines are no longer in the current diff. */
    outdated: boolean;
    /** Holds a comment left here that hasn't gone out with a review yet. */
    pending: boolean;
    /** Participants in first-comment-first order, deduplicated. */
    participants: string[];
}

export function summarizeThread(thread: Comment[]): ThreadSummary {
    const root = thread[0];
    const resolvedComment = thread.find(c => c.resolved);
    const threadId = thread.find(c => c.thread_id)?.thread_id || '';
    const participants: string[] = [];
    for (const c of thread) {
        if (c.author && !participants.includes(c.author)) participants.push(c.author);
    }
    return {
        rootId: root.id,
        threadId,
        path: root.path,
        comments: thread,
        // Resolution is a property of the whole thread, so any comment carrying
        // the flag resolves all of them.
        resolved: Boolean(resolvedComment),
        resolvedBy: resolvedComment?.resolved_by || '',
        outdated: thread.some(c => c.outdated),
        pending: thread.some(c => c.author === 'local'),
        participants,
    };
}

/** Human-readable relative age, e.g. "yesterday" or "3 days ago". */
export function relativeTime(iso: string, now: Date = new Date()): string {
    if (!iso || iso.startsWith('0001')) return '';
    const then = new Date(iso).getTime();
    if (Number.isNaN(then)) return '';
    const seconds = Math.round((now.getTime() - then) / 1000);
    if (seconds < 60) return 'just now';
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes} minute${minutes === 1 ? '' : 's'} ago`;
    const hours = Math.round(minutes / 60);
    if (hours < 24) return `${hours} hour${hours === 1 ? '' : 's'} ago`;
    const days = Math.round(hours / 24);
    if (days === 1) return 'yesterday';
    if (days < 30) return `${days} days ago`;
    const months = Math.round(days / 30);
    if (months < 12) return `${months} month${months === 1 ? '' : 's'} ago`;
    const years = Math.round(months / 12);
    return `${years} year${years === 1 ? '' : 's'} ago`;
}
