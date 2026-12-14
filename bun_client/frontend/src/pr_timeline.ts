import type {
    Comment,
    CommitInfo,
    PRMetadata,
    Reaction,
    ReviewData,
} from './components/review/types';
import { groupIntoThreads, summarizeThread, type ThreadSummary } from './discussion_utils';

// The PR's history as GitHub's Conversation tab tells it: its opening, then
// every commit, conversation comment and review in the order they happened,
// ending with the merge. The description isn't one of them: the overview draws
// it above the history, as what the PR is rather than something said on it.
// Pure, so the rules about what goes where are tested apart from the page that
// draws it.
//
// Nothing that was said on the PR is left out. Reviews with no text (a bare
// approval), and reviews that only replied to someone else's thread, used to be
// dropped as noise; they are what a reviewer reads a timeline for.

/** A reply made in one review to a thread another review opened. */
export interface TimelineReply {
    comment: Comment;
    /** The comment it answered, when that is still on the PR. */
    parent?: Comment;
    /** The whole thread it belongs to, for its file and state. */
    thread: ThreadSummary;
}

interface EventBase {
    /** Unique across the timeline, for React. */
    key: string;
    /** ISO time the event happened; '' when unknown (sorted last). */
    timestamp: string;
}

/** The PR being opened: where its history starts. Its description is drawn apart. */
export interface OpenedEvent extends EventBase {
    kind: 'opened';
    author: string;
}

export interface CommitsEvent extends EventBase {
    kind: 'commits';
    /** Consecutive commits with nothing else between them, oldest first. */
    commits: CommitInfo[];
}

export interface CommentEvent extends EventBase {
    kind: 'comment';
    author: string;
    comment: Comment;
}

export interface ReviewEvent extends EventBase {
    kind: 'review';
    author: string;
    /** APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED | PENDING */
    state: string;
    body: string;
    htmlUrl: string;
    reactions?: Reaction[];
    /** Threads this review opened, oldest first, with all their replies. */
    threads: ThreadSummary[];
    /** Replies this review made in threads opened elsewhere. */
    replies: TimelineReply[];
}

export interface MergedEvent extends EventBase {
    kind: 'merged';
    /** Who merged it; '' when the server doesn't know. */
    author: string;
    baseRef: string;
}

export interface ClosedEvent extends EventBase {
    kind: 'closed';
}

export type TimelineEvent =
    | OpenedEvent
    | CommitsEvent
    | CommentEvent
    | ReviewEvent
    | MergedEvent
    | ClosedEvent;

const usable = (iso: string | undefined): string =>
    iso && !iso.startsWith('0001') && !Number.isNaN(new Date(iso).getTime()) ? iso : '';

const timeValue = (iso: string): number =>
    iso ? new Date(iso).getTime() : Number.MAX_SAFE_INTEGER;

const earliest = (values: string[]): string =>
    values
        .map(usable)
        .filter(Boolean)
        .reduce((a, b) => (a && timeValue(a) <= timeValue(b) ? a : b), '');

export interface TimelineInput {
    metadata: PRMetadata | null;
    reviews: ReviewData[];
    comments: Comment[];
    outdatedComments?: Comment[];
    commits?: CommitInfo[];
}

/**
 * Every event on the PR, oldest first, its opening always leading.
 *
 * Conversation comments (no file, no review) stand alone. Review comments are
 * grouped into threads, each shown with the review that opened it; a reply
 * submitted with a later review is also shown with that review, at its time,
 * so a back-and-forth reads in order. Unsubmitted local comments are left
 * out: they aren't on the PR yet.
 */
export function buildPRTimeline({
    metadata,
    reviews,
    comments,
    outdatedComments = [],
    commits = [],
}: TimelineInput): TimelineEvent[] {
    const published = [...comments, ...outdatedComments].filter(c => c.author !== 'local');
    const threads = groupIntoThreads(published).map(summarizeThread);

    const reviewEvents = new Map<number, ReviewEvent>();
    const reviewEvent = (id: number, author: string): ReviewEvent => {
        let e = reviewEvents.get(id);
        if (!e) {
            // A review the API didn't return (or a comment posted outside a
            // review): it still gets a slot, dated from its comments below.
            e = {
                kind: 'review',
                key: `review-${id}`,
                author,
                timestamp: '',
                state: 'COMMENTED',
                body: '',
                htmlUrl: '',
                threads: [],
                replies: [],
            };
            reviewEvents.set(id, e);
        }
        return e;
    };
    for (const r of reviews) {
        reviewEvents.set(r.id, {
            kind: 'review',
            key: `review-${r.id}`,
            author: r.user,
            timestamp: usable(r.submitted_at),
            state: r.state || 'COMMENTED',
            body: r.body || '',
            htmlUrl: r.html_url || '',
            reactions: r.reactions,
            threads: [],
            replies: [],
        });
    }

    const events: TimelineEvent[] = [];
    // Comments that date an event with no time of its own.
    const datedBy = new Map<ReviewEvent, Comment[]>();
    const noteDate = (e: ReviewEvent, c: Comment) => {
        const list = datedBy.get(e);
        if (list) list.push(c);
        else datedBy.set(e, [c]);
    };

    for (const t of threads) {
        const root = t.comments[0];
        const rootReview = root.review_id || 0;
        if (!root.path && !root.in_reply_to && rootReview === 0) {
            // The conversation's own comments. Each stands alone: GitHub has
            // no replies to them, only more comments.
            for (const c of t.comments) {
                events.push({
                    kind: 'comment',
                    key: `comment-${c.id}`,
                    author: c.author,
                    timestamp: usable(c.created_at),
                    comment: c,
                });
            }
            continue;
        }
        // An inline thread posted outside any review reads as a one-thread
        // review by its author.
        const opener = reviewEvent(rootReview || -parseInt(root.id, 10), root.author);
        opener.threads.push(t);
        noteDate(opener, root);

        const byId = new Map(t.comments.map(c => [parseInt(c.id, 10), c]));
        for (const c of t.comments.slice(1)) {
            const rid = c.review_id || 0;
            if (rid === 0 || rid === rootReview) continue;
            const e = reviewEvent(rid, c.author);
            e.replies.push({ comment: c, parent: byId.get(c.in_reply_to), thread: t });
            noteDate(e, c);
        }
    }

    for (const e of reviewEvents.values()) {
        if (!e.timestamp) e.timestamp = earliest((datedBy.get(e) || []).map(c => c.created_at));
        events.push(e);
    }

    for (const c of commits) {
        events.push({
            kind: 'commits',
            key: `commit-${c.sha}`,
            timestamp: usable(c.date),
            commits: [c],
        });
    }

    if (metadata) {
        const mergedAt = usable(metadata.merged_at);
        const closedAt = usable(metadata.closed_at);
        if (mergedAt) {
            events.push({
                kind: 'merged',
                key: 'merged',
                timestamp: mergedAt,
                author: metadata.merged_by || '',
                baseRef: metadata.base_ref,
            });
        } else if (closedAt) {
            events.push({ kind: 'closed', key: 'closed', timestamp: closedAt });
        }
    }

    // Stable, so events at the same moment keep the order they were added in.
    const order = new Map(events.map((e, i) => [e, i]));
    events.sort(
        (a, b) => timeValue(a.timestamp) - timeValue(b.timestamp) || order.get(a)! - order.get(b)!
    );
    // The merge (or close) ends the story even when a comment came after it
    // without a time, or a commit's author date is later than the merge.
    const end = events.findIndex(e => e.kind === 'merged' || e.kind === 'closed');
    if (end >= 0) events.push(...events.splice(end, 1));

    const out: TimelineEvent[] = [];
    if (metadata) {
        out.push({
            kind: 'opened',
            key: 'opened',
            author: metadata.author,
            timestamp: usable(metadata.created_at),
        });
    }
    // Consecutive commits are one event, as GitHub shows a push.
    for (const e of events) {
        const prev = out[out.length - 1];
        if (e.kind === 'commits' && prev?.kind === 'commits') {
            prev.commits.push(...e.commits);
        } else {
            out.push(e.kind === 'commits' ? { ...e, commits: [...e.commits] } : e);
        }
    }
    return out;
}

/** Counts for the Conversation bar, so it says something while folded. */
export interface TimelineSummary {
    commits: number;
    /** Conversation comments plus review comments, replies included. */
    comments: number;
    reviews: number;
    threads: number;
    openThreads: number;
    /** Open threads whose lines are no longer in the diff. */
    openOutdatedThreads: number;
}

export function summarizeTimeline(events: TimelineEvent[]): TimelineSummary {
    const s: TimelineSummary = {
        commits: 0,
        comments: 0,
        reviews: 0,
        threads: 0,
        openThreads: 0,
        openOutdatedThreads: 0,
    };
    for (const e of events) {
        if (e.kind === 'commits') s.commits += e.commits.length;
        else if (e.kind === 'comment') s.comments++;
        else if (e.kind === 'review') {
            s.reviews++;
            for (const t of e.threads) {
                s.threads++;
                s.comments += t.comments.length;
                if (!t.resolved) {
                    s.openThreads++;
                    if (t.outdated) s.openOutdatedThreads++;
                }
            }
        }
    }
    return s;
}

/** What of a long timeline shows before the reader asks for the rest. */
export interface FoldedTimeline {
    head: TimelineEvent[];
    hidden: TimelineEvent[];
    tail: TimelineEvent[];
}

/**
 * Past `threshold` events, keep the first `keepStart` (the opening) and
 * the last `keepEnd` — the newest activity, which is what a returning reviewer
 * wants — and fold the middle behind a button, as GitHub does.
 */
export function foldTimeline(
    events: TimelineEvent[],
    { threshold = 14, keepStart = 1, keepEnd = 8 } = {}
): FoldedTimeline {
    if (events.length <= threshold || events.length <= keepStart + keepEnd) {
        return { head: events, hidden: [], tail: [] };
    }
    return {
        head: events.slice(0, keepStart),
        hidden: events.slice(keepStart, events.length - keepEnd),
        tail: events.slice(events.length - keepEnd),
    };
}

/** Where each reviewer stands, for the sidebar. */
export type ReviewerState =
    | 'approved'
    | 'changes_requested'
    | 'commented'
    | 'dismissed'
    | 'requested';

export interface ReviewerStanding {
    login: string;
    state: ReviewerState;
}

/** Logins in order without regard to case, as the server sorts them. */
const byLogin = (a: string, b: string): number => {
    const x = a.toLowerCase();
    const y = b.toLowerCase();
    return x < y ? -1 : x > y ? 1 : 0;
};

/**
 * One line per reviewer, by login. A pending request wins over an earlier
 * review: being asked again means the old verdict is stale. Otherwise changes
 * requested outranks an approval outranks a comment, the order that matters
 * for merging.
 */
export function reviewerStandings(metadata: PRMetadata): ReviewerStanding[] {
    const rank: Record<ReviewerState, number> = {
        requested: 5,
        changes_requested: 4,
        approved: 3,
        commented: 2,
        dismissed: 1,
    };
    const standings = new Map<string, ReviewerStanding>();
    const add = (logins: string[] | undefined, state: ReviewerState) => {
        for (const login of logins || []) {
            if (!login || login === metadata.author) continue;
            const prev = standings.get(login);
            if (!prev || rank[state] > rank[prev.state]) standings.set(login, { login, state });
        }
    };
    add(metadata.dismissed_by, 'dismissed');
    add(metadata.commented_by, 'commented');
    add(metadata.approved_by, 'approved');
    add(metadata.changes_requested_by, 'changes_requested');
    add(metadata.reviewers, 'requested');
    return [...standings.values()].sort((a, b) => byLogin(a.login, b.login));
}

/**
 * Where a team's review stands: still awaited, a member's verdict, or taken off
 * by GitHub after a review nobody can tie to the team (`reviewed`).
 */
export type TeamState = 'requested' | 'approved' | 'changes_requested' | 'reviewed';

export interface TeamStanding {
    /** Stable across renders: "org/slug", or the name of a team only requested_teams names. */
    key: string;
    name: string;
    /** "org/slug", when the server named it. */
    ref: string;
    state: TeamState;
    /** The PR's reviewers on the team, each at their own standing. */
    members: ReviewerStanding[];
}

export interface ReviewerGroups {
    teams: TeamStanding[];
    /** The reviewers on none of the PR's teams. */
    reviewers: ReviewerStanding[];
}

const TEAM_STATES: Record<string, TeamState> = {
    pending: 'requested',
    approved: 'approved',
    changes_requested: 'changes_requested',
    reviewed: 'reviewed',
};

/**
 * The sidebar's reviewers as GitHub's sidebar groups them: each team asked to
 * review the PR with its reviewers below it — one on several of the PR's teams
 * under each — then the reviewers on none of them. Who is on which team is the
 * server's answer (`reviewer_teams`), in its order; from an older server the
 * teams come from `requested_teams`, with nobody under them.
 */
export function reviewerGroups(metadata: PRMetadata): ReviewerGroups {
    const standings = reviewerStandings(metadata);
    const served = (metadata.reviewer_teams || []).filter(t => t && t.name);
    if (served.length === 0) {
        const names = [...new Set(metadata.requested_teams || [])].filter(Boolean).sort(byLogin);
        return {
            teams: names.map(name => ({
                key: name,
                name,
                ref: '',
                state: 'requested',
                members: [],
            })),
            reviewers: standings,
        };
    }

    const standingOf = new Map(standings.map(s => [s.login.toLowerCase(), s]));
    const nested = new Set<string>();
    const teams = served.map((team): TeamStanding => {
        const members: ReviewerStanding[] = [];
        for (const login of team.members || []) {
            const standing = standingOf.get((login || '').toLowerCase());
            if (!standing || members.includes(standing)) continue;
            members.push(standing);
            nested.add(standing.login.toLowerCase());
        }
        const ref = team.org && team.slug ? `${team.org}/${team.slug}` : '';
        return {
            key: ref || team.name,
            name: team.name,
            ref,
            state: TEAM_STATES[team.status] ?? 'reviewed',
            members,
        };
    });
    return {
        teams,
        reviewers: standings.filter(s => !nested.has(s.login.toLowerCase())),
    };
}

/** A commit message's first line. */
export const commitTitle = (message: string): string => message.split('\n')[0].trim();

/** The rest of a commit message, without the blank line after the title. */
export const commitBody = (message: string): string =>
    message.split('\n').slice(1).join('\n').trim();

export const shortSha = (sha: string): string => sha.slice(0, 7);

/** One line of a review comment's diff hunk, as the timeline quotes it. */
export interface HunkLine {
    kind: 'addition' | 'deletion' | 'context';
    text: string;
}

/**
 * The last `n` lines of a comment's diff hunk: the line it was left on and
 * those just above it, which is all GitHub quotes above a thread. The `@@`
 * header and "\ No newline" markers are left out.
 */
export function hunkTail(diffHunk: string, n = 4): HunkLine[] {
    if (!diffHunk) return [];
    const lines = diffHunk
        .replace(/\n$/, '')
        .split('\n')
        .filter(l => !l.startsWith('@@') && !l.startsWith('\\'))
        .map(
            (l): HunkLine => ({
                kind: l.startsWith('+') ? 'addition' : l.startsWith('-') ? 'deletion' : 'context',
                text: l.slice(1),
            })
        );
    return lines.slice(-n);
}

const COLLAPSED_KEY = 'crs.conversationCollapsed';

/** Whether the reader folded the Conversation away last time. */
export function loadConversationCollapsed(): boolean {
    try {
        return localStorage.getItem(COLLAPSED_KEY) === '1';
    } catch {
        return false;
    }
}

export function saveConversationCollapsed(collapsed: boolean): void {
    try {
        localStorage.setItem(COLLAPSED_KEY, collapsed ? '1' : '0');
    } catch {
        // Private mode and the like: the fold just isn't remembered.
    }
}
