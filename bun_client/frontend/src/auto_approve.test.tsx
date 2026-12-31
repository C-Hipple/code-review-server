import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { shouldRunOnOpen, type AIFeatureOutput } from './ai_utils';
import {
    autoApproveDisplay,
    checkResult,
    checkStatusText,
    currentAutoApproveBadge,
    parseAutoApproveReport,
    type AutoApproveBadge,
} from './auto_approve_utils';
import AutoApproveBadgeView from './components/review/AutoApproveBadge';
import {
    autoApproveSections,
    toggleAutoApproveCheck,
    validateDraft,
    type ConfigDraft,
} from './config_utils';

const yes: AutoApproveBadge = {
    verdict: 'yes',
    label: 'Yes — direct approve',
    status: 'success',
    stale: false,
    confidence: 0.87,
    review_ease: 'easy',
};

function output(partial: Partial<AIFeatureOutput>): AIFeatureOutput {
    return {
        feature: 'auto-approve',
        name: 'Auto-approve',
        status: 'success',
        body: { body_type: 'markdown', body_content: '' },
        annotations: [],
        report: null,
        outstanding: null,
        covers_sha: 'sha-1',
        covers_digest: 'd',
        current_sha: 'sha-1',
        current_digest: 'd',
        stale: false,
        truncated: false,
        updated_at: '',
        ...partial,
    };
}

describe('autoApproveDisplay', () => {
    test('draws each verdict in its tone, with what it means on hover', () => {
        const display = autoApproveDisplay(yes)!;
        expect(display.verdict).toBe('yes');
        expect(display.variant).toBe('success');
        expect(display.text).toBe('✓ Auto-approve');
        expect(display.title).toContain('Yes — direct approve (87% confident)');
        expect(display.title).toContain('Review ease: easy.');
        expect(display.title).toContain('nothing is approved on GitHub');

        expect(autoApproveDisplay({ ...yes, verdict: 'maybe', label: '' })!.variant).toBe(
            'warning'
        );
        expect(autoApproveDisplay({ ...yes, verdict: 'maybe', label: '' })!.title).toContain(
            'Maybe — give it a once-over'
        );
        expect(autoApproveDisplay({ ...yes, verdict: 'no' })!.variant).toBe('danger');
    });

    test('mutes a verdict for an older commit, and says one is coming', () => {
        const display = autoApproveDisplay({ ...yes, stale: true, status: 'pending' })!;
        expect(display.stale).toBe(true);
        expect(display.pending).toBe(true);
        expect(display.title).toContain('older commit');
    });

    test('says what it waits on before there is a verdict', () => {
        expect(autoApproveDisplay(null)).toBeNull();
        const waiting = autoApproveDisplay({
            verdict: '',
            label: '',
            status: 'not-run',
            stale: false,
        })!;
        expect(waiting.verdict).toBeNull();
        expect(waiting.variant).toBe('neutral');
        expect(waiting.title).toContain("waiting for the section's checks");
        expect(
            autoApproveDisplay({ verdict: '', label: '', status: 'error', stale: false })!.text
        ).toBe('! Auto-approve');
    });
});

describe('currentAutoApproveBadge', () => {
    const fromMetadata: AutoApproveBadge = { ...yes, verdict: 'no', label: "No — don't approve" };

    test('shows nothing outside an auto-approve section', () => {
        expect(currentAutoApproveBadge(null, output({ report: { verdict: 'yes' } }))).toBeNull();
    });

    test("prefers the feature's output, which follows every run", () => {
        expect(currentAutoApproveBadge(fromMetadata, undefined)).toBe(fromMetadata);
        const badge = currentAutoApproveBadge(
            fromMetadata,
            output({
                status: 'pending',
                stale: true,
                report: { verdict: 'yes', label: 'Yes — direct approve', confidence: 0.6 },
            })
        )!;
        expect(badge.verdict).toBe('yes');
        expect(badge.status).toBe('pending');
        expect(badge.stale).toBe(true);
        expect(badge.confidence).toBe(0.6);
    });

    test('a lowered verdict claims none of the confidence the decision had in its own', () => {
        const report = { verdict: 'maybe', confidence: 0.9, lowered: 'CI is still running' };
        const badge = currentAutoApproveBadge(fromMetadata, output({ report }))!;
        expect(badge.verdict).toBe('maybe');
        expect(badge.confidence).toBeUndefined();
        const { title } = autoApproveDisplay(badge)!;
        expect(title).not.toContain('confident');
        // The reason is on the pill itself: a list row has no report to open.
        expect(title).toContain('Held back: CI is still running.');
        expect(autoApproveDisplay(yes)!.title).not.toContain('Held back');
    });

    test('a failed decision has no verdict to show', () => {
        const badge = currentAutoApproveBadge(fromMetadata, output({ status: 'error' }))!;
        expect(badge.verdict).toBe('');
        expect(badge.status).toBe('error');
    });
});

describe('parseAutoApproveReport', () => {
    test('reads a verdict, filling in what an older report lacks', () => {
        const report = parseAutoApproveReport({ verdict: 'maybe' })!;
        expect(report.label).toBe('Maybe — give it a once-over');
        expect(report.checks).toEqual([]);
        expect(report.lowered_from).toBeUndefined();
        const lowered = { verdict: 'maybe', lowered: 'not every check ran: lint (failed)' };
        expect(parseAutoApproveReport(lowered)!.lowered_from).toBe('yes');
        expect(parseAutoApproveReport({ ...lowered, lowered_from: 'no' })!.lowered_from).toBe('no');
        expect(parseAutoApproveReport({ verdict: 'probably' })).toBeNull();
        expect(parseAutoApproveReport(null)).toBeNull();
    });

    test('names what each check did', () => {
        expect(checkStatusText('success')).toBe('ran');
        expect(checkStatusText('error')).toBe('failed to run');
        expect(checkStatusText('not-run')).toBe('no result yet');
    });

    test("shows a check's own rating before whether it ran", () => {
        const check = { name: 'security', status: 'success', annotations: 0 };
        expect(checkResult(check)).toEqual({ text: 'ran', variant: 'success' });
        expect(checkResult({ ...check, rating: 'pass' }).variant).toBe('success');
        expect(checkResult({ ...check, rating: 'concerns' })).toMatchObject({
            text: '~ Concerns',
            variant: 'warning',
        });
        expect(checkResult({ ...check, rating: 'block' }).variant).toBe('danger');
        // A newer server's rating shows as it is.
        expect(checkResult({ ...check, rating: 'defer' })).toMatchObject({
            text: 'defer',
            variant: 'neutral',
        });
    });
});

describe('AutoApproveBadge', () => {
    test('renders the verdict as a button that opens its details', () => {
        const html = renderToStaticMarkup(
            <AutoApproveBadgeView
                badge={yes}
                report={null}
                onOpenReport={() => {}}
                onApprove={() => {}}
                onRerun={() => {}}
            />
        );
        expect(html).toContain('✓ Auto-approve');
        expect(html).toContain('aria-expanded="false"');
        expect(html).toContain('crs-auto-approve-pill');
    });
});

describe('validateDraft auto-approve', () => {
    test('a check must name a configured plugin', () => {
        const draft: ConfigDraft = {
            Repos: ['acme/widgets'],
            GithubUsername: 'me',
            RepoLocation: '',
            JiraDomain: '',
            AutoWorktree: false,
            DesktopNotifications: false,
            SleepDuration: 10,
            Workflows: [
                {
                    WorkflowType: 'SyncReviewRequestsWorkflow',
                    Name: 'Team',
                    SectionTitle: 'Team',
                    AutoApprove: true,
                    AutoApprovePlugins: ['security', 'lint'],
                },
            ],
            Plugins: [{ Name: 'security', Command: 'security_check' }],
            AI: { DefaultProvider: '', DefaultCommand: '', DefaultModel: '' },
            AIFeatures: [],
        };
        const problems = validateDraft(draft, [], []);
        expect(problems.map(p => p.field)).toEqual(['AutoApprovePlugins']);
        expect(problems[0].message).toContain('"lint"');
    });
});

describe('toggleAutoApproveCheck', () => {
    const offered = ['security', 'license', 'lint'];

    test('keeps ticked checks in the order the plugins are configured', () => {
        expect(toggleAutoApproveCheck(['lint'], offered, 'security', true)).toEqual([
            'security',
            'lint',
        ]);
    });

    test('unticking and ticking a check again saves the list it started as', () => {
        const start = ['security', 'license'];
        const off = toggleAutoApproveCheck(start, offered, 'security', false);
        expect(off).toEqual(['license']);
        expect(toggleAutoApproveCheck(off, offered, 'security', true)).toEqual(start);
    });
});

describe('autoApproveSections', () => {
    test('lists each section a workflow turns auto-approve on for, once', () => {
        const workflow = (SectionTitle: string, AutoApprove: boolean) => ({
            WorkflowType: 'SyncReviewRequestsWorkflow',
            Name: SectionTitle,
            SectionTitle,
            AutoApprove,
        });
        expect(
            autoApproveSections([
                workflow('Team', true),
                workflow('Mine', false),
                workflow('Deps', true),
                workflow('Team', true),
            ])
        ).toEqual(['Team', 'Deps']);
    });
});

describe('shouldRunOnOpen', () => {
    test('never runs auto-approve on open: the server decides once its checks land', () => {
        expect(shouldRunOnOpen(output({ status: 'not-run' }))).toBe(false);
        expect(shouldRunOnOpen(output({ stale: true }))).toBe(false);
        expect(shouldRunOnOpen(output({ feature: 'feature-flags', status: 'not-run' }))).toBe(true);
    });
});
