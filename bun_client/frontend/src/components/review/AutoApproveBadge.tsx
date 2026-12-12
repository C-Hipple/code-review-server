import { useEffect, useRef, useState } from 'react';
import {
    autoApproveDisplay,
    checkStatusText,
    checkStatusVariant,
    type AutoApproveBadge as Badge,
    type AutoApproveReport,
} from '../../auto_approve_utils';
import { Button, cn, getStatusTone } from '../../design';

interface AutoApproveBadgeProps {
    badge: Badge;
    /** The feature's full report, once GetAIOutput has it. */
    report: AutoApproveReport | null;
    /** Opens the auto-approve report (the AI output view). */
    onOpenReport: () => void;
    /** Opens the review submit dialog set to Approve. */
    onApprove: () => void;
    /** Asks for a fresh decision, whatever is stored. */
    onRerun: () => void;
    rerunning?: boolean;
}

/**
 * The auto-approve verdict on the review toolbar. It is a suggestion: clicking
 * it shows what the decision read — each check, the review-ease rating, how
 * sure it was — with the way to open its full report, decide again, or go on
 * to approve the PR through the usual submit dialog. Nothing is approved on
 * GitHub until the reviewer submits that.
 */
export default function AutoApproveBadge({
    badge,
    report,
    onOpenReport,
    onApprove,
    onRerun,
    rerunning = false,
}: AutoApproveBadgeProps) {
    const [open, setOpen] = useState(false);
    const rootRef = useRef<HTMLDivElement | null>(null);
    const display = autoApproveDisplay(badge);

    useEffect(() => {
        if (!open) return;
        const onPointer = (e: MouseEvent) => {
            if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
        };
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape') setOpen(false);
        };
        document.addEventListener('mousedown', onPointer);
        document.addEventListener('keydown', onKey);
        return () => {
            document.removeEventListener('mousedown', onPointer);
            document.removeEventListener('keydown', onKey);
        };
    }, [open]);

    if (!display) return null;
    const tone = getStatusTone(display.variant);
    const confidence =
        typeof badge.confidence === 'number' ? Math.round(badge.confidence * 100) : null;
    const act = (fn: () => void) => () => {
        setOpen(false);
        fn();
    };

    return (
        <div ref={rootRef} className="crs-auto-approve">
            <button
                type="button"
                className={cn(
                    'crs-auto-approve-pill',
                    'crs-auto-approve-button',
                    display.stale && 'crs-auto-approve-pill--stale',
                    display.pending && 'crs-auto-approve-pill--pending'
                )}
                style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
                title={display.title}
                aria-haspopup="dialog"
                aria-expanded={open}
                onClick={() => setOpen(o => !o)}
            >
                {display.text}
            </button>
            {open && (
                <div className="crs-auto-approve-popover" role="dialog" aria-label="Auto-approve">
                    <div className="crs-auto-approve-heading">
                        {badge.label || 'No verdict yet'}
                        {confidence !== null && (
                            <span className="crs-auto-approve-muted">
                                {' '}
                                · {confidence}% confident
                            </span>
                        )}
                    </div>
                    {!display.verdict && (
                        <p className="crs-auto-approve-note">{display.title.split('\n')[0]}</p>
                    )}
                    {display.stale && (
                        <p className="crs-auto-approve-note">
                            This verdict is for an older commit or older checks; a new one follows
                            once the checks have run.
                        </p>
                    )}
                    {report?.lowered && (
                        <p className="crs-auto-approve-note">Lowered from yes: {report.lowered}.</p>
                    )}
                    {report?.reason && <p className="crs-auto-approve-note">{report.reason}</p>}
                    {badge.review_ease && (
                        <p className="crs-auto-approve-note">
                            Review ease: <strong>{badge.review_ease}</strong>
                        </p>
                    )}
                    {report && report.checks.length > 0 && (
                        <ul className="crs-auto-approve-checks">
                            {report.checks.map(check => {
                                const checkTone = getStatusTone(checkStatusVariant(check.status));
                                return (
                                    <li key={check.name}>
                                        <span>{check.name}</span>
                                        <span
                                            className="crs-auto-approve-check-status"
                                            style={{ color: checkTone.fg }}
                                        >
                                            {checkStatusText(check.status)}
                                            {check.annotations > 0 &&
                                                ` · ${check.annotations} annotation${check.annotations === 1 ? '' : 's'}`}
                                        </span>
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                    <p className="crs-auto-approve-muted">
                        A suggestion only: nothing is approved on GitHub.
                    </p>
                    <div className="crs-auto-approve-actions">
                        <Button size="sm" variant="secondary" onClick={act(onOpenReport)}>
                            ✦ Open report
                        </Button>
                        <Button
                            size="sm"
                            variant="secondary"
                            onClick={act(onRerun)}
                            loading={rerunning || display.pending}
                        >
                            ↻ Decide again
                        </Button>
                        <Button
                            size="sm"
                            variant={
                                display.verdict === 'yes' && !display.stale
                                    ? 'primary'
                                    : 'secondary'
                            }
                            style={
                                display.verdict === 'yes' && !display.stale
                                    ? { background: 'var(--success)' }
                                    : undefined
                            }
                            onClick={act(onApprove)}
                        >
                            Approve…
                        </Button>
                    </div>
                </div>
            )}
        </div>
    );
}
