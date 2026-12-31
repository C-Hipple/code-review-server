/**
 * Auto-approve
 *
 * The server's auto-approve AI feature (docs/ai_features.md#auto-approve)
 * suggests whether a PR in a section that turns it on can be approved without
 * a full review: yes (approve it directly), maybe (give it a once-over) or no.
 * It approves nothing. The review list's rows and the PR's metadata carry its
 * verdict as `auto_approve` (absent outside such a section); the full report —
 * each check, the review-ease rating, the decision's probabilities — is the
 * feature's GetAIOutput result.
 *
 * The helpers here are the client's single interpretation of both.
 */

import type { AIFeatureOutput } from './ai_utils';
import type { StatusVariant } from './design';
import { ratingDisplay } from './plugin_utils';

export const AUTO_APPROVE = 'auto-approve';

export type AutoApproveVerdict = 'yes' | 'maybe' | 'no';

/** Every verdict, most permissive first. */
export const AUTO_APPROVE_VERDICTS: readonly AutoApproveVerdict[] = ['yes', 'maybe', 'no'];

/** The verdict as a review list row and the PR's metadata carry it. */
export interface AutoApproveBadge {
    /** yes, maybe or no; empty until there is a verdict. */
    verdict: string;
    label: string;
    /**
     * The stored result's status (success, error, insufficient-input),
     * `pending` while a decision is in flight, or `not-run` while the
     * section's checks are still landing.
     */
    status: string;
    /** The verdict is for an older commit (or, on the review page, older checks). */
    stale: boolean;
    /** Why the verdict isn't the decision's own, when it isn't (see the report's). */
    lowered?: string;
    confidence?: number;
    review_ease?: string;
}

/** One check the decision read, as its report lists it. */
export interface AutoApproveCheck {
    name: string;
    /** success (it ran), error (it failed to run), pending or not-run. */
    status: string;
    annotations: number;
    /** The check's own rating of the PR: pass, concerns or block; absent when it gave none. */
    rating?: string;
    /** Why it rated it so, in markdown. */
    notes?: string;
}

/** The feature's typed report, from GetAIOutput. */
export interface AutoApproveReport {
    verdict: AutoApproveVerdict;
    label: string;
    /** How sure the decision was of its own verdict: lowered_from, when that is set. */
    confidence?: number;
    probabilities?: Partial<Record<AutoApproveVerdict, number>>;
    /**
     * Why the decision was lowered to the verdict: a check that didn't run or
     * whose rating it went past, or where the PR stands now (CI, conflicts,
     * changes requested, open threads), which the server reads afresh each time.
     */
    lowered?: string;
    /** The decision's own verdict, when it was lowered. */
    lowered_from?: string;
    /** The model's reason, when a prompt (not a decisions API) gave the verdict. */
    reason?: string;
    review_ease?: string;
    review_ease_source?: string;
    sections: string[];
    checks: AutoApproveCheck[];
}

function isVerdict(value: unknown): value is AutoApproveVerdict {
    return AUTO_APPROVE_VERDICTS.includes(value as AutoApproveVerdict);
}

/** The report in a GetAIOutput result, or null when it holds no verdict. */
export function parseAutoApproveReport(report: unknown): AutoApproveReport | null {
    if (!report || typeof report !== 'object') return null;
    const r = report as Partial<AutoApproveReport>;
    if (!isVerdict(r.verdict)) return null;
    return {
        ...r,
        // Reports from before checks rated PRs were only ever lowered from yes.
        lowered_from: r.lowered ? r.lowered_from || 'yes' : undefined,
        verdict: r.verdict,
        label: r.label || AUTO_APPROVE_LABELS[r.verdict],
        sections: Array.isArray(r.sections) ? r.sections : [],
        checks: Array.isArray(r.checks) ? r.checks : [],
    };
}

export const AUTO_APPROVE_LABELS: Record<AutoApproveVerdict, string> = {
    yes: 'Yes — direct approve',
    maybe: 'Maybe — give it a once-over',
    no: "No — don't approve",
};

/**
 * The badge the review page shows: the PR's metadata says whether the PR is in
 * an auto-approve section at all (null: no badge), and the feature's output,
 * which follows every run as it lands, says where its verdict stands now.
 */
export function currentAutoApproveBadge(
    fromMetadata: AutoApproveBadge | null | undefined,
    output: AIFeatureOutput | undefined
): AutoApproveBadge | null {
    if (!fromMetadata) return null;
    if (!output) return fromMetadata;
    const report = parseAutoApproveReport(output.report);
    if (!report || output.status === 'error' || output.status === 'insufficient-input') {
        return { ...fromMetadata, verdict: '', label: '', status: output.status, stale: false };
    }
    return {
        verdict: report.verdict,
        label: report.label,
        status: output.status,
        stale: output.stale,
        lowered: report.lowered,
        // As the server's badge has it: how sure the decision was is of its
        // own verdict, not of the one it was held to.
        confidence: report.lowered ? undefined : report.confidence,
        review_ease: report.review_ease,
    };
}

/** How a badge is drawn: its short text, tooltip and tone. */
export interface AutoApproveDisplay {
    verdict: AutoApproveVerdict | null;
    text: string;
    title: string;
    variant: StatusVariant;
    /** The verdict is for an older commit or older checks: draw it muted. */
    stale: boolean;
    /** A decision is in flight. */
    pending: boolean;
}

const VERDICT_DISPLAY: Record<AutoApproveVerdict, { text: string; variant: StatusVariant }> = {
    yes: { text: '✓ Auto-approve', variant: 'success' },
    maybe: { text: '~ Once-over', variant: 'warning' },
    no: { text: "✗ Don't approve", variant: 'danger' },
};

const SUGGESTION = 'A suggestion only: nothing is approved on GitHub.';

/** How to draw a badge; null when there is none. */
export function autoApproveDisplay(
    badge: AutoApproveBadge | null | undefined
): AutoApproveDisplay | null {
    if (!badge) return null;
    const pending = badge.status === 'pending';
    if (isVerdict(badge.verdict)) {
        const shown = VERDICT_DISPLAY[badge.verdict];
        const parts = [`Auto-approve: ${badge.label || AUTO_APPROVE_LABELS[badge.verdict]}`];
        if (typeof badge.confidence === 'number') {
            parts[0] += ` (${Math.round(badge.confidence * 100)}% confident)`;
        }
        if (badge.lowered) parts.push(`Held back: ${badge.lowered}.`);
        if (badge.review_ease) parts.push(`Review ease: ${badge.review_ease}.`);
        if (badge.stale)
            parts.push('This verdict is for an older commit or older checks; a new one follows.');
        if (pending) parts.push('Deciding again…');
        parts.push(SUGGESTION);
        return {
            verdict: badge.verdict,
            text: shown.text,
            title: parts.join('\n'),
            variant: shown.variant,
            stale: badge.stale,
            pending,
        };
    }
    let text = '… Auto-approve';
    let title = "Auto-approve: waiting for the section's checks to run at this commit.";
    if (pending) {
        title = 'Auto-approve: deciding…';
    } else if (badge.status === 'error') {
        text = '! Auto-approve';
        title = 'Auto-approve: the decision failed. Open its report for why.';
    } else if (badge.status === 'insufficient-input') {
        text = '— Auto-approve';
        title = 'Auto-approve: not enough to decide on. Open its report for why.';
    }
    return {
        verdict: null,
        text,
        title: `${title}\n${SUGGESTION}`,
        variant: 'neutral',
        stale: false,
        pending,
    };
}

/** What came of a check, for the badge's details: its rating, or else whether it ran. */
export function checkResult(check: AutoApproveCheck): { text: string; variant: StatusVariant } {
    return (
        ratingDisplay(check.rating) ?? {
            text: checkStatusText(check.status),
            variant: checkStatusVariant(check.status),
        }
    );
}

/** What a check's status means, for the badge's details. */
export function checkStatusText(status: string): string {
    switch (status) {
        case 'success':
            return 'ran';
        case 'error':
            return 'failed to run';
        case 'pending':
            return 'running';
        default:
            return 'no result yet';
    }
}

/** A check's tone: one that didn't run counts against approving. */
export function checkStatusVariant(status: string): StatusVariant {
    switch (status) {
        case 'success':
            return 'success';
        case 'error':
            return 'danger';
        default:
            return 'neutral';
    }
}
