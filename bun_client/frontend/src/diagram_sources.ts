/**
 * Where a change diagram's nodes come from
 *
 * The server asks the model which lines of the diff each node of the change
 * diagram stands for, checks the answer against the diff, and stores it in
 * the report as `sources`: for each node's ID in the Mermaid source, the
 * ranges of the diff its code is on, with the code there
 * (ai/change_diagram_sources.go). The diagram shows a node's code when the
 * pointer is over it, and takes the reviewer to its line of the diff when it
 * is clicked.
 */

/** A side of the diff, as GitHub names it: the head, or the base for removed lines. */
export type DiffSide = 'RIGHT' | 'LEFT';

/** One place in the diff a node stands for: the lines from a first to a last, in diff order. */
export interface DiagramSource {
    /** The file, as the diff names it at the head (at the base for a deleted file). */
    path: string;
    /** The first line: its side, and its number there. */
    start_side: DiffSide;
    start_line: number;
    /** The last line, the same way. */
    end_side: DiffSide;
    end_line: number;
    /** The diff's lines over the range, each with its +, - or space marker. */
    code: string;
    /** The code stops short of the last line. */
    truncated?: boolean;
}

/** Each node's sources, by the node's ID in the Mermaid source. */
export type DiagramSources = Record<string, DiagramSource[]>;

const isSide = (v: unknown): v is DiffSide => v === 'RIGHT' || v === 'LEFT';
const isLine = (v: unknown): v is number => typeof v === 'number' && Number.isInteger(v) && v > 0;

/**
 * A report's `sources`, keeping only the well-formed ranges: the field is
 * absent from a diagram drawn before the server stored sources, and is model
 * output checked by the server, so it is read defensively.
 */
export function parseDiagramSources(raw: unknown): DiagramSources {
    const out: DiagramSources = {};
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
    for (const [node, list] of Object.entries(raw as Record<string, unknown>)) {
        if (!Array.isArray(list)) continue;
        const ranges = list.filter(
            (s): s is DiagramSource =>
                !!s &&
                typeof s === 'object' &&
                typeof s.path === 'string' &&
                s.path !== '' &&
                isSide(s.start_side) &&
                isLine(s.start_line) &&
                isSide(s.end_side) &&
                isLine(s.end_line) &&
                typeof s.code === 'string'
        );
        if (ranges.length > 0) out[node] = ranges;
    }
    return out;
}

/**
 * The node ID a drawn element stands for, given the SVG's own ID (the render
 * ID mermaid prefixes every element's with). mermaid names a flowchart node's
 * group `<svg id>-flowchart-<node ID>-<n>` and a subgraph's
 * `<svg id>-<subgraph ID>`; null for anything else.
 */
export function diagramNodeId(
    elementId: string,
    svgId: string,
    kind: 'node' | 'cluster'
): string | null {
    if (!svgId || !elementId.startsWith(`${svgId}-`)) return null;
    const rest = elementId.slice(svgId.length + 1);
    if (kind === 'cluster') return rest || null;
    const m = rest.match(/^flowchart-(.+)-\d+$/);
    return m ? m[1] : null;
}

/**
 * Where a source is, for people: `server/api.go:42–60`. Base-side line
 * numbers (removed code) read L12, and so do head-side ones in a range that
 * starts or ends on the base side, R12, to tell the two apart.
 */
export function sourceLocation(source: DiagramSource): string {
    const sides = source.start_side === 'LEFT' || source.end_side === 'LEFT';
    const label = (side: DiffSide, line: number) =>
        sides ? `${side === 'LEFT' ? 'L' : 'R'}${line}` : String(line);
    const start = label(source.start_side, source.start_line);
    const end = label(source.end_side, source.end_line);
    return start === end ? `${source.path}:${start}` : `${source.path}:${start}–${end}`;
}

/** A line of a source's code, and what kind of diff line it is. */
export interface SourceCodeLine {
    text: string;
    kind: 'add' | 'del' | 'hunk' | 'context';
}

/** A source's code as lines, each with its kind, for drawing like the diff. */
export function sourceCodeLines(source: DiagramSource): SourceCodeLine[] {
    if (source.code === '') return [];
    return source.code.split('\n').map(text => ({
        text,
        kind: text.startsWith('@@')
            ? 'hunk'
            : text.startsWith('+')
              ? 'add'
              : text.startsWith('-')
                ? 'del'
                : 'context',
    }));
}

/** What a diff row says it is: its file and line numbers (DiffView's data-* attributes). */
export interface DiffRowInfo {
    file: string | undefined;
    oldLine: string | undefined;
    newLine: string | undefined;
}

/**
 * How the diff on screen numbers its rows. A filtered diff runs from a commit
 * of the PR rather than its base, so its base-side numbers count that commit's
 * lines, not the base's that a source's LEFT lines count: only head-side
 * numbers can be matched on it (`headOnly`).
 */
export interface DiffNumbering {
    headOnly?: boolean;
}

/** Whether a row is a source's line: the same file, and the line's number on its side. */
function rowIsLine(
    row: DiffRowInfo,
    path: string,
    side: DiffSide,
    line: number,
    numbering: DiffNumbering
): boolean {
    if (row.file !== path) return false;
    if (side === 'LEFT') return !numbering.headOnly && row.oldLine === String(line);
    return row.newLine === String(line);
}

/**
 * Whether a row of the diff on screen is where a source starts: the same
 * file, and the start line's number on its side. A context line has both
 * numbers, so it matches either.
 */
export function rowIsSourceStart(
    row: DiffRowInfo,
    source: DiagramSource,
    numbering: DiffNumbering = {}
): boolean {
    return rowIsLine(row, source.path, source.start_side, source.start_line, numbering);
}

/** Whether a row of the diff on screen is where a source ends, the same way. */
export function rowIsSourceEnd(
    row: DiffRowInfo,
    source: DiagramSource,
    numbering: DiffNumbering = {}
): boolean {
    return rowIsLine(row, source.path, source.end_side, source.end_line, numbering);
}

/** The most rows a jump flashes: past it, the start row says where the code is. */
const MAX_FLASH_ROWS = 400;

/**
 * Which of the diff's rows, in order, a source covers: from the first row it
 * starts on to the next it ends on, as indexes into `rows`. Only the start
 * row when the diff doesn't show the end (a filtered diff), or shows the
 * start again first (a second copy of the file's diff, docked beside the
 * review). Null when it doesn't show the start, or can't tell where it is:
 * removed code on a filtered diff (`DiffNumbering`).
 */
export function sourceRowSpan(
    rows: DiffRowInfo[],
    source: DiagramSource,
    numbering: DiffNumbering = {}
): [number, number] | null {
    const start = rows.findIndex(r => rowIsSourceStart(r, source, numbering));
    if (start < 0) return null;
    for (let i = start; i < rows.length && i - start < MAX_FLASH_ROWS; i++) {
        if (i > start && rowIsSourceStart(rows[i], source, numbering)) break;
        if (rowIsSourceEnd(rows[i], source, numbering)) return [start, i];
    }
    return [start, start];
}

/**
 * The rows of the diff on screen that a source covers (DiffView marks each
 * code row with its file and line numbers), skipping any in a hidden panel.
 */
export function sourceRowsInDiff(
    source: DiagramSource,
    numbering: DiffNumbering = {},
    root: ParentNode = document
): HTMLElement[] {
    const rows = Array.from(root.querySelectorAll<HTMLElement>('[data-file]')).filter(
        el => el.dataset.file === source.path && el.getClientRects().length > 0
    );
    const span = sourceRowSpan(
        rows.map(el => ({
            file: el.dataset.file,
            oldLine: el.dataset.oldLine,
            newLine: el.dataset.newLine,
        })),
        source,
        numbering
    );
    return span ? rows.slice(span[0], span[1] + 1) : [];
}
