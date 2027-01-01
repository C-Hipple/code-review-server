import { useEffect, useLayoutEffect, useRef } from 'react';
import {
    autoApproveDisplay,
    checkResult,
    checksNotRun,
    checksOnDemand,
    type AutoApproveBadge as Badge,
    type AutoApproveReport,
} from '../../auto_approve_utils';
import type { AutoRunRequest } from '../../config_utils';
import { Button, cn, getStatusTone } from '../../design';
import PluginBodyView from '../PluginBodyView';

interface AutoApproveBadgeProps {
    badge: Badge;
    /**
     * Whether its details are open. The review holds this, as it draws the
     * badge in its toolbar and in its sidebar: the details go with it from
     * one to the other as the page scrolls.
     */
    open: boolean;
    onOpenChange: (open: boolean) => void;
    /** The feature's full report, once GetAIOutput has it. */
    report: AutoApproveReport | null;
    /** Opens the auto-approve report (the AI output view). */
    onOpenReport: () => void;
    /** Opens the review submit dialog set to Approve. */
    onApprove: () => void;
    /** Asks for a fresh decision, whatever is stored. */
    onRerun: () => void;
    rerunning?: boolean;
    /** Runs these of the section's checks on this PR. */
    onRunChecks: (plugins: string[]) => void;
    /** Whether a plugin asked for is on its way to running on this PR. */
    isRunning: (plugin: string) => boolean;
    /** Opens the config editor with plugins ticked to auto-run, to save there. */
    onAutoRun?: (request: AutoRunRequest) => void;
}

/**
 * The auto-approve verdict on the review toolbar. It is a suggestion: clicking
 * it shows what the decision read — each check with how it rated the PR, the
 * review-ease rating, how sure it was — with the way to open its full report,
 * decide again, or go on to approve the PR through the usual submit dialog.
 * Nothing is approved on GitHub until the reviewer submits that.
 *
 * Without a verdict it says why. Auto-approve runs none of the section's
 * checks itself, so for one that hasn't run on the PR it offers to run it, and
 * to set it to auto-run in the section when nothing else will.
 */
export default function AutoApproveBadge({
    badge,
    open,
    onOpenChange,
    report,
    onOpenReport,
    onApprove,
    onRerun,
    rerunning = false,
    onRunChecks,
    isRunning,
    onAutoRun,
}: AutoApproveBadgeProps) {
    const detailsRef = useRef<HTMLDivElement | null>(null);
    // The details were opened from this copy of the badge.
    const openedHere = useRef(false);
    const display = autoApproveDisplay(badge);

    useEffect(() => {
        if (!open) return;
        const onPointer = (e: MouseEvent) => {
            const inside = e.target instanceof Element && e.target.closest('.crs-auto-approve');
            if (!inside) onOpenChange(false);
        };
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape') onOpenChange(false);
        };
        document.addEventListener('mousedown', onPointer);
        document.addEventListener('keydown', onKey);
        return () => {
            document.removeEventListener('mousedown', onPointer);
            document.removeEventListener('keydown', onKey);
        };
    }, [open]);

    // The details open to the right of the badge's left edge; on a narrow
    // window they move left as far as it takes to fit. Opened low in the
    // window, they are scrolled up into it: their buttons are at the bottom.
    useLayoutEffect(() => {
        const details = detailsRef.current;
        if (!open || !details) return;
        const room = document.documentElement.clientWidth - 8;
        const over = details.getBoundingClientRect().right - room;
        if (over > 0) details.style.left = `${-over}px`;
        if (openedHere.current) details.scrollIntoView({ block: 'nearest' });
    }, [open]);

    if (!display) return null;
    const tone = getStatusTone(display.variant);
    const { waiting } = badge;
    // With no verdict on this commit, an older one's details would read as
    // this one's: they stay in the report.
    const shown = display.verdict ? report : null;
    const confidence =
        display.verdict && typeof badge.confidence === 'number'
            ? Math.round(badge.confidence * 100)
            : null;
    const act = (fn: () => void) => () => {
        onOpenChange(false);
        fn();
    };

    return (
        <div className="crs-auto-approve">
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
                onClick={() => {
                    openedHere.current = !open;
                    onOpenChange(!open);
                }}
            >
                {display.text}
            </button>
            {open && (
                <div
                    ref={detailsRef}
                    className="crs-auto-approve-popover"
                    role="dialog"
                    aria-label="Auto-approve"
                >
                    <div className="crs-auto-approve-heading">
                        {display.verdict
                            ? badge.label
                            : badge.stale
                              ? 'No verdict on this commit yet'
                              : 'No verdict yet'}
                        {confidence !== null && (
                            <span className="crs-auto-approve-muted">
                                {' '}
                                · {confidence}% confident
                            </span>
                        )}
                    </div>
                    {!display.verdict && !display.undecided && (
                        <p className="crs-auto-approve-note">{display.title.split('\n')[0]}</p>
                    )}
                    {display.stale && (
                        <p className="crs-auto-approve-note">
                            This verdict is for an older commit or older checks
                            {waiting ? '.' : '; a new one follows once the checks have run.'}
                        </p>
                    )}
                    {waiting && (
                        <div className="crs-auto-approve-waiting">
                            <p className="crs-auto-approve-note">{waiting.reason}</p>
                            {waiting.suggestion && (
                                <p className="crs-auto-approve-note">{waiting.suggestion}</p>
                            )}
                            <WaitingActions
                                notRun={checksNotRun(waiting).map(check => check.name)}
                                onDemand={checksOnDemand(waiting).map(check => check.name)}
                                sections={waiting.sections ?? []}
                                isRunning={isRunning}
                                onRunChecks={onRunChecks}
                                onAutoRun={
                                    onAutoRun &&
                                    (request => {
                                        onOpenChange(false);
                                        onAutoRun(request);
                                    })
                                }
                            />
                        </div>
                    )}
                    {!display.verdict && badge.label && (
                        <p className="crs-auto-approve-note crs-auto-approve-muted">
                            The last verdict, for an older commit: {badge.label}
                        </p>
                    )}
                    {shown?.lowered && (
                        <p className="crs-auto-approve-note">
                            Lowered from {shown.lowered_from}: {shown.lowered}.
                        </p>
                    )}
                    {shown?.reason && (
                        <p className="crs-auto-approve-note">
                            {shown.lowered_from &&
                                `The decision's reason for ${shown.lowered_from}: `}
                            {shown.reason}
                        </p>
                    )}
                    {display.verdict && badge.review_ease && (
                        <p className="crs-auto-approve-note">
                            Review ease: <strong>{badge.review_ease}</strong>
                        </p>
                    )}
                    {shown && shown.checks.length > 0 && (
                        <ul className="crs-auto-approve-checks">
                            {shown.checks.map(check => {
                                const result = checkResult(check);
                                return (
                                    <li key={check.name}>
                                        <span>{check.name}</span>
                                        <span
                                            className="crs-auto-approve-check-status"
                                            style={{ color: getStatusTone(result.variant).fg }}
                                        >
                                            {result.text}
                                            {check.annotations > 0 &&
                                                ` · ${check.annotations} annotation${check.annotations === 1 ? '' : 's'}`}
                                        </span>
                                        {check.notes && (
                                            <div className="crs-auto-approve-check-notes markdown-content">
                                                <PluginBodyView
                                                    body={{
                                                        body_type: 'markdown',
                                                        body_content: check.notes,
                                                    }}
                                                />
                                            </div>
                                        )}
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
                            title={
                                waiting && waiting.checks.length > 0
                                    ? 'Decide without the checks that have no result yet: a maybe at most'
                                    : undefined
                            }
                        >
                            {badge.status === 'not-run' ? '▶ Decide now' : '↻ Decide again'}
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

/** What to do about the checks a decision is waiting for: run them here, or set them to auto-run. */
function WaitingActions({
    notRun,
    onDemand,
    sections,
    isRunning,
    onRunChecks,
    onAutoRun,
}: {
    /** The checks that haven't run on the PR's commit. */
    notRun: string[];
    /** Those of them that only run on demand, in the sections that name them. */
    onDemand: string[];
    sections: string[];
    isRunning: (plugin: string) => boolean;
    onRunChecks: (plugins: string[]) => void;
    onAutoRun?: (request: AutoRunRequest) => void;
}) {
    if (notRun.length === 0) return null;
    const them = (names: string[]) => (names.length === 1 ? 'it' : 'them');
    return (
        <div className="crs-auto-approve-actions">
            <Button
                size="sm"
                onClick={() => onRunChecks(notRun)}
                loading={notRun.some(isRunning)}
                title={`Run ${notRun.join(', ')} on this PR`}
            >
                ▶ Run {them(notRun)} now
            </Button>
            {onAutoRun && onDemand.length > 0 && sections.length > 0 && (
                <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => onAutoRun({ sections, plugins: onDemand })}
                    title={`Have ${onDemand.join(', ')} run by itself on every PR in ${sections.join(', ')}: opens Preferences to save it`}
                >
                    Set {them(onDemand)} to auto-run…
                </Button>
            )}
        </div>
    );
}
