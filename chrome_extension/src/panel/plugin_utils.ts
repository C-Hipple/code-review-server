// The panel's reading of ListPlugins / GetPluginOutput replies: a plugin
// card's status, its button, the body to render, and annotation order.

import type { PluginAnnotation, PluginBody, PluginConfig, PluginOutput } from '../types';
import type { Tone } from './list_utils';

/** A plugin's status for the PR; `none` when it has no entry (never ran). */
export function pluginStatus(output: PluginOutput | null | undefined): string {
    return output ? (output.status || 'none').toLowerCase() : 'none';
}

export function pluginStatusLabel(status: string): string {
    switch (status) {
        case 'none':
            return 'Not run yet';
        case 'deferred':
            return 'On demand';
        case 'pending':
            return 'Running';
        case 'success':
            return 'Success';
        case 'error':
            return 'Failed';
        default:
            return status;
    }
}

export function pluginStatusTone(status: string): Tone {
    switch (status) {
        case 'pending':
            return 'accent';
        case 'success':
            return 'success';
        case 'error':
            return 'danger';
        default:
            return 'neutral';
    }
}

export interface PluginRunAction {
    label: 'Run' | 'Re-run' | 'Running…';
    disabled: boolean;
}

/**
 * **Run** for a plugin that hasn't run (no entry, or `deferred` — on demand
 * and not asked for yet), **Re-run** for one with a result; both are
 * RerunPlugins for that plugin. Nothing to press while it runs.
 */
export function pluginRunAction(output: PluginOutput | null | undefined): PluginRunAction {
    const status = pluginStatus(output);
    if (status === 'pending') return { label: 'Running…', disabled: true };
    if (status === 'none' || status === 'deferred') return { label: 'Run', disabled: false };
    return { label: 'Re-run', disabled: false };
}

/**
 * The plugins Re-run all reruns: the ones that run automatically. They are
 * named rather than left to RerunPlugins' default, which also clears the
 * on-demand plugins' results, so an expensive on-demand run someone asked for
 * keeps its result.
 */
export function automaticPluginNames(plugins: readonly PluginConfig[]): string[] {
    return plugins.filter(p => !p.OnlyOnDemand).map(p => p.Name);
}

export function isPluginPending(output: PluginOutput | null | undefined): boolean {
    return pluginStatus(output) === 'pending';
}

/** What a plugin reads as from the moment its rerun is accepted. */
export const PENDING_PLUGIN: PluginOutput = {
    result: '',
    status: 'pending',
    body: { body_type: 'markdown', body_content: '' },
    annotations: null,
};

/**
 * The output to show while reruns are awaited. A rerun deletes the plugin's
 * stored result before the server gets round to marking it pending, so for a
 * moment the plugin is missing from GetPluginOutput altogether; it reads as
 * pending meanwhile rather than as never run.
 */
export function withAwaitedReruns(
    outputs: Record<string, PluginOutput>,
    awaiting: ReadonlySet<string>
): Record<string, PluginOutput> {
    const missing = [...awaiting].filter(name => !(name in outputs));
    if (missing.length === 0) return outputs;
    const merged = { ...outputs };
    for (const name of missing) merged[name] = PENDING_PLUGIN;
    return merged;
}

/**
 * The reruns still awaited once `outputs` has arrived. The server deletes a
 * plugin's result before it accepts the rerun, so any result read after that
 * which isn't pending is the rerun's own.
 */
export function rerunsStillAwaited(
    awaiting: ReadonlySet<string>,
    outputs: Record<string, PluginOutput>
): Set<string> {
    return new Set(
        [...awaiting].filter(name => !(name in outputs) || isPluginPending(outputs[name]))
    );
}

/**
 * The body to render: the parsed body when it has a known type, else the raw
 * stdout as markdown (what a plugin printing plain text produces).
 */
export function resolvePluginBody(output: PluginOutput | null | undefined): PluginBody {
    const type = (output?.body?.body_type || '').toLowerCase();
    if (type === 'markdown' || type === 'html') {
        return { body_type: type, body_content: output?.body?.body_content ?? '' };
    }
    return { body_type: 'markdown', body_content: output?.result ?? '' };
}

/** Annotations by file, then line. */
export function sortAnnotations<T extends PluginAnnotation>(annotations: readonly T[] | null): T[] {
    return [...(annotations ?? [])].sort(
        (a, b) => a.filename.localeCompare(b.filename) || a.line - b.line
    );
}

/** How a plugin's rating of a PR reads on its card. */
export interface RatingDisplay {
    label: string;
    meaning: string;
    tone: Tone;
}

/**
 * How to show a plugin's rating; null when it gave none. The server serves only
 * the three it knows, so another is a newer server's, shown as it is.
 */
export function ratingDisplay(rating = ''): RatingDisplay | null {
    switch (rating) {
        case '':
            return null;
        case 'pass':
            return {
                label: 'Pass',
                meaning: 'Nothing this plugin checks stands in the way.',
                tone: 'success',
            };
        case 'concerns':
            return {
                label: 'Concerns',
                meaning: 'A person should look before this PR is approved.',
                tone: 'attention',
            };
        case 'block':
            return {
                label: 'Block',
                meaning: "This PR shouldn't be approved as it stands.",
                tone: 'danger',
            };
        default:
            return { label: rating, meaning: `The plugin says: ${rating}.`, tone: 'neutral' };
    }
}

/** Severity is free-form; unknown values read as neutral. */
export function severityTone(severity: string): Tone {
    switch (severity.toLowerCase()) {
        case 'error':
        case 'critical':
        case 'high':
            return 'danger';
        case 'warning':
        case 'warn':
        case 'medium':
            return 'attention';
        case 'info':
        case 'note':
        case 'low':
            return 'accent';
        default:
            return 'neutral';
    }
}
