import {
    useCallback,
    useEffect,
    useLayoutEffect,
    useRef,
    useState,
    type CSSProperties,
} from 'react';
import { Button } from '../design';
import {
    diagramNodeId,
    sourceLocation,
    type DiagramSource,
    type DiagramSources,
} from '../diagram_sources';
import { copyPng, diagramPng, downloadBlob, type LegendItem } from '../mermaid_image';
import {
    appThemeIsDark,
    fitScale,
    renderMermaid,
    stepZoom,
    svgSize,
    wheelZoom,
    type Size,
} from '../mermaid_utils';
import DiagramSourceTooltip from './DiagramSourceTooltip';

interface MermaidDiagramProps {
    /** The diagram's raw Mermaid source. */
    source: string;
    /** Show what the added / changed / removed colors mean (a change diagram's flowchart). */
    legend?: boolean;
    /** Grow to fill the parent, a flex column, rather than taking a fixed height. */
    fill?: boolean;
    /** The name Download image saves the diagram as, without the extension. */
    imageName?: string;
    /**
     * Where each node's code is, by node ID (a change diagram's): a node with
     * any shows its code while the pointer is on it.
     */
    sources?: DiagramSources;
    /** Takes the reviewer to a node's code in the diff when the node is clicked. */
    onJumpToSource?: (source: DiagramSource) => void;
}

/** A drawing of `source`: its SVG, or why mermaid couldn't draw it. */
type Drawing =
    | { source: string; svg: string; size: Size | null; error?: undefined }
    | { source: string; error: string };

/** Space kept around the diagram inside the canvas. */
const CANVAS_PADDING = 16;

/** How far a press may move and still be a click on a node rather than a drag. */
const CLICK_SLOP = 5;

/**
 * Where a wheel zoom was aimed: the point of the diagram under the pointer,
 * as a fraction of the drawing's width and height, and where on screen the
 * pointer was, which the point is kept under once the new scale is drawn.
 */
interface ZoomAnchor {
    fx: number;
    fy: number;
    x: number;
    y: number;
}

/** The node whose code the tooltip shows, and where it is on screen. */
interface ShownNode {
    id: string;
    label: string;
    rect: DOMRect;
    /** Shown by a touch, which a second touch on the node follows to the code. */
    touch?: boolean;
}

/**
 * Marks the drawn nodes and subgraphs that have sources: they carry their
 * node ID in data-crs-node, take the keyboard's focus, and are named for
 * what they are and where their code is. A mark from an earlier set of
 * sources comes off.
 */
function markSourceNodes(svg: SVGSVGElement, sources: DiagramSources, jumpable: boolean) {
    for (const el of svg.querySelectorAll<SVGGElement>('g.node, g.cluster')) {
        const kind = el.classList.contains('cluster') ? 'cluster' : 'node';
        const id = diagramNodeId(el.id, svg.id, kind);
        const list = id ? sources[id] : undefined;
        if (!id || !list?.length) {
            if (el.hasAttribute('data-crs-node')) {
                el.removeAttribute('data-crs-node');
                el.removeAttribute('tabindex');
                el.removeAttribute('role');
                el.removeAttribute('aria-label');
                el.classList.remove('mermaid-node-linked', 'mermaid-node-jump');
            }
            continue;
        }
        const label = nodeLabel(el);
        el.setAttribute('data-crs-node', id);
        el.setAttribute('tabindex', '0');
        el.setAttribute('role', jumpable ? 'button' : 'group');
        el.setAttribute(
            'aria-label',
            `${label ? `${label}: ` : ''}${list.map(sourceLocation).join(', ')}`
        );
        el.classList.add('mermaid-node-linked');
        el.classList.toggle('mermaid-node-jump', jumpable);
    }
}

/** A drawn node's label, as it reads. */
function nodeLabel(el: Element): string {
    return (el.textContent ?? '').replace(/\s+/g, ' ').trim();
}

/** The marked node an event happened on, if any. */
function linkedNodeAt(target: EventTarget | null): SVGGElement | null {
    if (!(target instanceof Element)) return null;
    return target.closest<SVGGElement>('[data-crs-node]');
}

// Mirrors the classes the server defines for a change diagram
// (changeClasses in ai/change_diagram.go).
const LEGEND: LegendItem[] = [
    { label: 'Added', fill: '#dcfce7', stroke: '#16a34a', dashed: false },
    { label: 'Changed', fill: '#fef3c7', stroke: '#d97706', dashed: false },
    { label: 'Removed', fill: '#fee2e2', stroke: '#dc2626', dashed: true },
];

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e));

const alertStyle: CSSProperties = {
    padding: '10px 12px',
    borderRadius: '6px',
    fontSize: '13px',
    background: 'var(--bg-warning-dim)',
    border: '1px solid var(--border-warning-dim)',
    whiteSpace: 'pre-wrap',
};

/**
 * A Mermaid diagram, drawn with the mermaid library (see mermaid_utils).
 *
 * It opens fitted to its canvas; the zoom buttons and the mouse wheel (or a
 * trackpad pinch, around the pointer) scale it from there, and dragging pans
 * it once it outgrows the canvas. The raw source is one click
 * away, and shown outright when mermaid can't parse it. Once drawn, the
 * diagram can be copied or downloaded as a PNG to share (see mermaid_image).
 */
export default function MermaidDiagram({
    source,
    legend,
    fill,
    imageName = 'diagram',
    sources,
    onJumpToSource,
}: MermaidDiagramProps) {
    const dark = useAppThemeIsDark();
    const [drawing, setDrawing] = useState<Drawing | null>(null);
    // Null fits the diagram to the canvas.
    const [zoom, setZoom] = useState<number | null>(null);
    const [showSource, setShowSource] = useState(false);
    const [box, setBox] = useState<Size | null>(null);
    // What was just copied, which its button says for a moment.
    const [copied, setCopied] = useState<'source' | 'image' | null>(null);
    const [copyingImage, setCopyingImage] = useState(false);
    const [savingImage, setSavingImage] = useState(false);
    // Why the last image couldn't be made, for the source it was made of.
    const [imageError, setImageError] = useState<{ source: string; message: string } | null>(null);
    const drag = useRef<{ x: number; y: number; left: number; top: number } | null>(null);
    // The element the SVG is drawn into, once it is on screen.
    const [drawnEl, setDrawnEl] = useState<HTMLDivElement | null>(null);
    const [shown, setShown] = useState<ShownNode | null>(null);
    // A press on a marked node: a click unless it moves into a drag.
    const press = useRef<{ x: number; y: number; node: string } | null>(null);
    const jumpable = !!onJumpToSource;
    // The scale the wheel zooms from: the one drawn, or the one a wheel
    // event asked for that hasn't been drawn yet.
    const scaleRef = useRef(1);
    const drawnRef = useRef<HTMLDivElement | null>(null);
    drawnRef.current = drawnEl;
    const zoomAnchor = useRef<ZoomAnchor | null>(null);

    useEffect(() => {
        let cancelled = false;
        renderMermaid(source, dark).then(
            svg => {
                if (!cancelled) setDrawing({ source, svg, size: svgSize(svg) });
            },
            e => {
                if (!cancelled) setDrawing({ source, error: errorText(e) });
            }
        );
        return () => {
            cancelled = true;
        };
    }, [source, dark]);

    // Tracks the canvas's inner size, which "fit" scales the diagram to.
    const measureRef = useCallback((el: HTMLDivElement | null) => {
        if (!el || typeof ResizeObserver === 'undefined') return;
        const measure = () =>
            setBox({
                width: Math.max(el.clientWidth - 2 * CANVAS_PADDING, 1),
                height: Math.max(el.clientHeight - 2 * CANVAS_PADDING, 1),
            });
        measure();
        const observer = new ResizeObserver(measure);
        observer.observe(el);
        return () => observer.disconnect();
    }, []);

    // The wheel zooms rather than scrolls (drag pans), keeping the point under
    // the pointer where it is. Listened for natively: React's wheel handlers
    // are passive, so they can't stop the page scrolling.
    const wheelRef = useCallback((el: HTMLDivElement | null) => {
        if (!el) return;
        const onWheel = (e: WheelEvent) => {
            if (e.deltaY === 0) return;
            e.preventDefault();
            const from = scaleRef.current;
            const to = wheelZoom(from, e.deltaY, e.deltaMode);
            if (to === from) return;
            const rect = drawnRef.current?.getBoundingClientRect();
            if (rect && rect.width > 0 && rect.height > 0) {
                zoomAnchor.current = {
                    fx: Math.min(Math.max((e.clientX - rect.left) / rect.width, 0), 1),
                    fy: Math.min(Math.max((e.clientY - rect.top) / rect.height, 0), 1),
                    x: e.clientX,
                    y: e.clientY,
                };
            }
            scaleRef.current = to;
            setZoom(to);
        };
        el.addEventListener('wheel', onWheel, { passive: false });
        return () => el.removeEventListener('wheel', onWheel);
    }, []);

    const canvasRef = useCallback(
        (el: HTMLDivElement | null) => {
            const unmeasure = measureRef(el);
            const unwheel = wheelRef(el);
            return () => {
                unmeasure?.();
                unwheel?.();
            };
        },
        [measureRef, wheelRef]
    );

    // A theme change redraws the same source; the old drawing stays until then.
    const current = drawing?.source === source ? drawing : null;
    const svg = current && current.error === undefined ? current : null;
    const error = current?.error;
    const scale = zoom ?? (svg?.size && box ? fitScale(svg.size, box) : 1);
    scaleRef.current = scale;

    // Once a wheel zoom is drawn, scroll its point back under the pointer.
    useLayoutEffect(() => {
        const anchor = zoomAnchor.current;
        zoomAnchor.current = null;
        const canvas = drawnEl?.parentElement;
        if (!anchor || !drawnEl || !canvas) return;
        const rect = drawnEl.getBoundingClientRect();
        canvas.scrollLeft += rect.left + anchor.fx * rect.width - anchor.x;
        canvas.scrollTop += rect.top + anchor.fy * rect.height - anchor.y;
    }, [scale, drawnEl]);

    // The SVG is written here, once per drawing, rather than with
    // dangerouslySetInnerHTML: React 19 writes that again whenever its object
    // is new, which would replace the drawing (and its nodes' marks) on each
    // re-render of the page around it — every heartbeat.
    const drawnSvg = svg && !showSource ? svg.svg : null;
    useLayoutEffect(() => {
        if (drawnEl && drawnSvg !== null) drawnEl.innerHTML = drawnSvg;
    }, [drawnEl, drawnSvg]);

    // Then the nodes with sources are marked.
    useLayoutEffect(() => {
        const root = drawnEl?.querySelector('svg');
        if (!root || !drawnSvg) return;
        markSourceNodes(root, sources ?? {}, jumpable);
    }, [drawnEl, drawnSvg, sources, jumpable]);

    // A node moves under a tooltip that stays put: hide it as the drawing,
    // its zoom or what it shows changes.
    useEffect(() => setShown(null), [drawnSvg, scale, sources]);

    const show = (el: SVGGElement, touch?: boolean) => {
        const id = el.getAttribute('data-crs-node');
        if (!id || !sources?.[id]) return;
        const label = nodeLabel(el);
        const rect = el.getBoundingClientRect();
        // A tap focuses the node after its pointerup has shown the code, and
        // the focus shows it again: keep the tap's mark, or the next tap would
        // only show the code again rather than go to it.
        setShown(prev => ({ id, label, rect, touch: touch || (prev?.id === id && prev.touch) }));
    };

    const jumpTo = (id: string) => {
        const first = sources?.[id]?.[0];
        if (!first || !onJumpToSource) return;
        setShown(null);
        onJumpToSource(first);
    };

    const flashCopied = (what: 'source' | 'image') => {
        setCopied(what);
        setTimeout(() => setCopied(c => (c === what ? null : c)), 2000);
    };

    const copy = () => {
        navigator.clipboard?.writeText(source).then(() => flashCopied('source'));
    };

    const png = useDiagramPng(svg, dark, legend ? LEGEND : []);
    const failedImage = (message: string) => setImageError({ source, message });

    const copyImage = () => {
        if (!png) return;
        setImageError(null);
        setCopyingImage(true);
        copyPng(png)
            .then(() => flashCopied('image'))
            .catch(e => failedImage(`Could not copy the image: ${errorText(e)}`))
            .finally(() => setCopyingImage(false));
    };

    const downloadImage = () => {
        if (!png) return;
        setImageError(null);
        setSavingImage(true);
        Promise.resolve(png())
            .then(blob => downloadBlob(blob, `${imageName}.png`))
            .catch(e => failedImage(`Could not save the image: ${errorText(e)}`))
            .finally(() => setSavingImage(false));
    };

    const canvasStyle: CSSProperties = {
        ...(fill ? { flex: 1, minHeight: 0 } : { height: '60vh', minHeight: '320px' }),
        overflow: 'auto',
        display: 'flex',
        padding: `${CANVAS_PADDING}px`,
        background: 'var(--bg-primary)',
        border: '1px solid var(--border)',
        borderRadius: '6px',
        cursor: 'grab',
        userSelect: 'none',
        touchAction: 'pinch-zoom',
    };

    let content;
    if (showSource || error) {
        content = (
            <pre
                data-testid="mermaid-source"
                style={{
                    ...(fill ? { flex: 1, minHeight: 0 } : { maxHeight: '60vh' }),
                    margin: 0,
                    overflow: 'auto',
                    padding: '12px',
                    fontSize: '12px',
                    background: 'var(--bg-primary)',
                    border: '1px solid var(--border)',
                    borderRadius: '6px',
                }}
            >
                {source}
            </pre>
        );
    } else if (svg) {
        content = (
            <div
                ref={canvasRef}
                className="mermaid-canvas"
                style={canvasStyle}
                onPointerDown={e => {
                    if (e.button !== 0) return;
                    const el = e.currentTarget;
                    drag.current = {
                        x: e.clientX,
                        y: e.clientY,
                        left: el.scrollLeft,
                        top: el.scrollTop,
                    };
                    const node = linkedNodeAt(e.target)?.getAttribute('data-crs-node');
                    press.current = node ? { x: e.clientX, y: e.clientY, node } : null;
                    el.setPointerCapture(e.pointerId);
                }}
                onPointerMove={e => {
                    const d = drag.current;
                    if (!d) {
                        // Hovering: show the code of the node under the pointer.
                        if (e.pointerType !== 'mouse') return;
                        const node = linkedNodeAt(e.target);
                        const id = node?.getAttribute('data-crs-node');
                        if (!node) {
                            if (shown) setShown(null);
                        } else if (id !== shown?.id) {
                            show(node);
                        }
                        return;
                    }
                    const p = press.current;
                    if (p && Math.hypot(e.clientX - p.x, e.clientY - p.y) > CLICK_SLOP) {
                        press.current = null;
                    }
                    if (!press.current && shown) setShown(null);
                    e.currentTarget.scrollLeft = d.left - (e.clientX - d.x);
                    e.currentTarget.scrollTop = d.top - (e.clientY - d.y);
                }}
                onPointerUp={e => {
                    drag.current = null;
                    const p = press.current;
                    press.current = null;
                    if (!p) return;
                    // A mouse goes straight to the code. A touch has no
                    // hover, so its first tap on a node shows the code and
                    // a second goes to it.
                    if (e.pointerType !== 'mouse' && !(shown?.touch && shown.id === p.node)) {
                        const node = drawnEl?.querySelector<SVGGElement>(
                            `[data-crs-node="${CSS.escape(p.node)}"]`
                        );
                        if (node) show(node, true);
                        return;
                    }
                    jumpTo(p.node);
                }}
                onPointerCancel={() => {
                    drag.current = null;
                    press.current = null;
                }}
                onPointerLeave={e => {
                    if (e.pointerType === 'mouse' && !drag.current) setShown(null);
                }}
                onScroll={() => {
                    if (shown && !shown.touch) setShown(null);
                }}
                onFocus={e => {
                    const node = linkedNodeAt(e.target);
                    if (node && node === (e.target as Element)) show(node);
                }}
                onBlur={e => {
                    if (linkedNodeAt(e.target)) setShown(null);
                }}
                onKeyDown={e => {
                    const node = linkedNodeAt(e.target);
                    if (!node || node !== e.target) return;
                    if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        jumpTo(node.getAttribute('data-crs-node')!);
                    } else if (e.key === 'Escape' && shown) {
                        // Hide the code, but leave Escape to close a modal
                        // once nothing is shown.
                        e.stopPropagation();
                        setShown(null);
                    }
                }}
            >
                {/* Auto margins center a diagram smaller than the canvas and
                    collapse for a larger one, so all of it can be scrolled to. */}
                <div
                    ref={setDrawnEl}
                    className={svg.size ? 'mermaid-sized' : undefined}
                    style={{
                        margin: 'auto',
                        flex: 'none',
                        ...(svg.size && {
                            width: `${svg.size.width * scale}px`,
                            height: `${svg.size.height * scale}px`,
                        }),
                    }}
                />
            </div>
        );
    } else {
        content = (
            <div
                style={{
                    ...(fill ? { flex: 1 } : { minHeight: '120px' }),
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'center',
                    color: 'var(--text-secondary)',
                    fontStyle: 'italic',
                }}
            >
                Drawing the diagram…
            </div>
        );
    }

    return (
        <div
            data-testid="mermaid-diagram"
            style={{
                display: 'flex',
                flexDirection: 'column',
                gap: '8px',
                ...(fill && { flex: 1, minHeight: 0 }),
            }}
        >
            <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: '6px' }}>
                {svg && !showSource && (
                    <>
                        <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => setZoom(stepZoom(scale, -1))}
                            title="Zoom out"
                            aria-label="Zoom out"
                        >
                            −
                        </Button>
                        <Button
                            size="sm"
                            variant={zoom === null ? 'primary' : 'secondary'}
                            onClick={() => setZoom(null)}
                            title="Fit the diagram to the window"
                        >
                            Fit
                        </Button>
                        <Button
                            size="sm"
                            variant="secondary"
                            onClick={() => setZoom(stepZoom(scale, 1))}
                            title="Zoom in"
                            aria-label="Zoom in"
                        >
                            +
                        </Button>
                        <Button
                            size="sm"
                            variant={zoom === 1 ? 'primary' : 'secondary'}
                            onClick={() => setZoom(1)}
                            title="Draw the diagram at its natural size"
                        >
                            1:1
                        </Button>
                        <span
                            data-testid="mermaid-zoom"
                            style={{
                                fontSize: '12px',
                                color: 'var(--text-secondary)',
                                minWidth: '40px',
                            }}
                        >
                            {Math.round(scale * 100)}%
                        </span>
                    </>
                )}
                {legend && <Legend />}
                <span style={{ flex: 1 }} />
                {!error && (
                    <Button size="sm" variant="secondary" onClick={() => setShowSource(s => !s)}>
                        {showSource ? 'Diagram' : 'Source'}
                    </Button>
                )}
                <Button size="sm" variant="secondary" onClick={copy}>
                    {copied === 'source' ? '✓ Copied' : 'Copy source'}
                </Button>
                {png && (
                    <>
                        <Button
                            size="sm"
                            variant="secondary"
                            onClick={copyImage}
                            loading={copyingImage}
                            title="Copy the diagram to the clipboard as a PNG image"
                        >
                            {copied === 'image' ? '✓ Copied' : 'Copy image'}
                        </Button>
                        <Button
                            size="sm"
                            variant="secondary"
                            onClick={downloadImage}
                            loading={savingImage}
                            title={`Save the diagram as ${imageName}.png`}
                        >
                            Download image
                        </Button>
                    </>
                )}
            </div>
            {imageError?.source === source && (
                <div role="alert" style={alertStyle}>
                    {imageError.message}
                </div>
            )}
            {error && (
                <div role="alert" style={alertStyle}>
                    Mermaid could not draw this diagram, so here is its source. {error}
                </div>
            )}
            {content}
            {shown && sources?.[shown.id] && (
                <DiagramSourceTooltip
                    label={shown.label}
                    sources={sources[shown.id]}
                    anchor={shown.rect}
                    jumpable={jumpable}
                    touch={shown.touch}
                />
            )}
        </div>
    );
}

function Legend() {
    return (
        <div
            style={{
                display: 'flex',
                gap: '10px',
                marginLeft: '8px',
                fontSize: '12px',
                color: 'var(--text-secondary)',
            }}
        >
            {LEGEND.map(item => (
                <span
                    key={item.label}
                    style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                >
                    <span
                        aria-hidden="true"
                        style={{
                            width: '12px',
                            height: '12px',
                            borderRadius: '3px',
                            background: item.fill,
                            border: `1.5px ${item.dashed ? 'dashed' : 'solid'} ${item.stroke}`,
                        }}
                    />
                    {item.label}
                </span>
            ))}
        </div>
    );
}

interface KeptPng {
    of: object;
    png: Promise<Blob>;
    made?: Blob;
}

/**
 * The PNG of a drawing, for Copy image and Download image: made in the
 * background once the diagram is drawn, so a click rarely waits for it and
 * the clipboard gets an image rather than the promise of one, and kept for
 * both buttons. Returns a function giving the PNG once it's made, or until
 * then the promise of it; null until the diagram is drawn at a known size. A
 * failed attempt is forgotten, so the next call tries again.
 */
function useDiagramPng(
    drawing: { source: string; svg: string; size: Size | null } | null,
    dark: boolean,
    legend: readonly LegendItem[]
): (() => Blob | Promise<Blob>) | null {
    const kept = useRef<KeptPng | null>(null);
    const size = drawing?.size;
    const png =
        drawing && size
            ? () => {
                  let entry = kept.current;
                  if (entry?.of !== drawing) {
                      const made: KeptPng = {
                          of: drawing,
                          png: diagramPng(
                              { source: drawing.source, svg: drawing.svg, size, dark },
                              legend
                          ),
                      };
                      made.png.then(
                          blob => (made.made = blob),
                          () => {
                              if (kept.current === made) kept.current = null;
                          }
                      );
                      kept.current = entry = made;
                  }
                  return entry.made ?? entry.png;
              }
            : null;

    useEffect(() => {
        if (!png) return;
        return whenIdle(png);
    }, [drawing]);

    return png;
}

/** Runs `run` once the browser is idle (soon, where it can't tell); returns what cancels it. */
function whenIdle(run: () => void): () => void {
    if (typeof requestIdleCallback === 'function') {
        const id = requestIdleCallback(() => run(), { timeout: 2000 });
        return () => cancelIdleCallback(id);
    }
    const id = setTimeout(run, 200);
    return () => clearTimeout(id);
}

/** Whether the app's theme is dark, kept current as the theme changes. */
function useAppThemeIsDark(): boolean {
    const [dark, setDark] = useState(appThemeIsDark);
    useEffect(() => {
        const observer = new MutationObserver(() => setDark(appThemeIsDark()));
        observer.observe(document.documentElement, {
            attributes: true,
            attributeFilter: ['data-theme'],
        });
        return () => observer.disconnect();
    }, []);
    return dark;
}
