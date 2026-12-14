import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { Prism as SyntaxHighlighter } from 'react-syntax-highlighter';
import { buildDiffTheme } from './components/review/diff_theme';
import type { Theme } from './design';
import {
    highlightedLine,
    highlightLeaves,
    MAX_HIGHLIGHT_LINE_LENGTH,
    tokenStyle,
    type PrismTheme,
} from './syntax_highlight';

// The diff used to draw each line with react-syntax-highlighter's Prism
// component; highlightedLine must draw it the same, span for span and style
// for style. This renders both and compares them.

/** The line as the diff drew it before, with the props DiffView passed. */
function before(code: string, language: string, theme: PrismTheme) {
    const inherit = {
        whiteSpace: 'inherit',
        overflowWrap: 'inherit',
        wordBreak: 'inherit',
        wordWrap: 'inherit',
    } as const;
    return renderToStaticMarkup(
        <SyntaxHighlighter
            language={language}
            style={theme as any}
            customStyle={{
                background: 'transparent',
                margin: 0,
                padding: 0,
                display: 'inline',
                fontSize: 'inherit',
                fontFamily: 'inherit',
                ...inherit,
            }}
            codeTagProps={{
                style: { background: 'transparent', fontFamily: 'inherit', ...inherit },
            }}
            PreTag="span"
            CodeTag="span"
        >
            {code || ' '}
        </SyntaxHighlighter>
    );
}

/** A line's wrapper style and its runs of text, each with its inline style. */
function runs(inner: string): [string, string][] {
    const out: [string, string][] = [];
    for (const m of inner.matchAll(/<span([^>]*)>([^<]*)<\/span>|([^<]+)/g)) {
        if (m[3] !== undefined) {
            out.push([m[3], '']);
        } else {
            const style = m[1].match(/style="([^"]*)"/)?.[1] ?? '';
            out.push([m[2], style]);
        }
    }
    // Neighbouring runs with the same style read the same.
    return out.reduce<[string, string][]>((acc, [text, style]) => {
        const last = acc[acc.length - 1];
        if (last && last[1] === style) last[0] += text;
        else acc.push([text, style]);
        return acc;
    }, []);
}

function parseBefore(html: string) {
    const m = html.match(/^<span style="([^"]*)"><span style="([^"]*)">([\s\S]*)<\/span><\/span>$/);
    if (!m) throw new Error(`unexpected markup: ${html}`);
    return { wrapper: m[1], code: m[2], runs: runs(m[3]) };
}

function parseAfter(html: string) {
    const m = html.match(/^<span style="([^"]*)">([\s\S]*)<\/span>$/);
    if (!m) throw new Error(`unexpected markup: ${html}`);
    return { wrapper: m[1], runs: runs(m[2]) };
}

const LINES: [string, string][] = [
    ['go', '\tif pr.GetState() == "closed" && (pr.GetMerged() || pr.MergedAt != nil) {'],
    ['go', '// prState reports a closed PR that was merged as `merged`.'],
    ['go', 'func (s *Server) GetPR(args *GetPRArgs, reply *PRPayload) error {'],
    ['tsx', '    const [open, setOpen] = useState<boolean>(() => load("x") ?? false);'],
    ['tsx', '        <span style={{ color: `var(--accent)` }}>{label}</span>'],
    ['typescript', "export const slugify = (s: string): string => s.replace(/[^a-z]+/g, '-');"],
    ['python', "    return f'{name!r} has {len(items):>3} items'  # comment"],
    ['rust', "    let x: Vec<&str> = s.split(',').map(|p| p.trim()).collect();"],
    ['bash', 'for f in $(git ls-files "*.go"); do gofmt -l "$f"; done'],
    ['yaml', '  - name: "Run tests" # step'],
    ['css', '.diff-file-row:hover { background: var(--bg-tertiary) !important; }'],
    ['json', '{"okay": true, "items": [1, 2.5, null]}'],
    ['markdown', '## What changed — `prState` and **more**'],
    // One-line paragraphs, as CLAUDE.md is written: highlighted without the
    // setext heading rule, which can't match within a line.
    [
        'markdown',
        `- \`server/\` — ${'**RPC** handlers [serve](https://x.io) `data` _to_ clients. '.repeat(30)}`,
    ],
    ['markdown', 'Title\r'],
    ['markdown', '---'],
    ['markdown', '    indented code ==='],
    ['text', 'plain text & <html> "quotes"'],
    ['nosuchlanguage', 'func main() {}'],
    ['go', ''],
];

const THEMES: Theme[] = ['dark', 'light', 'github-dark', 'dracula', 'solarized-light', 'nord'];

describe('highlightedLine', () => {
    for (const themeName of THEMES) {
        test(`draws lines as react-syntax-highlighter did (${themeName})`, () => {
            const theme = buildDiffTheme(themeName) as PrismTheme;
            for (const [language, code] of LINES) {
                const was = parseBefore(before(code, language, theme));
                const now = parseAfter(
                    renderToStaticMarkup(<>{highlightedLine(code || ' ', language, theme)}</>)
                );
                expect(now.wrapper).toBe(was.wrapper);
                expect(now.runs).toEqual(was.runs);
                // The code span react-syntax-highlighter put inside only
                // inherited or cleared what the wrapper set, so dropping it
                // changes nothing.
                for (const decl of was.code.split(';').filter(Boolean)) {
                    expect(decl).toMatch(/:(inherit|transparent)$/);
                }
            }
        });
    }

    test('hands back the same element for the same line and theme', () => {
        const theme = buildDiffTheme('dark') as PrismTheme;
        const a = highlightedLine('const x = 1;', 'typescript', theme);
        expect(highlightedLine('const x = 1;', 'typescript', theme)).toBe(a);
        expect(highlightedLine('const x = 1;', 'javascript', theme)).not.toBe(a);
        expect(
            highlightedLine('const x = 1;', 'typescript', buildDiffTheme('light') as PrismTheme)
        ).not.toBe(a);
    });
});

describe('highlightLeaves', () => {
    test('leaves a very long line plain', () => {
        const line = `const x = ${'1 + '.repeat(MAX_HIGHLIGHT_LINE_LENGTH)}1;`;
        expect(highlightLeaves(line, 'typescript')).toEqual([{ text: line, classes: '' }]);
    });

    test('caches a line', () => {
        expect(highlightLeaves('x := 1', 'go')).toBe(highlightLeaves('x := 1', 'go'));
    });

    test("is one plain leaf in a language Prism doesn't know", () => {
        expect(highlightLeaves('a <b> c', 'klingon')).toEqual([{ text: 'a <b> c', classes: '' }]);
    });
});

describe('tokenStyle', () => {
    test('merges compound selectors as react-syntax-highlighter does', () => {
        const theme: PrismTheme = {
            keyword: { color: 'red' },
            builtin: { color: 'blue', fontStyle: 'italic' },
            'keyword.builtin': { color: 'green' },
        };
        expect(tokenStyle(theme, 'token keyword builtin')).toEqual({
            color: 'green',
            fontStyle: 'italic',
        });
        expect(tokenStyle(theme, 'token')).toBeUndefined();
        expect(tokenStyle(theme, '')).toBeUndefined();
    });
});
