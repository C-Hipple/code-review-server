import type { PullRef } from '../github_url';
import type { RpcError } from '../rpc';
import type { PluginConfig, PluginOutput } from '../types';
import { bodyPreview } from './ai_utils';
import { Annotations } from './Annotations';
import { Button } from './Button';
import { PlayIcon, RefreshIcon } from './icons';
import { Markdown } from './Markdown';
import { OutputBody } from './OutputBody';
import {
    pluginRunAction,
    pluginStatus,
    pluginStatusLabel,
    pluginStatusTone,
    ratingDisplay,
    resolvePluginBody,
} from './plugin_utils';
import { Pill, StatusChip } from './StatusChip';
import { CardNotice, ToolCard } from './ToolCard';

export interface PluginCardProps {
    pr: PullRef;
    plugin: PluginConfig;
    output: PluginOutput | undefined;
    outputLoading?: boolean;
    busy?: boolean;
    error?: RpcError | null;
    /** A chip on the GitHub page asked for this card; bring it into view. */
    focused?: boolean;
    onRun: (name: string) => void;
    defaultExpanded?: boolean;
}

/** One configured plugin's output for the PR, with Run / Re-run. */
export function PluginCard({
    pr,
    plugin,
    output,
    outputLoading = false,
    busy = false,
    error,
    focused = false,
    onRun,
    defaultExpanded,
}: PluginCardProps) {
    const status = pluginStatus(output);
    const action = pluginRunAction(output);
    const body = resolvePluginBody(output);
    const annotationCount = output?.annotations?.length ?? 0;
    const rating = ratingDisplay(output?.auto_approve?.rating);
    const notes = output?.auto_approve?.notes ?? '';
    const hasOutput =
        status !== 'none' &&
        status !== 'deferred' &&
        (!!body.body_content.trim() || annotationCount > 0 || !!notes);

    let summary = '';
    if (status === 'deferred') summary = 'Runs on demand: press Run to run it for this PR.';
    else if (status === 'none') summary = "Hasn't run for this PR yet.";
    else if (notes) summary = bodyPreview(notes);
    else if (hasOutput && body.body_type !== 'html') summary = bodyPreview(body.body_content);

    return (
        <ToolCard
            storageKey={`plugin:${plugin.Name}`}
            title={plugin.Name}
            titleHint={plugin.Command}
            focused={focused}
            chips={
                outputLoading ? (
                    <StatusChip tone="neutral" label="Loading" spinning />
                ) : (
                    <>
                        <StatusChip
                            tone={pluginStatusTone(status)}
                            label={pluginStatusLabel(status)}
                            spinning={status === 'pending'}
                        />
                        {rating && (
                            <Pill
                                tone={rating.tone}
                                title={`Ready to approve without a full review? ${rating.meaning}`}
                            >
                                {rating.label}
                            </Pill>
                        )}
                        {annotationCount > 0 && (
                            <Pill>
                                {annotationCount}{' '}
                                {annotationCount === 1 ? 'annotation' : 'annotations'}
                            </Pill>
                        )}
                    </>
                )
            }
            actions={
                <Button
                    size="sm"
                    variant={action.label === 'Run' ? 'primary' : 'default'}
                    icon={action.label === 'Re-run' ? <RefreshIcon /> : <PlayIcon />}
                    busy={busy || action.disabled}
                    disabled={outputLoading}
                    onClick={() => onRun(plugin.Name)}
                    aria-label={`${action.label.replace('…', '')} ${plugin.Name}`}
                >
                    {action.label}
                </Button>
            }
            summary={summary || undefined}
            notice={
                error ? (
                    <CardNotice tone="danger">Couldn&apos;t run it: {error.message}</CardNotice>
                ) : null
            }
            expandable={hasOutput}
            defaultExpanded={defaultExpanded}
        >
            {rating && notes && (
                <div className={`rating-notes rating-notes-${rating.tone}`}>
                    <Markdown>{notes}</Markdown>
                </div>
            )}
            {/* An annotations-only plugin has an empty body by design. */}
            {(body.body_content.trim() || annotationCount === 0) && <OutputBody body={body} />}
            {output && <Annotations pr={pr} annotations={output.annotations} />}
        </ToolCard>
    );
}
