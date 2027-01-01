import { describe, expect, test } from 'bun:test';
import type { PluginConfig, PluginOutput } from '../types';
import {
    automaticPluginNames,
    PENDING_PLUGIN,
    pluginRunAction,
    pluginStatus,
    pluginStatusLabel,
    pluginStatusTone,
    ratingDisplay,
    rerunsStillAwaited,
    resolvePluginBody,
    severityTone,
    sortAnnotations,
    withAwaitedReruns,
} from './plugin_utils';

function output(overrides: Partial<PluginOutput> = {}): PluginOutput {
    return {
        result: '',
        status: 'success',
        body: { body_type: 'markdown', body_content: 'ok' },
        annotations: null,
        ...overrides,
    };
}

describe('plugin status and button', () => {
    test.each([
        ['no entry', undefined, 'none', 'Not run yet', 'Run', false],
        ['deferred', output({ status: 'deferred' }), 'deferred', 'On demand', 'Run', false],
        ['pending', output({ status: 'pending' }), 'pending', 'Running', 'Running…', true],
        ['success', output(), 'success', 'Success', 'Re-run', false],
        ['error', output({ status: 'error' }), 'error', 'Failed', 'Re-run', false],
        ['upper case', output({ status: 'SUCCESS' }), 'success', 'Success', 'Re-run', false],
    ])('%s', (_name, out, status, label, button, disabled) => {
        expect(pluginStatus(out)).toBe(status);
        expect(pluginStatusLabel(status)).toBe(label);
        expect(pluginRunAction(out)).toEqual({
            label: button as 'Run' | 'Re-run' | 'Running…',
            disabled,
        });
    });

    test('tones', () => {
        expect(pluginStatusTone('success')).toBe('success');
        expect(pluginStatusTone('error')).toBe('danger');
        expect(pluginStatusTone('pending')).toBe('accent');
        expect(pluginStatusTone('deferred')).toBe('neutral');
        expect(pluginStatusTone('none')).toBe('neutral');
    });
});

test('ratingDisplay: a label and tone per rating, none without one', () => {
    expect(ratingDisplay(undefined)).toBeNull();
    expect(ratingDisplay('pass')).toMatchObject({ label: 'Pass', tone: 'success' });
    expect(ratingDisplay('concerns')).toMatchObject({ label: 'Concerns', tone: 'attention' });
    expect(ratingDisplay('block')).toMatchObject({ label: 'Block', tone: 'danger' });
    // A newer server's rating shows as it is.
    expect(ratingDisplay('defer')).toMatchObject({ label: 'defer', tone: 'neutral' });
});

describe('resolvePluginBody', () => {
    test('a known body type is used as is, even when empty', () => {
        expect(
            resolvePluginBody(output({ body: { body_type: 'HTML', body_content: '<b>x</b>' } }))
        ).toEqual({ body_type: 'html', body_content: '<b>x</b>' });
        expect(
            resolvePluginBody(
                output({ result: 'raw', body: { body_type: 'markdown', body_content: '' } })
            )
        ).toEqual({ body_type: 'markdown', body_content: '' });
    });

    test('otherwise the raw stdout, as markdown', () => {
        expect(
            resolvePluginBody(
                output({ result: 'plain text', body: { body_type: '', body_content: '' } })
            )
        ).toEqual({ body_type: 'markdown', body_content: 'plain text' });
        expect(resolvePluginBody(undefined)).toEqual({ body_type: 'markdown', body_content: '' });
    });
});

describe('annotations', () => {
    test('sorted by file, then line', () => {
        const sorted = sortAnnotations([
            { filename: 'b.go', line: 3, severity: 'info', content: '' },
            { filename: 'a.go', line: 10, severity: 'info', content: '' },
            { filename: 'a.go', line: 2, severity: 'info', content: '' },
        ]);
        expect(sorted.map(a => `${a.filename}:${a.line}`)).toEqual(['a.go:2', 'a.go:10', 'b.go:3']);
        expect(sortAnnotations(null)).toEqual([]);
    });

    test.each([
        ['error', 'danger'],
        ['Critical', 'danger'],
        ['warning', 'attention'],
        ['medium', 'attention'],
        ['info', 'accent'],
        ['nit', 'neutral'],
    ])('severity %s', (severity, tone) => {
        expect(severityTone(severity)).toBe(tone as ReturnType<typeof severityTone>);
    });
});

describe('automaticPluginNames', () => {
    const plugin = (Name: string, OnlyOnDemand: boolean): PluginConfig => ({
        Name,
        Command: Name,
        IncludeDiff: true,
        IncludeHeaders: false,
        IncludeComments: false,
        IncludeBranch: false,
        OnlyOnDemand,
        Provider: '',
        Model: '',
    });

    test('leaves out the on-demand plugins, in config order', () => {
        expect(
            automaticPluginNames([
                plugin('summarize', false),
                plugin('style', true),
                plugin('security', false),
            ])
        ).toEqual(['summarize', 'security']);
    });

    test('is empty when every plugin runs on demand', () => {
        expect(automaticPluginNames([plugin('style', true)])).toEqual([]);
    });
});

describe('awaited reruns', () => {
    test('a rerun missing from the output reads as running', () => {
        const lint = output();
        expect(withAwaitedReruns({ lint }, new Set(['summarize']))).toEqual({
            lint,
            summarize: PENDING_PLUGIN,
        });
        // Present (pending or landed) or not awaited: the output as read.
        const outputs = { summarize: output({ status: 'pending' }) };
        expect(withAwaitedReruns(outputs, new Set(['summarize']))).toBe(outputs);
        expect(withAwaitedReruns(outputs, new Set())).toBe(outputs);
    });

    test('a rerun is awaited until a result that is not pending is read', () => {
        const awaiting = new Set(['summarize', 'lint', 'style']);
        const still = rerunsStillAwaited(awaiting, {
            summarize: output({ status: 'pending' }),
            lint: output({ status: 'error' }),
        });
        expect([...still].sort()).toEqual(['style', 'summarize']);
    });
});
