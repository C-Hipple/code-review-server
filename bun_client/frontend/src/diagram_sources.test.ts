import { describe, expect, test } from 'bun:test';
import {
    diagramNodeId,
    parseDiagramSources,
    rowIsSourceStart,
    sourceCodeLines,
    sourceLocation,
    sourceRowSpan,
    type DiagramSource,
    type DiffRowInfo,
} from './diagram_sources';

function source(fields: Partial<DiagramSource> = {}): DiagramSource {
    return {
        path: 'server/api.go',
        start_side: 'RIGHT',
        start_line: 41,
        end_side: 'RIGHT',
        end_line: 43,
        code: ' check()\n+log()\n return',
        ...fields,
    };
}

describe('parseDiagramSources', () => {
    test('keeps the well-formed ranges of each node', () => {
        const good = source();
        expect(
            parseDiagramSources({
                login: [good, { ...good, start_side: 'MIDDLE' }, { ...good, end_line: 0 }],
                api: [{ ...good, path: '' }],
                db: 'server/db.go:R1',
                audit: [{ ...good, code: undefined }],
            })
        ).toEqual({ login: [good] });
    });

    test('is empty for a report from before the server stored sources', () => {
        expect(parseDiagramSources(undefined)).toEqual({});
        expect(parseDiagramSources(null)).toEqual({});
        expect(parseDiagramSources([source()])).toEqual({});
    });
});

describe('diagramNodeId', () => {
    test('reads a flowchart node from its group ID', () => {
        expect(diagramNodeId('crs-mermaid-3-flowchart-api-0', 'crs-mermaid-3', 'node')).toBe('api');
        // IDs may hold hyphens, and mermaid counts nodes past 9.
        expect(diagramNodeId('crs-mermaid-3-flowchart-auth-x-12', 'crs-mermaid-3', 'node')).toBe(
            'auth-x'
        );
    });

    test('reads a subgraph from its ID', () => {
        expect(diagramNodeId('crs-mermaid-3-server', 'crs-mermaid-3', 'cluster')).toBe('server');
    });

    test('is null for another diagram or kind of element', () => {
        expect(diagramNodeId('crs-mermaid-4-flowchart-api-0', 'crs-mermaid-3', 'node')).toBeNull();
        expect(diagramNodeId('crs-mermaid-3-L-api-db-0', 'crs-mermaid-3', 'node')).toBeNull();
        expect(diagramNodeId('crs-mermaid-3-', 'crs-mermaid-3', 'cluster')).toBeNull();
        expect(diagramNodeId('flowchart-api-0', '', 'node')).toBeNull();
    });
});

describe('sourceLocation', () => {
    test('names the head lines plainly', () => {
        expect(sourceLocation(source())).toBe('server/api.go:41–43');
        expect(sourceLocation(source({ start_line: 7, end_line: 7 }))).toBe('server/api.go:7');
    });

    test('names the sides once removed code is involved', () => {
        expect(
            sourceLocation(
                source({ start_side: 'LEFT', start_line: 11, end_side: 'LEFT', end_line: 14 })
            )
        ).toBe('server/api.go:L11–L14');
        expect(sourceLocation(source({ start_side: 'LEFT', start_line: 11, end_line: 12 }))).toBe(
            'server/api.go:L11–R12'
        );
    });
});

test('sourceCodeLines tells each line of the code by its marker', () => {
    expect(
        sourceCodeLines(source({ code: ' a\n-b\n+c\n@@ -40,2 +41,3 @@ func login() {\n d' }))
    ).toEqual([
        { text: ' a', kind: 'context' },
        { text: '-b', kind: 'del' },
        { text: '+c', kind: 'add' },
        { text: '@@ -40,2 +41,3 @@ func login() {', kind: 'hunk' },
        { text: ' d', kind: 'context' },
    ]);
    expect(sourceCodeLines(source({ code: '' }))).toEqual([]);
});

describe('finding a source in the diff', () => {
    const row = (oldLine?: number, newLine?: number, file = 'server/api.go'): DiffRowInfo => ({
        file,
        oldLine: oldLine?.toString(),
        newLine: newLine?.toString(),
    });
    // server/api.go's diff: a context line, a removed one, two added ones and
    // another context line, then the second hunk.
    const rows = [
        row(10, 10),
        row(11, undefined),
        row(undefined, 11),
        row(undefined, 12),
        row(12, 13),
        row(40, 41),
        row(undefined, 42),
        row(41, 43),
    ];

    test('a row starts a source on its side', () => {
        expect(rowIsSourceStart(row(undefined, 41), source())).toBe(true);
        expect(rowIsSourceStart(row(41, undefined), source())).toBe(false);
        expect(rowIsSourceStart(row(41, 41, 'server/db.go'), source())).toBe(false);
        // A context line has both numbers.
        expect(rowIsSourceStart(row(40, 41), source())).toBe(true);
        expect(
            rowIsSourceStart(row(11, undefined), source({ start_side: 'LEFT', start_line: 11 }))
        ).toBe(true);
    });

    test('spans the rows from the start to the end', () => {
        expect(sourceRowSpan(rows, source())).toEqual([5, 7]);
        expect(
            sourceRowSpan(rows, source({ start_side: 'LEFT', start_line: 11, end_line: 12 }))
        ).toEqual([1, 3]);
    });

    test('is the start row alone when the end is not shown', () => {
        expect(sourceRowSpan(rows, source({ end_line: 60 }))).toEqual([5, 5]);
        // A second copy of the file's diff, docked beside the review.
        expect(sourceRowSpan([...rows.slice(5, 7), ...rows], source())).toEqual([0, 0]);
    });

    test('is null when the start is not shown', () => {
        expect(sourceRowSpan(rows, source({ start_line: 30 }))).toBeNull();
        expect(sourceRowSpan([], source())).toBeNull();
    });

    test('on a filtered diff, matches head-side lines only', () => {
        // A filtered diff numbers its base side from the commit it starts at,
        // so base line 11 there needn't be the base's line 11.
        const headOnly = { headOnly: true };
        const removed = source({ start_side: 'LEFT', start_line: 11, end_line: 12 });
        expect(rowIsSourceStart(row(11, undefined), removed, headOnly)).toBe(false);
        expect(sourceRowSpan(rows, removed, headOnly)).toBeNull();
        // Head-side lines are the head's either way, a context line's too.
        expect(rowIsSourceStart(row(40, 41), source(), headOnly)).toBe(true);
        expect(sourceRowSpan(rows, source(), headOnly)).toEqual([5, 7]);
        // A range ending on removed code flashes its start alone.
        expect(
            sourceRowSpan(
                rows,
                source({ start_line: 10, end_side: 'LEFT', end_line: 11 }),
                headOnly
            )
        ).toEqual([0, 0]);
        expect(
            sourceRowSpan(rows, source({ start_line: 10, end_side: 'LEFT', end_line: 11 }))
        ).toEqual([0, 1]);
    });
});
