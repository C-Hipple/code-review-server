import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import FileIndex from './components/review/FileIndex';
import { parseDiff } from './diff_utils';

const LONG_PATH = 'bun_client/frontend/src/components/review/some_deeply_nested_module_name.tsx';

const DIFF = `diff --git a/${LONG_PATH} b/${LONG_PATH}
index 111..222 100644
--- a/${LONG_PATH}
+++ b/${LONG_PATH}
@@ -1,2 +1,2 @@
 const a = 1;
-const c = 3;
+const c = 4;
`;

describe('FileIndex', () => {
    test('shows a long path in full rather than truncated', () => {
        const html = renderToStaticMarkup(
            <FileIndex parsed={parseDiff(DIFF)} onSelectFile={() => {}} />
        );
        expect(LONG_PATH.length).toBeGreaterThan(40);
        expect(html).toContain(`<span class="file-index-name">${LONG_PATH}</span>`);
        expect(html).not.toContain('…');
    });

    const file = (path: string, rows: string) =>
        `diff --git a/${path} b/${path}\n--- a/${path}\n+++ b/${path}\n@@ -1,1 +1,2 @@\n${rows}\n`;
    const totals = (diff: string, testFiles?: string[]) =>
        renderToStaticMarkup(
            <FileIndex parsed={parseDiff(diff)} testFiles={testFiles} onSelectFile={() => {}} />
        )
            .replace(/<button.*/s, '')
            .replace(/<[^>]+>/g, '');

    test('counts the lines of tests apart from the rest', () => {
        const diff =
            file('app/views.py', '+a\n+b\n-c') +
            file('tests/test_views.py', '+d') +
            // Not in the server's list, as a file only a filtered diff holds.
            file('src/gone.test.ts', '-e\n-f');
        expect(totals(diff, ['tests/test_views.py'])).toBe('3 filescode +2 −1 · tests +1 −2');
    });

    test('shows one pair of counts when nothing is a test, and names a tests-only diff', () => {
        expect(totals(file('app/views.py', '+a\n-c'), [])).toBe('1 file+1 −1');
        expect(totals(file('a_test.go', '+a'), ['a_test.go'])).toBe('1 filetests +1 −0');
    });
});
