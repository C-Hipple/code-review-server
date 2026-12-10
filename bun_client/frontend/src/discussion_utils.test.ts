import { expect, test, describe } from 'bun:test';
import {
    buildReplyTree,
    flattenReplyTree,
    groupIntoThreads,
    relativeTime,
    replyTargetFor,
    summarizeThread,
} from './discussion_utils';
import type { Comment } from './components/review/types';

const comment = (over: Partial<Comment> & { id: string }): Comment => ({
    author: 'alice',
    body: 'body',
    path: 'src/a.ts',
    position: '5',
    in_reply_to: 0,
    created_at: '2026-01-01T00:00:00Z',
    outdated: false,
    diff_hunk: '',
    ...over,
});

describe('groupIntoThreads', () => {
    test('keeps a reply to a reply in its root thread', () => {
        const comments = [
            comment({ id: '1' }),
            comment({ id: '2', in_reply_to: 1 }),
            // Replying to a thread targets its last comment, so nesting is real.
            comment({ id: '3', in_reply_to: 2 }),
        ];
        const threads = groupIntoThreads(comments);
        expect(threads.length).toBe(1);
        expect(threads[0].map(c => c.id)).toEqual(['1', '2', '3']);
    });

    test('separates independent roots on the same line', () => {
        const threads = groupIntoThreads([
            comment({ id: '1' }),
            comment({ id: '2' }),
            comment({ id: '3', in_reply_to: 1 }),
        ]);
        expect(threads.length).toBe(2);
        expect(threads[0].map(c => c.id)).toEqual(['1', '3']);
        expect(threads[1].map(c => c.id)).toEqual(['2']);
    });

    test('promotes an orphaned reply to its own thread', () => {
        const threads = groupIntoThreads([comment({ id: '9', in_reply_to: 404 })]);
        expect(threads.length).toBe(1);
        expect(threads[0][0].id).toBe('9');
    });

    test('puts the root first even when replies arrive before it', () => {
        const threads = groupIntoThreads([
            comment({ id: '2', in_reply_to: 1 }),
            comment({ id: '1' }),
        ]);
        expect(threads[0].map(c => c.id)).toEqual(['1', '2']);
    });

    test('does not hang on a reply cycle', () => {
        const threads = groupIntoThreads([
            comment({ id: '1', in_reply_to: 2 }),
            comment({ id: '2', in_reply_to: 1 }),
        ]);
        expect(threads.flat().length).toBe(2);
    });

    test('loses no comments', () => {
        const comments = [
            comment({ id: '1' }),
            comment({ id: '2', in_reply_to: 1 }),
            comment({ id: '3', in_reply_to: 2 }),
            comment({ id: '4' }),
            comment({ id: '5', in_reply_to: 99 }),
        ];
        expect(groupIntoThreads(comments).flat().length).toBe(comments.length);
    });
});

describe('replyTargetFor', () => {
    test('answers the last comment in a thread GitHub knows about', () => {
        const target = replyTargetFor([
            comment({ id: '2147483001' }),
            comment({ id: '2147483002', author: 'bob', in_reply_to: 2147483001 }),
        ]);
        expect(target?.id).toBe('2147483002');
    });

    test('skips back over pending local replies', () => {
        // A local id is a row id in the server's database; sending it as
        // in_reply_to gets the reply rejected and dropped when the review
        // is submitted.
        const target = replyTargetFor([
            comment({ id: '2147483001' }),
            comment({ id: '2147483002', author: 'bob', in_reply_to: 2147483001 }),
            comment({ id: '7', author: 'local', in_reply_to: 2147483002 }),
        ]);
        expect(target?.id).toBe('2147483002');
    });

    test('falls back to the last comment when the thread is all local', () => {
        const target = replyTargetFor([
            comment({ id: '7', author: 'local' }),
            comment({ id: '8', author: 'local', in_reply_to: 7 }),
        ]);
        expect(target?.id).toBe('8');
    });

    test('returns undefined for an empty thread', () => {
        expect(replyTargetFor([])).toBeUndefined();
    });
});

describe('buildReplyTree', () => {
    test('nests each reply under what it answered', () => {
        const thread = [
            comment({ id: '1' }),
            comment({ id: '2', in_reply_to: 1 }),
            comment({ id: '3', in_reply_to: 2 }),
            comment({ id: '4', in_reply_to: 1 }),
        ];
        const roots = buildReplyTree(thread);
        expect(roots.length).toBe(1);
        expect(roots[0].replies.map(n => n.comment.id)).toEqual(['2', '4']);
        expect(roots[0].replies[0].replies.map(n => n.comment.id)).toEqual(['3']);
    });

    test('records depth for indentation', () => {
        const flat = flattenReplyTree(
            buildReplyTree([
                comment({ id: '1' }),
                comment({ id: '2', in_reply_to: 1 }),
                comment({ id: '3', in_reply_to: 2 }),
            ])
        );
        expect(flat.map(n => [n.comment.id, n.depth])).toEqual([
            ['1', 0],
            ['2', 1],
            ['3', 2],
        ]);
    });

    test('hangs a reply with a missing parent off the top level', () => {
        const roots = buildReplyTree([comment({ id: '1' }), comment({ id: '2', in_reply_to: 77 })]);
        expect(roots.map(n => n.comment.id)).toEqual(['1', '2']);
    });

    test('renders in parent-then-replies order', () => {
        const flat = flattenReplyTree(
            buildReplyTree([
                comment({ id: '1' }),
                comment({ id: '2', in_reply_to: 1 }),
                comment({ id: '3', in_reply_to: 1 }),
                comment({ id: '4', in_reply_to: 2 }),
            ])
        );
        expect(flat.map(n => n.comment.id)).toEqual(['1', '2', '4', '3']);
    });

    test('handles an empty thread', () => {
        expect(buildReplyTree([])).toEqual([]);
    });
});

describe('summarizeThread', () => {
    test('treats resolution as a property of the whole thread', () => {
        const summary = summarizeThread([
            comment({ id: '1', resolved: true, resolved_by: 'bob' }),
            comment({ id: '2', in_reply_to: 1, author: 'carol' }),
        ]);
        expect(summary.resolved).toBe(true);
        expect(summary.resolvedBy).toBe('bob');
        expect(summary.participants).toEqual(['alice', 'carol']);
    });

    test('is outdated when any comment in it is', () => {
        const summary = summarizeThread([
            comment({ id: '1' }),
            comment({ id: '2', in_reply_to: 1, outdated: true }),
        ]);
        expect(summary.outdated).toBe(true);
        expect(summary.resolved).toBe(false);
    });
});

describe('relativeTime', () => {
    const now = new Date('2026-01-10T12:00:00Z');
    test('says yesterday for a day ago', () => {
        expect(relativeTime('2026-01-09T12:00:00Z', now)).toBe('yesterday');
    });
    test('counts days', () => {
        expect(relativeTime('2026-01-06T12:00:00Z', now)).toBe('4 days ago');
    });
    test('counts hours', () => {
        expect(relativeTime('2026-01-10T09:00:00Z', now)).toBe('3 hours ago');
    });
    test('returns empty for missing or zero timestamps', () => {
        expect(relativeTime('', now)).toBe('');
        expect(relativeTime('0001-01-01T00:00:00Z', now)).toBe('');
    });
});
