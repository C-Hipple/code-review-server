import { describe, expect, test } from 'bun:test';
import type {
    Comment,
    CommitInfo,
    PRMetadata,
    ReviewData,
    ReviewerTeam,
} from './components/review/types';
import {
    buildPRTimeline,
    commitBody,
    commitTitle,
    foldTimeline,
    hunkTail,
    loadConversationCollapsed,
    reviewerGroups,
    reviewerStandings,
    saveConversationCollapsed,
    shortSha,
    summarizeTimeline,
    type CommitsEvent,
    type ReviewEvent,
    type TimelineEvent,
} from './pr_timeline';

const comment = (over: Partial<Comment> & { id: string }): Comment => ({
    author: 'alice',
    body: 'body',
    path: 'src/a.ts',
    position: '5',
    in_reply_to: 0,
    created_at: '2026-01-02T00:00:00Z',
    outdated: false,
    diff_hunk: '',
    ...over,
});

// A conversation comment: no file, no review.
const talk = (over: Partial<Comment> & { id: string }): Comment =>
    comment({ path: '', position: '', review_id: 0, ...over });

const review = (over: Partial<ReviewData> & { id: number }): ReviewData => ({
    user: 'bob',
    body: '',
    state: 'COMMENTED',
    submitted_at: '2026-01-02T00:00:00Z',
    html_url: '',
    ...over,
});

const commit = (sha: string, date: string, over: Partial<CommitInfo> = {}): CommitInfo => ({
    sha,
    message: `commit ${sha}`,
    author: 'Alice',
    date,
    url: `https://github.com/acme/w/commit/${sha}`,
    ...over,
});

const metadata = (over: Partial<PRMetadata> = {}): PRMetadata => ({
    number: 7,
    title: 'Add widgets',
    author: 'alice',
    base_ref: 'main',
    head_ref: 'alice/widgets',
    state: 'open',
    milestone: '',
    labels: [],
    assignees: [],
    reviewers: [],
    requested_teams: [],
    approved_by: [],
    changes_requested_by: [],
    commented_by: [],
    draft: false,
    ci_status: '',
    ci_failures: [],
    body: 'The description.',
    url: 'https://github.com/acme/w/pull/7',
    repo_path: '',
    worktree_path: '',
    created_at: '2026-01-01T00:00:00Z',
    ...over,
});

const kinds = (events: TimelineEvent[]) => events.map(e => e.kind);

describe('buildPRTimeline', () => {
    test('opens with the PR being opened, then everything in the order it happened', () => {
        const events = buildPRTimeline({
            metadata: metadata(),
            reviews: [review({ id: 1, body: 'Looks close', submitted_at: '2026-01-03T00:00:00Z' })],
            comments: [talk({ id: '10', created_at: '2026-01-02T00:00:00Z', body: 'ping' })],
            commits: [commit('aaa', '2026-01-04T00:00:00Z')],
        });
        expect(kinds(events)).toEqual(['opened', 'comment', 'review', 'commits']);
        expect(events[0]).toEqual({
            kind: 'opened',
            key: 'opened',
            author: 'alice',
            timestamp: '2026-01-01T00:00:00Z',
        });
    });

    // Commits written before the PR was opened still come after it.
    test('keeps the opening first even when commits predate it', () => {
        const events = buildPRTimeline({
            metadata: metadata({ created_at: '2026-01-05T00:00:00Z' }),
            reviews: [],
            comments: [],
            commits: [commit('aaa', '2026-01-01T00:00:00Z')],
        });
        expect(kinds(events)).toEqual(['opened', 'commits']);
    });

    // A bare approval used to be dropped as bookkeeping.
    test('keeps a review with no text and no comments', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 1, state: 'APPROVED' })],
            comments: [],
        });
        expect(events).toHaveLength(1);
        expect(events[0]).toMatchObject({ kind: 'review', state: 'APPROVED', author: 'bob' });
    });

    // Replying to a thread on GitHub makes a bodyless COMMENTED review of its
    // own; keep the reply under its thread head without a duplicate entry.
    test('keeps a reply under its thread head and omits its reply-only review', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [
                review({ id: 1, user: 'bob', submitted_at: '2026-01-02T00:00:00Z' }),
                review({ id: 2, user: 'alice', submitted_at: '2026-01-03T00:00:00Z' }),
            ],
            comments: [
                comment({ id: '10', author: 'bob', review_id: 1, body: 'why?' }),
                comment({
                    id: '11',
                    author: 'alice',
                    review_id: 2,
                    in_reply_to: 10,
                    body: 'because',
                    created_at: '2026-01-03T00:00:00Z',
                }),
            ],
        });
        expect(events.map(e => e.key)).toEqual(['review-1']);
        const [opener] = events as ReviewEvent[];
        expect(opener.threads[0].comments.map(c => c.id)).toEqual(['10', '11']);
    });

    test('keeps a substantive review that also replied to an earlier thread', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [
                review({ id: 1, user: 'bob', submitted_at: '2026-01-02T00:00:00Z' }),
                review({
                    id: 2,
                    user: 'alice',
                    body: 'Addressed feedback',
                    submitted_at: '2026-01-03T00:00:00Z',
                }),
            ],
            comments: [
                comment({ id: '10', author: 'bob', review_id: 1, body: 'why?' }),
                comment({
                    id: '11',
                    author: 'alice',
                    review_id: 2,
                    in_reply_to: 10,
                    body: 'because',
                    created_at: '2026-01-03T00:00:00Z',
                }),
            ],
        });
        expect(events.map(e => e.key)).toEqual(['review-1', 'review-2']);
        const [opener, replier] = events as ReviewEvent[];
        expect(opener.threads[0].comments.map(c => c.id)).toEqual(['10', '11']);
        expect(replier.threads).toEqual([]);
        expect(replier.body).toBe('Addressed feedback');
    });

    test('does not create a timeline entry for a reply whose review never came back', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 1 })],
            comments: [
                comment({ id: '10', review_id: 1 }),
                comment({
                    id: '11',
                    author: 'dana',
                    review_id: 99,
                    in_reply_to: 10,
                    created_at: '2026-01-05T00:00:00Z',
                }),
            ],
        });
        expect(events.map(e => e.key)).toEqual(['review-1']);
        expect((events[0] as ReviewEvent).threads[0].comments.map(c => c.id)).toEqual(['10', '11']);
    });

    test('omits a COMMENTED review with only HTML comments and no threads', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 1, body: '<!-- hidden -->' })],
            comments: [],
        });
        expect(events).toEqual([]);
    });

    test('shows every conversation comment on its own', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [],
            comments: [
                talk({ id: '1', author: 'carol', body: 'first' }),
                talk({
                    id: '2',
                    author: 'dana',
                    body: 'second',
                    created_at: '2026-01-03T00:00:00Z',
                }),
            ],
        });
        expect(kinds(events)).toEqual(['comment', 'comment']);
        expect(events.map(e => (e.kind === 'comment' ? e.comment.body : ''))).toEqual([
            'first',
            'second',
        ]);
    });

    test('merges outdated comments into the review they came with', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 1, body: 'look' })],
            comments: [comment({ id: '1', review_id: 1 })],
            outdatedComments: [comment({ id: '2', review_id: 1, path: 'gone.ts', outdated: true })],
        });
        const e = events[0] as ReviewEvent;
        expect(e.threads).toHaveLength(2);
        expect(e.threads.some(t => t.outdated)).toBe(true);
    });

    test('leaves out unsubmitted local comments', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [],
            comments: [
                comment({ id: '1', author: 'local' }),
                comment({ id: '3', author: 'local', in_reply_to: 1 }),
                talk({ id: '2', author: 'local' }),
            ],
        });
        expect(events).toEqual([]);
    });

    test('keeps pending local replies inside the published thread they answer', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 1, user: 'bob', submitted_at: '2026-01-02T00:00:00Z' })],
            comments: [
                comment({ id: '10', author: 'bob', review_id: 1, body: 'why?' }),
                comment({
                    id: '11',
                    author: 'alice',
                    review_id: 2,
                    in_reply_to: 10,
                    body: 'because',
                }),
                comment({ id: '9001', author: 'local', in_reply_to: 11, body: 'Fair enough.' }),
            ],
        });
        expect(events).toHaveLength(1);
        const [opener] = events as ReviewEvent[];
        expect(opener.threads).toHaveLength(1);
        expect(opener.threads[0].pending).toBe(true);
        expect(opener.threads[0].comments.map(c => c.id)).toEqual(['10', '11', '9001']);
    });

    test('dates a review without a submit time from its comments', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [review({ id: 7, submitted_at: '0001-01-01T00:00:00Z', body: 'x' })],
            comments: [comment({ id: '1', review_id: 7, created_at: '2026-05-05T00:00:00Z' })],
        });
        expect(events[0].timestamp).toBe('2026-05-05T00:00:00Z');
    });

    test('an inline comment outside any review reads as its own review', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [],
            comments: [comment({ id: '5', review_id: 0, author: 'erin' })],
        });
        expect(events[0]).toMatchObject({ kind: 'review', author: 'erin' });
        expect((events[0] as ReviewEvent).threads).toHaveLength(1);
    });

    test('groups commits pushed together, and splits them around a comment', () => {
        const events = buildPRTimeline({
            metadata: null,
            reviews: [],
            comments: [talk({ id: '1', created_at: '2026-01-03T00:00:00Z' })],
            commits: [
                commit('a', '2026-01-01T00:00:00Z'),
                commit('b', '2026-01-02T00:00:00Z'),
                commit('c', '2026-01-04T00:00:00Z'),
            ],
        });
        expect(kinds(events)).toEqual(['commits', 'comment', 'commits']);
        expect((events[0] as CommitsEvent).commits.map(c => c.sha)).toEqual(['a', 'b']);
        expect((events[2] as CommitsEvent).commits.map(c => c.sha)).toEqual(['c']);
    });

    test('ends with the merge', () => {
        const events = buildPRTimeline({
            metadata: metadata({
                state: 'merged',
                merged_at: '2026-01-05T00:00:00Z',
                closed_at: '2026-01-05T00:00:00Z',
                merged_by: 'carol',
            }),
            reviews: [],
            // Its author date can be after the merge (a rebase-merge, a clock).
            comments: [],
            commits: [commit('a', '2026-01-06T00:00:00Z')],
        });
        expect(kinds(events)).toEqual(['opened', 'commits', 'merged']);
        expect(events[2]).toMatchObject({ author: 'carol', baseRef: 'main' });
    });

    test('ends a PR closed without merging with the close', () => {
        const events = buildPRTimeline({
            metadata: metadata({ state: 'closed', closed_at: '2026-01-05T00:00:00Z' }),
            reviews: [],
            comments: [],
        });
        expect(kinds(events)).toEqual(['opened', 'closed']);
    });

    test('an open PR has no end', () => {
        const events = buildPRTimeline({ metadata: metadata(), reviews: [], comments: [] });
        expect(kinds(events)).toEqual(['opened']);
    });
});

describe('summarizeTimeline', () => {
    test('counts commits, comments, reviews and open threads', () => {
        const events = buildPRTimeline({
            metadata: metadata(),
            reviews: [
                review({ id: 1, state: 'CHANGES_REQUESTED' }),
                review({ id: 2, state: 'APPROVED' }),
            ],
            comments: [
                talk({ id: '1' }),
                comment({ id: '2', review_id: 1, resolved: true }),
                comment({ id: '3', review_id: 1, in_reply_to: 2, resolved: true }),
                comment({ id: '4', review_id: 1, path: 'b.ts' }),
            ],
            outdatedComments: [comment({ id: '5', review_id: 1, path: 'c.ts', outdated: true })],
            commits: [commit('a', '2026-01-01T00:00:00Z'), commit('b', '2026-01-01T01:00:00Z')],
        });
        expect(summarizeTimeline(events)).toEqual({
            commits: 2,
            comments: 5,
            reviews: 2,
            threads: 3,
            openThreads: 2,
            openOutdatedThreads: 1,
        });
    });
});

describe('foldTimeline', () => {
    const events = (n: number): TimelineEvent[] =>
        Array.from({ length: n }, (_, i) => ({ kind: 'closed', key: `e${i}`, timestamp: '' }));

    test('shows a short timeline whole', () => {
        const folded = foldTimeline(events(14));
        expect(folded.head).toHaveLength(14);
        expect(folded.hidden).toEqual([]);
    });

    test('keeps the opening and the newest events of a long one', () => {
        const folded = foldTimeline(events(20));
        expect(folded.head.map(e => e.key)).toEqual(['e0']);
        expect(folded.hidden).toHaveLength(11);
        expect(folded.tail.map(e => e.key)).toEqual([
            'e12',
            'e13',
            'e14',
            'e15',
            'e16',
            'e17',
            'e18',
            'e19',
        ]);
    });
});

describe('reviewerStandings', () => {
    test('one line per reviewer, at their weightiest standing, by login', () => {
        const standings = reviewerStandings(
            metadata({
                dismissed_by: ['frank', 'erin'],
                commented_by: ['bob', 'Carol'],
                approved_by: ['Carol'],
                changes_requested_by: ['dana'],
                reviewers: ['bob', 'erin'],
                requested_teams: ['frontend'],
            })
        );
        expect(standings).toEqual([
            // Asked again after commenting: the old review is stale.
            { login: 'bob', state: 'requested' },
            { login: 'Carol', state: 'approved' },
            { login: 'dana', state: 'changes_requested' },
            // Asked again after dismissal: requested outranks dismissed.
            { login: 'erin', state: 'requested' },
            { login: 'frank', state: 'dismissed' },
        ]);
    });

    test('leaves out the author answering their own threads', () => {
        expect(reviewerStandings(metadata({ commented_by: ['alice'] }))).toEqual([]);
    });
});

describe('reviewerGroups', () => {
    const team = (over: Partial<ReviewerTeam> & { name: string }): ReviewerTeam => ({
        slug: over.name.toLowerCase(),
        org: 'acme',
        status: 'pending',
        members: [],
        ...over,
    });

    test("puts each reviewer under every team the server says they're on", () => {
        const groups = reviewerGroups(
            metadata({
                approved_by: ['bob'],
                commented_by: ['carol'],
                reviewers: ['dana', 'erin'],
                requested_teams: ['Frontend', 'Platform'],
                reviewer_teams: [
                    team({ name: 'Docs', status: 'approved', members: ['bob'] }),
                    // A login spelled differently from the review's still
                    // finds its reviewer.
                    team({ name: 'Frontend', members: ['Bob', 'dana'] }),
                    team({ name: 'Platform' }),
                ],
            })
        );

        expect(groups.teams).toEqual([
            {
                key: 'acme/docs',
                name: 'Docs',
                ref: 'acme/docs',
                state: 'approved',
                members: [{ login: 'bob', state: 'approved' }],
            },
            {
                key: 'acme/frontend',
                name: 'Frontend',
                ref: 'acme/frontend',
                state: 'requested',
                // bob again: a reviewer on two of the PR's teams is under both.
                members: [
                    { login: 'bob', state: 'approved' },
                    { login: 'dana', state: 'requested' },
                ],
            },
            {
                key: 'acme/platform',
                name: 'Platform',
                ref: 'acme/platform',
                state: 'requested',
                members: [],
            },
        ]);
        // Only those on none of the teams stand on their own.
        expect(groups.reviewers).toEqual([
            { login: 'carol', state: 'commented' },
            { login: 'erin', state: 'requested' },
        ]);
    });

    test("reads each of the server's team states", () => {
        const states = reviewerGroups(
            metadata({
                reviewer_teams: [
                    team({ name: 'A', status: 'pending' }),
                    team({ name: 'B', status: 'approved' }),
                    team({ name: 'C', status: 'changes_requested' }),
                    team({ name: 'D', status: 'reviewed' }),
                    team({ name: 'E', status: 'something new' }),
                ],
            })
        ).teams.map(t => t.state);
        expect(states).toEqual([
            'requested',
            'approved',
            'changes_requested',
            'reviewed',
            'reviewed',
        ]);
    });

    test('lists a dismissed reviewer under their pending team', () => {
        const groups = reviewerGroups(
            metadata({
                dismissed_by: ['bob'],
                reviewer_teams: [team({ name: 'Platform', status: 'pending', members: ['bob'] })],
            })
        );
        expect(groups.teams).toEqual([
            {
                key: 'acme/platform',
                name: 'Platform',
                ref: 'acme/platform',
                state: 'requested',
                members: [{ login: 'bob', state: 'dismissed' }],
            },
        ]);
        expect(groups.reviewers).toEqual([]);
    });

    test('leaves out members who are not reviewers, the author included', () => {
        const groups = reviewerGroups(
            metadata({
                reviewers: ['bob'],
                reviewer_teams: [team({ name: 'Frontend', members: ['alice', 'bob', 'zed'] })],
            })
        );
        expect(groups.teams[0].members).toEqual([{ login: 'bob', state: 'requested' }]);
        expect(groups.reviewers).toEqual([]);
    });

    test("without the server's teams, lists the requested teams with nobody under them", () => {
        const groups = reviewerGroups(
            metadata({ reviewers: ['bob'], requested_teams: ['Platform', 'Frontend', 'Platform'] })
        );
        expect(groups.teams).toEqual([
            { key: 'Frontend', name: 'Frontend', ref: '', state: 'requested', members: [] },
            { key: 'Platform', name: 'Platform', ref: '', state: 'requested', members: [] },
        ]);
        expect(groups.reviewers).toEqual([{ login: 'bob', state: 'requested' }]);
        // An empty list from the server reads the same way.
        expect(
            reviewerGroups(metadata({ requested_teams: ['Frontend'], reviewer_teams: [] })).teams
        ).toHaveLength(1);
    });
});

describe('commit helpers', () => {
    test('split a message into its title and body', () => {
        const message = 'Fix the thing\n\nIt was broken.\nNow it is not.';
        expect(commitTitle(message)).toBe('Fix the thing');
        expect(commitBody(message)).toBe('It was broken.\nNow it is not.');
        expect(commitBody('Just a title')).toBe('');
        expect(shortSha('0123456789abcdef')).toBe('0123456');
    });
});

describe('hunkTail', () => {
    test('quotes the last lines of a hunk, without its header', () => {
        const hunk = '@@ -1,5 +1,6 @@\n a\n b\n-c\n+C\n+D\n e\n';
        expect(hunkTail(hunk)).toEqual([
            { kind: 'deletion', text: 'c' },
            { kind: 'addition', text: 'C' },
            { kind: 'addition', text: 'D' },
            { kind: 'context', text: 'e' },
        ]);
        expect(hunkTail('')).toEqual([]);
        expect(hunkTail('@@ -1 +1 @@\n+x\n\\ No newline at end of file', 2)).toEqual([
            { kind: 'addition', text: 'x' },
        ]);
    });
});

describe('the Conversation fold', () => {
    test('is remembered', () => {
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
            expect(loadConversationCollapsed()).toBe(false);
            saveConversationCollapsed(true);
            expect(loadConversationCollapsed()).toBe(true);
            saveConversationCollapsed(false);
            expect(loadConversationCollapsed()).toBe(false);
        } finally {
            if (original) Object.defineProperty(globalThis, 'localStorage', original);
            else delete (globalThis as { localStorage?: unknown }).localStorage;
        }
    });
});
