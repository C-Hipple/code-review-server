import { expect, test, describe } from 'bun:test';
import { mapReviewEase, REVIEW_EASE_LEVELS, reviewEaseDisplay } from './design/styles/utils';
import {
    PINNED_SECTION,
    authorLogin,
    ciFailingTitle,
    countByState,
    facetsByOpenCount,
    formatRelativeTime,
    formatRerunSectionMessage,
    formatStateFilterLabel,
    groupBySection,
    itemMatchesQuery,
    itemMatchesReviewEase,
    itemMatchesStates,
    loadPRListViewState,
    loadStateFilter,
    parseGitHubPRUrl,
    parsePRListViewState,
    parseStateFilter,
    parseTags,
    prState,
    reviewEaseFacets,
    reviewEaseLevel,
    repoUrls,
    savePRListViewState,
    saveStateFilter,
    serializePRListViewState,
    serializeStateFilter,
    toggleStateFilter,
    uniqueValues,
} from './pr_list_utils';
import type { ReviewItem } from './pr_list_utils';

function item(overrides: Partial<ReviewItem> = {}): ReviewItem {
    return {
        section: 'Open PRs',
        status: 'TODO',
        tags: 'code-review-server',
        title: 'Add test files',
        owner: 'C-Hipple',
        repo: 'code-review-server',
        number: 83,
        author: 'C-Hipple',
        url: 'https://github.com/C-Hipple/code-review-server/pull/83',
        ...overrides,
    };
}

describe('itemMatchesQuery with required teams', () => {
    const withTeams = item({
        required_teams: [
            {
                name: 'Platform Eng',
                slug: 'platform-eng',
                org: 'acme',
                status: 'pending',
                mine: true,
                personal: false,
            },
        ],
    });

    test('matches a required team by name or slug', () => {
        expect(itemMatchesQuery(withTeams, 'platform eng')).toBe(true);
        expect(itemMatchesQuery(withTeams, 'platform-eng')).toBe(true);
    });

    test('still rejects what no field carries', () => {
        expect(itemMatchesQuery(withTeams, 'security')).toBe(false);
    });
});

describe('parseTags', () => {
    test('parses a JSON-encoded tag array from the Go backend', () => {
        expect(parseTags('["code-review-server","merged"]')).toEqual([
            'code-review-server',
            'merged',
        ]);
        expect(parseTags(' ["Repo", " Draft "] ')).toEqual(['repo', 'draft']);
    });

    test('splits and normalizes a comma-joined tag string', () => {
        expect(parseTags('code-review-server, Merged ')).toEqual(['code-review-server', 'merged']);
    });

    test('returns an empty list for missing tags', () => {
        expect(parseTags(undefined)).toEqual([]);
        expect(parseTags('')).toEqual([]);
    });
});

describe('prState', () => {
    test('TODO is open', () => {
        expect(prState(item({ status: 'TODO' }))).toBe('open');
    });

    test('WAITING is a draft', () => {
        expect(prState(item({ status: 'WAITING' }))).toBe('draft');
    });

    test('DONE with a merged tag is merged', () => {
        expect(prState(item({ status: 'DONE', tags: 'code-review-server,merged' }))).toBe('merged');
        expect(prState(item({ status: 'DONE', tags: '["code-review-server","merged"]' }))).toBe(
            'merged'
        );
    });

    test('DONE without a merged tag is closed', () => {
        expect(prState(item({ status: 'DONE' }))).toBe('closed');
    });

    test('CANCELLED is closed', () => {
        expect(prState(item({ status: 'CANCELLED' }))).toBe('closed');
    });

    test('falls back to the tags for statuses the server does not emit', () => {
        expect(prState(item({ status: 'PROGRESS', tags: 'repo,draft' }))).toBe('draft');
        expect(prState(item({ status: 'PROGRESS', tags: 'repo,merged' }))).toBe('merged');
    });

    test('treats an unknown status as open rather than dropping the item', () => {
        expect(prState(item({ status: 'BLOCKED' }))).toBe('open');
        expect(prState(item({ status: '' }))).toBe('open');
    });

    test('does not confuse a repo named like a tag with the tag itself', () => {
        expect(prState(item({ status: 'TODO', tags: 'mergedeep' }))).toBe('open');
    });
});

describe('countByState', () => {
    test('buckets every item', () => {
        const counts = countByState([
            item({ status: 'TODO' }),
            item({ status: 'TODO' }),
            item({ status: 'WAITING' }),
            item({ status: 'DONE', tags: 'repo,merged' }),
            item({ status: 'DONE' }),
        ]);
        expect(counts).toEqual({ open: 2, draft: 1, merged: 1, closed: 1 });
    });

    test('is all zeroes for no items', () => {
        expect(countByState([])).toEqual({ open: 0, draft: 0, merged: 0, closed: 0 });
    });
});

describe('state filter helpers', () => {
    const labels = { open: 'Open', draft: 'Draft', merged: 'Merged', closed: 'Closed' };

    test('parseStateFilter defaults to open and accepts legacy and multi-state values', () => {
        expect(parseStateFilter(null)).toEqual(new Set(['open']));
        expect(parseStateFilter('all')).toEqual(new Set());
        expect(parseStateFilter('draft')).toEqual(new Set(['draft']));
        expect(parseStateFilter('open,draft')).toEqual(new Set(['open', 'draft']));
        expect(parseStateFilter(' draft , closed ')).toEqual(new Set(['draft', 'closed']));
        expect(parseStateFilter('open,draft,merged,closed')).toEqual(new Set());
        expect(parseStateFilter('bogus')).toEqual(new Set(['open']));
        expect(parseStateFilter('')).toEqual(new Set(['open']));
        expect(parseStateFilter('open,bogus')).toEqual(new Set(['open']));
    });

    test('serializeStateFilter uses canonical order and "all" for empty or full sets', () => {
        expect(serializeStateFilter(new Set())).toBe('all');
        expect(serializeStateFilter(new Set(['open']))).toBe('open');
        expect(serializeStateFilter(new Set(['draft', 'open']))).toBe('open,draft');
        expect(serializeStateFilter(new Set(['open', 'draft', 'merged', 'closed']))).toBe('all');
    });

    test('toggleStateFilter adds, removes, and collapses empty or full sets to Everything', () => {
        const openAndDraft = toggleStateFilter(new Set(['open']), 'draft');
        expect(openAndDraft).toEqual(new Set(['open', 'draft']));

        const draftOnly = toggleStateFilter(openAndDraft, 'open');
        expect(draftOnly).toEqual(new Set(['draft']));

        // Deselecting the last state falls back to Everything (empty set).
        expect(toggleStateFilter(draftOnly, 'draft')).toEqual(new Set());

        // Selecting from Everything narrows to just that state.
        expect(toggleStateFilter(new Set(), 'merged')).toEqual(new Set(['merged']));

        // Selecting all four states collapses to Everything.
        expect(toggleStateFilter(new Set(['open', 'draft', 'merged']), 'closed')).toEqual(
            new Set()
        );
    });

    test('itemMatchesStates matches everything when empty and any selected state otherwise', () => {
        const open = item({ status: 'TODO' });
        const draft = item({ status: 'WAITING' });
        const merged = item({ status: 'DONE', tags: 'repo,merged' });

        expect(itemMatchesStates(open, new Set())).toBe(true);
        expect(itemMatchesStates(draft, new Set())).toBe(true);
        expect(itemMatchesStates(merged, new Set())).toBe(true);

        const openOrDraft = new Set<'open' | 'draft' | 'merged' | 'closed'>(['open', 'draft']);
        expect(itemMatchesStates(open, openOrDraft)).toBe(true);
        expect(itemMatchesStates(draft, openOrDraft)).toBe(true);
        expect(itemMatchesStates(merged, openOrDraft)).toBe(false);
    });

    test('formatStateFilterLabel formats zero, one, two, and three selected states', () => {
        expect(formatStateFilterLabel(new Set(), labels)).toBe('');
        expect(formatStateFilterLabel(new Set(['open']), labels)).toBe('Open');
        expect(formatStateFilterLabel(new Set(['draft', 'open']), labels)).toBe('Open or Draft');
        expect(formatStateFilterLabel(new Set(['closed', 'open', 'draft']), labels)).toBe(
            'Open, Draft, or Closed'
        );
        expect(formatStateFilterLabel(new Set(['open', 'draft', 'merged', 'closed']), labels)).toBe(
            ''
        );
    });
});

describe('authorLogin', () => {
    test('strips the parenthesized full name', () => {
        expect(authorLogin('C-Hipple (Chris Hipple)')).toBe('C-Hipple');
    });

    test('leaves a bare login alone', () => {
        expect(authorLogin('test-user-afk')).toBe('test-user-afk');
        expect(authorLogin(undefined)).toBe('');
    });
});

describe('formatRelativeTime', () => {
    const now = new Date('2026-08-06T12:00:00');

    test('sub-minute is "just now"', () => {
        expect(formatRelativeTime('2026-08-06T11:59:30', now)).toBe('just now');
    });

    test('minutes within the hour', () => {
        expect(formatRelativeTime('2026-08-06T11:46:00', now)).toBe('14m');
    });

    test('earlier the same calendar day is "today"', () => {
        expect(formatRelativeTime('2026-08-06T02:00:00', now)).toBe('today');
    });

    test('the previous calendar day is "yesterday"', () => {
        expect(formatRelativeTime('2026-08-05T23:00:00', now)).toBe('yesterday');
    });

    test('days, weeks, months and years', () => {
        expect(formatRelativeTime('2026-08-03T12:00:00', now)).toBe('3d');
        expect(formatRelativeTime('2026-07-20T12:00:00', now)).toBe('2w');
        expect(formatRelativeTime('2026-03-06T12:00:00', now)).toBe('5mo');
        expect(formatRelativeTime('2024-08-06T12:00:00', now)).toBe('2y');
    });

    test('empty for missing, unparseable, or zero timestamps', () => {
        expect(formatRelativeTime(undefined, now)).toBe('');
        expect(formatRelativeTime('', now)).toBe('');
        expect(formatRelativeTime('not a date', now)).toBe('');
        expect(formatRelativeTime('0001-01-01T00:00:00Z', now)).toBe('');
    });
});

describe('itemMatchesQuery', () => {
    test('matches title, repo, owner and author case-insensitively', () => {
        expect(itemMatchesQuery(item(), 'test files')).toBe(true);
        expect(itemMatchesQuery(item(), 'CODE-REVIEW')).toBe(true);
        expect(itemMatchesQuery(item(), 'c-hipple')).toBe(true);
        expect(itemMatchesQuery(item(), 'nothing here')).toBe(false);
    });

    test('matches the PR number by prefix, with or without a leading hash', () => {
        expect(itemMatchesQuery(item({ number: 83 }), '#83')).toBe(true);
        expect(itemMatchesQuery(item({ number: 83 }), '83')).toBe(true);
        expect(itemMatchesQuery(item({ number: 830 }), '83')).toBe(true);
        expect(itemMatchesQuery(item({ number: 83 }), '99')).toBe(false);
    });

    test('an empty query matches everything', () => {
        expect(itemMatchesQuery(item(), '   ')).toBe(true);
    });
});

describe('facetsByOpenCount', () => {
    const items = [
        item({ repo: 'diff-lsp', status: 'TODO' }),
        item({ repo: 'diff-lsp', status: 'TODO' }),
        item({ repo: 'diff-lsp', status: 'DONE', tags: 'diff-lsp,merged' }),
        item({ repo: 'gtdbot', status: 'TODO' }),
        item({ repo: 'archived', status: 'DONE', tags: 'archived,merged' }),
        item({ repo: 'code-review-server', status: 'TODO' }),
    ];

    test('orders by open count, then alphabetically', () => {
        expect(facetsByOpenCount(items, i => i.repo)).toEqual([
            { value: 'diff-lsp', openCount: 2 },
            { value: 'code-review-server', openCount: 1 },
            { value: 'gtdbot', openCount: 1 },
            { value: 'archived', openCount: 0 },
        ]);
    });

    test('keeps values whose PRs are all closed, at a count of zero', () => {
        const facets = facetsByOpenCount(items, i => i.repo);
        expect(facets.find(f => f.value === 'archived')).toEqual({
            value: 'archived',
            openCount: 0,
        });
    });

    test('keys through a projection, so authors fold to their login', () => {
        const authors = [
            item({ author: 'zoe (Zoe Q)', status: 'TODO' }),
            item({ author: 'zoe', status: 'TODO' }),
            item({ author: '', status: 'TODO' }),
        ];
        expect(facetsByOpenCount(authors, i => authorLogin(i.author))).toEqual([
            { value: 'zoe', openCount: 2 },
        ]);
    });

    test('is empty for no items', () => {
        expect(facetsByOpenCount([], i => i.repo)).toEqual([]);
    });
});

describe('reviewEaseLevel', () => {
    test('reads each rating case-insensitively', () => {
        expect(reviewEaseLevel(item({ review_ease: 'easy' }))).toBe('easy');
        expect(reviewEaseLevel(item({ review_ease: 'Medium' }))).toBe('medium');
        expect(reviewEaseLevel(item({ review_ease: 'HARD' }))).toBe('hard');
    });

    test('is null for an unrated PR or a rating it does not know', () => {
        expect(reviewEaseLevel(item())).toBeNull();
        expect(reviewEaseLevel(item({ review_ease: '' }))).toBeNull();
        expect(reviewEaseLevel(item({ review_ease: '42' }))).toBeNull();
    });

    test('offers the pill each level is shown with in a row', () => {
        for (const level of REVIEW_EASE_LEVELS) {
            expect(mapReviewEase(level)).toEqual(reviewEaseDisplay(level));
        }
    });
});

describe('itemMatchesReviewEase', () => {
    const easy = item({ review_ease: 'easy' });
    const hard = item({ review_ease: 'hard' });
    const unrated = item({ review_ease: '' });

    test('no level selected matches everything, rated or not', () => {
        for (const i of [easy, hard, unrated]) {
            expect(itemMatchesReviewEase(i, new Set())).toBe(true);
        }
    });

    test('matches any of the selected levels', () => {
        const levels = new Set(['easy', 'medium']);
        expect(itemMatchesReviewEase(easy, levels)).toBe(true);
        expect(itemMatchesReviewEase(hard, levels)).toBe(false);
    });

    test('an unrated PR matches no level', () => {
        expect(itemMatchesReviewEase(unrated, new Set(['easy', 'medium', 'hard']))).toBe(false);
    });
});

describe('reviewEaseFacets', () => {
    test('lists every level easiest first, counting the open PRs rated it', () => {
        const facets = reviewEaseFacets([
            item({ review_ease: 'hard' }),
            item({ review_ease: 'hard' }),
            item({ review_ease: 'easy' }),
            item({ review_ease: 'easy', status: 'WAITING' }),
            item({ review_ease: 'medium', status: 'DONE', tags: 'repo,merged' }),
            item({ review_ease: '' }),
        ]);
        // Scale order, not count order, and a level nobody open is rated stays at zero.
        expect(facets).toEqual([
            { value: 'easy', openCount: 1 },
            { value: 'medium', openCount: 0 },
            { value: 'hard', openCount: 2 },
        ]);
    });

    test('is every level at zero for no items', () => {
        expect(reviewEaseFacets([]).map(f => f.openCount)).toEqual([0, 0, 0]);
    });
});

describe('repoUrls', () => {
    test("reads each repo's page off its PR URL", () => {
        const urls = repoUrls([
            item({ repo: 'diff-lsp', url: 'https://github.com/C-Hipple/diff-lsp/pull/12' }),
            item({ repo: 'tools', owner: 'corp', url: 'https://ghe.corp.com/corp/tools/pull/3' }),
        ]);
        expect(urls.get('diff-lsp')).toBe('https://github.com/C-Hipple/diff-lsp');
        // An enterprise host is kept, not swapped for github.com.
        expect(urls.get('tools')).toBe('https://ghe.corp.com/corp/tools');
    });

    test('falls back to github.com from the owner when the URL is no PR', () => {
        const urls = repoUrls([item({ repo: 'gtdbot', owner: 'C-Hipple', url: '' })]);
        expect(urls.get('gtdbot')).toBe('https://github.com/C-Hipple/gtdbot');
    });

    test('keeps the first place for a short name and skips what names none', () => {
        const urls = repoUrls([
            item({ repo: 'tools', url: 'https://github.com/first/tools/pull/1' }),
            item({ repo: 'tools', url: 'https://github.com/second/tools/pull/2' }),
            item({ repo: 'orphan', owner: '', url: '' }),
            item({ repo: '', url: '' }),
        ]);
        expect(Array.from(urls)).toEqual([['tools', 'https://github.com/first/tools']]);
    });
});

describe('uniqueValues', () => {
    test('dedupes, sorts case-insensitively, and drops blanks', () => {
        const items = [
            item({ author: 'zoe' }),
            item({ author: 'Adam' }),
            item({ author: 'zoe' }),
            item({ author: '' }),
        ];
        expect(uniqueValues(items, 'author')).toEqual(['Adam', 'zoe']);
    });
});

describe('groupBySection', () => {
    test('keeps the order the server sent sections in', () => {
        const grouped = groupBySection([
            item({ section: 'Open PRs', number: 1 }),
            item({ section: 'WaitingOnAuthor', number: 2 }),
            item({ section: 'Open PRs', number: 3 }),
        ]);
        expect(grouped.map(s => s.name)).toEqual(['Open PRs', 'WaitingOnAuthor']);
        expect(grouped[0].items.map(i => i.number)).toEqual([1, 3]);
    });

    test('files section-less items under Other as non-rerunnable', () => {
        const synthetic = groupBySection([item({ section: '' })])[0];
        expect(synthetic.name).toBe('Other');
        expect(synthetic.rerunnable).toBe(false);

        const real = groupBySection([item({ section: 'Other' })])[0];
        expect(real.name).toBe('Other');
        expect(real.rerunnable).toBe(true);
    });
});

describe('parseGitHubPRUrl', () => {
    test('parses a pull request URL', () => {
        expect(parseGitHubPRUrl('https://github.com/C-Hipple/diff-lsp/pull/12')).toEqual({
            owner: 'C-Hipple',
            repo: 'diff-lsp',
            number: 12,
        });
    });

    test('returns null for anything else', () => {
        expect(parseGitHubPRUrl('diff-lsp')).toBeNull();
        expect(parseGitHubPRUrl('https://github.com/C-Hipple/diff-lsp')).toBeNull();
    });
});

describe('ciFailingTitle', () => {
    test('no pill unless CI is failing', () => {
        expect(ciFailingTitle(item())).toBeNull();
        expect(ciFailingTitle(item({ ci_status: '' }))).toBeNull();
        expect(ciFailingTitle(item({ ci_status: 'pending' }))).toBeNull();
        expect(ciFailingTitle(item({ ci_status: 'success' }))).toBeNull();
    });

    test('names the failed checks', () => {
        expect(
            ciFailingTitle(item({ ci_status: 'failure', ci_failed_checks: ['lint', 'test'] }))
        ).toBe('CI failing: lint, test');
    });

    test('a failure without names still says so', () => {
        expect(ciFailingTitle(item({ ci_status: 'failure' }))).toBe('CI failing');
    });

    test('a long list is cut short', () => {
        const checks = ['a', 'b', 'c', 'd', 'e', 'f', 'g'];
        expect(ciFailingTitle(item({ ci_status: 'failure', ci_failed_checks: checks }))).toBe(
            'CI failing: a, b, c, d, e and 2 more'
        );
    });
});

describe('PR list view state persistence', () => {
    test('parsePRListViewState returns empty defaults for missing or malformed input', () => {
        const empty = {
            query: '',
            repos: new Set<string>(),
            authors: new Set<string>(),
            ease: new Set<string>(),
            collapsedSections: new Set<string>(),
        };
        expect(parsePRListViewState(null)).toEqual(empty);
        expect(parsePRListViewState('')).toEqual(empty);
        expect(parsePRListViewState('{not json')).toEqual(empty);
        expect(parsePRListViewState('[]')).toEqual(empty);
        expect(parsePRListViewState('"hello"')).toEqual(empty);
    });

    test('round-trips query, filters, and collapsed sections including values with commas', () => {
        const state = {
            query: 'refactor, build',
            repos: new Set(['widgets', 'repo,with,comma']),
            authors: new Set(['alice', 'bob']),
            ease: new Set(['easy', 'hard']),
            collapsedSections: new Set(['Needs Review', 'Waiting, On Author']),
        };
        const serialized = serializePRListViewState(state);
        expect(parsePRListViewState(serialized)).toEqual(state);
    });

    test('filters out invalid types, empty strings, and unknown review-ease levels', () => {
        const parsed = parsePRListViewState(
            JSON.stringify({
                query: 123,
                repos: ['widgets', '', 42, null],
                authors: 'not-an-array',
                ease: ['easy', 'impossible', '', 99],
                collapsedSections: ['Needs Review', ''],
            })
        );
        expect(parsed).toEqual({
            query: '',
            repos: new Set(['widgets']),
            authors: new Set(),
            ease: new Set(['easy']),
            collapsedSections: new Set(['Needs Review']),
        });
    });

    test('load/save helpers persist to localStorage and ignore storage errors', () => {
        const store = new Map<string, string>();
        const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
        Object.defineProperty(globalThis, 'localStorage', {
            configurable: true,
            value: {
                getItem: (key: string) => store.get(key) ?? null,
                setItem: (key: string, value: string) => {
                    store.set(key, value);
                },
            },
        });
        try {
            const state = {
                query: 'gadget',
                repos: new Set(['gadgets']),
                authors: new Set(['dave']),
                ease: new Set(['medium']),
                collapsedSections: new Set(['My PRs']),
            };
            savePRListViewState(state);
            expect(loadPRListViewState()).toEqual(state);

            saveStateFilter(new Set(['open', 'draft']));
            expect(loadStateFilter()).toEqual(new Set(['open', 'draft']));
        } finally {
            if (original) Object.defineProperty(globalThis, 'localStorage', original);
            else delete (globalThis as { localStorage?: unknown }).localStorage;
        }

        // Blocked storage falls back cleanly instead of throwing.
        Object.defineProperty(globalThis, 'localStorage', {
            configurable: true,
            value: {
                getItem: () => {
                    throw new Error('blocked');
                },
                setItem: () => {
                    throw new Error('blocked');
                },
            },
        });
        try {
            expect(loadPRListViewState()).toEqual({
                query: '',
                repos: new Set(),
                authors: new Set(),
                ease: new Set(),
                collapsedSections: new Set(),
            });
            expect(loadStateFilter()).toEqual(new Set(['open']));
            expect(() =>
                savePRListViewState({
                    query: 'x',
                    repos: new Set(),
                    authors: new Set(),
                    ease: new Set(),
                    collapsedSections: new Set(),
                })
            ).not.toThrow();
            expect(() => saveStateFilter(new Set(['open']))).not.toThrow();
        } finally {
            if (original) Object.defineProperty(globalThis, 'localStorage', original);
            else delete (globalThis as { localStorage?: unknown }).localStorage;
        }
    });
});

describe('formatRerunSectionMessage', () => {
    test('reports non-zero change counts in order', () => {
        expect(
            formatRerunSectionMessage('Needs Review', { added: 2, updated: 1, deleted: 3 })
        ).toBe('Re-ran Needs Review (2 added, 1 updated, 3 removed)');
        expect(formatRerunSectionMessage('My PRs', { added: 0, updated: 1, deleted: 0 })).toBe(
            'Re-ran My PRs (1 updated)'
        );
    });

    test('notes when nothing changed', () => {
        expect(
            formatRerunSectionMessage('Needs Review', { added: 0, updated: 0, deleted: 0 })
        ).toBe('Re-ran Needs Review (no changes)');
    });
});

describe('pinned section items', () => {
    test('always pass lifecycle state filters even when draft or merged', () => {
        const pinnedDraft = item({
            section: PINNED_SECTION,
            status: 'WAITING',
            tags: '["code-review-server","draft"]',
            pinned: true,
        });
        const pinnedMerged = item({
            section: PINNED_SECTION,
            status: 'DONE',
            tags: '["code-review-server","merged"]',
            pinned: true,
        });
        expect(itemMatchesStates(pinnedDraft, new Set(['open']))).toBe(true);
        expect(itemMatchesStates(pinnedMerged, new Set(['open']))).toBe(true);
    });

    test('groupBySection keeps pinned above the first section and non-rerunnable', () => {
        const sections = groupBySection([
            item({ section: PINNED_SECTION, number: 1, pinned: true }),
            item({ section: 'Needs Review', number: 2 }),
            item({ section: 'My PRs', number: 3 }),
        ]);
        expect(sections.map(s => s.name)).toEqual([PINNED_SECTION, 'Needs Review', 'My PRs']);
        expect(sections[0].rerunnable).toBe(false);
        expect(sections[1].rerunnable).toBe(true);
    });
});
