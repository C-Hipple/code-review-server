import { Button } from '../../design';
import type { Comment } from './types';

/** The one reply or edit currently being written inside a thread panel. */
export interface ThreadComposerState {
    rootId: string;
    mode: 'reply' | 'edit';
    comment?: Comment;
    body: string;
}

interface ThreadComposerProps {
    mode: 'reply' | 'edit';
    body: string;
    busy: boolean;
    onChange: (body: string) => void;
    onCancel: () => void;
    onSubmit: () => void;
}

/**
 * Shared reply/edit textarea and actions used inside both the comment tray
 * and the PR discussion timeline.
 */
export default function ThreadComposer({
    mode,
    body,
    busy,
    onChange,
    onCancel,
    onSubmit,
}: ThreadComposerProps) {
    const editing = mode === 'edit';
    return (
        <div className="ct-composer" onClick={e => e.stopPropagation()}>
            <textarea
                autoFocus
                aria-label={editing ? 'Edit your comment' : 'Write a reply'}
                placeholder={editing ? 'Edit your comment…' : 'Write a reply…'}
                value={body}
                disabled={busy}
                onChange={e => onChange(e.target.value)}
                onKeyDown={e => {
                    if (e.key === 'Escape') {
                        e.preventDefault();
                        e.stopPropagation();
                        onCancel();
                    } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                        e.preventDefault();
                        onSubmit();
                    }
                }}
            />
            <div className="ct-composer-actions">
                <span className="ct-hint">⌘/Ctrl+Enter to send</span>
                <Button variant="secondary" size="sm" disabled={busy} onClick={onCancel}>
                    Cancel
                </Button>
                <Button size="sm" loading={busy} disabled={!body.trim()} onClick={onSubmit}>
                    {editing ? 'Save' : 'Reply'}
                </Button>
            </div>
        </div>
    );
}
