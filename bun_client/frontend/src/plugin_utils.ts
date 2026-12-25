/**
 * Plugin response contract
 *
 * A plugin's stdout may be plain text, or JSON declaring how its body should be
 * rendered plus line-level annotations on the diff (see docs/plugins.md). The
 * server parses that contract and serves both the raw stdout (`result`) and the
 * parsed `body` / `annotations` alongside it. The helpers here are the client's
 * single interpretation of those fields.
 */

import type { StatusVariant } from './design';

export type PluginBodyType = 'markdown' | 'html';

export interface PluginBody {
    body_type: PluginBodyType;
    body_content: string;
}

export interface PluginAnnotation {
    filename: string;
    line: number;
    severity: string;
    content: string;
}

/**
 * How ready a plugin says the PR is to be approved without a full review,
 * going by what it checks.
 */
export interface PluginAutoApprove {
    /** pass, concerns or block. */
    rating: string;
    /** Why, in markdown; can be empty. */
    notes: string;
}

export interface PluginResult {
    /** Raw captured stdout of the plugin, unchanged. */
    result: string;
    status: string;
    /** Parsed body. Absent when talking to a server predating the contract. */
    body?: PluginBody;
    /** Diff annotations declared by the plugin; absent or empty for plain output. */
    annotations?: PluginAnnotation[];
    /** Absent when the plugin doesn't rate the PR, and unless its run succeeded. */
    auto_approve?: PluginAutoApprove;
}

/**
 * An annotation as it arrives on a reply, tagged with what produced it:
 * `source` is "plugin" (with `plugin` naming it) or "ai" (with `feature`
 * naming the AI feature). Older servers send no source, which means a plugin.
 */
export interface PRAnnotation extends PluginAnnotation {
    plugin: string;
    source?: 'plugin' | 'ai';
    feature?: string;
}

/**
 * Resolve which body to render for a plugin result.
 *
 * A server that speaks the contract always sends a body, and we trust it — an
 * empty body_content with annotations attached is a legitimate response from an
 * annotations-only plugin. Only when the body is missing or carries an
 * unrecognized type do we fall back to rendering the raw stdout as markdown,
 * which is what clients did before the contract existed.
 */
export function resolvePluginBody(plugin: PluginResult): PluginBody {
    const bodyType = (plugin.body?.body_type || '').toLowerCase();
    if (bodyType === 'markdown' || bodyType === 'html') {
        return { body_type: bodyType, body_content: plugin.body?.body_content ?? '' };
    }
    return { body_type: 'markdown', body_content: plugin.result || '' };
}

/**
 * Annotations of a plugin result in display order: grouped by file, then by
 * ascending line number. Annotations that can't be anchored to a line are
 * dropped by the server, so anything here has a filename and a line.
 */
export function sortedAnnotations(plugin: PluginResult): PluginAnnotation[] {
    return [...(plugin.annotations ?? [])].sort(
        (a, b) => a.filename.localeCompare(b.filename) || a.line - b.line
    );
}

/**
 * Badge variant for an annotation's severity. Severity is free-form in the
 * contract, so unrecognized values render as neutral rather than being hidden.
 */
export function annotationSeverityVariant(severity: string): StatusVariant {
    switch (severity.toLowerCase()) {
        case 'error':
        case 'critical':
        case 'high':
            return 'danger';
        case 'warning':
        case 'warn':
        case 'medium':
            return 'warning';
        case 'info':
        case 'note':
        case 'low':
            return 'info';
        default:
            return 'neutral';
    }
}

/** How a plugin's rating of a PR is drawn: its short text, what it says, its tone. */
export interface RatingDisplay {
    text: string;
    meaning: string;
    variant: StatusVariant;
}

/**
 * How to draw a plugin's rating; null when it gave none. The server serves only
 * the three it knows, so another is a newer server's, shown as it is.
 */
export function ratingDisplay(rating = ''): RatingDisplay | null {
    switch (rating) {
        case '':
            return null;
        case 'pass':
            return {
                text: '✓ Pass',
                meaning: 'Nothing this plugin checks stands in the way.',
                variant: 'success',
            };
        case 'concerns':
            return {
                text: '~ Concerns',
                meaning: 'A person should look before this PR is approved.',
                variant: 'warning',
            };
        case 'block':
            return {
                text: '✗ Block',
                meaning: "This PR shouldn't be approved as it stands.",
                variant: 'danger',
            };
        default:
            return { text: rating, meaning: `The plugin says: ${rating}.`, variant: 'neutral' };
    }
}

/**
 * Whether a plugin can be re-run from the UI.
 *
 * Only plugins that have finished executing offer a re-run: a `deferred`
 * plugin has never run (it gets an Execute button instead) and a `pending`
 * one is still in flight. Everything else — success, error, or a status a
 * newer server invents — has a result on screen worth refreshing.
 */
export function canRerunPlugin(plugin: PluginResult): boolean {
    const status = (plugin.status || '').toLowerCase();
    return status !== '' && status !== 'deferred' && status !== 'pending';
}

/** Whether a plugin is still running: its result is yet to land. */
export function isPluginPending(plugin: PluginResult | undefined): boolean {
    return (plugin?.status || '').toLowerCase() === 'pending';
}

/**
 * Stop standing in for a re-run's result after this long without one: the
 * server stops a plugin after five minutes, so a re-run that hasn't landed by
 * then was lost (a server restart) or never started.
 */
export const MAX_RERUN_WAIT_MS = 6 * 60 * 1000;

/**
 * The output to show while re-runs are awaited. A re-run deletes the plugin's
 * stored result before the server gets round to marking it pending, so for a
 * moment the plugin is missing from GetPluginOutput altogether; it reads as
 * pending meanwhile rather than vanishing from the list.
 */
export function withAwaitedReruns(
    outputs: Record<string, PluginResult>,
    awaiting: ReadonlySet<string>
): Record<string, PluginResult> {
    const missing = [...awaiting].filter(name => !(name in outputs));
    if (missing.length === 0) return outputs;
    const merged = { ...outputs };
    for (const name of missing) merged[name] = { result: '', status: 'pending' };
    return merged;
}

/**
 * The re-runs still awaited once `outputs` has arrived. The server deletes a
 * plugin's result before it accepts the re-run, so any result read after that
 * which isn't pending is the re-run's own.
 */
export function rerunsStillAwaited(
    awaiting: ReadonlySet<string>,
    outputs: Record<string, PluginResult>
): Set<string> {
    return new Set(
        [...awaiting].filter(name => !(name in outputs) || isPluginPending(outputs[name]))
    );
}

/** Total number of annotations across every plugin, for summary counts. */
export function totalAnnotationCount(plugins: Record<string, PluginResult>): number {
    return Object.values(plugins).reduce((sum, p) => sum + (p.annotations?.length ?? 0), 0);
}

/**
 * Past this many output lines across every plugin, the plugin output surfaces
 * open with each plugin collapsed, so one long report doesn't bury the rest.
 */
export const COLLAPSE_PLUGINS_OVER_LINES = 300;

/** A text's lines; a trailing newline adds none. */
function lineCount(text: string): number {
    const content = text.replace(/\n+$/, '');
    return content === '' ? 0 : content.split('\n').length;
}

/**
 * Lines a plugin's card shows when expanded: its rating's notes, its body's
 * lines (the source, for an HTML body) and one per annotation.
 */
export function pluginOutputLineCount(plugin: PluginResult): number {
    return (
        lineCount(plugin.auto_approve?.notes ?? '') +
        lineCount(resolvePluginBody(plugin).body_content) +
        (plugin.annotations?.length ?? 0)
    );
}

/** Whether every plugin starts collapsed: their output together is over the limit. */
export function collapsePluginsByDefault(plugins: Record<string, PluginResult>): boolean {
    const total = Object.values(plugins).reduce((sum, p) => sum + pluginOutputLineCount(p), 0);
    return total > COLLAPSE_PLUGINS_OVER_LINES;
}
