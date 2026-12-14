import type { CSSProperties, ReactNode } from 'react';
import { refractor } from 'refractor/all';

// Syntax highlighting for the diff, one line at a time, drawn exactly as
// react-syntax-highlighter's Prism component draws a line (the same refractor
// grammars, the same flattened spans, the same inline styles from the same
// Prism theme) without what made that slow on a large diff: the component
// worked out every theme selector again for each token it drew, ran Prism
// again whenever a line was mounted again (a file expanded, a PR reopened),
// and built a fresh style object per token. Here tokens are cached by
// language and text, styles by theme and token classes, and each line's
// elements by theme, so a line costs Prism once and a remount costs only DOM.

/** A Prism theme as react-syntax-highlighter's styles hold one: selector → style. */
export type PrismTheme = Record<string, CSSProperties>;

/** One run of a line's text and the token classes Prism gave it ('' for none). */
interface Leaf {
    text: string;
    classes: string;
}

interface HastText {
    type: 'text';
    value: string;
}
interface HastElement {
    type: 'element';
    properties?: { className?: unknown };
    children: HastNode[];
}
type HastNode = HastText | HastElement | { type: string; children?: HastNode[] };

// Bounded: a long session opens many PRs. Map keeps insertion order, so the
// oldest entry is the first key.
const MAX_CACHED_LINES = 50_000;
const leafCache = new Map<string, Leaf[]>();

function remember<V>(cache: Map<string, V>, key: string, value: V, max: number): V {
    if (cache.size >= max) {
        const oldest = cache.keys().next();
        if (!oldest.done) cache.delete(oldest.value);
    }
    cache.set(key, value);
    return value;
}

/**
 * Flattens refractor's tree into its text leaves, each with the deduplicated
 * classes of every token around it, as react-syntax-highlighter's
 * flattenCodeTree does.
 */
function flatten(nodes: HastNode[], classes: string[], out: Leaf[]) {
    for (const node of nodes) {
        if (node.type === 'text') {
            const text = (node as HastText).value;
            if (text) out.push({ text, classes: [...new Set(classes)].join(' ') });
        } else if ('children' in node && node.children) {
            const own = (node as HastElement).properties?.className;
            flatten(node.children, Array.isArray(own) ? classes.concat(own) : classes, out);
        }
    }
}

/**
 * Lines longer than this are left plain. Prism's grammars aren't written for
 * very long lines — a minified bundle in a diff could hold the page for
 * seconds — and a line this long reads no better highlighted.
 */
export const MAX_HIGHLIGHT_LINE_LENGTH = 5000;

type Grammar = Parameters<typeof refractor.highlight>[1];
let markdownLine: Grammar | null = null;

/**
 * The grammar for one line of `language` when it has no line break, where
 * that differs from refractor's. Markdown's setext heading (a line, then a
 * line of === or ---) can't match within one line, but its pattern
 * (`\S.*` then a line break) is tried from every character of the line, so a
 * long paragraph — CLAUDE.md is mostly one-line paragraphs — took Prism tens
 * of milliseconds a line. Without it the tokens are the same.
 */
function lineGrammar(code: string, language: string): Grammar {
    if (language !== 'markdown' || code.includes('\r')) return language;
    if (!markdownLine) {
        const markdown = refractor.languages.markdown as Record<string, unknown>;
        const title = markdown.title as { pattern: RegExp }[];
        markdownLine = {
            ...markdown,
            title: title.filter(t => !t.pattern.source.includes('(?:\\n|\\r\\n?)')),
        } as Grammar;
    }
    return markdownLine;
}

/**
 * The line's leaves in `language`. A language Prism doesn't know, or a line
 * it can't tokenize, is one plain leaf, as react-syntax-highlighter falls
 * back to; so is a line over MAX_HIGHLIGHT_LINE_LENGTH.
 */
export function highlightLeaves(code: string, language: string): Leaf[] {
    const key = `${language}\0${code}`;
    const cached = leafCache.get(key);
    if (cached) return cached;
    let leaves: Leaf[] = [{ text: code, classes: '' }];
    if (
        language &&
        language !== 'text' &&
        code.length <= MAX_HIGHLIGHT_LINE_LENGTH &&
        refractor.registered(language)
    ) {
        try {
            const out: Leaf[] = [];
            flatten(
                refractor.highlight(code, lineGrammar(code, language)).children as HastNode[],
                [],
                out
            );
            leaves = out;
        } catch {
            // Plain text, as above.
        }
    }
    return remember(leafCache, key, leaves, MAX_CACHED_LINES);
}

/**
 * Every ordering of every subset of up to four classes, shortest first, in
 * the order react-syntax-highlighter merges the theme's entries for them
 * (createStyleObject): a theme keys compound selectors as `a.b`.
 */
function classCombinations(classes: string[]): string[] {
    const pool = classes.slice(0, 4);
    if (pool.length <= 1) return pool;
    const out: string[] = [];
    const permute = (size: number, prefix: number[]) => {
        if (prefix.length === size) {
            out.push(prefix.map(i => pool[i]).join('.'));
            return;
        }
        for (let i = 0; i < pool.length; i++) {
            if (!prefix.includes(i)) permute(size, [...prefix, i]);
        }
    };
    for (let size = 1; size <= pool.length; size++) permute(size, []);
    return out;
}

const styleCaches = new WeakMap<PrismTheme, Map<string, CSSProperties | undefined>>();

/** The inline style a token with these classes takes from the theme. */
export function tokenStyle(theme: PrismTheme, classes: string): CSSProperties | undefined {
    let cache = styleCaches.get(theme);
    if (!cache) {
        cache = new Map();
        styleCaches.set(theme, cache);
    }
    if (cache.has(classes)) return cache.get(classes);
    const names = classes ? classes.split(' ').filter(c => c !== 'token') : [];
    let style: CSSProperties | undefined;
    for (const combo of classCombinations(names)) {
        const entry = theme[combo];
        if (entry) style = { ...style, ...entry };
    }
    cache.set(classes, style);
    return style;
}

/**
 * Inline styles that let a highlighted line take the line box's wrapping:
 * the Prism themes set `white-space: pre` on their `pre`, which would
 * otherwise keep a line on one line whatever the Wrap toggle says.
 */
const LINE_STYLE: CSSProperties = {
    background: 'transparent',
    margin: 0,
    padding: 0,
    display: 'inline',
    fontSize: 'inherit',
    fontFamily: 'inherit',
    whiteSpace: 'inherit',
    overflowWrap: 'inherit',
    wordBreak: 'inherit',
    wordWrap: 'inherit',
};

const lineStyles = new WeakMap<PrismTheme, CSSProperties>();

/** The style of the span around a line: the theme's `pre`, fitted to the diff row. */
function lineStyle(theme: PrismTheme): CSSProperties {
    let style = lineStyles.get(theme);
    if (!style) {
        style = { ...(theme['pre[class*="language-"]'] ?? {}), ...LINE_STYLE };
        lineStyles.set(theme, style);
    }
    return style;
}

const elementCaches = new WeakMap<PrismTheme, Map<string, ReactNode>>();

/**
 * One line of code, highlighted in `language` with `theme`. The same element
 * comes back for the same line, theme and language, so React skips a line it
 * drew before and a remount builds no new elements.
 */
export function highlightedLine(code: string, language: string, theme: PrismTheme): ReactNode {
    let cache = elementCaches.get(theme);
    if (!cache) {
        cache = new Map();
        elementCaches.set(theme, cache);
    }
    const key = `${language}\0${code}`;
    const cached = cache.get(key);
    if (cached !== undefined) return cached;
    const leaves = highlightLeaves(code, language);
    const element = (
        <span style={lineStyle(theme)}>
            {leaves.map((leaf, i) => {
                const style = tokenStyle(theme, leaf.classes);
                // Untokenized text needs no span of its own: it takes the
                // line's style either way.
                return style ? (
                    <span key={i} style={style}>
                        {leaf.text}
                    </span>
                ) : (
                    leaf.text
                );
            })}
        </span>
    );
    return remember(cache, key, element, MAX_CACHED_LINES);
}
