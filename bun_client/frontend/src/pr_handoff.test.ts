import { describe, expect, test } from 'bun:test';
import { HANDOFF_MAX_AGE_MS, handOffPR, takeHandedPR } from './pr_handoff';

describe('PR hand-off', () => {
    test('the review opening the PR takes it, once', () => {
        handOffPR('acme', 'widgets', 42, { diff: 'x' }, 1000);
        expect(takeHandedPR<{ diff: string }>('acme', 'widgets', 42, 1500)).toEqual({ diff: 'x' });
        expect(takeHandedPR('acme', 'widgets', 42, 1500)).toBeNull();
    });

    test('another PR gets nothing, and the hand-off is dropped', () => {
        handOffPR('acme', 'widgets', 42, { diff: 'x' }, 1000);
        expect(takeHandedPR('acme', 'widgets', 43, 1000)).toBeNull();
        expect(takeHandedPR('acme', 'widgets', 42, 1000)).toBeNull();
    });

    test('a stale payload is fetched afresh', () => {
        handOffPR('acme', 'widgets', 42, { diff: 'x' }, 1000);
        expect(takeHandedPR('acme', 'widgets', 42, 1000 + HANDOFF_MAX_AGE_MS + 1)).toBeNull();
    });
});
