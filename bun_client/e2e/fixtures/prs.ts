// Canned review data the fake `crs` backend serves. Shapes mirror the Go
// server's JSON (server/renderer.go ReviewItem, PRMetadata, CommentJSON,
// ReviewJSON) so the frontend sees exactly what it would in production.
//
// PR acme/widgets#42 is the "real" one: its metadata points repo_path at the
// fixture repo checked in next to this file, and its diff is the diff that
// turns the base revision into that checkout, so both LSP modes resolve
// symbols against files that actually exist on disk.

import { resolve } from 'node:path';

// The launcher points the real-LSP bridge at a git copy (CRS_E2E_REPO).
export const FIXTURE_REPO = process.env.CRS_E2E_REPO || resolve(import.meta.dirname, 'repo');

export interface ReviewItem {
    section: string;
    section_priority: number;
    status: string;
    tags: string;
    title: string;
    owner: string;
    repo: string;
    number: number;
    author: string;
    url: string;
    release_status: string;
    review_ease: string;
    created_at: string;
    required_teams: unknown[];
    merge_conflicts: boolean;
    ci_status: string;
    ci_failed_checks?: string[];
}

export interface CommentJSON {
    id: string;
    author: string;
    body: string;
    path: string;
    position: string;
    in_reply_to: number;
    created_at: string;
    outdated: boolean;
    diff_hunk: string;
    review_id: number;
    html_url: string;
    thread_id: string;
    resolved: boolean;
    resolved_by: string;
    reactions: unknown[];
}

export interface ReviewJSON {
    id: number;
    user: string;
    body: string;
    state: string;
    submitted_at: string;
    html_url: string;
    reactions: unknown[];
}

// server/renderer.go CommitJSON.
export interface CommitJSON {
    sha: string;
    message: string;
    author: string;
    date: string;
    url: string;
}

// server/reviewer_teams.go ReviewerTeam: a team asked to review the PR, with
// its reviewers on it.
export interface ReviewerTeamJSON {
    name: string;
    slug: string;
    org: string;
    status: string;
    members: string[];
}

// What the fake's auto-approve decides about a PR: the report's fields that
// differ from its stock yes (ai/auto_approve.go AutoApproveReport).
export interface AutoApproveFixture {
    verdict: 'yes' | 'maybe' | 'no';
    label: string;
    lowered?: string;
    lowered_from?: string;
    checks: {
        name: string;
        status: string;
        annotations: number;
        rating?: string;
        notes?: string;
    }[];
}

export interface PRFixture {
    item: ReviewItem;
    body: string;
    baseRef: string;
    headRef: string;
    repoPath: string;
    diff: string;
    comments: CommentJSON[];
    reviews: ReviewJSON[];
    // The PR's commits, oldest first; none when left out.
    commits?: CommitJSON[];
    // When it was merged, and by whom: a DONE PR with one reads as merged.
    mergedAt?: string;
    mergedBy?: string;
    plugins: Record<string, unknown>;
    // The PR's labels; ['e2e'] when left out.
    labels?: string[];
    // Who GitHub still asks to review it, and the teams asked, each with the
    // reviewers on it as the server groups them; none when left out. The
    // teams still `pending` are its requested_teams.
    requestedReviewers?: string[];
    reviewerTeams?: ReviewerTeamJSON[];
    // What the fake chat agent answers about this PR, and the change diagram
    // it serves for it, with where its nodes' code is (demo.ts); a stock
    // answer and DIAGRAM_SOURCE with DIAGRAM_SOURCES otherwise.
    chatReply?: string;
    diagram?: string;
    diagramSources?: Record<string, unknown>;
    // Its auto-approve verdict, once that has run; a yes when left out.
    autoApprove?: AutoApproveFixture;
    // The PR's files at its head, by path, for hunk expansion (GetHunkContext);
    // read from repoPath when left out.
    files?: Record<string, string>;
}

const created = (daysAgo: number) =>
    new Date(Date.now() - daysAgo * 24 * 60 * 60 * 1000).toISOString();

function item(fields: Partial<ReviewItem> & Pick<ReviewItem, 'title' | 'repo' | 'number'>) {
    const owner = fields.owner ?? 'acme';
    return {
        section: 'Needs Review',
        section_priority: 1,
        status: 'TODO',
        tags: fields.repo,
        owner,
        author: 'alice',
        url: `https://github.com/${owner}/${fields.repo}/pull/${fields.number}`,
        release_status: '',
        review_ease: '',
        created_at: created(1),
        required_teams: [],
        merge_conflicts: false,
        ci_status: '',
        ...fields,
    } satisfies ReviewItem;
}

export function comment(fields: Partial<CommentJSON> & Pick<CommentJSON, 'id' | 'body'>) {
    return {
        author: 'bob',
        path: '',
        position: '',
        in_reply_to: 0,
        created_at: created(0.5),
        outdated: false,
        diff_hunk: '',
        review_id: 0,
        html_url: '',
        thread_id: '',
        resolved: false,
        resolved_by: '',
        reactions: [],
        ...fields,
    } satisfies CommentJSON;
}

// The PR's diff, file order as GitHub returns it. GitHub comment positions
// count from the first line after each file's first @@ header. Built from a
// line list so the single-space prefix of blank context lines is explicit.
export const WIDGETS_DIFF = [
    'diff --git a/README.md b/README.md',
    'index 5d1c2a1..9f0e7b3 100644',
    '--- a/README.md',
    '+++ b/README.md',
    '@@ -1,3 +1,5 @@',
    ' # widgets',
    ' ',
    ' A tiny example project.',
    '+',
    '+Run `bun src/main.ts` to print a greeting.',
    'diff --git a/src/greet.ts b/src/greet.ts',
    'index 1c4e9d2..7a2b8f0 100644',
    '--- a/src/greet.ts',
    '+++ b/src/greet.ts',
    '@@ -3,7 +3,8 @@',
    ' export interface Greeting {',
    '     name: string;',
    '+    punctuation: string;',
    ' }',
    ' ',
    ' export function formatGreeting(greeting: Greeting): string {',
    '-    return `Hello, ${greeting.name}!`;',
    '+    return `Hello, ${greeting.name}${greeting.punctuation}`;',
    ' }',
    'diff --git a/src/main.ts b/src/main.ts',
    'index 3b18e51..a1c9d2f 100644',
    '--- a/src/main.ts',
    '+++ b/src/main.ts',
    '@@ -1,3 +1,4 @@',
    " import { formatGreeting } from './greet';",
    ' ',
    "-console.log('hello');",
    "+const message = formatGreeting({ name: 'world', punctuation: '!' });",
    '+console.log(message);',
    '',
].join('\n');

// Two bumps in deps.txt, far enough apart for a hunk each, with lines 10–16
// of the file between the hunks: fewer than the 20 an expansion asks for.
const DEPS_DIFF = [
    'diff --git a/deps.txt b/deps.txt',
    'index 4e1d0b7..c8a3f52 100644',
    '--- a/deps.txt',
    '+++ b/deps.txt',
    '@@ -3,7 +3,7 @@',
    ' balanced-match 1.0.2',
    ' brace-expansion 2.0.1',
    ' chalk 5.3.0',
    '-commander 11.1.0',
    '+commander 12.1.0',
    ' debug 4.3.7',
    ' diff 7.0.0',
    ' escape-string-regexp 5.0.0',
    '@@ -17,7 +17,7 @@',
    ' minimatch 10.0.1',
    ' ms 2.1.3',
    ' picomatch 4.0.2',
    '-semver 7.6.0',
    '+semver 7.6.3',
    ' strip-json-comments 5.0.1',
    ' supports-color 9.4.0',
    ' to-regex-range 5.0.1',
    '',
].join('\n');

const GADGETS_DIFF = [
    'diff --git a/overflow.go b/overflow.go',
    'index 0a1b2c3..3c2b1a0 100644',
    '--- a/overflow.go',
    '+++ b/overflow.go',
    '@@ -1,3 +1,4 @@',
    ' package gadgets',
    ' ',
    '-const MaxWidth = 80',
    '+const MaxWidth = 120',
    // Far wider than half the window, for the split view's long-line handling.
    `+// ${'A line much wider than a split panel, so it has to scroll or wrap. '.repeat(4)}`,
    '',
].join('\n');

/** A plugin result whose markdown report is a heading and then `findings` bullets. */
function longReport(heading: string, findings: number) {
    const content = [
        `## ${heading}`,
        ...Array.from({ length: findings }, (_, i) => `- ${heading} finding ${i + 1}`),
    ].join('\n');
    return {
        result: content,
        status: 'success',
        body: { body_type: 'markdown', body_content: content },
        annotations: [],
    };
}

export function buildFixtures(): PRFixture[] {
    return [
        {
            // Rated by review-ease, which the fake serves while it is on
            // (E2E.SetReviewEase), as the server does. #40 has no rating.
            item: item({
                title: 'Add greeting helper',
                repo: 'widgets',
                number: 42,
                review_ease: 'easy',
                // Every check passed: no pill.
                ci_status: 'success',
            }),
            body: 'Adds a `formatGreeting` helper and uses it from the CLI.\n\nCloses #12.',
            baseRef: 'main',
            headRef: 'alice/greeting',
            repoPath: FIXTURE_REPO,
            diff: WIDGETS_DIFF,
            comments: [
                comment({
                    id: '5001',
                    author: 'bob',
                    body: 'Should punctuation have a default?',
                    path: 'src/greet.ts',
                    position: '3',
                    diff_hunk: [
                        '@@ -3,7 +3,8 @@',
                        ' export interface Greeting {',
                        '     name: string;',
                        '+    punctuation: string;',
                    ].join('\n'),
                    review_id: 700,
                    thread_id: 'PRRT_5001',
                }),
                comment({
                    id: '5002',
                    author: 'alice',
                    body: 'Callers always pass one today, so no.',
                    path: 'src/greet.ts',
                    position: '3',
                    in_reply_to: 5001,
                    thread_id: 'PRRT_5001',
                }),
            ],
            commits: [
                {
                    sha: 'c0ffee1a2b3c4d5e6f708192a3b4c5d6e7f80912',
                    message: 'Add formatGreeting\n\nOne place to build the greeting.',
                    author: 'Alice',
                    date: created(0.9),
                    url: 'https://github.com/acme/widgets/commit/c0ffee1a2b3c4d5e6f708192a3b4c5d6e7f80912',
                },
                {
                    sha: 'beef2a3b4c5d6e7f8091a2b3c4d5e6f708192a3b',
                    message: 'Use formatGreeting from the CLI',
                    author: 'Alice',
                    date: created(0.8),
                    url: 'https://github.com/acme/widgets/commit/beef2a3b4c5d6e7f8091a2b3c4d5e6f708192a3b',
                },
            ],
            reviews: [
                {
                    id: 700,
                    user: 'bob',
                    body: 'A couple of questions.',
                    state: 'COMMENTED',
                    submitted_at: created(0.5),
                    html_url: 'https://github.com/acme/widgets/pull/42#pullrequestreview-700',
                    reactions: [],
                },
            ],
            // bob, on Docs and Frontend, has reviewed, which took Docs's
            // request off; carol, on Frontend, is still asked, and so is erin,
            // who is on neither; nobody reviewing is on Platform.
            requestedReviewers: ['carol', 'erin'],
            reviewerTeams: [
                { name: 'Docs', slug: 'docs', org: 'acme', status: 'reviewed', members: ['bob'] },
                {
                    name: 'Frontend',
                    slug: 'frontend',
                    org: 'acme',
                    status: 'pending',
                    members: ['bob', 'carol'],
                },
                { name: 'Platform', slug: 'platform', org: 'acme', status: 'pending', members: [] },
            ],
            plugins: {
                summarize: {
                    result: 'This PR adds a greeting helper.',
                    status: 'success',
                    body: {
                        body_type: 'markdown',
                        body_content: '## Summary\n\nThis PR adds a **greeting helper**.',
                    },
                    annotations: [],
                },
            },
        },
        {
            item: item({
                title: 'Refactor build scripts',
                repo: 'widgets',
                number: 43,
                status: 'WAITING',
                tags: 'widgets,draft',
                author: 'dave',
                review_ease: 'medium',
            }),
            body: 'Work in progress.',
            baseRef: 'main',
            headRef: 'dave/build',
            repoPath: FIXTURE_REPO,
            diff: WIDGETS_DIFF,
            comments: [],
            reviews: [],
            // 201 + 101 lines: over the 300 past which the plugin output
            // starts collapsed, though neither report is on its own.
            plugins: {
                lint: longReport('Lint', 200),
                security: longReport('Security', 100),
            },
            // The decision said yes, and one check's rating held it back.
            autoApprove: {
                verdict: 'maybe',
                label: 'Maybe — give it a once-over',
                lowered: 'rated concerns by architecture',
                lowered_from: 'yes',
                checks: [
                    {
                        name: 'security',
                        status: 'success',
                        annotations: 0,
                        rating: 'pass',
                        notes: 'No security problems found.',
                    },
                    {
                        name: 'architecture',
                        status: 'success',
                        annotations: 1,
                        rating: 'concerns',
                        notes: '1 warning, `build.sh:4`: a second copy of the release steps.',
                    },
                    { name: 'lint', status: 'success', annotations: 0 },
                ],
            },
        },
        {
            item: item({
                title: 'Fix gadget overflow',
                repo: 'gadgets',
                number: 7,
                section: 'My PRs',
                section_priority: 2,
                author: 'carol',
                review_ease: 'hard',
                // GitHub reports its branch conflicts with main.
                merge_conflicts: true,
                // And two of its checks failed.
                ci_status: 'failure',
                ci_failed_checks: ['lint', 'unit tests'],
            }),
            body: 'Widens the gadget.',
            baseRef: 'main',
            headRef: 'carol/overflow',
            // Not cloned locally: the review view must disable LSP.
            repoPath: '',
            diff: GADGETS_DIFF,
            comments: [],
            reviews: [],
            plugins: {},
        },
        {
            item: item({
                title: 'Bump dependencies',
                repo: 'widgets',
                number: 40,
                section: 'Recently Merged',
                section_priority: 3,
                status: 'DONE',
                tags: 'widgets,merged',
                author: 'erin',
                created_at: created(9),
            }),
            body: 'Routine bump.',
            baseRef: 'main',
            headRef: 'erin/deps',
            repoPath: FIXTURE_REPO,
            diff: DEPS_DIFF,
            comments: [],
            reviews: [],
            plugins: {},
        },
    ];
}

// The comments-addressed report the fake backend serves for a PR: one item
// per thread root, outstanding unless resolved — the shape (not the rules) of
// what the Go server's ai package produces.
export function commentsAddressedReport(pr: PRFixture) {
    const roots = pr.comments.filter(c => c.in_reply_to === 0 && c.path !== '');
    const items = roots.map(root => {
        const thread = [root, ...pr.comments.filter(c => c.in_reply_to === Number(root.id))];
        const last = thread[thread.length - 1];
        const lastAuthor =
            last.author === pr.item.author ? `${last.author} (the author)` : last.author;
        return {
            root_comment_id: root.id,
            thread_id: root.thread_id || null,
            kind: 'thread',
            status: root.resolved ? 'addressed' : 'outstanding',
            source: 'github',
            rationale: root.resolved
                ? `Resolved on GitHub by ${root.resolved_by}.`
                : `Unresolved on GitHub, and ${lastAuthor} replied after the latest commit.`,
            author: root.author,
            excerpt: root.body,
            path: root.path,
            line: Number(root.position) || 0,
            outdated: root.outdated,
            resolved: root.resolved,
            resolved_by: root.resolved_by,
            replies: thread.length - 1,
            last_author: last.author,
            last_activity: last.created_at,
            html_url: root.html_url,
            // The server keeps the last 8 lines of an open thread's hunk.
            code_context:
                !root.resolved && root.diff_hunk
                    ? root.diff_hunk.split('\n').slice(-8).join('\n')
                    : undefined,
        };
    });
    const outstanding = items.filter(i => i.status === 'outstanding');
    const addressed = items.length - outstanding.length;
    const verdict =
        items.length === 0
            ? 'no-comments'
            : outstanding.length > 0
              ? 'outstanding'
              : 'all-addressed';
    const summary =
        verdict === 'no-comments'
            ? 'There are no review threads or conversation comments to address.'
            : verdict === 'all-addressed'
              ? `All ${items.length} item(s) are addressed.`
              : `${outstanding.length} outstanding of ${items.length} item(s); ${addressed} addressed.`;
    return {
        report: {
            verdict,
            summary,
            counts: {
                total: items.length,
                addressed,
                outstanding: outstanding.length,
                unclear: 0,
                by_model: 0,
            },
            items,
            change_requests: [],
            model: { consulted: false, mode: 'oneshot', asked: 0 },
            truncated: false,
            missing: [],
        },
        outstanding,
        // The markdown body, laid out as the server's renderCommentsReport does.
        body: [
            `**${summary}**`,
            ...reportSection('Outstanding', outstanding),
            ...reportSection(
                'Addressed',
                items.filter(i => i.status === 'addressed')
            ),
        ].join('\n'),
    };
}

function reportSection(
    title: string,
    items: { path: string; line: number; author: string; excerpt: string; rationale: string }[]
) {
    if (items.length === 0) return [];
    return [
        '',
        `### ${title} (${items.length})`,
        ...items.map(
            i =>
                `- **${i.path}:${i.line}** — ${i.author}: “${i.excerpt}” _(GitHub)_  \n  ${i.rationale}`
        ),
    ];
}
