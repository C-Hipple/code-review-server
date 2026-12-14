import type { ParsedLine } from './diff_utils';

// Progressive drawing of a large diff (DiffView). Mounting every row of a
// several-thousand-line diff at once kept the page frozen for a second or more
// before anything showed. Instead each file's header is drawn at once — so the
// file index, sticky headers and jumps to a file work from the start — with
// its rows drawn in budgets: enough to fill the screen first, the rest in
// small chunks while the browser is idle, and any file the reviewer scrolls
// near straight away. Within a second or two everything is in the page, so
// the browser's find works across the whole diff as before.

/** One file's rows in the diff, or the rows ahead of the first file header. */
export interface DiffSection {
    /** Stable across diffs of the same PR: the file's path. */
    key: string;
    file: string | null;
    /** Index of the section's first line: its file header, when it has one. */
    start: number;
    /** One past its last line. */
    end: number;
    /** Lines after the header: what's drawn progressively. */
    bodyLength: number;
    hasHeader: boolean;
}

/** How many body lines of each section are drawn, by section key. */
export type ShownRows = ReadonlyMap<string, number>;

/** Rows drawn when a diff first opens: a tall screen's worth and then some. */
export const INITIAL_ROWS = 300;
/** Rows drawn per idle chunk: small enough that each stays well under a frame budget's worth of blocking. */
export const CHUNK_ROWS = 400;
/** More files than this expanding at once (Expand All) are drawn progressively too. */
export const MAX_EXPANDED_AT_ONCE = 3;

export function diffSections(lines: ParsedLine[]): DiffSection[] {
    const sections: DiffSection[] = [];
    const seen = new Map<string, number>();
    let current: DiffSection | null = null;
    const close = (end: number) => {
        if (!current) return;
        current.end = end;
        current.bodyLength = end - current.start - (current.hasHeader ? 1 : 0);
        sections.push(current);
    };
    lines.forEach((line, idx) => {
        if (line.lineType === 'file-header') {
            close(idx);
            const base = line.file ?? `\0section-${idx}`;
            // The same file twice (rare) still needs keys of its own.
            const n = seen.get(base) ?? 0;
            seen.set(base, n + 1);
            current = {
                key: n === 0 ? base : `${base}\0${n}`,
                file: line.file,
                start: idx,
                end: idx,
                bodyLength: 0,
                hasHeader: true,
            };
        } else if (!current) {
            current = {
                key: '\0preamble',
                file: null,
                start: idx,
                end: idx,
                bodyLength: 0,
                hasHeader: false,
            };
        }
    });
    close(lines.length);
    return sections;
}

const isCollapsed = (s: DiffSection, collapsed: ReadonlySet<string>) =>
    s.file !== null && collapsed.has(s.file);

/** Whether a section's rows are all drawn (a collapsed file draws none). */
export const sectionDone = (s: DiffSection, shown: ShownRows, collapsed: ReadonlySet<string>) =>
    !s.hasHeader || isCollapsed(s, collapsed) || (shown.get(s.key) ?? 0) >= s.bodyLength;

/** Whether every section is drawn, so there's nothing left to schedule. */
export const allShown = (
    sections: DiffSection[],
    shown: ShownRows,
    collapsed: ReadonlySet<string>
) => sections.every(s => sectionDone(s, shown, collapsed));

/**
 * Draws up to `budget` more rows, in diff order, skipping collapsed files.
 * Returns the new counts, or null when there was nothing left to draw.
 */
export function allot(
    sections: DiffSection[],
    shown: ShownRows,
    collapsed: ReadonlySet<string>,
    budget: number
): Map<string, number> | null {
    let left = budget;
    let next: Map<string, number> | null = null;
    for (const s of sections) {
        if (left <= 0) break;
        if (sectionDone(s, shown, collapsed)) continue;
        const have = shown.get(s.key) ?? 0;
        const take = Math.min(s.bodyLength - have, left);
        next ??= new Map(shown);
        next.set(s.key, have + take);
        left -= take;
    }
    return next;
}

/** `shown` with the whole of the section keyed `key` drawn, or null if it already is. */
export function showWhole(
    sections: DiffSection[],
    shown: ShownRows,
    key: string
): Map<string, number> | null {
    const s = sections.find(x => x.key === key);
    if (!s || (shown.get(key) ?? 0) >= s.bodyLength) return null;
    const next = new Map(shown);
    next.set(key, s.bodyLength);
    return next;
}

/**
 * `shown` with every section up to and including the one keyed `key` drawn
 * whole, or null if they already are. A jump to a row draws everything above
 * it first: a placeholder only estimates the height of the rows it stands
 * for, so one drawn above the target while the page scrolls there would move
 * the target from under the scroll.
 */
export function showThrough(
    sections: DiffSection[],
    shown: ShownRows,
    key: string
): Map<string, number> | null {
    const last = sections.findIndex(s => s.key === key);
    if (last < 0) return null;
    let next: Map<string, number> | null = null;
    for (const s of sections.slice(0, last + 1)) {
        if (!s.hasHeader || (shown.get(s.key) ?? 0) >= s.bodyLength) continue;
        next ??= new Map(shown);
        next.set(s.key, s.bodyLength);
    }
    return next;
}

/**
 * What a new diff starts with. A new diff of the same PR (a push, an
 * expanded hunk) keeps every file drawn so far — a file that was drawn whole
 * stays whole, however many lines it gained — so nothing on screen goes back
 * to a placeholder; another PR starts over.
 */
export function startShown(
    sections: DiffSection[],
    previous: { sections: DiffSection[]; shown: ShownRows } | null,
    collapsed: ReadonlySet<string>
): Map<string, number> {
    const kept = new Map<string, number>();
    if (previous) {
        const before = new Map(previous.sections.map(s => [s.key, s]));
        for (const s of sections) {
            const had = previous.shown.get(s.key);
            const was = before.get(s.key);
            if (had === undefined || !was) continue;
            kept.set(s.key, had >= was.bodyLength ? s.bodyLength : Math.min(had, s.bodyLength));
        }
    }
    return allot(sections, kept, collapsed, INITIAL_ROWS) ?? kept;
}

/**
 * After files are expanded: a few (a header clicked) are drawn whole at
 * once; many (Expand All) go back to being drawn progressively, from the top.
 */
export function afterExpanding(
    sections: DiffSection[],
    shown: ShownRows,
    expanded: ReadonlySet<string>,
    collapsed: ReadonlySet<string>
): Map<string, number> | null {
    if (expanded.size === 0) return null;
    const next = new Map(shown);
    for (const s of sections) {
        if (s.file === null || !expanded.has(s.file)) continue;
        next.set(s.key, expanded.size <= MAX_EXPANDED_AT_ONCE ? s.bodyLength : 0);
    }
    if (expanded.size <= MAX_EXPANDED_AT_ONCE) return next;
    return allot(sections, next, collapsed, INITIAL_ROWS) ?? next;
}
