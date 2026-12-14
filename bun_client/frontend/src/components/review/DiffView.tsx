import {
    Fragment,
    memo,
    startTransition,
    useCallback,
    useEffect,
    useLayoutEffect,
    useMemo,
    useRef,
    useState,
} from 'react';
import { flushSync } from 'react-dom';
import { colors } from '../../design';
import { fileAnnotationKey, lineAnnotationKey, type AnnotationIndex } from '../../annotation_utils';
import { type ParsedLine, sortParsedLinesTestsLast } from '../../diff_utils';
import { groupIntoThreads } from '../../discussion_utils';
import { getClickColumn } from '../../utils/dom';
import type { DiffSide } from '../../github_links';
import type { PRAnnotation } from '../../plugin_utils';
import type { LspData } from '../../hooks/useLsp';
import { uriToPath } from '../../lsp_utils';
import { highlightedLine, type PrismTheme } from '../../syntax_highlight';
import {
    afterExpanding,
    allot,
    allShown,
    CHUNK_ROWS,
    diffSections,
    showThrough,
    showWhole,
    startShown,
    type DiffSection,
    type ShownRows,
} from '../../diff_progress';
import LspPopover from '../LspPopover';
import AnnotationCard from './AnnotationCard';
import AnnotationIndicator from './AnnotationIndicator';
import CommentIndicator from './CommentIndicator';
import InlineCommentForm from './InlineCommentForm';
import {
    type Comment,
    MAX_HIGHLIGHT_LINES_PER_FILE,
    getFileStatusInfo,
    getLanguageFromFilename,
    slugify,
} from './types';
import type { DiffTheme } from './diff_theme';
import { diffRowStyles, diffRowTint } from './diff_row_style';

export interface DiffViewProps {
    parsedLines: ParsedLine[];
    // The PR the diff is of. A new diff of the same PR keeps every file drawn
    // so far; another PR's is drawn progressively from the top again.
    resetKey?: string;
    // When set, only render lines belonging to this file (used by docked diff tabs).
    filterFile?: string;
    comments: Comment[];
    outdatedComments: Comment[];
    collapsedFiles: Set<string>;
    // Threads live in the comment tray, not the diff. The diff marks the row
    // the tray's selected thread is on, and a row's badge opens the tray.
    trayOpen: boolean;
    selectedThreadId: string | null;
    // Plugin annotations bucketed by the row they anchor to.
    annotations: AnnotationIndex;
    // Annotation bucket keys whose card should render inline; buckets not in
    // this set are collapsed behind an indicator, same as comment threads.
    visibleAnnotationKeys: Set<string>;
    activeLineIndex: number | null;
    activeLspIndex: number | null;
    commentBody: string;
    isAddingComment: boolean;
    isMobile: boolean;
    // The diff sits in a split-view panel, narrower than the page: unwrapped
    // lines scroll horizontally inside it, as on a phone, rather than spilling
    // past the panel under its neighbour.
    contained?: boolean;
    wrapLines: boolean;
    diffTheme: DiffTheme;
    lspData: LspData | null;
    // Open the comment tray on a row's threads (the badge's click).
    onOpenThreads: (rootIds: string[]) => void;
    onToggleAnnotations: (key: string) => void;
    // Adopt a plugin annotation as a local comment on the row it is anchored to.
    onAnnotationToComment: (annotation: PRAnnotation, file: string, pos: number) => void;
    onCommentClick: (idx: number, file: string, pos: number) => void;
    onCodeClick: (
        idx: number,
        file: string,
        pos: number,
        originalLineIndex: number,
        col: number
    ) => void;
    onToggleFileCollapse: (file: string) => void;
    onShowOutdated: (file: string) => void;
    onDockDiffFile: (file: string) => void;
    onExpandHunk: (hunkLineIndex: number, file: string, direction: 'before' | 'after') => void;
    // Copy the GitHub link to `line`'s number on `side` (L base, R head).
    onCopyLineLink: (line: ParsedLine, side: DiffSide) => void;
    onOpenCodeViewer: (filePath: string, line: number, position: { x: number; y: number }) => void;
    // Close the LSP popover shown inline in the comment form (clears data only).
    onClearLspData: () => void;
    // Close the floating LSP popover (clears data and the active line).
    onCloseLsp: () => void;
    onCancelInline: () => void;
    onChangeCommentBody: (body: string) => void;
    onSubmitInline: () => void;
}

// What a row can ask of the review. One object for the life of the diff, so
// a row's props only change when something about that row does.
type Handlers = Pick<
    DiffViewProps,
    | 'onOpenThreads'
    | 'onToggleAnnotations'
    | 'onAnnotationToComment'
    | 'onCommentClick'
    | 'onCodeClick'
    | 'onToggleFileCollapse'
    | 'onShowOutdated'
    | 'onDockDiffFile'
    | 'onExpandHunk'
    | 'onCopyLineLink'
    | 'onOpenCodeViewer'
    | 'onClearLspData'
    | 'onCloseLsp'
    | 'onCancelInline'
    | 'onChangeCommentBody'
    | 'onSubmitInline'
>;

const HANDLER_NAMES: (keyof Handlers)[] = [
    'onOpenThreads',
    'onToggleAnnotations',
    'onAnnotationToComment',
    'onCommentClick',
    'onCodeClick',
    'onToggleFileCollapse',
    'onShowOutdated',
    'onDockDiffFile',
    'onExpandHunk',
    'onCopyLineLink',
    'onOpenCodeViewer',
    'onClearLspData',
    'onCloseLsp',
    'onCancelInline',
    'onChangeCommentBody',
    'onSubmitInline',
];

// The selected thread's row is tinted with an inset shadow, which paints
// over the row's own background (a diff tint, the header's gradient)
// without replacing it.
const SELECTED_ROW_TINT = 'inset 0 0 0 100vmax var(--accent-dim)';

const NO_THREADS: Comment[][] = [];

/** Where a row's plugin annotations are kept, and the ones there. */
interface RowAnnotations {
    key: string;
    list: PRAnnotation[];
    visible: boolean;
}

// What a row of the diff needs to draw itself. Everything that changes as the
// reviewer works (the line being commented on, the tray's selection, the
// comment being typed) reaches only the rows it concerns, so DiffRow's memo
// skips the rest: typing in a comment redraws one row, not the whole diff.
interface RowProps {
    item: ParsedLine;
    idx: number;
    highlighted: React.ReactNode;
    threads: Comment[][];
    annotations: RowAnnotations | null;
    // The tray is open, for a row with threads (false for the rest).
    trayOpen: boolean;
    // The tray's selected thread is on this row.
    threadSelected: boolean;
    inlineActive: boolean;
    lspActive: boolean;
    // For the active row only.
    lspData: LspData | null;
    commentBody: string;
    // For the active row and a row showing an annotation card.
    isAddingComment: boolean;
    isMobile: boolean;
    wrapLines: boolean;
    scrollsHorizontally: boolean;
    h: Handlers;
}

interface FileHeaderProps extends Omit<
    RowProps,
    'highlighted' | 'lspActive' | 'isMobile' | 'wrapLines' | 'scrollsHorizontally'
> {
    collapsed: boolean;
    additions: number;
    deletions: number;
    outdatedCount: number;
}

/** A row's threads' root ids, which the tray finds the row by. */
const anchorsOf = (threads: Comment[][]) =>
    threads.length > 0 ? threads.map(t => t[0].id).join(' ') : undefined;

// Badge by a commented line/file: opens the comment tray on the line's
// threads and previews them all on hover.
function ThreadBadge({
    threads,
    active,
    trayOpen,
    onOpenThreads,
}: {
    threads: Comment[][];
    active: boolean;
    trayOpen: boolean;
    onOpenThreads: (rootIds: string[]) => void;
}) {
    if (threads.length === 0) return null;
    return (
        <span onClick={e => e.stopPropagation()}>
            <CommentIndicator
                thread={threads.flat()}
                active={active}
                preview={!trayOpen}
                onOpen={() => onOpenThreads(threads.map(t => t[0].id))}
            />
        </span>
    );
}

// Collapsed badge for an annotated line/file; expands every annotation on
// that row together and previews them all on hover.
function AnnotationBadge({
    annotations,
    align,
    onToggle,
}: {
    annotations: RowAnnotations;
    align: 'left' | 'right';
    onToggle: (key: string) => void;
}) {
    return (
        <span onClick={e => e.stopPropagation()}>
            <AnnotationIndicator
                annotations={annotations.list}
                visible={annotations.visible}
                align={align}
                onToggle={() => onToggle(annotations.key)}
            />
        </span>
    );
}

function RowAnnotationCard({
    item,
    annotations,
    threads,
    stickyOnMobile,
    isAddingComment,
    h,
}: {
    item: ParsedLine;
    annotations: RowAnnotations | null;
    threads: Comment[][];
    stickyOnMobile: boolean;
    isAddingComment: boolean;
    h: Handlers;
}) {
    if (!annotations || !annotations.visible) return null;
    // A card only ever renders for a row with a file (see annotationsFor);
    // the local binding is what tells the closure below so.
    const file = item.file;
    const pos = item.pos;
    return (
        <AnnotationCard
            annotations={annotations.list}
            showLines={item.lineType === 'file-header'}
            stickyOnMobile={stickyOnMobile}
            existingCommentBodies={new Set(threads.flat().map(c => c.body))}
            isAddingComment={isAddingComment}
            onAddAsComment={
                file && pos !== null
                    ? annotation => h.onAnnotationToComment(annotation, file, pos)
                    : undefined
            }
            onCollapse={() => h.onToggleAnnotations(annotations.key)}
        />
    );
}

// A line number copies the GitHub link to its line when clicked, as on
// GitHub: the old number links the base side (L), the new one the head (R).
function lineNumberLink(item: ParsedLine, side: DiffSide, h: Handlers) {
    const n = side === 'L' ? item.oldLineNo : item.newLineNo;
    if (n == null || !item.file) return {};
    return {
        title: `Copy GitHub link to ${item.file}:${side}${n}`,
        onClick: (e: React.MouseEvent) => {
            e.stopPropagation();
            h.onCopyLineLink(item, side);
        },
    };
}

const FileHeader = memo(function FileHeader({
    item,
    threads,
    annotations,
    trayOpen,
    threadSelected,
    inlineActive,
    lspData,
    commentBody,
    isAddingComment,
    collapsed,
    additions,
    deletions,
    outdatedCount,
    h,
}: FileHeaderProps) {
    const statusInfo = getFileStatusInfo(item.fileStatus);
    const hasOutdated = outdatedCount > 0;
    return (
        // Fragment, not a wrapper div (same reason as hunk rows below):
        // the header's sticky containing block must be the whole file
        // section, not a box sized to the header itself, or it would
        // have no room to stay pinned while the file's lines scroll by.
        <>
            <div
                id={item.file ? `file-${slugify(item.file)}` : undefined}
                data-thread-anchors={anchorsOf(threads)}
                style={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: '10px',
                    padding: '10px 12px',
                    background:
                        'linear-gradient(135deg, var(--bg-tertiary) 0%, var(--bg-secondary) 100%)',
                    // Every file header keeps the same border and no top
                    // margin so all of them render at an identical height:
                    // Review.tsx measures one row to offset the sticky hunk
                    // headers below, and a margin above a pinned row would
                    // open a seam that scrolling content shows through.
                    borderTop: '2px solid var(--border)',
                    borderBottom: '1px solid var(--border)',
                    cursor: 'pointer',
                    borderLeft:
                        inlineActive || threadSelected
                            ? '3px solid var(--accent)'
                            : '3px solid transparent',
                    boxShadow: threadSelected ? SELECTED_ROW_TINT : undefined,
                    // `position` is left to .diff-file-row (sticky on
                    // desktop, static on mobile); an inline value here
                    // would override the class.
                }}
                onClick={() => item.file && h.onToggleFileCollapse(item.file)}
                className="hover-line diff-file-row"
            >
                {/* The whole header toggles the file; the chevron shows
                    which way and is its keyboard target. */}
                <button
                    style={{
                        background: 'transparent',
                        border: 'none',
                        padding: '4px',
                        cursor: 'pointer',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        color: 'var(--text-secondary)',
                        fontSize: '16px',
                        lineHeight: 1,
                        transition: 'transform 0.2s ease',
                        transform: collapsed ? 'rotate(-90deg)' : 'rotate(0deg)',
                    }}
                    title={collapsed ? 'Expand file' : 'Collapse file'}
                >
                    ▼
                </button>
                <span
                    style={{
                        display: 'inline-flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        width: '22px',
                        height: '22px',
                        borderRadius: '4px',
                        background: statusInfo.bg,
                        color: statusInfo.color,
                        fontSize: '14px',
                        fontWeight: 600,
                    }}
                >
                    {statusInfo.icon}
                </span>
                <span
                    style={{
                        fontSize: '11px',
                        fontWeight: 500,
                        textTransform: 'uppercase',
                        letterSpacing: '0.5px',
                        color: statusInfo.color,
                        minWidth: '60px',
                    }}
                >
                    {statusInfo.label}
                </span>
                <span
                    style={{
                        fontFamily: 'var(--font-mono)',
                        fontSize: '1em',
                        fontWeight: 500,
                        color: 'var(--text-primary)',
                        // Keep the header exactly one line tall: a wrapped
                        // path would make this file's row taller than the
                        // one measured for the sticky hunk offset.
                        minWidth: 0,
                        whiteSpace: 'nowrap',
                        overflow: 'hidden',
                        textOverflow: 'ellipsis',
                    }}
                    title={item.file || item.text}
                >
                    {item.fileStatus === 'renamed' && item.origName
                        ? `${item.origName} → ${item.text}`
                        : item.text}
                </span>
                {(additions > 0 || deletions > 0) && (
                    <span
                        style={{
                            display: 'inline-flex',
                            gap: '4px',
                            marginLeft: '4px',
                        }}
                    >
                        {additions > 0 && (
                            <span
                                style={{
                                    color: 'var(--text-success)',
                                    fontSize: '12px',
                                }}
                            >
                                +{additions}
                            </span>
                        )}
                        {deletions > 0 && (
                            <span
                                style={{
                                    color: 'var(--text-danger)',
                                    fontSize: '12px',
                                }}
                            >
                                −{deletions}
                            </span>
                        )}
                    </span>
                )}
                <ThreadBadge
                    threads={threads}
                    active={threadSelected}
                    trayOpen={trayOpen}
                    onOpenThreads={h.onOpenThreads}
                />
                {annotations && (
                    <AnnotationBadge
                        annotations={annotations}
                        align="left"
                        onToggle={h.onToggleAnnotations}
                    />
                )}
                {hasOutdated && (
                    <button
                        onClick={e => {
                            e.stopPropagation();
                            if (item.file) h.onShowOutdated(item.file);
                        }}
                        style={{
                            marginLeft: 'auto',
                            background: colors.bgWarningDim,
                            border: `1px solid ${colors.borderWarningDim}`,
                            color: colors.textWarning,
                            padding: '4px 8px',
                            borderRadius: '4px',
                            fontSize: '12px',
                            cursor: 'pointer',
                            display: 'flex',
                            alignItems: 'center',
                            gap: '6px',
                            fontWeight: 500,
                        }}
                    >
                        {' '}
                        <span>⚠️</span> Outdated Comments ({outdatedCount})
                    </button>
                )}
                {item.file && (
                    <button
                        onClick={e => {
                            e.stopPropagation();
                            h.onDockDiffFile(item.file!);
                        }}
                        style={{
                            marginLeft: hasOutdated ? '6px' : 'auto',
                            background: 'transparent',
                            border: '1px solid var(--border)',
                            color: 'var(--text-tertiary)',
                            padding: '4px 8px',
                            borderRadius: '4px',
                            fontSize: '12px',
                            cursor: 'pointer',
                            display: 'flex',
                            alignItems: 'center',
                            gap: '4px',
                            transition: 'color 0.15s ease',
                        }}
                        title="Open in tab"
                    >
                        <span style={{ fontSize: '13px' }}>⊞</span>
                    </button>
                )}
            </div>
            <RowAnnotationCard
                item={item}
                annotations={annotations}
                threads={threads}
                stickyOnMobile={false}
                isAddingComment={isAddingComment}
                h={h}
            />
            {inlineActive && (
                <InlineCommentForm
                    file={item.file}
                    pos={item.pos}
                    commentBody={commentBody}
                    isAddingComment={isAddingComment}
                    onChangeCommentBody={h.onChangeCommentBody}
                    onCancel={h.onCancelInline}
                    onSubmit={h.onSubmitInline}
                >
                    {lspData && (
                        <LspPopover
                            data={lspData}
                            variant="inline"
                            onRefClick={(r, e) => {
                                const filePath = uriToPath(r.uri);
                                h.onOpenCodeViewer(filePath, r.range.start.line + 1, {
                                    x: e.clientX + 20,
                                    y: e.clientY - 50,
                                });
                            }}
                            onClose={h.onClearLspData}
                        />
                    )}
                </InlineCommentForm>
            )}
        </>
    );
});

const DiffRow = memo(function DiffRow({
    item,
    idx,
    highlighted,
    threads,
    annotations,
    trayOpen,
    threadSelected,
    inlineActive,
    lspActive,
    lspData,
    commentBody,
    isAddingComment,
    isMobile,
    wrapLines,
    scrollsHorizontally,
    h,
}: RowProps) {
    const line = item.text;
    const isAddition = item.lineType === 'addition';
    const isDeletion = item.lineType === 'deletion';
    const isHunkHeader = item.lineType === 'hunk';
    const isCodeLine = isAddition || isDeletion || item.lineType === 'code';

    // On mobile, unwrapped lines scroll horizontally as a unit (see the
    // max-content wrapper in DiffView). The code span must size to its
    // content and never shrink so the row grows wider than the viewport.
    const mobileScroll = scrollsHorizontally && !wrapLines;

    // The row's own tint, re-applied behind the annotation badge at the end
    // of the line. null for context rows, which take the diff's background
    // unchanged.
    const rowTint = diffRowTint(item);

    // The badge's home on a code row: an end cap flush to the right of the
    // whole line, not a second gutter column — the code and its line numbers
    // sit exactly where they would in a PR with no annotations at all.
    //
    // It is opaque (the row's tint over the diff background) so an unwrapped
    // line spilling past the viewport passes behind the badge rather than
    // through it, and sticks to the visible right edge while the diff scrolls
    // horizontally on mobile.
    const annotationCell =
        isCodeLine && annotations ? (
            <span
                style={{
                    position: 'sticky',
                    right: 0,
                    display: 'flex',
                    alignItems: wrapLines ? 'flex-start' : 'center',
                    padding: wrapLines ? '2px 6px 0 10px' : '0 6px 0 10px',
                    backgroundColor: 'var(--bg-primary)',
                    backgroundImage: rowTint
                        ? `linear-gradient(${rowTint}, ${rowTint})`
                        : undefined,
                    userSelect: 'none',
                }}
            >
                <AnnotationBadge
                    annotations={annotations}
                    align="right"
                    onToggle={h.onToggleAnnotations}
                />
            </span>
        ) : null;

    // Tints, gutter and line box come from the shared row styling, so the
    // read-only re-renders of these same rows (the review preview's comment
    // context) look like the diff rather than merely resembling it.
    let {
        container: containerStyle,
        prefix: prefixStyle,
        line: lineStyle,
    } = diffRowStyles(item, {
        wrapLines,
        mobileScroll,
        clipLine: !!annotationCell,
    });

    if (item.clickable) {
        containerStyle = { ...containerStyle, cursor: 'default' };
        prefixStyle = { ...prefixStyle, cursor: 'pointer' };
    }

    const isThreadSelected = isCodeLine && threadSelected;
    const marked = inlineActive || lspActive || isThreadSelected;

    // Syntax-highlighted content for code; plain text for headers and
    // anything left unhighlighted.
    const lineContent: React.ReactNode =
        highlighted && isCodeLine ? highlighted : isCodeLine ? line.slice(1) : line;

    // Hunk headers render unwrapped (Fragment adds no DOM node): a
    // per-row wrapper div would be their sticky containing block, sized
    // exactly to the row, leaving the header no room to pin under the
    // toolbar while its hunk scrolls.
    const RowWrapper = isHunkHeader ? Fragment : 'div';

    return (
        <RowWrapper>
            <div
                className={
                    (item.clickable ? 'hover-line' : '') + (isHunkHeader ? ' diff-hunk-row' : '')
                }
                data-thread-anchors={isCodeLine ? anchorsOf(threads) : undefined}
                // Where the row is, for what takes the reviewer to a line
                // (the change diagram's nodes: rowIsSourceStart).
                data-file={isCodeLine ? (item.file ?? undefined) : undefined}
                data-old-line={isCodeLine ? (item.oldLineNo ?? undefined) : undefined}
                data-new-line={isCodeLine ? (item.newLineNo ?? undefined) : undefined}
                style={{
                    ...containerStyle,
                    borderLeft: marked ? '3px solid var(--accent)' : '3px solid transparent',
                    marginLeft: marked ? '-3px' : '0',
                    boxShadow: isThreadSelected ? SELECTED_ROW_TINT : undefined,
                }}
                title={undefined}
            >
                {isCodeLine && (
                    // Fixed-width comment gutter, to the LEFT of the line
                    // numbers. Always rendered (empty when the line has no
                    // comment) so a collapsed-comment badge never shifts the
                    // line numbers or code. A wider multi-comment badge is
                    // right-aligned here and overflows left into the diff
                    // padding, never over the line numbers to its right.
                    <span
                        style={{
                            width: '22px',
                            minWidth: '22px',
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'flex-end',
                            userSelect: 'none',
                        }}
                    >
                        <ThreadBadge
                            threads={threads}
                            active={isThreadSelected}
                            trayOpen={trayOpen}
                            onOpenThreads={h.onOpenThreads}
                        />
                    </span>
                )}
                {isCodeLine && !isMobile && (
                    <>
                        <span
                            className={
                                'diff-line-no' +
                                (item.oldLineNo != null ? ' diff-line-no-link' : '')
                            }
                            aria-hidden="true"
                            style={{
                                background: isDeletion ? colors.diffDelGutterBg : undefined,
                            }}
                            {...lineNumberLink(item, 'L', h)}
                        >
                            {item.oldLineNo ?? ''}
                        </span>
                        <span
                            className={
                                'diff-line-no' +
                                (item.newLineNo != null ? ' diff-line-no-link' : '')
                            }
                            aria-hidden="true"
                            style={{
                                background: isAddition ? colors.diffAddGutterBg : undefined,
                            }}
                            {...lineNumberLink(item, 'R', h)}
                        >
                            {item.newLineNo ?? ''}
                        </span>
                    </>
                )}
                {isCodeLine && (
                    <span
                        style={prefixStyle}
                        onClick={e => {
                            if (item.clickable && item.file && item.pos !== null) {
                                e.stopPropagation();
                                h.onCommentClick(idx, item.file, item.pos);
                            }
                        }}
                        title={
                            item.clickable ? `Add comment to ${item.file}:${item.pos}` : undefined
                        }
                    >
                        {isAddition ? '+' : isDeletion ? '-' : ''}
                    </span>
                )}
                {isHunkHeader && item.file && (
                    <span
                        style={{
                            display: 'inline-flex',
                            gap: '4px',
                            padding: '0 6px',
                            alignItems: 'center',
                        }}
                    >
                        <button
                            type="button"
                            onClick={e => {
                                e.stopPropagation();
                                h.onExpandHunk(item.originalLineIndex, item.file!, 'before');
                            }}
                            title="Expand 20 lines before this hunk"
                            style={{
                                background: 'transparent',
                                border: '1px solid var(--border)',
                                color: 'var(--text-secondary)',
                                borderRadius: '3px',
                                padding: '0 6px',
                                fontSize: '11px',
                                lineHeight: '16px',
                                cursor: 'pointer',
                            }}
                        >
                            ↑
                        </button>
                        <button
                            type="button"
                            onClick={e => {
                                e.stopPropagation();
                                h.onExpandHunk(item.originalLineIndex, item.file!, 'after');
                            }}
                            title="Expand 20 lines after this hunk"
                            style={{
                                background: 'transparent',
                                border: '1px solid var(--border)',
                                color: 'var(--text-secondary)',
                                borderRadius: '3px',
                                padding: '0 6px',
                                fontSize: '11px',
                                lineHeight: '16px',
                                cursor: 'pointer',
                            }}
                        >
                            ↓
                        </button>
                    </span>
                )}
                <span
                    style={{
                        ...lineStyle,
                        cursor: item.clickable ? 'pointer' : 'default',
                    }}
                    onClick={e => {
                        if (item.clickable && item.file && item.pos !== null) {
                            const col = getClickColumn(e, e.currentTarget);
                            h.onCodeClick(idx, item.file, item.pos, item.originalLineIndex, col);
                        }
                    }}
                >
                    {lineContent}
                </span>
                {annotationCell}
                {lspActive && lspData && (
                    <LspPopover
                        data={lspData}
                        variant="floating"
                        onRefClick={(r, e) => {
                            const filePath = uriToPath(r.uri);
                            h.onOpenCodeViewer(filePath, r.range.start.line + 1, {
                                x: e.clientX + 20,
                                y: e.clientY - 50,
                            });
                        }}
                        onClose={h.onCloseLsp}
                    />
                )}
            </div>
            <RowAnnotationCard
                item={item}
                annotations={annotations}
                threads={threads}
                stickyOnMobile={scrollsHorizontally}
                isAddingComment={isAddingComment}
                h={h}
            />
            {inlineActive && (
                <InlineCommentForm
                    file={item.file}
                    pos={item.pos}
                    commentBody={commentBody}
                    isAddingComment={isAddingComment}
                    stickyOnMobile={scrollsHorizontally}
                    onChangeCommentBody={h.onChangeCommentBody}
                    onCancel={h.onCancelInline}
                    onSubmit={h.onSubmitInline}
                />
            )}
        </RowWrapper>
    );
});

// Height a row not yet drawn holds in the page, so the scrollbar is about
// right while the rest of a large diff is drawn.
const PENDING_ROW_PX = 20;

// The diffs on screen (the review's, a docked file's), told to draw rows at
// once: see showRowsThrough.
const revealers = new Set<(file: string) => void>();

/**
 * Draws every row of the diff down to the end of `file` now, in each diff on
 * screen. Called ahead of a jump into `file` (to the file, a thread's row, a
 * diagram node's): rows of a large diff are drawn progressively, so the row
 * may not be there yet, and the placeholders above it only estimate their
 * rows' height, so drawing them while the page scrolls would leave the jump
 * short of its target.
 */
export function showRowsThrough(file: string) {
    for (const reveal of revealers) reveal(file);
}

/** How much of the diff is drawn (see diff_progress.ts), and for which diff. */
interface Progress {
    lines: ParsedLine[];
    sections: DiffSection[];
    resetKey: string | undefined;
    collapsed: Set<string>;
    shown: ShownRows;
}

/**
 * Threads by the row they're on (`file\0position`), each a root comment plus
 * its whole reply subtree. Grouping transitively matters: replying to a
 * thread targets its *last* comment, so a reply to a reply would otherwise be
 * left out. A comment with no position is on its file, whose header row is
 * position 0. A row whose comments haven't changed keeps its threads from
 * the last time, so a new comment redraws only its own row.
 */
function useThreadsByRow(comments: Comment[]): Map<string, Comment[][]> {
    const previous = useRef(new Map<string, { signature: string; threads: Comment[][] }>());
    return useMemo(() => {
        const buckets = new Map<string, Comment[]>();
        for (const c of comments) {
            if (!c.path) continue;
            const key = `${c.path}\u0000${c.position === '' ? '0' : c.position}`;
            const bucket = buckets.get(key);
            if (bucket) bucket.push(c);
            else buckets.set(key, [c]);
        }
        const out = new Map<string, Comment[][]>();
        const kept = new Map<string, { signature: string; threads: Comment[][] }>();
        for (const [key, list] of buckets) {
            const signature = JSON.stringify(list);
            const last = previous.current.get(key);
            const threads =
                last && last.signature === signature ? last.threads : groupIntoThreads(list);
            out.set(key, threads);
            kept.set(key, { signature, threads });
        }
        previous.current = kept;
        return out;
    }, [comments]);
}

// The main diff renderer: file headers, hunk rows, syntax-highlighted code
// lines, comment badges, plugin annotations, and the inline comment editor.
export default function DiffView(props: DiffViewProps) {
    const {
        parsedLines,
        filterFile,
        comments,
        outdatedComments,
        collapsedFiles,
        trayOpen,
        selectedThreadId,
        annotations,
        visibleAnnotationKeys,
        activeLineIndex,
        activeLspIndex,
        commentBody,
        isAddingComment,
        isMobile,
        contained = false,
        wrapLines,
        diffTheme,
        lspData,
    } = props;

    // The handlers the rows call: stable, each calling the latest prop.
    const latest = useRef(props);
    useLayoutEffect(() => {
        latest.current = props;
    });
    const h = useMemo(() => {
        const out = {} as Record<string, (...args: unknown[]) => unknown>;
        for (const name of HANDLER_NAMES) {
            out[name] = (...args: unknown[]) =>
                (latest.current[name] as (...a: unknown[]) => unknown)(...args);
        }
        return out as unknown as Handlers;
    }, []);

    const lines = useMemo(() => sortParsedLinesTestsLast(parsedLines), [parsedLines]);
    const sections = useMemo(() => diffSections(lines), [lines]);

    // Rows are drawn progressively (diff_progress.ts); a docked file's diff,
    // one file, is drawn whole.
    const progressive = !filterFile;
    const [progressState, setProgress] = useState<Progress>(() => ({
        lines,
        sections,
        resetKey: props.resetKey,
        collapsed: collapsedFiles,
        shown: startShown(sections, null, collapsedFiles),
    }));
    let progress = progressState;
    if (progress.lines !== lines) {
        progress = {
            lines,
            sections,
            resetKey: props.resetKey,
            collapsed: collapsedFiles,
            shown: startShown(
                sections,
                progress.resetKey === props.resetKey ? progress : null,
                collapsedFiles
            ),
        };
        setProgress(progress);
    } else if (progress.collapsed !== collapsedFiles) {
        const expanded = new Set([...progress.collapsed].filter(f => !collapsedFiles.has(f)));
        progress = {
            ...progress,
            collapsed: collapsedFiles,
            shown:
                afterExpanding(sections, progress.shown, expanded, collapsedFiles) ??
                progress.shown,
        };
        setProgress(progress);
    }

    // The rest of the diff, a chunk at a time while the browser is idle. A
    // transition, so typing or a click goes first.
    useEffect(() => {
        if (!progressive || allShown(progress.sections, progress.shown, progress.collapsed)) {
            return;
        }
        const scheduled = progress;
        const run = () =>
            startTransition(() =>
                setProgress(p => {
                    if (p !== scheduled) return p;
                    const shown = allot(p.sections, p.shown, p.collapsed, CHUNK_ROWS);
                    return shown ? { ...p, shown } : p;
                })
            );
        if (typeof window.requestIdleCallback === 'function') {
            const handle = window.requestIdleCallback(run, { timeout: 100 });
            return () => window.cancelIdleCallback(handle);
        }
        const timer = setTimeout(run, 16);
        return () => clearTimeout(timer);
    }, [progress, progressive]);

    // A file the reviewer scrolls near is drawn at once.
    const showSection = useCallback((key: string) => {
        setProgress(p => {
            const shown = showWhole(p.sections, p.shown, key);
            return shown ? { ...p, shown } : p;
        });
    }, []);
    const pendingObserver = useRef<IntersectionObserver | null>(null);
    const observePending = useCallback(
        (el: HTMLDivElement | null) => {
            if (!el || typeof IntersectionObserver === 'undefined') return;
            pendingObserver.current ??= new IntersectionObserver(
                entries => {
                    for (const entry of entries) {
                        const key = (entry.target as HTMLElement).dataset.diffPending;
                        if (entry.isIntersecting && key !== undefined) showSection(key);
                    }
                },
                // A screen or so ahead, so rows are usually there before
                // they're scrolled to: of the page, and (scrollMargin) of a
                // split panel's own scroll box, which would otherwise clip
                // the look-ahead to what the panel shows.
                { rootMargin: '1500px 0px', scrollMargin: '1500px 0px' }
            );
            const observer = pendingObserver.current;
            observer.observe(el);
            return () => observer.unobserve(el);
        },
        [showSection]
    );
    useEffect(
        () => () => {
            pendingObserver.current?.disconnect();
            pendingObserver.current = null;
        },
        []
    );

    // showRowsThrough: draw the diff down to a file, before a jump into it.
    useEffect(() => {
        const reveal = (file: string) =>
            flushSync(() =>
                setProgress(p => {
                    const section = p.sections.find(s => s.file === file);
                    const shown = section && showThrough(p.sections, p.shown, section.key);
                    return shown ? { ...p, shown } : p;
                })
            );
        revealers.add(reveal);
        return () => {
            revealers.delete(reveal);
        };
    }, []);

    // Whether the diff scrolls horizontally inside its own box: always on a
    // phone, and in a split panel unless lines wrap. Not on a full-width
    // desktop diff — a scroll container would re-anchor the sticky file and
    // hunk headers to itself instead of the viewport.
    const scrollsHorizontally = isMobile || (contained && !wrapLines);

    // Each code line's highlighted text, by row. A file with more changed
    // lines than MAX_HIGHLIGHT_LINES_PER_FILE is left plain; the renderer
    // falls back to plain text for a row with no entry. highlightedLine
    // caches by line, so a new diff (a live refresh, an expanded hunk) only
    // tokenizes the lines it hasn't seen.
    const highlightedLines = useMemo(() => {
        const result: Map<number, React.ReactNode> = new Map();
        const theme = diffTheme as PrismTheme;
        // Rows ahead of the first file header belong to no file.
        let language: string | null = null;
        let fileRows: number[] = [];
        const flush = () => {
            if (language === null || fileRows.length > MAX_HIGHLIGHT_LINES_PER_FILE) return;
            for (const idx of fileRows) {
                result.set(idx, highlightedLine(lines[idx].text.slice(1) || ' ', language, theme));
            }
        };
        lines.forEach((item, idx) => {
            if (item.lineType === 'file-header') {
                flush();
                language = getLanguageFromFilename(item.text);
                fileRows = [];
            } else if (
                item.lineType === 'addition' ||
                item.lineType === 'deletion' ||
                item.lineType === 'code'
            ) {
                fileRows.push(idx);
            }
        });
        flush();
        return result;
    }, [lines, diffTheme]);

    const threadsByRow = useThreadsByRow(comments);

    // Per-file add/del counts for the file headers.
    const fileCounts = useMemo(() => {
        const counts = new Map<string, { add: number; del: number }>();
        let file: string | null = null;
        for (const p of lines) {
            if (p.lineType === 'file-header') {
                file = p.file;
                if (file && !counts.has(file)) counts.set(file, { add: 0, del: 0 });
            } else if (file) {
                const fc = counts.get(file);
                if (!fc) continue;
                if (p.lineType === 'addition') fc.add++;
                else if (p.lineType === 'deletion') fc.del++;
            }
        }
        return counts;
    }, [lines]);

    const outdatedCounts = useMemo(() => {
        const counts = new Map<string, number>();
        for (const c of outdatedComments) counts.set(c.path, (counts.get(c.path) ?? 0) + 1);
        return counts;
    }, [outdatedComments]);

    // Annotation descriptors are rebuilt each render; keep the last one per
    // row while nothing about it changed, so DiffRow's memo holds.
    const annotationMemo = useRef(new Map<number, RowAnnotations>());

    if (lines.length === 0) return null;

    const threadsOn = (item: ParsedLine): Comment[][] =>
        (item.file && item.pos !== null
            ? threadsByRow.get(`${item.file}\u0000${item.pos}`)
            : undefined) ?? NO_THREADS;

    // Plugin annotations for a row: those anchored to the line's head-side line
    // number, or — on a file header — those whose line this diff doesn't render.
    const annotationsFor = (item: ParsedLine): RowAnnotations | null => {
        if (!item.file) return null;
        const key =
            item.lineType === 'file-header'
                ? fileAnnotationKey(item.file)
                : item.newLineNo != null
                  ? lineAnnotationKey(item.file, item.newLineNo)
                  : null;
        if (!key) return null;
        const list =
            item.lineType === 'file-header'
                ? annotations.byFile.get(key)
                : annotations.byLine.get(key);
        return list && list.length > 0
            ? { key, list, visible: visibleAnnotationKeys.has(key) }
            : null;
    };

    const stableAnnotations = (idx: number, next: RowAnnotations | null) => {
        if (!next) {
            annotationMemo.current.delete(idx);
            return null;
        }
        const last = annotationMemo.current.get(idx);
        if (
            last &&
            last.key === next.key &&
            last.list === next.list &&
            last.visible === next.visible
        ) {
            return last;
        }
        annotationMemo.current.set(idx, next);
        return next;
    };

    const renderLine = (item: ParsedLine, idx: number) => {
        const isFileHeader = item.lineType === 'file-header';

        // A hunk joined onto the one above it draws no header of its own: its
        // lines carry on under that hunk's, whose ↓ grows the joined run.
        if (item.lineType === 'hunk' && item.coalesced) {
            return null;
        }

        const threads = threadsOn(item);
        const rowAnnotations = stableAnnotations(idx, annotationsFor(item));
        const inlineActive = activeLineIndex === idx;
        const threadSelected =
            trayOpen &&
            selectedThreadId !== null &&
            threads.some(t => t[0].id === selectedThreadId);
        const shared = {
            item,
            idx,
            threads,
            annotations: rowAnnotations,
            trayOpen: trayOpen && threads.length > 0,
            threadSelected,
            inlineActive,
            commentBody: inlineActive ? commentBody : '',
            isAddingComment:
                inlineActive || rowAnnotations?.visible === true ? isAddingComment : false,
            h,
        };

        if (isFileHeader) {
            const counts = item.file ? fileCounts.get(item.file) : undefined;
            return (
                <FileHeader
                    key={idx}
                    {...shared}
                    lspData={inlineActive ? lspData : null}
                    collapsed={item.file ? collapsedFiles.has(item.file) : false}
                    additions={counts?.add ?? 0}
                    deletions={counts?.del ?? 0}
                    outdatedCount={item.file ? (outdatedCounts.get(item.file) ?? 0) : 0}
                />
            );
        }

        const lspActive = activeLspIndex === idx;
        return (
            <DiffRow
                key={idx}
                {...shared}
                highlighted={highlightedLines.get(idx)}
                lspActive={lspActive}
                lspData={lspActive ? lspData : null}
                isMobile={isMobile}
                wrapLines={wrapLines}
                scrollsHorizontally={scrollsHorizontally}
            />
        );
    };

    // Each file's rows under a section wrapper. That wrapper is the sticky
    // containing block for the file's header and hunk rows, so they pin below
    // the toolbar while the file is on screen and scroll away with it —
    // rather than a header from a file you already passed lingering up there.
    // Rows not drawn yet hold their place under one placeholder.
    const sectionNodes: React.ReactNode[] = [];
    for (const section of sections) {
        // A docked file's diff shows that file alone.
        if (filterFile && section.file !== filterFile) continue;
        const collapsed = section.file !== null && collapsedFiles.has(section.file);
        const bodyStart = section.start + (section.hasHeader ? 1 : 0);
        const drawn =
            progressive && section.hasHeader
                ? (progress.shown.get(section.key) ?? 0)
                : section.bodyLength;
        const bodyEnd = collapsed ? bodyStart : Math.min(section.end, bodyStart + drawn);
        const sectionRows: React.ReactNode[] = [];
        for (let idx = section.start; idx < bodyEnd; idx++) {
            const row = renderLine(lines[idx], idx);
            if (row) sectionRows.push(row);
        }
        if (!collapsed && bodyEnd < section.end) {
            sectionRows.push(
                <div
                    key="pending"
                    ref={observePending}
                    data-diff-pending={section.key}
                    aria-hidden="true"
                    style={{ height: `${(section.end - bodyEnd) * PENDING_ROW_PX}px` }}
                />
            );
        }
        if (sectionRows.length === 0) continue;
        sectionNodes.push(<div key={`section-${sectionNodes.length}`}>{sectionRows}</div>);
    }

    // On phones, let the whole diff slide horizontally so long lines can be
    // read in full. `max-content` makes every row as wide as the longest
    // line (so add/del backgrounds extend across the full scroll width),
    // while `minWidth: 100%` keeps short diffs filling the viewport. The
    // comment editor and annotation cards are pinned back to the left edge
    // (see their sticky styles) so they stay readable however far it scrolls.
    //
    // A split panel does the same when lines don't wrap. The wrapper is an
    // inline-size container so those pinned cards are sized to the box they
    // scroll in (`cqw`), not to the viewport.
    if (scrollsHorizontally) {
        return (
            <div
                data-testid="diff-scroller"
                style={{
                    overflowX: 'auto',
                    WebkitOverflowScrolling: 'touch',
                    containerType: 'inline-size',
                }}
            >
                <div
                    style={{
                        display: 'flex',
                        flexDirection: 'column',
                        width: 'max-content',
                        minWidth: '100%',
                    }}
                >
                    {sectionNodes}
                </div>
            </div>
        );
    }

    return <>{sectionNodes}</>;
}
