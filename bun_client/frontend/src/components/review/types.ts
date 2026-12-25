import type { AutoApproveBadge } from '../../auto_approve_utils';
import { colors } from '../../design';
import type { PRAnnotation } from '../../plugin_utils';

// Above this many changed lines in a single file, the diff renders that file
// without per-line syntax highlighting to avoid thousands of Prism instances.
export const MAX_HIGHLIGHT_LINES_PER_FILE = 2000;

// Stable slug for in-page anchor IDs from file paths.
export const slugify = (s: string): string =>
    s.replace(/[^a-zA-Z0-9_-]+/g, '-').replace(/^-+|-+$/g, '');

// Strip HTML comments from text (e.g., <!-- comment -->)
export const stripHtmlComments = (text: string): string => {
    return text.replace(/<!--[\s\S]*?-->/g, '');
};

// One emoji's worth of reactions on a comment or review, with the logins
// behind it. The server normalises GitHub's GraphQL enum to the REST name
// ("+1", "heart") and carries the emoji itself so clients don't each keep a
// copy of the mapping. `count` is GitHub's total, which can exceed `users`
// when a reaction has more reactors than the server asks for.
export interface Reaction {
    content: string;
    emoji: string;
    users: string[];
    count: number;
    viewer_reacted: boolean;
}

export interface Comment {
    id: string;
    author: string;
    body: string;
    path: string;
    position: string;
    in_reply_to: number;
    created_at: string;
    outdated: boolean;
    diff_hunk: string;
    // The review this comment was submitted with (0 for standalone issue
    // comments and unsubmitted local comments). Lets the discussion panel group
    // "alice requested changes" together with the four comments she left.
    review_id?: number;
    html_url?: string;
    // Review-thread resolution, which only GitHub's GraphQL API reports. Absent
    // when the server could not fetch it, so treat undefined as "unknown", not
    // "unresolved".
    thread_id?: string;
    resolved?: boolean;
    resolved_by?: string;
    // Emoji reactions left on this comment. Absent when the server could not
    // fetch them; empty when nobody has reacted.
    reactions?: Reaction[];
}

export interface ReviewData {
    id: number;
    user: string;
    body: string;
    state: string;
    submitted_at: string;
    html_url: string;
    // Reactions on the review's own body, same shape as a comment's.
    reactions?: Reaction[];
}

// The plugin response contract lives in plugin_utils, alongside the helpers
// that interpret it; re-exported here so review components have one import.
export type {
    PluginAnnotation,
    PluginAutoApprove,
    PluginBody,
    PluginBodyType,
    PluginResult,
    PRAnnotation,
} from '../../plugin_utils';

// How much of a diff some of its files make up.
export interface DiffSize {
    files: number;
    additions: number;
    deletions: number;
}

export interface DiffBreakdown {
    code: DiffSize; // Everything that isn't a test
    tests: DiffSize;
    test_files: string[]; // The paths counted under tests
}

export interface PRMetadata {
    number: number;
    title: string;
    author: string;
    base_ref: string;
    head_ref: string;
    state: string;
    milestone: string;
    labels: string[];
    assignees: string[];
    reviewers: string[]; // Requested individual reviewers
    requested_teams: string[]; // Requested team reviewers
    approved_by: string[]; // Users who approved
    changes_requested_by: string[]; // Users who requested changes
    commented_by: string[]; // Users who commented
    dismissed_by?: string[]; // Users whose latest review was dismissed
    draft: boolean;
    ci_status: string;
    ci_failures: string[];
    body: string;
    url: string;
    repo_path: string;
    worktree_path: string;
    // The PR's size, as GitHub counts it. Absent from metadata a cycle cached.
    changed_files?: number;
    additions?: number;
    deletions?: number;
    // The same split into tests and the rest, counted from the diff.
    diff_breakdown?: DiffBreakdown;
    // When the PR was opened, merged and closed (RFC 3339), and who merged it:
    // the start and end of the timeline. Absent when unknown — metadata cached
    // before the server kept them, or a merger only a single-PR fetch names.
    created_at?: string;
    merged_at?: string;
    closed_at?: string;
    merged_by?: string;
    // The auto-approve verdict, when a section holding the PR turns that on.
    auto_approve?: AutoApproveBadge | null;
    // Every team asked to review the PR, each with the reviewers on it, as the
    // server works out from GitHub's team members. Absent when the PR has no
    // teams, and from an older server, where requested_teams names them.
    reviewer_teams?: ReviewerTeam[];
    // True when the PR is pinned in the server DB.
    pinned?: boolean;
}

// A team asked to review the PR (server/reviewer_teams.go): where its review
// stands and the PR's reviewers on it — asked for a review or having given one,
// the author left out. A reviewer on several of the PR's teams is a member of
// each; `members` is empty when none is, or the server can't list the team.
export interface ReviewerTeam {
    name: string;
    slug: string;
    org: string;
    // "pending" | "approved" | "changes_requested" | "reviewed"
    status: string;
    members: string[];
}

// One of the PR's commits, oldest first as GitHub lists them. `author` is the
// commit's author name (not a login) and `date` its author date.
export interface CommitInfo {
    sha: string;
    message: string;
    author: string;
    date: string;
    url: string;
}

export interface PRResponse {
    content: string;
    diff: string;
    // The head `diff` is of. Absent from older servers.
    head_sha?: string;
    comments: Comment[];
    outdated_comments: Comment[];
    reviews: ReviewData[];
    // Absent from a reply that doesn't carry the PR (and from older servers).
    commits?: CommitInfo[];
    metadata: PRMetadata;
    feedback: string;
    // Annotations from every plugin that has already run for this PR, each
    // tagged with its source plugin. The review view builds the same list from
    // the plugin outputs it loads (see annotation_utils) so a plugin rerun
    // refreshes the diff, and reads this field for clients that don't.
    annotations?: PRAnnotation[];
    // Only set by SyncPR: true when the sync pulled in a new head SHA or new comments.
    updated?: boolean;
    // Only set by SubmitReview: replies GitHub refused. The local comments
    // behind them are still pending, so the review did not go out whole.
    failed_replies?: string[];
}

// Map file extensions to Prism language identifiers
export const getLanguageFromFilename = (filename: string): string => {
    const ext = filename.split('.').pop()?.toLowerCase() || '';
    const languageMap: Record<string, string> = {
        // JavaScript/TypeScript
        js: 'javascript',
        jsx: 'jsx',
        ts: 'typescript',
        tsx: 'tsx',
        mjs: 'javascript',
        cjs: 'javascript',
        // Web
        html: 'html',
        htm: 'html',
        css: 'css',
        scss: 'scss',
        sass: 'sass',
        less: 'less',
        json: 'json',
        xml: 'xml',
        svg: 'xml',
        // Backend
        py: 'python',
        rb: 'ruby',
        go: 'go',
        rs: 'rust',
        java: 'java',
        kt: 'kotlin',
        scala: 'scala',
        php: 'php',
        c: 'c',
        h: 'c',
        cpp: 'cpp',
        cc: 'cpp',
        cxx: 'cpp',
        hpp: 'cpp',
        cs: 'csharp',
        swift: 'swift',
        // Shell/Config
        sh: 'bash',
        bash: 'bash',
        zsh: 'bash',
        fish: 'bash',
        ps1: 'powershell',
        yaml: 'yaml',
        yml: 'yaml',
        toml: 'toml',
        ini: 'ini',
        conf: 'ini',
        // Data/Docs
        md: 'markdown',
        mdx: 'markdown',
        sql: 'sql',
        graphql: 'graphql',
        gql: 'graphql',
        // Other
        dockerfile: 'docker',
        makefile: 'makefile',
        lua: 'lua',
        r: 'r',
        dart: 'dart',
        ex: 'elixir',
        exs: 'elixir',
        erl: 'erlang',
        hrl: 'erlang',
        clj: 'clojure',
        vim: 'vim',
        el: 'lisp',
        lisp: 'lisp',
        hs: 'haskell',
        ml: 'ocaml',
        proto: 'protobuf',
    };

    // Handle special filenames
    const basename = filename.split('/').pop()?.toLowerCase() || '';
    if (basename === 'dockerfile') return 'docker';
    if (basename === 'makefile' || basename === 'gnumakefile') return 'makefile';
    if (basename.endsWith('.d.ts')) return 'typescript';

    return languageMap[ext] || 'text';
};

// Get icon and color for file status
export const getFileStatusInfo = (status?: 'modified' | 'new' | 'deleted' | 'renamed') => {
    switch (status) {
        case 'new':
            return {
                icon: '+',
                label: 'new file',
                color: colors.success,
                bg: colors.bgSuccessDim,
            };
        case 'deleted':
            return {
                icon: '−',
                label: 'deleted',
                color: colors.danger,
                bg: colors.bgDangerDim,
            };
        case 'renamed':
            return {
                icon: '→',
                label: 'renamed',
                color: colors.warning,
                bg: colors.bgWarningDim,
            };
        default:
            return {
                icon: '●',
                label: 'modified',
                color: colors.accent,
                bg: colors.bgInfoDimStrong,
            };
    }
};
