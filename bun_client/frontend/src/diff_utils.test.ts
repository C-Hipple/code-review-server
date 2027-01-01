import { expect, test, describe } from 'bun:test';
import { parseDiff, parseHunkHeader, planHunkExpansion, type ParsedLine } from './diff_utils';

describe('parseDiff', () => {
    test('handles new empty file', () => {
        const diff = `diff --git a/newfile.txt b/newfile.txt
new file mode 100644
index 0000000..e69de29
`;
        const lines = parseDiff(diff);
        // Expect one file header
        const fileHeaders = lines.filter(l => l.lineType === 'file-header');
        expect(fileHeaders.length).toBe(1);
        expect(fileHeaders[0].text).toBe('newfile.txt');
        expect(fileHeaders[0].fileStatus).toBe('new');
    });

    test('handles modified file followed by new empty file', () => {
        const diff = `diff --git a/mod.txt b/mod.txt
index 123..456 100644
--- a/mod.txt
+++ b/mod.txt
@@ -1 +1 @@
-foo
+bar
diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..789
`;
        const lines = parseDiff(diff);
        const fileHeaders = lines.filter(l => l.lineType === 'file-header');
        expect(fileHeaders.length).toBe(2);
        expect(fileHeaders[0].text).toBe('mod.txt');
        expect(fileHeaders[1].text).toBe('new.txt');
        expect(fileHeaders[1].fileStatus).toBe('new');
    });

    test('handles new empty file followed by modified file', () => {
        const diff = `diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..789
diff --git a/mod.txt b/mod.txt
index 123..456 100644
--- a/mod.txt
+++ b/mod.txt
@@ -1 +1 @@
-foo
+bar
`;
        const lines = parseDiff(diff);
        const fileHeaders = lines.filter(l => l.lineType === 'file-header');
        expect(fileHeaders.length).toBe(2);

        expect(fileHeaders[0].text).toBe('new.txt');
        expect(fileHeaders[0].fileStatus).toBe('new');

        expect(fileHeaders[1].text).toBe('mod.txt');
        expect(fileHeaders[1].fileStatus).toBe('modified');
    });

    test('handles new empty file with spaces', () => {
        const diff = `diff --git a/my new file.txt b/my new file.txt
new file mode 100644
index 0000000..e69de29
`;
        const lines = parseDiff(diff);
        const fileHeaders = lines.filter(l => l.lineType === 'file-header');
        expect(fileHeaders.length).toBe(1);
        expect(fileHeaders[0].text).toBe('my new file.txt');
        expect(fileHeaders[0].fileStatus).toBe('new');
    });
});

// The server sends git's whole header (formatDiff), its names unescaped.
describe('parseDiff on every kind of file header', () => {
    const edit = (before: string, after: string) => [
        `--- a/${before}`,
        `+++ b/${after}`,
        '',
        '@@ -1,1 +1,1 @@',
        '- one',
        '+ two',
    ];
    const files: { header: string[]; name: string; status: string; origName?: string }[] = [
        {
            header: [
                'old mode 100644',
                'new mode 100755',
                'index 1..2',
                ...edit('run.sh', 'run.sh'),
            ],
            name: 'run.sh',
            status: 'modified',
        },
        { header: ['old mode 100644', 'new mode 100755'], name: 'tool.sh', status: 'modified' },
        {
            header: ['old mode 100644', 'new mode 100755', 'index 1..2', ...edit('x b/y', 'x b/y')],
            name: 'x b/y',
            status: 'modified',
        },
        {
            header: ['index 1..2 100644', ...edit('café one.go', 'café one.go')],
            name: 'café one.go',
            status: 'modified',
        },
        {
            header: [
                'similarity index 90%',
                'rename from old.go',
                'rename to say "hi".go',
                'index 1..2 100644',
                ...edit('old.go', 'say "hi".go'),
            ],
            name: 'say "hi".go',
            status: 'renamed',
            origName: 'old.go',
        },
        {
            header: ['similarity index 100%', 'rename from a.go', 'rename to café.go'],
            name: 'café.go',
            status: 'renamed',
            origName: 'a.go',
        },
        {
            header: [
                'new file mode 100644',
                'index 0..1',
                'Binary files /dev/null and b/logo.png differ',
            ],
            name: 'logo.png',
            status: 'new',
        },
        { header: ['new file mode 100644', 'index 0..1'], name: 'empty', status: 'new' },
        {
            header: [
                'deleted file mode 100644',
                'index 1..0',
                'Binary files a/x and /dev/null differ',
            ],
            name: 'x',
            status: 'deleted',
        },
    ];

    test('each file is listed once, with its own lines', () => {
        const diff = files
            .flatMap(f => [`diff --git a/${f.origName ?? f.name} b/${f.name}`, ...f.header, ''])
            .join('\n');
        const got: typeof files = [];
        const rows: Record<string, string[]> = {};
        for (const line of parseDiff(diff)) {
            if (line.lineType === 'file-header') {
                got.push({
                    header: [],
                    name: line.file!,
                    status: line.fileStatus!,
                    origName: line.origName,
                });
                rows[line.file!] = [];
            } else if (line.lineType !== 'hunk') {
                rows[line.file!].push(`${line.pos}: ${line.text}`);
            }
        }
        expect(got).toEqual(files.map(f => ({ ...f, header: [] })));
        for (const f of files) {
            const changed = f.header.some(l => l.startsWith('@@'));
            expect(rows[f.name], f.name).toEqual(changed ? ['1: - one', '2: + two'] : []);
        }
    });
});

describe('parseHunkHeader', () => {
    test('reads both ranges and the text after them', () => {
        expect(parseHunkHeader('@@ -10,3 +12,4 @@ func f() {')).toEqual({
            oldStart: 10,
            oldLines: 3,
            newStart: 12,
            newLines: 4,
            context: 'func f() {',
        });
    });

    test('a range without a length is one line long', () => {
        expect(parseHunkHeader('@@ -1 +1 @@')).toEqual({
            oldStart: 1,
            oldLines: 1,
            newStart: 1,
            newLines: 1,
            context: '',
        });
    });

    test('anything else is not a header', () => {
        expect(parseHunkHeader(' @@ -1 +1 @@')).toBeNull();
        expect(parseHunkHeader('+@@ -1 +1 @@')).toBeNull();
    });
});

// f.go has two hunks with lines 5–9 between them, written the way the server
// writes a diff: a blank line ahead of each hunk header, none between files.
const HEAD_F = [
    'type T struct {',
    'B',
    'c',
    'd',
    'e',
    'f',
    'g',
    'h',
    'i',
    'j',
    'k',
    'N',
    'l',
    'm',
    'n',
];
const TWO_HUNKS = [
    'diff --git a/f.go b/f.go', // 0
    'index 1111111..2222222 100644',
    '--- a/f.go',
    '+++ b/f.go',
    '',
    '@@ -1,4 +1,4 @@', // 5
    ' type T struct {',
    '-b',
    '+B',
    ' c',
    ' d', // 10
    '',
    '@@ -10,3 +10,4 @@ func f() {', // 12
    ' j',
    ' k',
    '+N', // 15
    ' l',
    'diff --git a/g.go b/g.go', // 17
    'index 3333333..4444444 100644',
    '--- a/g.go',
    '+++ b/g.go', // 20
    '',
    '@@ -1,2 +1,2 @@', // 22
    '-a',
    '+z',
    ' y', // 25
    '',
].join('\n');

/**
 * Expand a hunk the way the review view does: plan it, answer the request the
 * way the server's GetHunkContext does from `head`, then put its header and
 * lines into the diff, marking those lines expanded.
 */
function expand(
    diff: string,
    expanded: Set<number>,
    hunkLineIndex: number,
    direction: 'before' | 'after',
    count = 20,
    head = HEAD_F
) {
    const lines = diff.split('\n');
    const plan = planHunkExpansion(lines, hunkLineIndex, direction, count);
    if (!plan) throw new Error('nothing to expand');
    const { hunk } = plan;
    const [start, end] =
        direction === 'before'
            ? [Math.max(1, hunk.newStart - plan.count), hunk.newStart - 1]
            : [
                  hunk.newStart + hunk.newLines,
                  Math.min(head.length, hunk.newStart + hunk.newLines - 1 + plan.count),
              ];
    const fetched = head.slice(start - 1, end);
    const n = fetched.length;
    const shift = direction === 'before' ? n : 0;
    lines[plan.headerIndex] =
        `@@ -${hunk.oldStart - shift},${hunk.oldLines + n} +${hunk.newStart - shift},${hunk.newLines + n} @@` +
        (hunk.context ? ` ${hunk.context}` : '');
    lines.splice(plan.insertAt, 0, ...fetched.map(l => ` ${l}`));
    const next = new Set([...expanded].map(i => (i >= plan.insertAt ? i + n : i)));
    for (let k = 0; k < n; k++) next.add(plan.insertAt + k);
    return { diff: lines.join('\n'), expanded: next, plan };
}

const rowsOf = (lines: ParsedLine[], file: string) => lines.filter(l => l.file === file);
const hunkRows = (lines: ParsedLine[], file: string) =>
    rowsOf(lines, file).filter(l => l.lineType === 'hunk');
const codeText = (lines: ParsedLine[], file: string) =>
    rowsOf(lines, file)
        .filter(l => l.lineType !== 'hunk' && l.lineType !== 'file-header')
        .map(l => l.text.slice(1));

describe('planHunkExpansion', () => {
    const lines = TWO_HUNKS.split('\n');

    test('stops at the lines between a hunk and the next one down', () => {
        expect(planHunkExpansion(lines, 5, 'after', 20)).toMatchObject({
            headerIndex: 5,
            hunk: { newStart: 1, newLines: 4 },
            count: 5,
            // Ahead of the next hunk's header.
            insertAt: 12,
        });
    });

    test('stops at the lines between a hunk and the one above it', () => {
        expect(planHunkExpansion(lines, 12, 'before', 20)).toMatchObject({
            headerIndex: 12,
            hunk: { newStart: 10, newLines: 4, context: 'func f() {' },
            count: 5,
            insertAt: 13,
        });
    });

    test('asks for no more than it was asked to', () => {
        expect(planHunkExpansion(lines, 5, 'after', 3)?.count).toBe(3);
        expect(planHunkExpansion(lines, 12, 'before', 3)?.count).toBe(3);
    });

    test("is limited by nothing past the file's first and last hunks", () => {
        // f.go's last hunk ends ahead of g.go's header.
        expect(planHunkExpansion(lines, 12, 'after', 20)).toMatchObject({
            count: 20,
            insertAt: 17,
        });
        // g.go's first hunk sees nothing of f.go's above it.
        expect(planHunkExpansion(lines, 22, 'before', 20)).toMatchObject({
            count: 20,
            insertAt: 23,
        });
        expect(planHunkExpansion(lines, 22, 'after', 20)).toMatchObject({
            count: 20,
            insertAt: lines.length,
        });
    });

    test('grows the last hunk of a touching run going down, its first going up', () => {
        const run = [
            'diff --git a/r.go b/r.go',
            '--- a/r.go',
            '+++ b/r.go',
            '@@ -1,2 +1,2 @@', // 3
            ' a',
            ' b',
            '@@ -3,2 +3,3 @@', // 6
            ' c',
            '+X',
            ' d',
            '@@ -5,1 +6,1 @@', // 10
            ' e',
        ];
        expect(planHunkExpansion(run, 3, 'after', 20)).toMatchObject({
            headerIndex: 10,
            hunk: { newStart: 6 },
            insertAt: run.length,
        });
        expect(planHunkExpansion(run, 10, 'before', 20)).toMatchObject({
            headerIndex: 3,
            insertAt: 4,
        });
    });

    test('fetches nothing when a neighbour already overlaps', () => {
        const overlapping = lines.slice();
        overlapping[5] = '@@ -1,12 +1,12 @@';
        expect(planHunkExpansion(overlapping, 5, 'after', 20)).toBeNull();
        expect(planHunkExpansion(overlapping, 12, 'before', 20)).toBeNull();
    });

    test('plans nothing for a line that is not a hunk header', () => {
        expect(planHunkExpansion(lines, 6, 'after', 20)).toBeNull();
        expect(planHunkExpansion(lines, 99, 'after', 20)).toBeNull();
    });
});

describe('hunks that expansion leaves touching', () => {
    const canonical = parseDiff(TWO_HUNKS);

    test('hunks with lines between them stay apart', () => {
        expect(canonical.some(l => l.coalesced)).toBe(false);
        expect(hunkRows(canonical, 'f.go').map(l => l.text)).toEqual([
            '@@ -1,4 +1,4 @@',
            '@@ -10,3 +10,4 @@ func f() {',
        ]);
    });

    for (const [name, index, direction] of [
        ['growing the first one down', 5, 'after'],
        ['growing the second one up', 12, 'before'],
    ] as const) {
        test(`${name} joins them, every line shown once`, () => {
            const { diff, expanded, plan } = expand(TWO_HUNKS, new Set(), index, direction);
            expect(plan.count).toBe(5);
            const parsed = parseDiff(diff, expanded);

            // One header spans both hunks…
            const hunks = hunkRows(parsed, 'f.go');
            expect(hunks.filter(h => !h.coalesced).map(h => h.text)).toEqual(['@@ -1,12 +1,13 @@']);
            expect(hunks[1].coalesced).toBe(true);
            // …over the file's first 13 head lines, each once, numbered in order.
            expect(codeText(parsed, 'f.go')).toEqual([
                'type T struct {',
                'b',
                'B',
                'c',
                'd',
                'e',
                'f',
                'g',
                'h',
                'i',
                'j',
                'k',
                'N',
                'l',
            ]);
            const newNumbers = rowsOf(parsed, 'f.go')
                .map(l => l.newLineNo)
                .filter(n => n != null);
            expect(newNumbers).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13]);

            // The second header still takes its position, so every comment
            // anchor below it is where it was in the canonical diff.
            const positions = (lines: ParsedLine[]) =>
                rowsOf(lines, 'f.go')
                    .filter(l => l.clickable)
                    .map(l => [l.text, l.pos]);
            expect(positions(parsed)).toEqual(positions(canonical));
            expect(hunks[1].pos).toBe(hunkRows(canonical, 'f.go')[1].pos);
            // g.go is untouched.
            expect(rowsOf(parsed, 'g.go').map(l => [l.text, l.pos])).toEqual(
                rowsOf(canonical, 'g.go').map(l => [l.text, l.pos])
            );
        });
    }

    test('growing the joined hunk down grows its last part', () => {
        const once = expand(TWO_HUNKS, new Set(), 5, 'after');
        const head = parseDiff(once.diff, once.expanded).find(
            l => l.file === 'f.go' && l.lineType === 'hunk'
        )!;
        const twice = expand(once.diff, once.expanded, head.originalLineIndex, 'after');
        // f.go's second hunk, lines 10–13, grows by the file's last two lines.
        expect(twice.plan.hunk).toMatchObject({ newStart: 10, newLines: 4 });
        const parsed = parseDiff(twice.diff, twice.expanded);
        expect(
            hunkRows(parsed, 'f.go')
                .filter(h => !h.coalesced)
                .map(h => h.text)
        ).toEqual(['@@ -1,14 +1,15 @@']);
        expect(codeText(parsed, 'f.go').slice(-3)).toEqual(['l', 'm', 'n']);
    });

    test("a joined run keeps the first hunk's text after its ranges", () => {
        const diff = TWO_HUNKS.replace('@@ -1,4 +1,4 @@', '@@ -1,4 +1,4 @@ package f');
        const { diff: grown, expanded } = expand(diff, new Set(), 5, 'after');
        expect(hunkRows(parseDiff(grown, expanded), 'f.go').find(h => !h.coalesced)?.text).toBe(
            '@@ -1,12 +1,13 @@ package f'
        );
    });

    test('runs of touching hunks join whole', () => {
        const run = [
            'diff --git a/r.go b/r.go',
            '--- a/r.go',
            '+++ b/r.go',
            '@@ -1,2 +1,2 @@',
            ' a',
            ' b',
            '@@ -3,2 +3,3 @@ two',
            ' c',
            '+X',
            ' d',
            '@@ -5,1 +6,1 @@ three',
            ' e',
            '',
        ].join('\n');
        const parsed = parseDiff(run);
        expect(parsed.filter(l => l.lineType === 'hunk').map(l => [l.text, l.coalesced])).toEqual([
            ['@@ -1,5 +1,6 @@', undefined],
            ['@@ -3,2 +3,3 @@ two', true],
            ['@@ -5,1 +6,1 @@ three', true],
        ]);
        // Positions count every header after the first, as GitHub does.
        expect(
            parsed.filter(l => l.clickable && l.lineType !== 'file-header').map(l => l.pos)
        ).toEqual([1, 2, 4, 5, 6, 8]);
    });

    test("a file's first hunk never joins the last one of the file above", () => {
        const twoFiles = [
            'diff --git a/a.go b/a.go',
            '--- a/a.go',
            '+++ b/a.go',
            '@@ -1,2 +1,2 @@',
            '-x',
            '+y',
            'diff --git a/b.go b/b.go',
            '--- a/b.go',
            '+++ b/b.go',
            '@@ -3,1 +3,1 @@',
            '-p',
            '+q',
            '',
        ].join('\n');
        expect(parseDiff(twoFiles).some(l => l.coalesced)).toBe(false);
    });
});

// Removing `-- x` gives a row that starts with `---`, and adding `++ x` one
// that starts with `+++`, as the lines of a file's header do.
describe('changed lines that look like file headers', () => {
    const LOOKALIKES = [
        '--- comment',
        '--- a/other.sql',
        '--- /dev/null',
        '---',
        '---flag',
        '+++ b/README.md',
        '+++ README.md',
        '+++ /dev/null',
        '+++',
        '+++i;',
    ];

    // Two hunks that each start and end with `row`, and another file.
    const diffWith = (row: string) => {
        const [first, second] =
            row[0] === '-'
                ? ['@@ -1,5 +1,2 @@', '@@ -11,3 +8,1 @@']
                : ['@@ -1,2 +1,5 @@', '@@ -8,1 +11,3 @@'];
        return [
            'diff --git a/f.go b/f.go', // 0
            '--- a/f.go',
            '+++ b/f.go',
            '',
            first, // 4
            row,
            ' a',
            row,
            ' b',
            row,
            '',
            second, // 11
            row,
            ' c',
            row,
            'diff --git a/g.go b/g.go', // 15
            '--- a/g.go',
            '+++ b/g.go',
            '',
            '@@ -1,1 +1,1 @@',
            '-y',
            '+z',
            '',
        ].join('\n');
    };

    for (const row of LOOKALIKES) {
        const plain = `${row[0]}x`;
        const asPlain = (lines: ParsedLine[]) =>
            lines.map(l => (l.text === row ? { ...l, text: plain } : l));

        test(`${row} reads like any other changed line`, () => {
            expect(asPlain(parseDiff(diffWith(row)))).toEqual(parseDiff(diffWith(plain)));
        });

        // The header of an expanded hunk is replaced by one the server sends,
        // which counts the lines put in.
        for (const headers of ['replaced', 'kept'] as const) {
            test(`${row} in expanded hunks, their headers ${headers}`, () => {
                const expandAll = (diff: string) => {
                    let grown = expand(diff, new Set(), 4, 'after', 2);
                    grown = expand(grown.diff, grown.expanded, 13, 'before', 2);
                    grown = expand(grown.diff, grown.expanded, 13, 'after', 2);
                    if (headers === 'replaced') return grown;
                    const lines = grown.diff.split('\n');
                    [lines[4], lines[13]] = [diff.split('\n')[4], diff.split('\n')[11]];
                    return { ...grown, diff: lines.join('\n') };
                };
                const got = expandAll(diffWith(row));
                const want = expandAll(diffWith(plain));
                const parsed = parseDiff(got.diff, got.expanded);
                expect(asPlain(parsed)).toEqual(parseDiff(want.diff, want.expanded));

                // What can be commented on is where it is without the expansion.
                const positions = (lines: ParsedLine[]) =>
                    lines.filter(l => l.clickable).map(l => [l.file, l.text, l.pos]);
                expect(positions(parsed)).toEqual(positions(parseDiff(diffWith(row))));
            });
        }
    }

    // With no `diff --git` line between files, only an exact count tells a
    // hunk's last row from the header below it.
    test('a hunk has the lines its header counts', () => {
        const parsed = parseDiff(
            [
                '--- a/one.sql',
                '+++ b/one.sql',
                '@@ -3 +3 @@', // a line on each side
                '--- old',
                '\\ No newline at end of file', // on neither
                '+++ new',
                '\\ No newline at end of file',
                '--- a/two.sql',
                '+++ b/two.sql',
                '@@ -0,0 +1,3 @@', // no old lines
                '+++ b/README.md',
                '+a',
                '+++ c',
                '--- a/three.sql',
                '+++ b/three.sql',
                '@@ -1,3 +1,2 @@',
                '--- a',
                ' b', // on both
                '--- c',
                '+++ d',
                '--- a/four.sql',
                '+++ b/four.sql',
                '@@ -1,1 +0,0 @@', // no new lines
                '--- e',
                '',
            ].join('\n')
        );
        expect(
            parsed
                .filter(l => l.lineType !== 'hunk')
                .map(l => [l.file, l.text, l.pos, l.oldLineNo ?? null, l.newLineNo ?? null])
        ).toEqual([
            ['one.sql', 'one.sql', 0, null, null],
            ['one.sql', '--- old', 1, 3, null],
            ['one.sql', '+++ new', 2, null, 3],
            ['two.sql', 'two.sql', 0, null, null],
            ['two.sql', '+++ b/README.md', 1, null, 1],
            ['two.sql', '+a', 2, null, 2],
            ['two.sql', '+++ c', 3, null, 3],
            ['three.sql', 'three.sql', 0, null, null],
            ['three.sql', '--- a', 1, 1, null],
            ['three.sql', ' b', 2, 2, 1],
            ['three.sql', '--- c', 3, 3, null],
            ['three.sql', '+++ d', 4, null, 2],
            ['four.sql', 'four.sql', 0, null, null],
            ['four.sql', '--- e', 1, 1, null],
        ]);
    });

    const rowsRead = (diff: string[]) =>
        parseDiff(diff.join('\n'))
            .filter(l => l.lineType !== 'hunk')
            .map(l => [l.file, l.lineType, l.text, l.pos]);

    test('rows past the lines a header counts are shown unless they look like one', () => {
        expect(
            rowsRead([
                'diff --git a/f.go b/f.go',
                '--- a/f.go',
                '+++ b/f.go',
                '@@ -1,1 +1,1 @@',
                '--- one',
                '+++ two',
                ' three',
                '-four',
                '+five',
                '--- six',
                '+++seven',
                '+++ b/g.go',
                '@@ -1,1 +1,1 @@',
                '-a',
                '',
            ])
        ).toEqual([
            ['f.go', 'file-header', 'f.go', 0],
            ['f.go', 'deletion', '--- one', 1],
            ['f.go', 'addition', '+++ two', 2],
            ['f.go', 'code', ' three', 3],
            ['f.go', 'deletion', '-four', 4],
            ['f.go', 'addition', '+five', 5],
            ['g.go', 'file-header', 'g.go', 0],
            ['g.go', 'deletion', '-a', 1],
        ]);
    });

    test('a hunk shorter than its header says ends with its file', () => {
        expect(
            rowsRead([
                'diff --git a/f.go b/f.go',
                '--- a/f.go',
                '+++ b/f.go',
                '@@ -1,9 +1,9 @@',
                '-one',
                'diff --git a/g.go b/g.go',
                '--- a/g.go',
                '+++ b/g.go',
                '@@ -1,1 +1,1 @@',
                '-a',
                '',
            ])
        ).toEqual([
            ['f.go', 'file-header', 'f.go', 0],
            ['f.go', 'deletion', '-one', 1],
            ['g.go', 'file-header', 'g.go', 0],
            ['g.go', 'deletion', '-a', 1],
        ]);
    });
});
