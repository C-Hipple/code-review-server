import { readFileSync } from 'node:fs';
import { expect, test } from 'bun:test';
import { parseDiff } from './diff_utils';

// The web client's half of a check that it reads the diff the server writes:
// a diff as the server serves it, and what each of its lines is. The server's
// half, server/served_diff_test.go, checks that it still writes this very text
// and counts the same comment positions. Neither half may use a diff of its
// own, or the two could drift apart with every test passing.
const fixture = (name: string) =>
    readFileSync(new URL(`../../../server/testdata/served_diff/${name}`, import.meta.url), 'utf8');

test('parseDiff reads the diff the server serves', () => {
    const want: { file: string; position: number; old?: number; new?: number; text: string }[] =
        JSON.parse(fixture('lines.json'));
    const parsed = parseDiff(fixture('served.diff'));

    const lineTypes: Record<string, string> = { '+': 'addition', '-': 'deletion', ' ': 'code' };
    expect(
        parsed
            .filter(l => l.lineType !== 'file-header' && l.lineType !== 'hunk')
            .map(l => [l.file, l.pos, l.oldLineNo, l.newLineNo, l.text, l.lineType, l.clickable])
    ).toEqual(
        want.map(l => [
            l.file,
            l.position,
            l.old ?? null,
            l.new ?? null,
            l.text,
            lineTypes[l.text[0]],
            true,
        ])
    );

    // The files are the ones the PR touches and no others.
    expect(
        parsed.filter(l => l.lineType === 'file-header').map(l => [l.file, l.fileStatus])
    ).toEqual([...new Set(want.map(l => l.file))].map(file => [file, 'modified']));
});
