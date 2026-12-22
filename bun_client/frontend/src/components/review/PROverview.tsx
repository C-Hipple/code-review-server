import { type ReactNode, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { authorHue, authorInitials, displayAuthor } from '../../comment_tray_utils';
import {
    buildReplyTree,
    flattenReplyTree,
    relativeTime,
    type ThreadSummary,
} from '../../discussion_utils';
import {
    buildPRTimeline,
    commitBody,
    commitTitle,
    foldTimeline,
    hunkTail,
    reviewerGroups,
    shortSha,
    summarizeTimeline,
    type CommitsEvent,
    type ReviewerStanding,
    type ReviewEvent,
    type TeamStanding,
    type TimelineEvent,
} from '../../pr_timeline';
import GitHubMarkdown from '../GitHubMarkdown';
import LineCounts from './LineCounts';
import Reactions from './Reactions';
import ThreadComposer, { type ThreadComposerState } from './ThreadComposer';
import {
    type Comment,
    type CommitInfo,
    type DiffSize,
    type PRMetadata,
    type ReviewData,
    stripHtmlComments,
} from './types';

interface PROverviewProps {
    metadata: PRMetadata;
    reviews: ReviewData[];
    comments: Comment[];
    outdatedComments: Comment[];
    commits: CommitInfo[];
    // The Conversation's timeline is folded away; the title, the description
    // and the sidebar stay.
    collapsed: boolean;
    onToggleCollapsed: () => void;
    // Take the diff to a thread's line and open it in the comment tray.
    onOpenThread: (rootId: string, path: string) => void;
    // A reply, edit or delete is in flight.
    busy?: boolean;
    // Thread ID currently being resolved/unresolved on GitHub, if any.
    resolvingThreadId?: string | null;
    // Resolve to true once the comment is saved, so the composer can close.
    onReply?: (thread: ThreadSummary, body: string) => Promise<boolean>;
    onEdit?: (comment: Comment, body: string) => Promise<boolean>;
    onDelete?: (comment: Comment) => void;
    onResolve?: (thread: ThreadSummary, resolve: boolean) => Promise<void>;
    // The review toolbar's actions, shown down the sidebar under the
    // reviewers while the toolbar itself is low in the window or below it.
    sideActions?: ReactNode;
    // Pin or unpin the PR in the server DB.
    onTogglePin?: () => void;
    pinBusy?: boolean;
}

// The PR's size for LineCounts: the split when some of it is tests, else the
// forge's own totals.
function lineCounts(metadata: PRMetadata): { code: DiffSize; tests: DiffSize } {
    const split = metadata.diff_breakdown;
    if (split && split.tests.files > 0) return split;
    return {
        code: {
            files: metadata.changed_files ?? 0,
            additions: metadata.additions ?? 0,
            deletions: metadata.deletions ?? 0,
        },
        tests: { files: 0, additions: 0, deletions: 0 },
    };
}

interface ThreadActions {
    composer: ThreadComposerState | null;
    busy: boolean;
    resolvingThreadId: string | null;
    onStartReply?: (thread: ThreadSummary) => void;
    onStartEdit?: (thread: ThreadSummary, comment: Comment) => void;
    onChangeComposer: (body: string) => void;
    onCancelComposer: () => void;
    onSubmitComposer: (thread: ThreadSummary) => void;
    onDelete?: (comment: Comment) => void;
    onResolve?: (thread: ThreadSummary, resolve: boolean) => Promise<void>;
}

const fullTime = (iso: string): string | undefined =>
    iso && !iso.startsWith('0001') ? new Date(iso).toLocaleString() : undefined;

function Time({ iso }: { iso: string }) {
    const rel = relativeTime(iso);
    if (!rel) return null;
    return (
        <time className="tl-time" dateTime={iso} title={fullTime(iso)}>
            {rel}
        </time>
    );
}

function Avatar({ login, size = 32 }: { login: string; size?: number }) {
    const local = login === 'local';
    return (
        <span
            className={'ct-avatar tl-avatar' + (local ? ' is-you' : '')}
            style={
                {
                    ...(local ? {} : { '--ct-hue': authorHue(login) }),
                    width: size,
                    height: size,
                    fontSize: local ? Math.round(size * 0.36) : Math.round(size * 0.4),
                } as React.CSSProperties
            }
            aria-hidden="true"
        >
            {authorInitials(login)}
        </span>
    );
}

// A body as people wrote it. HTML comments (templates' hidden prompts, bots'
// bookkeeping) are taken out, as GitHub hides them.
function Body({ text }: { text: string }) {
    return (
        <div className="pr-description tl-markdown">
            <GitHubMarkdown>{stripHtmlComments(text)}</GitHubMarkdown>
        </div>
    );
}

const STATE_LABEL: Record<string, { label: string; icon: string }> = {
    open: { label: 'Open', icon: '○' },
    draft: { label: 'Draft', icon: '◌' },
    merged: { label: 'Merged', icon: '⑂' },
    closed: { label: 'Closed', icon: '✕' },
};

function stateKey(metadata: PRMetadata): string {
    const state = (metadata.state || '').toLowerCase();
    if (state === 'merged' || metadata.merged_at) return 'merged';
    if (state === 'closed') return 'closed';
    return metadata.draft ? 'draft' : 'open';
}

function ciKind(status: string): 'success' | 'failure' | 'pending' | 'neutral' {
    const s = status.toLowerCase();
    if (s.startsWith('success') || s.startsWith('passed')) return 'success';
    if (s.startsWith('failure') || s.startsWith('failed') || s.startsWith('error'))
        return 'failure';
    if (s.startsWith('pending') || s.startsWith('running')) return 'pending';
    return 'neutral';
}

const CI_ICON = { success: '✓', failure: '✗', pending: '●', neutral: '○' } as const;

function CopyLink({ url }: { url: string }) {
    const [copied, setCopied] = useState(false);
    return (
        <button
            type="button"
            className="pro-btn"
            onClick={() =>
                navigator.clipboard.writeText(url).then(() => {
                    setCopied(true);
                    setTimeout(() => setCopied(false), 2000);
                })
            }
            title="Copy the PR's URL"
        >
            {copied ? '✓ Copied' : '⎘ Copy URL'}
        </button>
    );
}

// ── Timeline events ─────────────────────────────────────────────────────────

// The description: what the PR is, so it leads the overview under the title
// rather than sitting in the timeline as one more comment. A long one is cut
// off with a fade and opened in place, rather than scrolled inside a box.
function Description({ body }: { body: string }) {
    const [expanded, setExpanded] = useState(false);
    const [overflows, setOverflows] = useState(false);
    const bodyRef = useRef<HTMLDivElement | null>(null);
    const text = stripHtmlComments(body).trim();
    useLayoutEffect(() => {
        const el = bodyRef.current;
        if (!el) return;
        const measure = () => setOverflows(el.scrollHeight > el.clientHeight + 4);
        measure();
        const ro = new ResizeObserver(measure);
        ro.observe(el);
        return () => ro.disconnect();
    }, [text]);
    return (
        <section className="pro-description" aria-label="Description">
            {text ? (
                <>
                    <div
                        ref={bodyRef}
                        className={
                            'pro-description-body' +
                            (expanded ? ' is-expanded' : overflows ? ' is-clamped' : '')
                        }
                    >
                        <Body text={body} />
                    </div>
                    {(overflows || expanded) && (
                        <button
                            type="button"
                            className="pro-more"
                            onClick={() => setExpanded(e => !e)}
                            aria-expanded={expanded}
                        >
                            {expanded ? 'Show less' : 'Show the full description'}
                        </button>
                    )}
                </>
            ) : (
                <div className="pro-description-empty">No description provided.</div>
            )}
        </section>
    );
}

// Where the history starts. The description it was opened with is drawn
// above the timeline, so this is one line, like the other events.
function OpenedItem({ author, timestamp }: { author: string; timestamp: string }) {
    return (
        <li className="tl-item tl-event">
            <span className="tl-marker">
                <span className="tl-icon tl-icon-opened" aria-hidden="true">
                    ⑂
                </span>
            </span>
            <div className="tl-event-main">
                <div className="tl-event-line">
                    <Avatar login={author} size={20} />
                    <span className="tl-author">{author}</span> opened this pull request
                    <Time iso={timestamp} />
                </div>
            </div>
        </li>
    );
}

function CommentItem({ comment }: { comment: Comment }) {
    return (
        <li className="tl-item">
            <span className="tl-marker">
                <Avatar login={comment.author} />
            </span>
            <div className="tl-card">
                <div className="tl-card-head">
                    <span className="tl-head-text">
                        <span className="tl-author">{comment.author}</span>
                        <span>commented</span>
                        <Time iso={comment.created_at} />
                    </span>
                    {comment.html_url && (
                        <a
                            className="tl-head-link"
                            href={comment.html_url}
                            target="_blank"
                            rel="noopener noreferrer"
                            title="Open on GitHub"
                        >
                            ↗
                        </a>
                    )}
                </div>
                <div className="tl-card-body">
                    <Body text={comment.body} />
                    <Reactions reactions={comment.reactions} />
                </div>
            </div>
        </li>
    );
}

function CommitRow({ commit, showAuthor }: { commit: CommitInfo; showAuthor: boolean }) {
    const [open, setOpen] = useState(false);
    const body = commitBody(commit.message);
    return (
        <li className="tl-commit">
            <span className="tl-commit-dot" aria-hidden="true" />
            <div className="tl-commit-main">
                <div className="tl-commit-line">
                    <span className="tl-commit-title" title={commit.message}>
                        {commitTitle(commit.message)}
                    </span>
                    {body && (
                        <button
                            type="button"
                            className="tl-commit-expand"
                            onClick={() => setOpen(o => !o)}
                            aria-expanded={open}
                            title={open ? 'Hide the commit message' : 'Show the commit message'}
                        >
                            …
                        </button>
                    )}
                    {showAuthor && <span className="tl-commit-author">{commit.author}</span>}
                    {commit.url ? (
                        <a
                            className="tl-sha"
                            href={commit.url}
                            target="_blank"
                            rel="noopener noreferrer"
                            title={commit.sha}
                        >
                            {shortSha(commit.sha)}
                        </a>
                    ) : (
                        <code className="tl-sha" title={commit.sha}>
                            {shortSha(commit.sha)}
                        </code>
                    )}
                </div>
                {open && <pre className="tl-commit-body">{body}</pre>}
            </div>
        </li>
    );
}

function CommitsItem({ event }: { event: CommitsEvent }) {
    const authors = Array.from(new Set(event.commits.map(c => c.author).filter(Boolean)));
    const n = event.commits.length;
    const what = `${n} commit${n === 1 ? '' : 's'}`;
    return (
        <li className="tl-item tl-event">
            <span className="tl-marker">
                <span className="tl-icon tl-icon-commit" aria-hidden="true" />
            </span>
            <div className="tl-event-main">
                <div className="tl-event-line">
                    {authors.length === 1 ? (
                        <>
                            <span className="tl-author">{authors[0]}</span> added {what}
                        </>
                    ) : (
                        <>{what} added</>
                    )}
                    <Time iso={event.timestamp} />
                </div>
                <ul className="tl-commits">
                    {event.commits.map(c => (
                        <CommitRow key={c.sha} commit={c} showAuthor={authors.length > 1} />
                    ))}
                </ul>
            </div>
        </li>
    );
}

function HunkQuote({ hunk }: { hunk: string }) {
    const lines = hunkTail(hunk);
    if (lines.length === 0) return null;
    return (
        <div className="tl-hunk">
            {lines.map((l, i) => (
                <div key={i} className={`tl-hunk-line is-${l.kind}`}>
                    <span className="tl-hunk-sign" aria-hidden="true">
                        {l.kind === 'addition' ? '+' : l.kind === 'deletion' ? '−' : ' '}
                    </span>
                    <code>{l.text || ' '}</code>
                </div>
            ))}
        </div>
    );
}

function ThreadChips({ thread }: { thread: ThreadSummary }) {
    return (
        <>
            {thread.pending && (
                <span className="ct-chip ct-chip-pending" title="Goes out with your next review">
                    Pending
                </span>
            )}
            {thread.outdated && (
                <span
                    className="ct-chip ct-chip-outdated"
                    title="These lines are no longer in the current diff"
                >
                    Outdated
                </span>
            )}
            {thread.resolved && (
                <span
                    className="ct-chip ct-chip-resolved"
                    title={
                        thread.resolvedBy
                            ? `Resolved by ${thread.resolvedBy}`
                            : 'Conversation resolved'
                    }
                >
                    ✓ Resolved
                </span>
            )}
        </>
    );
}

function ThreadComment({
    comment,
    depth,
    busy,
    onStartEdit,
    onDelete,
}: {
    comment: Comment;
    depth: number;
    busy: boolean;
    onStartEdit?: (comment: Comment) => void;
    onDelete?: (comment: Comment) => void;
}) {
    const local = comment.author === 'local';
    return (
        <div className="tl-thread-comment" style={{ marginLeft: Math.min(depth, 3) * 20 }}>
            <Avatar login={comment.author} size={22} />
            <div className="tl-thread-comment-main">
                <div className="tl-thread-comment-meta">
                    <span className="tl-author">{displayAuthor(comment.author)}</span>
                    <Time iso={comment.created_at} />
                    {local && (onStartEdit || onDelete) && (
                        <span className="ct-comment-actions">
                            {onStartEdit && (
                                <button
                                    type="button"
                                    className="ct-link-btn"
                                    disabled={busy}
                                    onClick={() => onStartEdit(comment)}
                                >
                                    Edit
                                </button>
                            )}
                            {onDelete && (
                                <button
                                    type="button"
                                    className="ct-link-btn ct-danger"
                                    disabled={busy}
                                    title="Delete local comment"
                                    onClick={() => onDelete(comment)}
                                >
                                    Delete
                                </button>
                            )}
                        </span>
                    )}
                </div>
                <Body text={comment.body} />
                <Reactions reactions={comment.reactions} compact />
            </div>
        </div>
    );
}

function ThreadHead({
    thread,
    onOpenThread,
    children,
}: {
    thread: ThreadSummary;
    onOpenThread: (rootId: string, path: string) => void;
    children?: React.ReactNode;
}) {
    return (
        <div className="tl-thread-head">
            <button
                type="button"
                className="tl-path"
                onClick={() => onOpenThread(thread.rootId, thread.path)}
                title={`Show ${thread.path} in the diff, with this thread in the comment tray`}
            >
                {thread.path || 'general comment'}
            </button>
            <ThreadChips thread={thread} />
            {children}
        </div>
    );
}

// A review thread as GitHub quotes it in the timeline: its file, the lines it
// was left on, and the conversation. A resolved one starts folded unless it
// has a pending reply waiting to go out.
function TimelineThread({
    thread,
    onOpenThread,
    threadActions,
}: {
    thread: ThreadSummary;
    onOpenThread: (rootId: string, path: string) => void;
    threadActions: ThreadActions;
}) {
    const [open, setOpen] = useState(!thread.resolved || thread.pending);
    const nodes = useMemo(() => flattenReplyTree(buildReplyTree(thread.comments)), [thread]);
    const root = thread.comments[0];
    const {
        composer,
        busy,
        resolvingThreadId,
        onStartReply,
        onStartEdit,
        onChangeComposer,
        onCancelComposer,
        onSubmitComposer,
        onDelete,
        onResolve,
    } = threadActions;
    const composingHere = composer?.rootId === thread.rootId;
    const canReply = Boolean(onStartReply && thread.path !== '');
    const canResolve = Boolean(onResolve && thread.threadId);
    const actionsDisabled = busy || Boolean(resolvingThreadId);
    return (
        <div className={'tl-thread' + (thread.resolved ? ' is-resolved' : '')}>
            <ThreadHead thread={thread} onOpenThread={onOpenThread}>
                {!open && (
                    <span className="tl-thread-who">
                        {thread.participants.map(displayAuthor).join(', ')}
                    </span>
                )}
                <button
                    type="button"
                    className="tl-thread-toggle"
                    onClick={() => setOpen(o => !o)}
                    aria-expanded={open}
                >
                    {open
                        ? 'Hide'
                        : `Show ${thread.comments.length === 1 ? 'comment' : `${thread.comments.length} comments`}`}
                </button>
            </ThreadHead>
            {open && (
                <>
                    <HunkQuote hunk={root.diff_hunk} />
                    <div className="tl-thread-comments">
                        {nodes.map(({ comment, depth }) => (
                            <ThreadComment
                                key={comment.id}
                                comment={comment}
                                depth={depth}
                                busy={busy}
                                onStartEdit={onStartEdit ? c => onStartEdit(thread, c) : undefined}
                                onDelete={onDelete}
                            />
                        ))}
                    </div>
                    {(composingHere || canReply || canResolve) && (
                        <div className="tl-thread-reply">
                            {composingHere ? (
                                <ThreadComposer
                                    mode={composer.mode}
                                    body={composer.body}
                                    busy={busy}
                                    onChange={onChangeComposer}
                                    onCancel={onCancelComposer}
                                    onSubmit={() => onSubmitComposer(thread)}
                                />
                            ) : (
                                <div className="ct-thread-footer">
                                    {canReply && (
                                        <button
                                            type="button"
                                            className="ct-reply-prompt"
                                            disabled={actionsDisabled}
                                            onClick={() => onStartReply?.(thread)}
                                        >
                                            Reply…
                                        </button>
                                    )}
                                    {canResolve && (
                                        <button
                                            type="button"
                                            className="ct-resolve-btn"
                                            disabled={actionsDisabled}
                                            title={
                                                thread.resolved
                                                    ? 'Unresolve conversation on GitHub'
                                                    : 'Resolve conversation on GitHub'
                                            }
                                            onClick={() => onResolve?.(thread, !thread.resolved)}
                                        >
                                            {resolvingThreadId === thread.threadId
                                                ? thread.resolved
                                                    ? 'Unresolving…'
                                                    : 'Resolving…'
                                                : thread.resolved
                                                  ? 'Unresolve'
                                                  : 'Resolve'}
                                        </button>
                                    )}
                                </div>
                            )}
                        </div>
                    )}
                </>
            )}
        </div>
    );
}

const REVIEW_VERB: Record<string, { verb: string; icon: string; tone: string }> = {
    APPROVED: { verb: 'approved these changes', icon: '✓', tone: 'success' },
    CHANGES_REQUESTED: { verb: 'requested changes', icon: '±', tone: 'danger' },
    DISMISSED: { verb: 'left a review, since dismissed', icon: '⊘', tone: 'muted' },
    PENDING: { verb: 'has a review in progress', icon: '…', tone: 'muted' },
    COMMENTED: { verb: 'reviewed', icon: '👁', tone: 'muted' },
};

function ReviewItem({
    event,
    onOpenThread,
    threadActions,
}: {
    event: ReviewEvent;
    onOpenThread: (rootId: string, path: string) => void;
    threadActions: ThreadActions;
}) {
    const v = REVIEW_VERB[event.state] ?? REVIEW_VERB.COMMENTED;
    const body = stripHtmlComments(event.body).trim();
    const hasContent = body || event.threads.length > 0;
    return (
        <li className={'tl-item tl-event' + (hasContent ? ' has-content' : '')}>
            <span className="tl-marker">
                <span className={`tl-icon tl-icon-${v.tone}`} aria-hidden="true">
                    {v.icon}
                </span>
            </span>
            <div className="tl-event-main">
                <div className="tl-event-line">
                    <Avatar login={event.author} size={20} />
                    <span className="tl-author">{event.author}</span> {v.verb}
                    <Time iso={event.timestamp} />
                    {event.htmlUrl && (
                        <a
                            className="tl-head-link"
                            href={event.htmlUrl}
                            target="_blank"
                            rel="noopener noreferrer"
                            title="Open on GitHub"
                        >
                            ↗
                        </a>
                    )}
                </div>
                {body && (
                    <div className={`tl-card tl-review-body is-${v.tone}`}>
                        <div className="tl-card-body">
                            <Body text={event.body} />
                            <Reactions reactions={event.reactions} />
                        </div>
                    </div>
                )}
                {event.threads.map(t => (
                    <TimelineThread
                        key={t.rootId}
                        thread={t}
                        onOpenThread={onOpenThread}
                        threadActions={threadActions}
                    />
                ))}
            </div>
        </li>
    );
}

function EndItem({ event }: { event: Extract<TimelineEvent, { kind: 'merged' | 'closed' }> }) {
    const merged = event.kind === 'merged';
    return (
        <li className="tl-item tl-event tl-end">
            <span className="tl-marker">
                <span
                    className={`tl-icon ${merged ? 'tl-icon-merged' : 'tl-icon-danger'}`}
                    aria-hidden="true"
                >
                    {merged ? '⑂' : '✕'}
                </span>
            </span>
            <div className="tl-event-main">
                <div className="tl-event-line">
                    {merged ? (
                        event.author ? (
                            <>
                                <span className="tl-author">{event.author}</span> merged this into{' '}
                                <code className="tl-ref">{event.baseRef}</code>
                            </>
                        ) : (
                            <>
                                Merged into <code className="tl-ref">{event.baseRef}</code>
                            </>
                        )
                    ) : (
                        <>Closed without merging</>
                    )}
                    <Time iso={event.timestamp} />
                </div>
            </div>
        </li>
    );
}

function EventItem({
    event,
    onOpenThread,
    threadActions,
}: {
    event: TimelineEvent;
    onOpenThread: (rootId: string, path: string) => void;
    threadActions: ThreadActions;
}) {
    switch (event.kind) {
        case 'opened':
            return <OpenedItem author={event.author} timestamp={event.timestamp} />;
        case 'comment':
            return <CommentItem comment={event.comment} />;
        case 'commits':
            return <CommitsItem event={event} />;
        case 'review':
            return (
                <ReviewItem
                    event={event}
                    onOpenThread={onOpenThread}
                    threadActions={threadActions}
                />
            );
        case 'merged':
        case 'closed':
            return <EndItem event={event} />;
    }
}

function Timeline({
    events,
    onOpenThread,
    threadActions,
}: {
    events: TimelineEvent[];
    onOpenThread: (rootId: string, path: string) => void;
    threadActions: ThreadActions;
}) {
    const [showAll, setShowAll] = useState(false);
    const folded = foldTimeline(events);
    const visible = showAll || folded.hidden.length === 0;
    return (
        <ol className="tl" aria-label="Timeline">
            {(visible ? events : folded.head).map(e => (
                <EventItem
                    key={e.key}
                    event={e}
                    onOpenThread={onOpenThread}
                    threadActions={threadActions}
                />
            ))}
            {!visible && (
                <li className="tl-item tl-fold">
                    <span className="tl-marker" />
                    <button type="button" className="tl-fold-btn" onClick={() => setShowAll(true)}>
                        Show {folded.hidden.length} earlier event
                        {folded.hidden.length === 1 ? '' : 's'}
                    </button>
                </li>
            )}
            {!visible &&
                folded.tail.map(e => (
                    <EventItem
                        key={e.key}
                        event={e}
                        onOpenThread={onOpenThread}
                        threadActions={threadActions}
                    />
                ))}
        </ol>
    );
}

// ── Sidebar ─────────────────────────────────────────────────────────────────

interface StandingMark {
    icon: string;
    title: string;
    tone: string;
}

const STANDING: Record<ReviewerStanding['state'], StandingMark> = {
    approved: { icon: '✓', title: 'Approved', tone: 'success' },
    changes_requested: { icon: '±', title: 'Requested changes', tone: 'danger' },
    commented: { icon: '💬', title: 'Left review comments', tone: 'muted' },
    dismissed: { icon: '⊘', title: 'Review dismissed', tone: 'muted' },
    requested: { icon: '●', title: 'Review requested — awaiting their review', tone: 'warning' },
};

const TEAM_STANDING: Record<TeamStanding['state'], StandingMark> = {
    approved: { icon: '✓', title: 'A member approved', tone: 'success' },
    changes_requested: { icon: '±', title: 'A member requested changes', tone: 'danger' },
    requested: {
        icon: '●',
        title: "Review requested — awaiting a member's review",
        tone: 'warning',
    },
    reviewed: {
        icon: '✓',
        title: "Reviewed — GitHub took the request off, but who reviewed for the team isn't known",
        tone: 'neutral',
    },
};

function Standing({ mark }: { mark: StandingMark }) {
    return (
        <span className={`pro-standing is-${mark.tone}`} title={mark.title} aria-label={mark.title}>
            {mark.icon}
        </span>
    );
}

function ReviewerRow({ reviewer }: { reviewer: ReviewerStanding }) {
    return (
        <li>
            <Avatar login={reviewer.login} size={20} />
            <span className="pro-reviewer-name">{reviewer.login}</span>
            <Standing mark={STANDING[reviewer.state]} />
        </li>
    );
}

// A team asked to review the PR, with the reviewers on it on a branch below,
// as GitHub's sidebar draws them.
function TeamRow({ team }: { team: TeamStanding }) {
    return (
        <li className="pro-team">
            <div className="pro-team-row">
                <span className="pro-team-icon" aria-hidden="true">
                    ⚇
                </span>
                <span className="pro-reviewer-name" title={`Team ${team.ref || team.name}`}>
                    {team.name}
                </span>
                <Standing mark={TEAM_STANDING[team.state]} />
            </div>
            {team.members.length > 0 && (
                <ul
                    className="pro-reviewers pro-team-members"
                    aria-label={`Reviewers on ${team.name}`}
                >
                    {team.members.map(m => (
                        <ReviewerRow key={m.login} reviewer={m} />
                    ))}
                </ul>
            )}
        </li>
    );
}

function Sidebar({ metadata, actions }: { metadata: PRMetadata; actions?: ReactNode }) {
    const { teams, reviewers } = reviewerGroups(metadata);
    const ci = metadata.ci_status ? ciKind(metadata.ci_status) : null;
    return (
        <aside className="pro-side" aria-label="Pull request details">
            <section className="pro-side-section">
                <h3>Reviewers</h3>
                {teams.length === 0 && reviewers.length === 0 ? (
                    <div className="pro-side-empty">No reviews yet</div>
                ) : (
                    <ul className="pro-reviewers" aria-label="Reviewers">
                        {teams.map(t => (
                            <TeamRow key={`team:${t.key}`} team={t} />
                        ))}
                        {reviewers.map(r => (
                            <ReviewerRow key={r.login} reviewer={r} />
                        ))}
                    </ul>
                )}
            </section>
            {actions && (
                <section className="pro-side-section" aria-label="Review actions">
                    <h3>Review</h3>
                    <div className="pro-side-actions">{actions}</div>
                </section>
            )}
            {ci && (
                <section className="pro-side-section">
                    <h3>Checks</h3>
                    <div className={`pro-ci is-${ci}`}>
                        {CI_ICON[ci]} {metadata.ci_status}
                    </div>
                    {metadata.ci_failures?.length > 0 && (
                        <ul className="pro-ci-failures">
                            {metadata.ci_failures.map((f, i) => (
                                <li key={i}>{f}</li>
                            ))}
                        </ul>
                    )}
                </section>
            )}
            {metadata.assignees?.length > 0 && (
                <section className="pro-side-section">
                    <h3>Assignees</h3>
                    <ul className="pro-reviewers">
                        {metadata.assignees.map(a => (
                            <li key={a}>
                                <Avatar login={a} size={20} />
                                <span className="pro-reviewer-name">{a}</span>
                            </li>
                        ))}
                    </ul>
                </section>
            )}
            {metadata.labels?.length > 0 && (
                <section className="pro-side-section">
                    <h3>Labels</h3>
                    <div className="pro-labels">
                        {metadata.labels.map(l => (
                            <span key={l} className="pro-label">
                                {l}
                            </span>
                        ))}
                    </div>
                </section>
            )}
            {metadata.milestone && (
                <section className="pro-side-section">
                    <h3>Milestone</h3>
                    <div className="pro-side-text">{metadata.milestone}</div>
                </section>
            )}
        </aside>
    );
}

// ── The overview ────────────────────────────────────────────────────────────

// The top of a review: the PR's title and one line saying what it is, its
// description, and its Conversation — everything since it was opened, in
// order — beside who is reviewing it. The Conversation folds away; the
// description stays, as what the PR is.
export default function PROverview({
    metadata,
    reviews,
    comments,
    outdatedComments,
    commits,
    collapsed,
    onToggleCollapsed,
    onOpenThread,
    busy = false,
    resolvingThreadId = null,
    onReply,
    onEdit,
    onDelete,
    onResolve,
    sideActions,
    onTogglePin,
    pinBusy = false,
}: PROverviewProps) {
    const [composer, setComposer] = useState<ThreadComposerState | null>(null);
    useEffect(() => {
        setComposer(null);
    }, [metadata.url, metadata.number]);

    const submitComposer = async (thread: ThreadSummary) => {
        if (!composer || !composer.body.trim()) return;
        const ok =
            composer.mode === 'edit' && composer.comment
                ? onEdit
                    ? await onEdit(composer.comment, composer.body)
                    : false
                : onReply
                  ? await onReply(thread, composer.body)
                  : false;
        if (ok) setComposer(null);
    };

    const threadActions: ThreadActions = {
        composer,
        busy,
        resolvingThreadId,
        onStartReply: onReply
            ? thread => setComposer({ rootId: thread.rootId, mode: 'reply', body: '' })
            : undefined,
        onStartEdit: onEdit
            ? (thread, comment) =>
                  setComposer({
                      rootId: thread.rootId,
                      mode: 'edit',
                      comment,
                      body: comment.body,
                  })
            : undefined,
        onChangeComposer: body => setComposer(prev => (prev ? { ...prev, body } : prev)),
        onCancelComposer: () => setComposer(null),
        onSubmitComposer: submitComposer,
        onDelete: onDelete
            ? comment => {
                  if (composer?.comment?.id === comment.id) setComposer(null);
                  onDelete(comment);
              }
            : undefined,
        onResolve,
    };

    const events = useMemo(
        () => buildPRTimeline({ metadata, reviews, comments, outdatedComments, commits }),
        [metadata, reviews, comments, outdatedComments, commits]
    );
    const summary = useMemo(() => summarizeTimeline(events), [events]);
    const state = stateKey(metadata);
    const { label, icon } = STATE_LABEL[state];
    const ci = metadata.ci_status ? ciKind(metadata.ci_status) : null;
    const merged = state === 'merged';
    const nCommits = commits.length;
    const commitsText = nCommits > 0 ? `${nCommits} commit${nCommits === 1 ? '' : 's'}` : '';
    const approvals = metadata.approved_by?.length ?? 0;
    const changesRequested = metadata.changes_requested_by?.length ?? 0;

    const counts = [
        summary.commits > 0 && `${summary.commits} commit${summary.commits === 1 ? '' : 's'}`,
        summary.comments > 0 && `${summary.comments} comment${summary.comments === 1 ? '' : 's'}`,
        summary.reviews > 0 && `${summary.reviews} review${summary.reviews === 1 ? '' : 's'}`,
    ].filter(Boolean);

    return (
        <section className="pr-overview">
            <header className="pro-head">
                <div className="pro-title-row">
                    <h1 className="pro-title">
                        {metadata.title} <span className="pro-number">#{metadata.number}</span>
                    </h1>
                    <div className="pro-actions">
                        {onTogglePin && (
                            <button
                                type="button"
                                className={'pro-btn' + (metadata.pinned ? ' is-pinned' : '')}
                                onClick={onTogglePin}
                                disabled={pinBusy}
                                aria-pressed={!!metadata.pinned}
                                title={
                                    metadata.pinned
                                        ? 'Unpin this PR from the pinned section'
                                        : 'Pin this PR to the top pinned section'
                                }
                            >
                                {metadata.pinned ? '★ Pinned' : '☆ Pin'}
                            </button>
                        )}
                        <a
                            className="pro-btn"
                            href={metadata.url}
                            target="_blank"
                            rel="noopener noreferrer"
                        >
                            ↗ GitHub
                        </a>
                        <CopyLink url={metadata.url} />
                    </div>
                </div>
                <div className="pro-meta">
                    <span className={`pro-state is-${state}`}>
                        <span aria-hidden="true">{icon}</span> {label}
                    </span>
                    <span className="pro-meta-text">
                        <span className="tl-author">{metadata.author}</span>{' '}
                        {merged ? 'merged' : 'wants to merge'} {commitsText && `${commitsText} `}
                        into <code className="tl-ref">{metadata.base_ref}</code> from{' '}
                        <code className="tl-ref">{metadata.head_ref}</code>
                        {metadata.created_at && (
                            <>
                                {' '}
                                · opened <Time iso={metadata.created_at} />
                            </>
                        )}
                    </span>
                    {(metadata.changed_files ?? 0) > 0 && (
                        <span className="pro-size">
                            {metadata.changed_files} file{metadata.changed_files === 1 ? '' : 's'}{' '}
                            <LineCounts {...lineCounts(metadata)} />
                        </span>
                    )}
                    {ci && (
                        <span
                            className={`pro-ci-chip is-${ci}`}
                            title={`Checks: ${metadata.ci_status}`}
                        >
                            {CI_ICON[ci]}{' '}
                            {ci === 'success'
                                ? 'Checks pass'
                                : ci === 'failure'
                                  ? 'Checks fail'
                                  : ci === 'pending'
                                    ? 'Checks running'
                                    : metadata.ci_status}
                        </span>
                    )}
                </div>
            </header>

            <div className="pro-body">
                <Description body={metadata.body || ''} />
                <Sidebar metadata={metadata} actions={sideActions} />
                <div className="pro-conversation">
                    <button
                        type="button"
                        className="pro-bar"
                        onClick={onToggleCollapsed}
                        aria-expanded={!collapsed}
                        title={collapsed ? 'Show the timeline' : 'Fold the timeline away'}
                    >
                        <span
                            className={'pro-caret' + (collapsed ? ' is-collapsed' : '')}
                            aria-hidden="true"
                        >
                            ▾
                        </span>
                        <span className="pro-bar-title">Conversation</span>
                        <span className="pro-bar-counts">{counts.join(' · ')}</span>
                        {summary.openThreads > 0 && (
                            <span
                                className="ct-chip ct-chip-outdated"
                                title={
                                    `${summary.openThreads} of ${summary.threads} review threads are unresolved` +
                                    (summary.openOutdatedThreads > 0
                                        ? `, ${summary.openOutdatedThreads} of them on lines no longer in the diff`
                                        : '')
                                }
                            >
                                {summary.openThreads} unresolved thread
                                {summary.openThreads === 1 ? '' : 's'}
                            </span>
                        )}
                        {approvals > 0 && (
                            <span className="ct-chip ct-chip-resolved">
                                ✓ {approvals} approval{approvals === 1 ? '' : 's'}
                            </span>
                        )}
                        {changesRequested > 0 && (
                            <span className="ct-chip pro-chip-danger">± changes requested</span>
                        )}
                    </button>
                    {!collapsed && (
                        <Timeline
                            events={events}
                            onOpenThread={onOpenThread}
                            threadActions={threadActions}
                        />
                    )}
                </div>
            </div>
        </section>
    );
}
