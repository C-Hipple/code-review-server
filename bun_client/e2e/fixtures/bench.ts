// Data for the performance benchmark (`e2e/bench.ts`): the fake `crs` serves
// these in place of `prs.ts` when CRS_E2E_FIXTURES=bench. Two PRs whose diffs
// are real changes from this repository's history, read with git, each with
// review threads spread across its files so the comment paths are exercised:
//
//   acme/code-review-server#369 — 45 files, ~5,300 diff lines (66b0a47)
//   acme/code-review-server#367 — 14 files, ~1,900 diff lines (2425161)

import { execFileSync } from 'node:child_process';
import { resolve } from 'node:path';
import { comment, type CommentJSON, type PRFixture, type ReviewItem } from './prs';

const REPO_ROOT = resolve(import.meta.dirname, '../../..');
// The fake crs runs with a PATH of shims only (harness/start_server.ts), so
// the benchmark passes the git it found.
const GIT = process.env.CRS_E2E_GIT || 'git';

/** The diff a commit made, or a stub saying the history doesn't reach it. */
function commitDiff(commit: string): string {
    try {
        return execFileSync(GIT, ['diff', `${commit}~1`, commit], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            maxBuffer: 64 * 1024 * 1024,
            stdio: ['ignore', 'pipe', 'ignore'],
        });
    } catch {
        throw new Error(`bench fixture: this checkout's history doesn't reach ${commit}`);
    }
}

/** The PR's file at the commit, for hunk expansion. */
function fileAt(commit: string, path: string): string {
    try {
        return execFileSync(GIT, ['show', `${commit}:${path}`], {
            cwd: REPO_ROOT,
            encoding: 'utf8',
            maxBuffer: 64 * 1024 * 1024,
            stdio: ['ignore', 'pipe', 'ignore'],
        });
    } catch {
        return '';
    }
}

/**
 * Review threads on the diff: on every `every`th file, a thread at the third
 * row after its first hunk header, with a reply on every other one.
 */
function threads(diff: string, every: number): CommentJSON[] {
    const out: CommentJSON[] = [];
    const files = diff.split(/^(?=diff --git )/m).filter(Boolean);
    let id = 5000;
    files.forEach((section, i) => {
        if (i % every !== 0) return;
        const path = section.match(/^\+\+\+ b\/(.+)$/m)?.[1];
        const lines = section.split('\n');
        const header = lines.findIndex(l => l.startsWith('@@'));
        if (!path || header < 0 || lines.length < header + 4) return;
        const rootId = id++;
        out.push(
            comment({
                id: String(rootId),
                author: i % 2 ? 'bob' : 'carol',
                path,
                position: '3',
                body: `Should this handle the empty case too? (${path})`,
                diff_hunk: lines.slice(header, header + 4).join('\n'),
                thread_id: `T_${rootId}`,
            })
        );
        if (i % 2 === 0) {
            out.push(
                comment({
                    id: String(id++),
                    author: 'alice',
                    path,
                    position: '3',
                    in_reply_to: rootId,
                    body: 'Good catch, done in the next push.',
                    thread_id: `T_${rootId}`,
                })
            );
        }
    });
    return out;
}

function benchPR(
    fields: Pick<ReviewItem, 'title' | 'number'>,
    commit: string,
    threadEvery: number
): PRFixture {
    const diff = commitDiff(commit);
    const files: Record<string, string> = {};
    for (const m of diff.matchAll(/^\+\+\+ b\/(.+)$/gm)) files[m[1]] = fileAt(commit, m[1]);
    const owner = 'acme';
    const repo = 'code-review-server';
    return {
        item: {
            section: 'Needs Review',
            section_priority: 1,
            status: 'TODO',
            tags: repo,
            owner,
            repo,
            author: 'alice',
            url: `https://github.com/${owner}/${repo}/pull/${fields.number}`,
            release_status: '',
            review_ease: 'hard',
            created_at: new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString(),
            required_teams: [],
            merge_conflicts: false,
            ci_status: '',
            ...fields,
        },
        body: `Commit ${commit} of this repository, served as a PR for the benchmark.`,
        baseRef: 'main',
        headRef: `alice/pr-${fields.number}`,
        repoPath: '',
        diff,
        comments: threads(diff, threadEvery),
        reviews: [],
        plugins: {},
        files,
    };
}

export function buildFixtures(): PRFixture[] {
    return [
        benchPR(
            {
                title: 'Auto-approve: suggest per section whether a PR can be approved',
                number: 369,
            },
            '66b0a47',
            2
        ),
        benchPR(
            {
                title: 'Re-run a reviewed PR through every section, search sections included',
                number: 367,
            },
            '2425161',
            1
        ),
    ];
}
