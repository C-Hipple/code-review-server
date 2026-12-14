import { describe, expect, test } from 'bun:test';
import {
    afterExpanding,
    allot,
    allShown,
    diffSections,
    INITIAL_ROWS,
    MAX_EXPANDED_AT_ONCE,
    showThrough,
    showWhole,
    startShown,
} from './diff_progress';
import { parseDiff } from './diff_utils';

/** A diff of `files`, each with `rows` added lines in one hunk. */
function diffOf(files: [string, number][]): string {
    return files
        .map(([path, rows]) =>
            [
                `diff --git a/${path} b/${path}`,
                'index 1111111..2222222 100644',
                `--- a/${path}`,
                `+++ b/${path}`,
                `@@ -0,0 +1,${rows} @@`,
                ...Array.from({ length: rows }, (_, i) => `+line ${i + 1}`),
            ].join('\n')
        )
        .join('\n');
}

const none = new Set<string>();

describe('diffSections', () => {
    test('one section per file, its body the lines after the header', () => {
        const lines = parseDiff(
            diffOf([
                ['a.go', 3],
                ['b.go', 5],
            ])
        );
        const sections = diffSections(lines);
        expect(sections.map(s => [s.key, s.bodyLength, s.hasHeader])).toEqual([
            [
                'a.go',
                lines.findIndex(l => l.file === 'b.go' && l.lineType === 'file-header') - 1,
                true,
            ],
            ['b.go', expect.any(Number), true],
        ]);
        expect(sections[0].start).toBe(0);
        expect(sections[1].end).toBe(lines.length);
        // Every line belongs to exactly one section.
        expect(sections.reduce((n, s) => n + (s.end - s.start), 0)).toBe(lines.length);
    });

    test('an empty diff has no sections', () => {
        expect(diffSections([])).toEqual([]);
    });
});

describe('allot', () => {
    test('draws rows in diff order, up to the budget', () => {
        const sections = diffSections(
            parseDiff(
                diffOf([
                    ['a.go', 100],
                    ['b.go', 100],
                    ['c.go', 100],
                ])
            )
        );
        const shown = allot(sections, new Map(), none, 150)!;
        expect(shown.get('a.go')).toBe(sections[0].bodyLength);
        expect(shown.get('b.go')).toBe(150 - sections[0].bodyLength);
        expect(shown.has('c.go')).toBe(false);
    });

    test('skips collapsed files and says when nothing is left', () => {
        const sections = diffSections(
            parseDiff(
                diffOf([
                    ['a.go', 10],
                    ['b.go', 10],
                ])
            )
        );
        const shown = allot(sections, new Map(), new Set(['a.go']), 1000)!;
        expect(shown.has('a.go')).toBe(false);
        expect(allShown(sections, shown, new Set(['a.go']))).toBe(true);
        expect(allot(sections, shown, new Set(['a.go']), 1000)).toBeNull();
    });
});

describe('startShown', () => {
    const sections = diffSections(
        parseDiff(
            diffOf([
                ['a.go', 500],
                ['b.go', 500],
            ])
        )
    );
    const all = new Map(sections.map(s => [s.key, s.bodyLength]));

    test('a new PR starts with the first screenful', () => {
        const shown = startShown(sections, null, none);
        expect(shown.get('a.go')).toBe(INITIAL_ROWS);
        expect(shown.has('b.go')).toBe(false);
    });

    test('a new diff of the same PR keeps what was drawn', () => {
        expect(startShown(sections, { sections, shown: all }, none)).toEqual(all);
    });

    test('a file drawn whole stays whole when it gains lines', () => {
        // An expanded hunk adds context lines to b.go.
        const grown = diffSections(
            parseDiff(
                diffOf([
                    ['a.go', 500],
                    ['b.go', 520],
                ])
            )
        );
        const shown = startShown(grown, { sections, shown: all }, none);
        expect(shown.get('b.go')).toBe(grown[1].bodyLength);
        expect(grown[1].bodyLength).toBeGreaterThan(sections[1].bodyLength);
    });

    test('a file drawn in part keeps its part', () => {
        const part = new Map([['a.go', 100]]);
        expect(startShown(sections, { sections, shown: part }, none).get('a.go')).toBe(
            100 + INITIAL_ROWS
        );
    });
});

describe('showWhole', () => {
    test('draws one file whole', () => {
        const sections = diffSections(
            parseDiff(
                diffOf([
                    ['a.go', 500],
                    ['b.go', 500],
                ])
            )
        );
        const shown = showWhole(sections, new Map(), 'b.go')!;
        expect(shown.get('b.go')).toBe(sections[1].bodyLength);
        expect(showWhole(sections, shown, 'b.go')).toBeNull();
        expect(showWhole(sections, shown, 'nope.go')).toBeNull();
    });
});

describe('showThrough', () => {
    test('draws every file down to the one jumped to, and nothing below it', () => {
        const sections = diffSections(
            parseDiff(
                diffOf([
                    ['a.go', 500],
                    ['b.go', 500],
                    ['c.go', 500],
                ])
            )
        );
        const start = new Map([['a.go', 300]]);
        const shown = showThrough(sections, start, 'b.go')!;
        expect(shown.get('a.go')).toBe(sections[0].bodyLength);
        expect(shown.get('b.go')).toBe(sections[1].bodyLength);
        expect(shown.has('c.go')).toBe(false);
        expect(start.get('a.go')).toBe(300);
        expect(showThrough(sections, shown, 'b.go')).toBeNull();
        expect(showThrough(sections, shown, 'a.go')).toBeNull();
        expect(showThrough(sections, shown, 'nope.go')).toBeNull();
    });
});

describe('afterExpanding', () => {
    const files: [string, number][] = Array.from({ length: 10 }, (_, i) => [`f${i}.go`, 100]);
    const sections = diffSections(parseDiff(diffOf(files)));

    test('a file or two expanded are drawn whole at once', () => {
        const shown = afterExpanding(sections, new Map(), new Set(['f7.go']), none)!;
        expect(shown.get('f7.go')).toBe(sections[7].bodyLength);
    });

    test('Expand All draws progressively from the top', () => {
        const all = new Set(files.map(([f]) => f));
        expect(all.size).toBeGreaterThan(MAX_EXPANDED_AT_ONCE);
        const full = new Map(sections.map(s => [s.key, s.bodyLength]));
        const shown = afterExpanding(sections, full, all, none)!;
        const drawn = [...shown.values()].reduce((a, b) => a + b, 0);
        expect(drawn).toBe(INITIAL_ROWS);
        expect(shown.get('f0.go')).toBe(sections[0].bodyLength);
        expect(shown.get('f9.go')).toBe(0);
    });

    test('nothing expanded changes nothing', () => {
        expect(afterExpanding(sections, new Map(), none, none)).toBeNull();
    });
});
