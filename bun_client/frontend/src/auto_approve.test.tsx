import { describe, expect, test } from 'bun:test';
import type { ComponentProps } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { shouldRunOnOpen, type AIFeatureOutput } from './ai_utils';
import {
    autoApproveDisplay,
    checkResult,
    checkStatusText,
    checksNotRun,
    checksOnDemand,
    currentAutoApproveBadge,
    parseAutoApproveReport,
    type AutoApproveBadge,
    type AutoApproveWait,
} from './auto_approve_utils';
import AIReportView from './components/AIReportView';
import AutoApproveBadgeView from './components/review/AutoApproveBadge';
import {
    applyAutoRunRequest,
    autoApproveSections,
    checksNotAutoRun,
    togglePlugin,
    validateDraft,
    withAutoRun,
    type ConfigDraft,
    type PluginEntry,
    type WorkflowEntry,
} from './config_utils';
import type { PluginBody } from './plugin_utils';

const yes: AutoApproveBadge = {
    verdict: 'yes',
    label: 'Yes — direct approve',
    status: 'success',
    stale: false,
    confidence: 0.87,
    review_ease: 'easy',
};

const none: AutoApproveBadge = { verdict: '', label: '', status: 'not-run', stale: false };

// A section's checks as the server lists them on a PR they haven't run on: one
// that only runs on demand, and one the section sets to auto-run.
const security = { name: 'security', status: 'not-run', on_demand: true };
const style = { name: 'style', status: 'not-run', on_demand: false };
const waitingForSecurity: AutoApproveWait = {
    reason: "security hasn't run on this commit: it only runs on demand.",
    suggestion:
        'Run it on this PR, or set it to auto-run in "Team" (AlwaysRunPlugins) to have it run on every PR there.',
    checks: [security],
    sections: ['Team'],
};
const waitingForStyle: AutoApproveWait = {
    reason: "style hasn't run on this commit yet: it runs with the next sync.",
    checks: [style],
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

    test('has no verdict to draw before there is one, or after a failure', () => {
        expect(autoApproveDisplay(null)).toBeNull();
        const undecided = autoApproveDisplay(none)!;
        expect(undecided).toMatchObject({
            verdict: null,
            variant: 'neutral',
            text: '… Auto-approve',
            undecided: true,
        });
        expect(undecided.title).toContain('no verdict yet');
        expect(autoApproveDisplay({ ...none, status: 'error' })).toMatchObject({
            text: '! Auto-approve',
            undecided: false,
        });
        expect(autoApproveDisplay({ ...none, status: 'pending' })).toMatchObject({
            text: '… Auto-approve',
            pending: true,
            undecided: false,
        });
    });
});

describe('a PR with no verdict says why', () => {
    test('a plugin nothing runs there by itself is on the pill, and what to do on hover', () => {
        const display = autoApproveDisplay({ ...none, waiting: waitingForSecurity })!;
        expect(display).toMatchObject({
            text: 'Auto-approve: 1 plugin not run',
            verdict: null,
            variant: 'neutral',
            undecided: true,
        });
        expect(display.title.split('\n')).toEqual([
            'Auto-approve: no verdict yet.',
            waitingForSecurity.reason,
            waitingForSecurity.suggestion!,
            'A suggestion only: nothing is approved on GitHub.',
        ]);

        // One the section will run by itself isn't counted: it needs no one.
        const more = { ...waitingForSecurity, checks: [security, { ...security, name: 'design' }] };
        expect(autoApproveDisplay({ ...none, waiting: more })!.text).toBe(
            'Auto-approve: 2 plugins not run'
        );
        const mixed = { ...waitingForSecurity, checks: [security, style] };
        expect(autoApproveDisplay({ ...none, waiting: mixed })!.text).toBe(
            'Auto-approve: 1 plugin not run'
        );
    });

    test('a check that will land by itself leaves the pill waiting', () => {
        const display = autoApproveDisplay({ ...none, waiting: waitingForStyle })!;
        expect(display.text).toBe('… Auto-approve');
        expect(display.title).toContain(waitingForStyle.reason);

        // So does one someone has just run.
        const running = {
            reason: 'security is still running.',
            checks: [{ ...security, status: 'pending' }],
        };
        expect(autoApproveDisplay({ ...none, waiting: running })!.text).toBe('… Auto-approve');
        expect(checksNotRun(running)).toEqual([]);
        expect(checksOnDemand({ ...running, checks: [...running.checks, style] })).toEqual([]);
    });

    test('an older commit’s verdict doesn’t hide that this one gets none', () => {
        const stale = { ...yes, stale: true, waiting: waitingForSecurity };
        const display = autoApproveDisplay(stale)!;
        expect(display.text).toBe('Auto-approve: 1 plugin not run');
        expect(display.verdict).toBeNull();
        expect(display.title).toContain('no verdict on this commit yet');
        expect(display.title).toContain(
            'The last verdict, for an older commit: Yes — direct approve.'
        );

        // Once the check runs, a new verdict is on its way: the old one shows, muted.
        const landing = autoApproveDisplay({ ...yes, stale: true, waiting: waitingForStyle })!;
        expect(landing).toMatchObject({ verdict: 'yes', stale: true });
        expect(landing.title).toContain(waitingForStyle.reason);
        expect(landing.title).not.toContain('a new one follows');

        // Nor does an older commit's failure.
        const failed = { ...none, status: 'error', stale: true };
        expect(autoApproveDisplay({ ...failed, waiting: waitingForSecurity })!.text).toBe(
            'Auto-approve: 1 plugin not run'
        );
        expect(autoApproveDisplay({ ...failed, waiting: waitingForStyle })).toMatchObject({
            text: '… Auto-approve',
            undecided: true,
        });
    });

    test('a decision someone asked for anyway stands, with what it went without', () => {
        const maybe = { ...yes, verdict: 'maybe', label: '', waiting: waitingForSecurity };
        const display = autoApproveDisplay(maybe)!;
        expect(display).toMatchObject({ text: '~ Once-over', stale: false });
        expect(display.title).toContain(waitingForSecurity.reason);
        expect(display.title).toContain(waitingForSecurity.suggestion!);

        // It can't have been a yes: that one is from before the check was one.
        expect(autoApproveDisplay({ ...yes, waiting: waitingForSecurity })!.stale).toBe(true);
        // A yes that is only missing a new review-ease rating is as good as it was.
        const ease = { reason: "Review ease hasn't rated this commit yet.", checks: [] };
        expect(autoApproveDisplay({ ...yes, waiting: ease })!.stale).toBe(false);
    });

    test('a failed decision keeps its say, with what it was missing', () => {
        const display = autoApproveDisplay({
            ...none,
            status: 'error',
            waiting: waitingForSecurity,
        })!;
        expect(display.text).toBe('! Auto-approve');
        expect(display.title).toContain('the decision failed');
        expect(display.title).toContain(waitingForSecurity.reason);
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

    test('what the decision is waiting for comes from the output too', () => {
        const waiting = { ...fromMetadata, waiting: waitingForSecurity };
        const undecided = output({ status: 'not-run', waiting: waitingForStyle });
        expect(currentAutoApproveBadge(waiting, undecided)!.waiting).toBe(waitingForStyle);
        // It waits for nothing any more, whatever the metadata still says.
        const decided = output({ report: { verdict: 'yes' } });
        expect(currentAutoApproveBadge(waiting, decided)!.waiting).toBeUndefined();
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

type BadgeProps = Partial<ComponentProps<typeof AutoApproveBadgeView>>;

function badgeView(badge: AutoApproveBadge, props: BadgeProps = {}) {
    return (
        <AutoApproveBadgeView
            badge={badge}
            open={true}
            onOpenChange={() => {}}
            report={null}
            onOpenReport={() => {}}
            onApprove={() => {}}
            onRerun={() => {}}
            onRunChecks={() => {}}
            isRunning={() => false}
            {...props}
        />
    );
}

describe('AutoApproveBadge', () => {
    test('renders the verdict as a button that opens its details', () => {
        const html = renderToStaticMarkup(badgeView(yes, { open: false }));
        expect(html).toContain('✓ Auto-approve');
        expect(html).toContain('aria-expanded="false"');
        expect(html).toContain('crs-auto-approve-pill');
    });

    const details = (badge: AutoApproveBadge, props: BadgeProps = {}) =>
        renderToStaticMarkup(badgeView(badge, { onAutoRun: () => {}, ...props }));

    test('its details say why there is no verdict, with a way to get one', () => {
        const html = details({ ...none, waiting: waitingForSecurity });
        expect(html).toContain('No verdict yet');
        expect(html).toContain('it only runs on demand.');
        expect(html).toContain('▶ Run it now');
        expect(html).toContain('Set it to auto-run…');
        expect(html).toContain('▶ Decide now');
        expect(details(yes)).toContain('↻ Decide again');

        const two = { ...waitingForSecurity, checks: [security, { ...security, name: 'design' }] };
        expect(details({ ...none, waiting: two })).toContain('▶ Run them now');

        // The section runs it by itself: nothing to set, but no need to wait.
        const style = details({ ...none, waiting: waitingForStyle });
        expect(style).toContain('▶ Run it now');
        expect(style).not.toContain('to auto-run');

        // Already running, whoever asked.
        const running = { reason: 'security is still running.', checks: [] };
        expect(details({ ...none, waiting: running })).not.toContain('Run it now');
    });

    test('an older commit’s verdict is named, and its details left to the report', () => {
        const report = parseAutoApproveReport({
            verdict: 'yes',
            reason: 'Small and tested.',
            checks: [{ name: 'lint', status: 'success', annotations: 0 }],
        });
        const html = details({ ...yes, stale: true, waiting: waitingForSecurity }, { report });
        expect(html).toContain('No verdict on this commit yet');
        expect(html).toContain('The last verdict, for an older commit: Yes — direct approve');
        for (const old of ['87% confident', 'Review ease', 'Small and tested.', 'lint']) {
            expect(html).not.toContain(`>${old}`);
        }
        expect(details(yes, { report })).toContain('Small and tested.');
    });
});

describe('the auto-approve report', () => {
    const body: PluginBody = {
        body_type: 'markdown',
        body_content: '**No verdict yet.** security…',
    };

    test('says why there is none, where another feature shows nothing', () => {
        const html = renderToStaticMarkup(
            <AIReportView output={output({ status: 'not-run', body })} />
        );
        expect(html).toContain('No verdict yet.');
        const empty: PluginBody = { body_type: 'markdown', body_content: '' };
        expect(
            renderToStaticMarkup(
                <AIReportView output={output({ status: 'not-run', body: empty })} />
            )
        ).not.toContain('No output.');
    });

    test('doesn’t offer a re-run as the way to a verdict the checks are missing for', () => {
        const stale = { stale: true, updated_at: '2026-01-01T00:00:00Z', body };
        expect(renderToStaticMarkup(<AIReportView output={output(stale)} />)).toContain(
            'Re-run it for a current answer'
        );
        const waiting = output({ ...stale, waiting: waitingForSecurity });
        expect(renderToStaticMarkup(<AIReportView output={waiting} />)).not.toContain(
            'Re-run it for a current answer'
        );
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
                    AlwaysRunPlugins: ['security', 'style'],
                    AutoApprove: true,
                    AutoApprovePlugins: ['security', 'lint'],
                },
            ],
            Plugins: [{ Name: 'security', Command: 'security_check' }],
            AI: { DefaultProvider: '', DefaultCommand: '', DefaultModel: '' },
            AIFeatures: [],
        };
        const problems = validateDraft(draft, [], []);
        expect(problems.map(p => p.field)).toEqual(['AlwaysRunPlugins', 'AutoApprovePlugins']);
        expect(problems[0].message).toContain('"style"');
        expect(problems[1].message).toContain('"lint"');
    });
});

describe('togglePlugin', () => {
    const offered = ['security', 'license', 'lint'];

    test('keeps ticked checks in the order the plugins are configured', () => {
        expect(togglePlugin(['lint'], offered, 'security', true)).toEqual(['security', 'lint']);
    });

    test('unticking and ticking a check again saves the list it started as', () => {
        const start = ['security', 'license'];
        const off = togglePlugin(start, offered, 'security', false);
        expect(off).toEqual(['license']);
        expect(togglePlugin(off, offered, 'security', true)).toEqual(start);
    });
});

describe('setting a section’s checks to auto-run', () => {
    const plugins: PluginEntry[] = [
        { Name: 'summarize', Command: 'summarize_diff' },
        { Name: 'security', Command: 'security_check', OnlyOnDemand: true },
        { Name: 'style', Command: 'style_guidelines', OnlyOnDemand: true },
    ];
    const workflow = (partial: Partial<WorkflowEntry>): WorkflowEntry => ({
        WorkflowType: 'SyncReviewRequestsWorkflow',
        Name: 'Team',
        SectionTitle: 'Team',
        AutoApprove: true,
        AutoApprovePlugins: ['summarize', 'security', 'style'],
        ...partial,
    });

    test('points out the checks no PR there gets by itself', () => {
        const team = workflow({});
        expect(checksNotAutoRun(team, [team], plugins)).toEqual(['security', 'style']);
        // Any workflow writing into the section can have one run there.
        const other = workflow({
            Name: 'Other',
            SectionTitle: ' Team ',
            AutoApprove: false,
            AlwaysRunPlugins: ['style'],
        });
        expect(checksNotAutoRun(team, [team, other], plugins)).toEqual(['security']);
        const elsewhere = workflow({ SectionTitle: 'Mine', AlwaysRunPlugins: ['security'] });
        expect(checksNotAutoRun(team, [team, elsewhere], plugins)).toEqual(['security', 'style']);
    });

    test('adds them to the plugins the workflow runs already, in the configured order', () => {
        const team = workflow({ AlwaysRunPlugins: ['style', 'gone'] });
        expect(withAutoRun(team, plugins, ['security']).AlwaysRunPlugins).toEqual([
            'security',
            'style',
            'gone',
        ]);
        expect(team.AlwaysRunPlugins).toEqual(['style', 'gone']);
    });

    test('carries out what a PR’s badge asks for, once per section', () => {
        const workflows = [
            workflow({ Name: 'Mine', SectionTitle: 'Mine', AutoApprove: false }),
            workflow({ Name: 'Team', AutoApprovePlugins: ['summarize'] }),
            workflow({ Name: 'Team too', AutoApprovePlugins: ['security'] }),
            workflow({ Name: 'Team again', AutoApprovePlugins: ['security'] }),
            workflow({ Name: 'Third', SectionTitle: 'Third' }),
        ];
        const request = { sections: ['Team', 'Third', 'Mine'], plugins: ['security'] };
        const { workflows: next, changed } = applyAutoRunRequest(workflows, plugins, request);
        // The first workflow of the section that names the check, and not one
        // that turns auto-approve off.
        expect(changed).toEqual([2, 4]);
        expect(next.map(w => w.AlwaysRunPlugins)).toEqual([
            undefined,
            undefined,
            ['security'],
            undefined,
            ['security'],
        ]);
        expect(workflows[2].AlwaysRunPlugins).toBeUndefined();

        // Asked again, there is nothing left to do.
        expect(applyAutoRunRequest(next, plugins, request).changed).toEqual([]);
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
