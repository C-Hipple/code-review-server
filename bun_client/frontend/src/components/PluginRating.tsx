import { getStatusTone } from '../design';
import { ratingDisplay, type PluginAutoApprove } from '../plugin_utils';
import PluginBodyView from './PluginBodyView';

/** A plugin's rating of how ready the PR is to be approved, for its card's header. */
export function PluginRatingPill({ autoApprove }: { autoApprove?: PluginAutoApprove }) {
    const display = ratingDisplay(autoApprove?.rating);
    if (!display) return null;
    const tone = getStatusTone(display.variant);
    return (
        <span
            className="crs-plugin-rating"
            style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
            title={`Ready to approve without a full review? ${display.meaning}`}
        >
            {display.text}
        </span>
    );
}

/** Why the plugin rated the PR as it did, above its output. */
export function PluginRatingNotes({ autoApprove }: { autoApprove?: PluginAutoApprove }) {
    const display = ratingDisplay(autoApprove?.rating);
    if (!display || !autoApprove?.notes) return null;
    return (
        <div
            className="crs-plugin-rating-notes markdown-content"
            style={{ borderLeftColor: getStatusTone(display.variant).fg }}
        >
            <PluginBodyView body={{ body_type: 'markdown', body_content: autoApprove.notes }} />
        </div>
    );
}
