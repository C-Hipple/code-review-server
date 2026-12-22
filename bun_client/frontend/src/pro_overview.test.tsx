import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import PROverview from './components/review/PROverview';
import type { Comment, PRMetadata, ReviewData } from './components/review/types';

const metadata: PRMetadata = {
    number: 42,
    title: 'Add greeting helper',
    author: 'alice',
    base_ref: 'main',
    head_ref: 'alice/greet',
    state: 'open',
    milestone: '',
    labels: [],
    assignees: [],
    reviewers: [],
    requested_teams: [],
    approved_by: [],
    changes_requested_by: [],
    commented_by: ['bob'],
    draft: false,
    ci_status: '',
    ci_failures: [],
    body: 'Adds a helper.',
    url: 'https://github.com/acme/widgets/pull/42',
    repo_path: '',
    worktree_path: '',
    created_at: '2026-01-01T00:00:00Z',
};

const review: ReviewData = {
    id: 1,
    user: 'bob',
    body: 'A couple of questions.',
    state: 'COMMENTED',
    submitted_at: '2026-01-02T00:00:00Z',
    html_url: '',
};

const comment = (over: Partial<Comment> & { id: string }): Comment => ({
    author: 'bob',
    body: 'body',
    path: 'src/greet.ts',
    position: '3',
    in_reply_to: 0,
    created_at: '2026-01-02T00:00:00Z',
    outdated: false,
    diff_hunk: '',
    review_id: 1,
    ...over,
});

const render = (
    comments: Comment[],
    outdatedComments: Comment[] = [],
    over: Partial<PRMetadata> = {}
) =>
    renderToStaticMarkup(
        <PROverview
            metadata={{ ...metadata, ...over }}
            reviews={[review]}
            comments={comments}
            outdatedComments={outdatedComments}
            commits={[]}
            collapsed={false}
            onToggleCollapsed={() => {}}
            onOpenThread={() => {}}
            onReply={async () => true}
            onEdit={async () => true}
            onDelete={() => {}}
            onResolve={async () => {}}
        />
    );

describe('PROverview discussion replies', () => {
    test('offers a reply button on open review threads and not on general comments', () => {
        const html = render([
            comment({ id: '10', body: 'Should punctuation have a default?' }),
            comment({ id: '20', path: '', position: '', review_id: 0, body: 'Looks good overall' }),
        ]);
        expect(html).toContain('Should punctuation have a default?');
        expect(html).toContain('Looks good overall');
        expect(html.match(/Reply…/g)).toHaveLength(1);
    });

    test('renders pending local replies with You, Pending chip, Edit, and Delete', () => {
        const html = render([
            comment({ id: '10', body: 'Why 4?' }),
            comment({ id: '9001', author: 'local', in_reply_to: 10, body: 'Off by one.' }),
        ]);
        expect(html).toContain('Pending');
        expect(html).toContain('You');
        expect(html).toContain('Off by one.');
        expect(html).toContain('Edit');
        expect(html).toContain('title="Delete local comment"');
    });

    test('keeps a resolved thread open when it has a pending reply, and folds one without', () => {
        const folded = render([comment({ id: '10', body: 'Fixed?', resolved: true })]);
        expect(folded).toContain('Show comment');
        expect(folded).not.toContain('Reply…');

        const open = render([
            comment({ id: '10', body: 'Fixed?', resolved: true }),
            comment({ id: '9001', author: 'local', in_reply_to: 10, body: 'Yep!' }),
        ]);
        expect(open).toContain('Yep!');
        expect(open).toContain('Reply…');
    });

    test('supports replying to outdated review threads', () => {
        const html = render([], [comment({ id: '10', body: 'Old line', outdated: true })]);
        expect(html).toContain('Outdated');
        expect(html).toContain('Reply…');
    });

    test('offers Resolve on open GitHub threads and omits it when there is no thread_id', () => {
        const html = render([
            comment({ id: '10', body: 'Check edge case', thread_id: 'PRRT_10' }),
            comment({ id: '20', path: '', position: '', review_id: 0, body: 'General note' }),
        ]);
        expect(html.match(/ct-resolve-btn/g)).toHaveLength(1);
        expect(html).toContain('>Resolve<');
    });
});

describe('PROverview size', () => {
    const size = (over: Partial<PRMetadata>) =>
        render([], [], { changed_files: 3, additions: 30, deletions: 5, ...over })
            .match(/<span class="pro-size">.*?<\/span><\/span><\/span>/s)?.[0]
            .replace(/<[^>]+>/g, '');

    test("splits the lines into code and tests when the server's breakdown has tests", () => {
        const code = { files: 2, additions: 10, deletions: 4 };
        const tests = { files: 1, additions: 20, deletions: 1 };
        expect(size({ diff_breakdown: { code, tests, test_files: ['a_test.go'] } })).toBe(
            '3 files code +10 −4 · tests +20 −1'
        );
    });

    test('shows the totals without one', () => {
        expect(size({})).toBe('3 files +30 −5');
    });
});
