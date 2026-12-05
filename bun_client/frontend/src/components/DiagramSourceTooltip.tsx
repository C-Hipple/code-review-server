import { createPortal } from 'react-dom';
import { colors } from '../design';
import {
    sourceCodeLines,
    sourceLocation,
    type DiagramSource,
    type SourceCodeLine,
} from '../diagram_sources';

interface DiagramSourceTooltipProps {
    /** The node's label, as the diagram draws it. */
    label: string;
    sources: DiagramSource[];
    /** Where the node is on screen, which the tooltip is placed beside. */
    anchor: DOMRect;
    /** A click on the node takes the reviewer to its code: say so. */
    jumpable: boolean;
    /** A touch shows the code; touching the node again goes to it. */
    touch?: boolean;
}

/** The widest the tooltip gets, and the gap kept between it, the node and the window's edges. */
const MAX_WIDTH = 600;
const GAP = 8;

function lineBackground(kind: SourceCodeLine['kind']): string {
    switch (kind) {
        case 'add':
            return colors.diffAddBg;
        case 'del':
            return colors.diffDelBg;
        case 'hunk':
            return colors.diffHunkBg;
        default:
            return 'transparent';
    }
}

/**
 * The code a change diagram's node stands for, shown over the diagram while
 * the pointer is on the node (or it has the keyboard's focus): each place in
 * the diff, with its lines drawn as the diff draws them.
 *
 * It is portalled to the body, so neither the canvas's scrolling nor a
 * modal's overflow clips it, and placed below the node, or above it when
 * there is more room there. It never takes the pointer: moving onto it
 * would leave the node.
 */
export default function DiagramSourceTooltip({
    label,
    sources,
    anchor,
    jumpable,
    touch,
}: DiagramSourceTooltipProps) {
    if (typeof document === 'undefined') return null;
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const width = Math.min(MAX_WIDTH, vw - 2 * GAP);
    const below = vh - anchor.bottom;
    const above = anchor.top;
    const placeBelow = below >= above;
    const room = Math.max((placeBelow ? below : above) - 2 * GAP, 120);
    const left = Math.min(Math.max(anchor.left, GAP), vw - width - GAP);

    return createPortal(
        <div
            role="tooltip"
            data-testid="diagram-source-tooltip"
            style={{
                position: 'fixed',
                left: `${left}px`,
                ...(placeBelow
                    ? { top: `${anchor.bottom + GAP}px` }
                    : { bottom: `${vh - anchor.top + GAP}px` }),
                maxWidth: `${width}px`,
                maxHeight: `${room}px`,
                overflow: 'hidden',
                zIndex: 1100,
                pointerEvents: 'none',
                display: 'flex',
                flexDirection: 'column',
                gap: '6px',
                padding: '8px 10px',
                background: 'var(--bg-secondary)',
                border: '1px solid var(--border)',
                borderRadius: '6px',
                boxShadow: '0 8px 24px rgba(0, 0, 0, 0.3)',
                color: 'var(--text-primary)',
                fontSize: '12px',
            }}
        >
            {label && <div style={{ fontWeight: 600 }}>{label}</div>}
            {sources.map(source => (
                <div
                    key={sourceLocation(source)}
                    style={{ display: 'flex', flexDirection: 'column', gap: '4px', minHeight: 0 }}
                >
                    <div
                        data-testid="diagram-source-location"
                        style={{
                            fontFamily: 'var(--font-mono)',
                            color: 'var(--text-secondary)',
                        }}
                    >
                        {sourceLocation(source)}
                    </div>
                    <pre
                        style={{
                            margin: 0,
                            padding: '4px 0',
                            border: '1px solid var(--border)',
                            borderRadius: '4px',
                            background: 'var(--bg-primary)',
                            fontFamily: 'var(--font-mono)',
                            fontSize: '12px',
                            lineHeight: 1.45,
                            // Narrow, as the LSP popover's are: the tooltip has little width.
                            tabSize: 4,
                            overflow: 'hidden',
                        }}
                    >
                        {sourceCodeLines(source).map((line, i) => (
                            <span
                                key={i}
                                style={{
                                    display: 'block',
                                    padding: '0 8px',
                                    whiteSpace: 'pre',
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    background: lineBackground(line.kind),
                                    color:
                                        line.kind === 'hunk'
                                            ? 'var(--text-secondary)'
                                            : 'var(--text-primary)',
                                }}
                            >
                                {line.text || ' '}
                            </span>
                        ))}
                    </pre>
                    {source.truncated && (
                        <div style={{ color: 'var(--text-secondary)', fontStyle: 'italic' }}>
                            … more in the diff
                        </div>
                    )}
                </div>
            ))}
            {jumpable && (
                <div style={{ color: 'var(--text-secondary)' }}>
                    {touch ? 'Tap again' : 'Click'} to go to{' '}
                    {sources.length > 1 ? 'the first' : 'it'} in the diff
                </div>
            )}
        </div>,
        document.body
    );
}
