import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import PluginsPanel from './components/review/PluginsPanel';
import type { PluginAutoApprove, PluginResult } from './plugin_utils';

function markdown(content: string): PluginResult {
    return {
        result: content,
        status: 'success',
        body: { body_type: 'markdown', body_content: content },
    };
}

/** A plugin whose output is `lines` lines, the first reading `first`. */
function longOutput(first: string, lines: number): PluginResult {
    return markdown(
        [first, ...Array.from({ length: lines - 1 }, (_, i) => `- finding ${i + 1}`)].join('\n')
    );
}

function renderPanel(pluginOutputs: Record<string, PluginResult>): string {
    return renderToStaticMarkup(
        <PluginsPanel
            pluginOutputs={pluginOutputs}
            executingPlugins={new Set()}
            onRefresh={() => {}}
            onExecutePlugin={() => {}}
            onClose={() => {}}
        />
    );
}

describe('PluginsPanel', () => {
    test('shows each plugin expanded while the output is short', () => {
        const html = renderPanel({
            summarize: markdown('This PR adds a **greeting helper**.'),
            security: markdown('No issues found.'),
        });

        expect(html.match(/aria-expanded="true"/g)).toHaveLength(2);
        expect(html).toContain('greeting helper');
        expect(html).toContain('No issues found.');
    });

    test("opens a plugin's links in a new tab so the review stays put", () => {
        const html = renderPanel({
            security: markdown('See [the advisory](https://example.com/advisory).'),
        });

        expect(html).toContain('href="https://example.com/advisory"');
        expect(html).toContain('target="_blank"');
        expect(html).toContain('rel="noreferrer"');
    });

    test('collapses every plugin when the output is over 300 lines in total', () => {
        const html = renderPanel({
            summarize: longOutput('Summary of the change', 200),
            security: longOutput('Security findings', 101),
        });

        expect(html).not.toContain('aria-expanded="true"');
        expect(html.match(/aria-expanded="false"/g)).toHaveLength(2);
        // The names stay, with how much each would show; the output doesn't.
        expect(html).toContain('summarize');
        expect(html).toContain('200 lines');
        expect(html).toContain('101 lines');
        expect(html).not.toContain('Summary of the change');
        expect(html).not.toContain('Security findings');
    });

    test("shows each plugin's rating of the PR, with its notes above the output", () => {
        const rated = (auto_approve: PluginAutoApprove) => ({
            ...markdown('The report.'),
            auto_approve,
        });
        const html = renderPanel({
            security: rated({ rating: 'pass', notes: '' }),
            architecture: rated({ rating: 'concerns', notes: 'Look at `cache.go` first.' }),
            license: rated({ rating: 'block', notes: 'It vendors GPL code.' }),
            summarize: markdown('A summary rates nothing.'),
        });

        expect(html.match(/crs-plugin-rating"/g)).toHaveLength(3);
        expect(html).toContain('✓ Pass');
        expect(html).toContain('~ Concerns');
        expect(html).toContain('✗ Block');
        expect(html).toContain('title="Ready to approve without a full review? A person should');
        expect(html.match(/crs-plugin-rating-notes/g)).toHaveLength(2);
        expect(html).toContain('<p>Look at <code>cache.go</code> first.</p>');
        expect(html.indexOf('Look at')).toBeLessThan(html.lastIndexOf('The report.'));
    });

    test('keeps the ratings in view when the output is collapsed', () => {
        const html = renderPanel({
            security: {
                ...longOutput('Security findings', 400),
                auto_approve: { rating: 'block', notes: 'A token is logged.' },
            },
        });

        expect(html).toContain('401 lines');
        expect(html).toContain('✗ Block');
        expect(html).not.toContain('A token is logged.');
    });

    test('collapses a plugin with its annotations', () => {
        const html = renderPanel({
            lint: {
                ...longOutput('Lint report', 300),
                annotations: [
                    { filename: 'src/a.ts', line: 3, severity: 'error', content: 'unused var' },
                ],
            },
        });

        expect(html).toContain('301 lines');
        expect(html).not.toContain('unused var');
    });
});
