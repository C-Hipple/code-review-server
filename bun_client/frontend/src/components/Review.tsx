import { useState, useEffect, useMemo, useCallback, useRef, useLayoutEffect } from 'react';
import {
    getAIOutput,
    getConfig,
    getFilteredDiff,
    getHunkContext,
    listAIFeatures,
    listDiffFilters,
    pinPR,
    rpcCall,
    rpcErrorMessage,
    runAIFeature,
    unpinPR,
} from '../api';
import {
    attentionCount,
    hasResult,
    reportFeatures,
    type AIFeatureInfo,
    type AIFeatureOutput,
    type ReportItem,
} from '../ai_utils';
import {
    AUTO_APPROVE,
    currentAutoApproveBadge,
    parseAutoApproveReport,
} from '../auto_approve_utils';
import type { AutoRunRequest } from '../config_utils';
import { Button, Select, Theme, StatusVariant } from '../design';
import {
    commentsOnFilteredDiff,
    showsFilteredDiff,
    toFullPosition,
    type DiffFilterInfo,
    type FilteredDiffResult,
} from '../diff_filter_utils';
import { useAIBackgroundRuns } from '../hooks/useAIBackgroundRuns';
import { useEscape } from '../hooks/useEscape';
import { useLsp } from '../hooks/useLsp';
import { useIsMobile } from '../hooks/useMediaQuery';
import { usePluginOutputs } from '../hooks/usePluginOutputs';
import { usePRUpdates } from '../hooks/usePRUpdates';
import { changesPR, isChangeFor, prUpdateMessage, type PRUpdate } from '../server_events';
import { annotationCommentBody, collectPRAnnotations, indexAnnotations } from '../annotation_utils';
import {
    parseDiff,
    planHunkExpansion,
    sortParsedLinesTestsLast,
    type ParsedLine,
} from '../diff_utils';
import { copyText, githubDiffLink, lineLinkTarget, type DiffSide } from '../github_links';
import { buildPendingPreviews, reviewSubmittedMessage } from '../review_preview_utils';
import { clearReviewDraft, loadReviewDraft, saveReviewDraft } from '../review_draft_utils';
import { takeHandedPR } from '../pr_handoff';
import { groupIntoThreads, replyTargetFor } from '../discussion_utils';
import {
    buildTrayGroups,
    clampTrayWidth,
    countTrayThreads,
    fileOrderOf,
    loadTrayWidth,
    saveTrayWidth,
    type TrayThread,
} from '../comment_tray_utils';
import { loadConversationCollapsed, saveConversationCollapsed } from '../pr_timeline';
import {
    dockViewer as dockViewerState,
    undockTab as undockTabState,
    closeDockedTab as closeDockedTabState,
    dockDiffFile as dockDiffFileState,
    moveTabToPanel,
    toggleSplit,
    allDockedTabs,
    dockAIFeature,
    findAITab,
    revealReview,
    swapPanels,
} from '../dock_utils';
import type { ActiveTab, DockState, PanelId, PanelState } from '../dock_utils';
import { sourceRowsInDiff, type DiagramSource } from '../diagram_sources';
import AIReportModal from './AIReportModal';
import AIReportPane from './AIReportPane';
import ChatWidget from './ChatWidget';
import CodeViewerModal from './CodeViewerModal';
import AutoApproveBadge from './review/AutoApproveBadge';
import CommentTray from './review/CommentTray';
import DiffView, { showRowsThrough } from './review/DiffView';
import FileIndex from './review/FileIndex';
import FilteredDiffBanner from './review/FilteredDiffBanner';
import MobileReviewBar from './review/MobileReviewBar';
import OutdatedCommentsPanel from './review/OutdatedCommentsPanel';
import PluginsPanel from './review/PluginsPanel';
import PROverview from './review/PROverview';
import ReviewNav from './review/ReviewNav';
import ReviewSubmitModal from './review/ReviewSubmitModal';
import { buildDiffTheme } from './review/diff_theme';
import {
    slugify,
    type Comment,
    type CommitInfo,
    type PRAnnotation,
    type PRMetadata,
    type PRResponse,
} from './review/types';

/**
 * Publishes where the sticky diff headers pin (index.css reads
 * --review-sticky-top and --review-hunk-sticky-top). Written as a rule for
 * just the elements that read them rather than on the document: a custom
 * property inherits, so setting it on <html> made the browser restyle every
 * row of the diff, twice on each open. Unchanged offsets write nothing.
 */
function setStickyOffsets(top: number, hunkTop: number) {
    const id = 'review-sticky-offsets';
    let style = document.getElementById(id) as HTMLStyleElement | null;
    if (!style) {
        style = document.createElement('style');
        style.id = id;
        document.head.appendChild(style);
    }
    const css =
        `.diff-file-row, .diff-hunk-row, .pro-side {` +
        ` --review-sticky-top: ${top}px; --review-hunk-sticky-top: ${hunkTop}px; }`;
    if (style.textContent !== css) style.textContent = css;
}

/** A state update to `next`, keeping the state as it is when they're the same. */
function unlessSame<T>(next: T): (prev: T) => T {
    return prev => (JSON.stringify(prev) === JSON.stringify(next) ? prev : next);
}

/** Whether two answers for a filtered diff show the same thing, whenever each was computed. */
function sameFilteredDiff(a: FilteredDiffResult, b: FilteredDiffResult | null): boolean {
    return (
        b !== null &&
        JSON.stringify({ ...a, computed_at: '' }) === JSON.stringify({ ...b, computed_at: '' })
    );
}

// Comments are anchored by their position in the PR's full diff, so a row of
// a filtered diff the full diff doesn't show can't take one.
const LINE_NOT_IN_FULL_DIFF =
    "This line isn't in the PR's diff, so it can't take a comment. Switch to \"Full diff\" to comment around it.";

interface ReviewProps {
    owner: string;
    repo: string;
    number: number;
    theme: Theme;
    onThemeChange: (theme: Theme) => void;
    // Raises a transient notification. It outlives this view, so a review
    // submit that lands after the reviewer has gone back to the list still
    // reports how it went.
    onToast: (message: string, variant?: StatusVariant) => void;
    // Leaving the review for the previous or next PR, or the list: offered
    // in the sticky toolbar, which stays on screen however far down the
    // diff the reviewer is. Without them the toolbar offers no way out.
    onNavigatePR?: (previous: boolean) => void;
    onBackToList?: () => void;
    navigating?: boolean;
    // Opens the server configuration with plugins ticked to auto-run, as the
    // auto-approve badge suggests for a check that only runs on demand.
    onAutoRun?: (request: AutoRunRequest) => void;
    // Goes up each time the server configuration is saved.
    configVersion?: number;
}

export default function Review({
    owner,
    repo,
    number,
    theme,
    onThemeChange: _onThemeChange,
    onToast: showToast,
    onNavigatePR,
    onBackToList,
    navigating = false,
    onAutoRun,
    configVersion = 0,
}: ReviewProps) {
    const [content, setContent] = useState<string>('');
    // The diff on screen: the PR's full diff, or a filtered one (see
    // diffFilter below). Hunk expansion splices context into whichever it is.
    const [diff, setDiff] = useState<string>('');
    // The diff as last set, ahead of the render that shows it: an expansion
    // checks it once its context arrives, and drops a splice planned against
    // a diff that has changed since.
    const diffRef = useRef('');
    // The PR's full diff as the server last sent it. Comment positions count
    // rows of this diff, so it stays at hand while a filtered one is shown.
    const [fullDiff, setFullDiff] = useState<string>('');
    const fullDiffRef = useRef('');
    // The head the full diff is of, which a comment on it is sent with: the
    // server may have fetched a newer one since.
    const fullDiffHeadRef = useRef('');
    // Filtered diffs the server offers, the one picked ('' for the full
    // diff), and the server's answer for it.
    const [diffFilters, setDiffFilters] = useState<DiffFilterInfo[]>([]);
    const [diffFilter, setDiffFilter] = useState('');
    const diffFilterRef = useRef('');
    const [filteredDiff, setFilteredDiff] = useState<FilteredDiffResult | null>(null);
    const filteredDiffRef = useRef(filteredDiff);
    filteredDiffRef.current = filteredDiff;
    const [filterLoading, setFilterLoading] = useState(false);
    // A filtered diff is on screen. Its rows' positions are not the PR's, so
    // comments are placed on it, and started from it, through the server's
    // map onto the full diff (see displayedComments and commentPosition).
    const filteredView = diffFilter !== '' && showsFilteredDiff(filteredDiff);
    // Indices (into diff.split('\n')) of context lines fetched on demand via
    // hunk expansion. These lines are NOT part of the PR's canonical diff, so
    // they must not consume a GitHub comment "position" — otherwise every line
    // below an expansion shifts and comments created while expanded are stored
    // at a position that no longer exists once the canonical diff is restored.
    const [expandedLineIndices, setExpandedLineIndices] = useState<Set<number>>(new Set());
    const [comments, setComments] = useState<Comment[]>([]);
    const [outdatedComments, setOutdatedComments] = useState<Comment[]>([]);
    const [reviews, setReviews] = useState<PRResponse['reviews']>([]);
    const [commits, setCommits] = useState<CommitInfo[]>([]);
    const [metadata, setMetadata] = useState<PRMetadata | null>(null);
    // Loaded when the PR opens, and read again as the server announces plugins
    // starting and finishing.
    const {
        outputs: pluginOutputs,
        executing: executingPlugins,
        load: loadPluginOutputs,
        execute: executePlugin,
    } = usePluginOutputs(owner, repo, number);
    const [loading, setLoading] = useState(false);
    const [resolvingThreadId, setResolvingThreadId] = useState<string | null>(null);

    // UI State
    const [activeLineIndex, setActiveLineIndex] = useState<number | null>(null); // For inline comments
    const [activeLspIndex, setActiveLspIndex] = useState<number | null>(null); // For LSP display
    const [showPlugins, setShowPlugins] = useState(false);
    // AI features the server has switched on, each one's latest output for
    // this PR (for the toolbar count), and whose report is open in a modal
    // (a report docked beside the code is a tab of dockState instead).
    const [aiFeatures, setAIFeatures] = useState<AIFeatureInfo[]>([]);
    const [aiOutputs, setAIOutputs] = useState<Record<string, AIFeatureOutput>>({});
    const [openAIFeature, setOpenAIFeature] = useState<string | null>(null);
    // A fresh auto-approve decision asked for from its badge, until the
    // server's reply says it started.
    const [rerunningAutoApprove, setRerunningAutoApprove] = useState(false);
    const [autoApproveOpen, setAutoApproveOpen] = useState(false);
    // The PR the view shows now, and blank once the view is gone. Work that
    // lands after a wait — AI loads, a review submit — checks it before
    // applying its results, so a reply for the PR just navigated away from
    // can't paint onto this one.
    const prRef = `${owner}/${repo}#${number}`;
    const prKey = useRef('');
    const [collapsedFiles, setCollapsedFiles] = useState<Set<string>>(new Set());
    // The comment tray: every conversation on the PR in a panel beside the
    // diff (CommentTray). The diff shows a badge on each commented line and
    // marks the row of the thread selected here.
    const [trayOpen, setTrayOpen] = useState(false);
    const [selectedThreadId, setSelectedThreadId] = useState<string | null>(null);
    const [trayWidth, setTrayWidth] = useState(() =>
        clampTrayWidth(loadTrayWidth(), window.innerWidth)
    );
    // Plugin annotations are hidden by default too; a bucket's key (see
    // annotation_utils) must be in this set for its card to render inline.
    const [visibleAnnotationKeys, setVisibleAnnotationKeys] = useState<Set<string>>(new Set());
    const toggleAnnotations = (key: string) => {
        setVisibleAnnotationKeys(prev => {
            const next = new Set(prev);
            if (next.has(key)) next.delete(key);
            else next.add(key);
            return next;
        });
    };
    const [activeOutdatedFile, setActiveOutdatedFile] = useState<string | null>(null);
    // The Conversation (the timeline under the description) starts open —
    // it's the context for everything below it — unless the reader folded it
    // away last time, which is remembered across PRs.
    const [conversationCollapsed, setConversationCollapsed] = useState(loadConversationCollapsed);
    const toggleConversation = () =>
        setConversationCollapsed(c => {
            saveConversationCollapsed(!c);
            return !c;
        });
    // On phones, wrap long diff lines by default so they read without
    // horizontal scrolling; keep `pre` (scroll) as the default on desktop where
    // column alignment matters more.
    const isMobile = useIsMobile();
    const [wrapLines, setWrapLines] = useState<boolean>(() => isMobile);

    // Measure the sticky toolbar and a file header row and publish their
    // heights as CSS variables, so the file header pins directly below the
    // toolbar and hunk headers pin directly below the file header —
    // regardless of font size, button padding, or wrap. Every file header
    // renders at the same height (see DiffView), so one row is enough.
    const toolbarRef = useRef<HTMLDivElement | null>(null);
    useLayoutEffect(() => {
        const el = toolbarRef.current;
        if (!el) return;
        // Queried rather than ref'd: DiffView renders one of these per file and
        // any of them gives the same height.
        const fileRow = document.querySelector<HTMLElement>('.diff-file-row');
        const sync = () => {
            // Toolbar `top` offset (10px) + rendered height. No extra gap — any
            // pixel between the toolbar's bottom and the row pinned beneath it
            // would expose scrolling content through the seam. Both heights
            // are read before anything is written, so this costs at most the
            // layout the browser was about to do anyway.
            const top = 10 + el.offsetHeight;
            // Before any file header exists, hunk headers pin under the toolbar.
            const hunkTop = top + (fileRow?.offsetHeight ?? 0);
            setStickyOffsets(top, hunkTop);
        };
        sync();
        const ro = new ResizeObserver(sync);
        ro.observe(el);
        if (fileRow) ro.observe(fileRow);
        window.addEventListener('resize', sync);
        return () => {
            ro.disconnect();
            window.removeEventListener('resize', sync);
        };
        // Re-run once the diff renders (or changes) so the file row is measured.
    }, [diff]);

    // Whether the sticky toolbar is still low in the window (in its bottom
    // quarter) or below it, as it is on opening a PR with a long description
    // or Conversation. Its actions then move up to the overview's sidebar, so
    // they are at hand without scrolling; once the toolbar rises past that
    // (and then sticks), they come back to it.
    const [toolbarLow, setToolbarLow] = useState(false);
    const hasToolbar = !(loading && !content);
    useLayoutEffect(() => {
        const el = toolbarRef.current;
        if (!el || typeof IntersectionObserver === 'undefined') return;
        // The observer first answers after a paint; measured here, the actions
        // are drawn where they belong from the start.
        setToolbarLow(el.getBoundingClientRect().top > window.innerHeight * 0.75);
        const io = new IntersectionObserver(
            entries => {
                const entry = entries[entries.length - 1];
                // Out of the window's upper three quarters, and not off its top.
                setToolbarLow(!entry.isIntersecting && entry.boundingClientRect.top > 0);
            },
            { rootMargin: '0px 0px -25% 0px' }
        );
        io.observe(el);
        return () => io.disconnect();
    }, [hasToolbar]);
    // Inline review feedback drafting is hidden behind a toggle; the body is also
    // editable in the Submit Review modal.
    const [feedbackCollapsed, setFeedbackCollapsed] = useState(true);

    const [submitting, setSubmitting] = useState(false);
    // PRs with a review submit still in flight. Keyed by PR because the submit
    // runs in the background: navigating on to the next PR mid-submit leaves
    // that one free to review.
    const [submittingPRs, setSubmittingPRs] = useState<Set<string>>(new Set());
    const isSubmittingReview = submittingPRs.has(prRef);
    const [isAddingComment, setIsAddingComment] = useState(false);

    // Comment form data (a new comment: inline under a line, or the general
    // comment dialog). Replies and edits are written in the comment tray.
    const [filename, setFilename] = useState('');
    const [position, setPosition] = useState('');
    const [commentBody, setCommentBody] = useState('');

    // Review feedback (PR-level comment body, persisted server-side)
    const [feedbackBody, setFeedbackBody] = useState('');
    const [isSavingFeedback, setIsSavingFeedback] = useState(false);

    // Submit form
    const [reviewBody, setReviewBody] = useState('');
    const [reviewEvent, setReviewEvent] = useState('COMMENT');
    // The login the review posts as, for the submit preview's verdict line.
    const [githubUsername, setGithubUsername] = useState('');

    // Where the PR's files are on disk for the code viewer: its worktree when
    // the server made one, else the main checkout, which may be on another
    // branch entirely.
    const checkoutPath = metadata?.worktree_path || metadata?.repo_path || '';

    // LSP Hook
    const lsp = useLsp({
        repoPath: metadata?.repo_path || null,
        worktreePath: metadata?.worktree_path || '',
        repoName: repo,
        prNumber: number,
        diffContent: diff,
        enabled: !!diff && !!metadata,
    });

    // Dock state (floating viewers + split panels)
    const [dockState, setDockState] = useState<DockState>({
        codeViewers: [],
        split: false,
        left: { dockedTabs: [], activeTab: 'review' },
        right: { dockedTabs: [], activeTab: 'review' },
    });
    const [dragOverPanel, setDragOverPanel] = useState<PanelId | null>(null);

    // Convenience accessors
    const codeViewers = dockState.codeViewers;
    const dockedTabs = allDockedTabs(dockState);

    useEffect(() => {
        diffFilterRef.current = '';
        setDiffFilter('');
        setFilteredDiff(null);
        loadPR();
        prKey.current = prRef;
        deferredUpdates.current = null;
        setOpenAIFeature(null);
        setAutoApproveOpen(false);
        setAIOutputs({});
        // The tray stays open from one PR to the next; its selection doesn't.
        setSelectedThreadId(null);
        loadAIFeatures();
        return () => {
            prKey.current = '';
        };
    }, [owner, repo, number]);

    // Make room for the comment tray beside the diff while it's open on a
    // wide screen (index.css reads --comment-tray-space); on a phone it
    // covers the page instead. A narrower window narrows the tray with it.
    // Set on the container it pads, not the document: it doesn't inherit, so
    // only that box is restyled (index.css).
    useEffect(() => {
        const app = document.querySelector<HTMLElement>('.app-container');
        app?.style.setProperty(
            '--comment-tray-space',
            trayOpen && !isMobile ? `${trayWidth}px` : '0px'
        );
    }, [trayOpen, isMobile, trayWidth]);
    useEffect(() => {
        const onResize = () => setTrayWidth(w => clampTrayWidth(w, window.innerWidth));
        window.addEventListener('resize', onResize);
        return () => {
            window.removeEventListener('resize', onResize);
            document
                .querySelector<HTMLElement>('.app-container')
                ?.style.removeProperty('--comment-tray-space');
        };
    }, []);

    // Filtered diffs are optional too: an older server has no such RPC, and
    // the toolbar then offers no choice of diff.
    useEffect(() => {
        let cancelled = false;
        listDiffFilters()
            .then(filters => {
                if (!cancelled) setDiffFilters(filters);
            })
            .catch(e => {
                console.error('Failed to load diff filters:', e);
            });
        return () => {
            cancelled = true;
        };
    }, []);

    useEffect(() => {
        if (metadata?.title) {
            document.title = `${metadata.title} (#${number})`;
        }
    }, [metadata?.title, number]);

    // The submit preview attributes the review to the configured login. Fetched
    // the first time the modal opens rather than on mount: the review view has
    // no other use for the server config, and the preview reads fine without it.
    useEffect(() => {
        if (!submitting || githubUsername) return;
        let cancelled = false;
        getConfig()
            .then(reply => {
                if (!cancelled) setGithubUsername(reply.config?.GithubUsername || '');
            })
            .catch(e => {
                // Not worth interrupting a submit over — the preview just falls
                // back to an unattributed verdict line.
                console.error('Could not load the configured GitHub username', e);
            });
        return () => {
            cancelled = true;
        };
    }, [submitting, githubUsername]);

    useEscape(() => {
        setShowPlugins(false);
        setSubmitting(false);
        setActiveLineIndex(null);
        setActiveLspIndex(null);
        lsp.clearData();
        setActiveOutdatedFile(null);
    });

    // The AI features are optional: none are enabled by default, and an older
    // server has no AI RPCs at all. Either way the toolbar simply shows no AI
    // buttons.
    const loadAIFeatures = async () => {
        const key = prKey.current;
        try {
            const enabled = reportFeatures(await listAIFeatures());
            const outputs =
                enabled.length > 0
                    ? await getAIOutput({ Owner: owner, Repo: repo, Number: number })
                    : {};
            if (prKey.current !== key) return;
            setAIFeatures(enabled);
            // Outputs already here were read after these, on a run landing.
            setAIOutputs(prev => ({ ...outputs, ...prev }));
        } catch (e) {
            console.error('Failed to load AI features:', e);
            if (prKey.current !== key) return;
            setAIFeatures([]);
            setAIOutputs({});
        }
    };

    // Refresh the AI outputs (for the toolbar counts) after something that can
    // change what they cover, like a sync.
    const loadAIOutputs = async () => {
        if (aiFeatures.length === 0) return;
        const key = prKey.current;
        try {
            const outputs = await getAIOutput({ Owner: owner, Repo: repo, Number: number });
            if (prKey.current === key) setAIOutputs(outputs);
        } catch (e) {
            console.error('Failed to load AI outputs:', e);
        }
    };

    // Runs the toolbar follows without a report open: a feature that never
    // ran is generated from its button, which spins until the result lands.
    const aiRuns = useAIBackgroundRuns({
        owner,
        repo,
        number,
        features: aiFeatures,
        outputs: aiOutputs,
        onOutputs: outputs => setAIOutputs(prev => ({ ...prev, ...outputs })),
        openFeatures: [
            ...(openAIFeature ? [openAIFeature] : []),
            ...dockedTabs.flatMap(t => (t.tabType === 'ai' && t.featureId ? [t.featureId] : [])),
        ],
        onToast: showToast,
    });

    // Put a diff on screen, with no hunk expanded.
    const showDiff = (next: string) => {
        diffRef.current = next;
        setDiff(next);
        setExpandedLineIndices(new Set());
    };

    // Take the PR's full diff from a reply. It goes on screen unless a
    // filtered diff is being shown, which stays put.
    const applyFullDiff = (res: PRResponse) => {
        const next = res.diff || '';
        fullDiffRef.current = next;
        fullDiffHeadRef.current = res.head_sha || '';
        setFullDiff(next);
        if (!diffFilterRef.current) showDiff(next);
    };

    // Show the full diff, or the diff a filter narrows it to. A filter that
    // has no diff to show (no baseline, a rewritten history) leaves the full
    // diff on screen under a banner saying why.
    const selectDiffFilter = async (filter: string) => {
        diffFilterRef.current = filter;
        setDiffFilter(filter);
        setActiveLineIndex(null);
        if (!filter) {
            setFilteredDiff(null);
            showDiff(fullDiffRef.current);
            return;
        }
        await loadFilteredDiff(filter);
    };

    // `quiet` is a live refresh asking again: no spinner, nothing said if it
    // fails, and the diff on screen — expanded hunks and all — left as it is
    // when the answer hasn't changed.
    const loadFilteredDiff = async (filter: string, quiet = false) => {
        const key = prKey.current;
        if (!quiet) setFilterLoading(true);
        try {
            const res = await getFilteredDiff({
                Owner: owner,
                Repo: repo,
                Number: number,
                Filter: filter,
            });
            if (prKey.current !== key || diffFilterRef.current !== filter) return;
            if (quiet && sameFilteredDiff(res, filteredDiffRef.current)) return;
            setFilteredDiff(res);
            showDiff(showsFilteredDiff(res) ? res.diff : fullDiffRef.current);
        } catch (e) {
            console.error(e);
            if (quiet || prKey.current !== key || diffFilterRef.current !== filter) return;
            showToast(`Couldn't load the filtered diff: ${rpcErrorMessage(e)}`, 'danger');
            diffFilterRef.current = '';
            setDiffFilter('');
            setFilteredDiff(null);
            showDiff(fullDiffRef.current);
        } finally {
            if (!quiet && prKey.current === key) setFilterLoading(false);
        }
    };

    // Apply a PR response payload to component state.
    const applyPRResponse = (res: PRResponse) => {
        setContent(res.content || '');
        applyFullDiff(res);
        // A sync or a submitted review can move the filter's baseline or
        // the head it diffs to, so ask again.
        if (diffFilterRef.current) loadFilteredDiff(diffFilterRef.current);
        setComments(res.comments || []);
        setOutdatedComments(res.outdated_comments || []);
        setReviews(res.reviews || []);
        setCommits(res.commits || []);
        setMetadata(res.metadata || null);
        setFeedbackBody(res.feedback || '');
    };

    // The review stays mounted from one PR to the next, so a reply for a PR
    // it has since left (a slow GetPR when the reviewer pressed Next) is
    // dropped rather than landing over the PR now open.
    const loadPR = async () => {
        const key = prRef;
        // Previous / Next PR already fetched it (pr_handoff.ts).
        const handed = takeHandedPR<PRResponse>(owner, repo, number);
        if (handed) {
            applyPRResponse(handed);
            // The last PR's load may still be in flight; it no longer clears this.
            setLoading(false);
            return;
        }
        setLoading(true);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.GetPR', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                },
            ]);
            if (prKey.current !== key) return;
            applyPRResponse(res);
        } catch (e) {
            console.error(e);
            if (prKey.current !== key) return;
            setContent('Error loading PR.');
        } finally {
            if (prKey.current === key) setLoading(false);
        }
    };

    const handleSync = async () => {
        setLoading(true);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.SyncPR', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                },
            ]);
            applyPRResponse(res);
            loadPluginOutputs();
            loadAIOutputs();
            if (res.updated) {
                showToast('Synced — new commits, comments, or reviews pulled in', 'success');
            } else {
                showToast('Synced — already up to date', 'info');
            }
        } catch (e) {
            console.error(e);
            showToast('Sync failed — see console for details', 'danger');
        } finally {
            setLoading(false);
        }
    };

    // A comment being written is anchored to a row of the diff on screen, so a
    // live refresh that brings in a new diff waits until it is done.
    const composing = activeLineIndex !== null;
    const composingRef = useRef(composing);
    composingRef.current = composing;
    // The updates a live refresh held back for a comment being written.
    const deferredUpdates = useRef<PRUpdate[] | null>(null);
    // Bumped per live refresh, so a slow one can't land over a newer one.
    const refreshSeq = useRef(0);

    // A webhook delivery changed this PR (see server_events.ts): fetch it again
    // — from the server's caches, which the delivery has just updated — and
    // take in what changed without the loading state a sync shows. Open
    // threads, expanded hunks, the comment being written and the feedback
    // being typed are left as they are; only a new diff resets the expanded
    // hunks, as a sync does. A toast says what happened.
    const refreshLive = async (updates: PRUpdate[], held = false) => {
        const key = prKey.current;
        const seq = ++refreshSeq.current;
        let res: PRResponse;
        try {
            res = await rpcCall<PRResponse>('RPCHandler.GetPR', [
                { Owner: owner, Repo: repo, Number: number },
            ]);
        } catch (e) {
            console.error('Could not refresh the PR after the server reported a change:', e);
            return;
        }
        if (prKey.current !== key || refreshSeq.current !== seq) return;
        const nextDiff = res.diff || '';
        const diffChanged = nextDiff !== fullDiffRef.current;
        if (diffChanged && composingRef.current) {
            const holding = deferredUpdates.current !== null;
            deferredUpdates.current = [...(deferredUpdates.current ?? []), ...updates];
            if (!holding) {
                const message = prUpdateMessage(updates) ?? 'This PR was updated';
                showToast(`${message}\nIt will refresh once you finish your comment.`, 'info');
            }
            return;
        }
        if (diffChanged) applyFullDiff(res);
        else fullDiffHeadRef.current = res.head_sha || '';
        // A push moves the head a filtered diff runs to, and the user's own
        // review or comment can move its baseline.
        if (diffFilterRef.current && (diffChanged || updates.some(u => u.own))) {
            loadFilteredDiff(diffFilterRef.current, true);
        }
        // Most deliveries change one thing (a check run, the CI line), so what
        // came back unchanged keeps its identity and its memos stand.
        setContent(res.content || '');
        setComments(unlessSame(res.comments || []));
        setOutdatedComments(unlessSame(res.outdated_comments || []));
        setReviews(unlessSame(res.reviews || []));
        setCommits(unlessSame(res.commits || []));
        setMetadata(unlessSame<PRMetadata | null>(res.metadata || null));
        // Comments and a push can change what the AI features' results cover,
        // which no AI change event reports. The plugins a push re-runs
        // announce themselves (usePluginOutputs).
        loadAIOutputs();
        const message = held ? 'Refreshed with the latest changes' : prUpdateMessage(updates);
        if (message) showToast(message, 'info');
    };

    const [pinBusy, setPinBusy] = useState(false);

    const handleTogglePin = async () => {
        if (!metadata || pinBusy) return;
        const wasPinned = !!metadata.pinned;
        setPinBusy(true);
        try {
            const ref = { Owner: owner, Repo: repo, Number: number };
            const res = wasPinned ? await unpinPR(ref) : await pinPR(ref);
            setMetadata(prev => (prev ? { ...prev, pinned: res.pinned } : prev));
        } catch (e) {
            showToast(
                `Couldn't ${wasPinned ? 'unpin' : 'pin'} PR: ${rpcErrorMessage(e)}`,
                'danger'
            );
        } finally {
            setPinBusy(false);
        }
    };

    usePRUpdates(
        update => isChangeFor(update, { owner, repo, number }) && changesPR(update),
        updates => refreshLive(updates)
    );

    // What the auto-approve badge says the PR is waiting for depends on the
    // configuration, so a saved change to it is read too.
    const seenConfigVersion = useRef(configVersion);
    useEffect(() => {
        if (seenConfigVersion.current === configVersion) return;
        seenConfigVersion.current = configVersion;
        refreshLive([]);
    }, [configVersion]);

    // Take in what was held back once the comment is posted or cancelled.
    useEffect(() => {
        const held = deferredUpdates.current;
        if (composing || !held) return;
        deferredUpdates.current = null;
        refreshLive(held, true);
    }, [composing]);

    // Expand a hunk by fetching extra context lines from the server and
    // splicing them into the current diff text. The context stops at the
    // neighbouring hunk (see planHunkExpansion); a hunk it reaches is then
    // drawn together with this one.
    const handleExpandHunk = async (
        hunkLineIndex: number,
        file: string,
        direction: 'before' | 'after',
        count: number = 20
    ) => {
        const base = diffRef.current;
        const lines = base.split('\n');
        const plan = planHunkExpansion(lines, hunkLineIndex, direction, count);
        if (!plan) return;
        const { hunk, headerIndex, insertAt } = plan;

        // Anchor: for "before", the first new-side line of the hunk; for "after",
        // the last new-side line of the hunk.
        const anchorLine =
            direction === 'before' ? hunk.newStart : hunk.newStart + hunk.newLines - 1;
        if (anchorLine < 1) return;

        try {
            const res = await getHunkContext({
                Owner: owner,
                Repo: repo,
                Number: number,
                Filename: file,
                Side: 'new',
                AnchorLine: anchorLine,
                Direction: direction,
                Count: plan.count,
                OrigStart: hunk.oldStart,
                OrigLength: hunk.oldLines,
                NewStart: hunk.newStart,
                NewLength: hunk.newLines,
                HunkHeader: hunk.context,
            });

            // The plan's line indices are into `base`. Another expansion (a
            // double click) or a new diff may have landed while this one was
            // in flight; splicing into that would misplace the lines and
            // mark the wrong ones expanded.
            if (diffRef.current !== base) return;
            if (!res.lines || res.lines.length === 0) return;

            // Prefix each context line with a single space (diff convention for
            // unchanged lines).
            const contextLines = res.lines.map(l => ` ${l}`);

            const newLines = lines.slice();
            // Replace the hunk header with the updated range header from the server.
            if (res.range_header) {
                newLines[headerIndex] = res.range_header;
            }
            newLines.splice(insertAt, 0, ...contextLines);

            // Record the newly inserted lines as expanded context, shifting any
            // previously expanded indices at/after the insertion point. Keeping
            // this in sync with the diff string lets parseDiff exclude these
            // lines from comment-position counting.
            const expandedCount = contextLines.length;
            setExpandedLineIndices(prev => {
                const next = new Set<number>();
                for (const i of prev) {
                    next.add(i >= insertAt ? i + expandedCount : i);
                }
                for (let k = 0; k < expandedCount; k++) {
                    next.add(insertAt + k);
                }
                return next;
            });

            diffRef.current = newLines.join('\n');
            setDiff(diffRef.current);
        } catch (e) {
            console.error('Failed to expand hunk context:', e);
        }
    };

    const resetCommentForm = () => {
        setFilename('');
        setPosition('');
        setCommentBody('');
        setActiveLineIndex(null);
        // Do not reset LSP index here as users might want to keep references open while adding a comment
    };

    // Show the thread a comment just landed in, in the tray. Threads are keyed
    // by their root, so a reply selects the thread it joined — not the comment
    // it answered, which is the root only for the first reply in a
    // conversation. On a phone the tray would cover the diff just commented
    // on, so it is only selected there, for when the tray is next opened.
    const selectNewThread = (before: Comment[], after: Comment[]) => {
        const prevIds = new Set(before.map(c => c.id));
        const added = after.find(c => !prevIds.has(c.id));
        if (!added) return;
        let rootId = added.id;
        for (const thread of groupIntoThreads(after)) {
            if (thread.some(c => c.id === added.id)) rootId = thread[0].id;
        }
        setSelectedThreadId(rootId);
        if (!isMobile) setTrayOpen(true);
    };

    // Post a comment, then take in the PR the server sends back. Throws when
    // the server refuses it.
    const postComment = async (
        fields: {
            Filename: string;
            Position: number;
            Body: string;
            ReplyToID?: number;
        },
        { openTray = true }: { openTray?: boolean } = {}
    ) => {
        const res = await rpcCall<PRResponse>('RPCHandler.AddComment', [
            {
                Owner: owner,
                Repo: repo,
                Number: number,
                HeadSHA: fullDiffHeadRef.current,
                ...fields,
            },
        ]);
        setContent(res.content || '');
        applyFullDiff(res);
        if (openTray) selectNewThread(comments, res.comments || []);
        setComments(res.comments || []);
        setOutdatedComments(res.outdated_comments || []);
        setReviews(res.reviews || []);
    };

    const handleAddComment = async () => {
        if (!filename || !commentBody) return;
        setIsAddingComment(true);
        try {
            await postComment({
                Filename: filename,
                Position: parseInt(position, 10) || 0,
                Body: commentBody,
            });
            resetCommentForm();
        } catch (e) {
            console.error(e);
            alert('Error adding comment');
        } finally {
            setIsAddingComment(false);
        }
    };

    // A reply written in the comment tray or the discussion timeline. The
    // thread's root holds its file and its position in the PR's full diff,
    // whatever diff is on screen.
    const replyToThread = async (
        thread: { path: string; position?: string; comments: Comment[] },
        body: string,
        { openTray = true }: { openTray?: boolean } = {}
    ): Promise<boolean> => {
        const target = replyTargetFor(thread.comments);
        if (!target || !thread.path) return false;
        const pos = thread.position ?? thread.comments[0]?.position ?? '';
        setIsAddingComment(true);
        try {
            await postComment(
                {
                    Filename: thread.path,
                    Position: parseInt(pos, 10) || 0,
                    Body: body,
                    ReplyToID: parseInt(target.id, 10),
                },
                { openTray }
            );
            return true;
        } catch (e) {
            console.error(e);
            showToast(`Couldn't post the reply: ${rpcErrorMessage(e)}`, 'danger');
            return false;
        } finally {
            setIsAddingComment(false);
        }
    };

    const handleResolveThread = async (
        thread: { threadId: string; resolved: boolean },
        resolve: boolean
    ) => {
        if (!thread.threadId) return;
        setResolvingThreadId(thread.threadId);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.ResolveThread', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                    ThreadID: thread.threadId,
                    Unresolve: !resolve,
                },
            ]);
            applyPRResponse(res);
            loadPluginOutputs();
            loadAIOutputs();
            showToast(resolve ? 'Conversation resolved' : 'Conversation unresolved', 'success');
        } catch (e) {
            console.error(e);
            showToast(
                `Couldn't ${resolve ? 'resolve' : 'unresolve'} conversation: ${rpcErrorMessage(e)}`,
                'danger'
            );
        } finally {
            setResolvingThreadId(null);
        }
    };

    // Adopt a plugin annotation as a local comment on the row it annotates, so
    // it goes out with the review under the reviewer's name, attributed to the
    // plugin that raised it.
    // The position to comment at for row `pos` of the diff on screen: the row
    // itself on the full diff, the same line's row there on a filtered one.
    // Null, after saying why, when the full diff doesn't show the line.
    const commentPosition = (file: string, pos: number): number | null => {
        if (!filteredView) return pos;
        const full = toFullPosition(filteredDiff, file, pos);
        if (full === null) showToast(LINE_NOT_IN_FULL_DIFF, 'info');
        return full;
    };

    const handleAnnotationToComment = async (
        annotation: PRAnnotation,
        file: string,
        rowPos: number
    ) => {
        const pos = commentPosition(file, rowPos);
        if (pos === null) return;
        setIsAddingComment(true);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.AddComment', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                    Filename: file,
                    Position: pos,
                    HeadSHA: fullDiffHeadRef.current,
                    Body: annotationCommentBody(annotation),
                },
            ]);
            // Only the comments changed, so the diff is left as it is — this is a
            // one-click action, and reloading the diff would throw away any hunks
            // the reviewer has expanded around the annotation they just adopted.
            selectNewThread(comments, res.comments || []);
            setComments(res.comments || []);
            setOutdatedComments(res.outdated_comments || []);
            setReviews(res.reviews || []);
            showToast(`Added ${annotation.plugin} annotation as a local comment`, 'success');
        } catch (e) {
            console.error(e);
            showToast('Error adding annotation as a comment', 'danger');
        } finally {
            setIsAddingComment(false);
        }
    };

    const handleDeleteComment = async (id: number) => {
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.DeleteComment', [
                { Owner: owner, Repo: repo, Number: number, ID: id },
            ]);
            setComments(res.comments || []);
            setOutdatedComments(res.outdated_comments || []);
            setReviews(res.reviews || []);
        } catch (e) {
            console.error(e);
            alert('Error deleting comment');
        }
    };

    const handleDeleteAllLocalComments = async (): Promise<boolean> => {
        const key = prRef;
        setIsAddingComment(true);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.RemovePRComments', [
                { Owner: owner, Repo: repo, Number: number },
            ]);
            showToast(`Deleted your local comments on ${key}`, 'success');
            // The reviewer may have moved on: this is the other PR's payload.
            if (prKey.current !== key) return false;
            setComments(res.comments || []);
            setOutdatedComments(res.outdated_comments || []);
            setReviews(res.reviews || []);
            return true;
        } catch (e) {
            console.error(e);
            showToast(`Error deleting local comments on ${key}`, 'danger');
            return false;
        } finally {
            setIsAddingComment(false);
        }
    };

    // An edit to one of your pending comments, written in the tray.
    const handleEditComment = async (comment: Comment, body: string): Promise<boolean> => {
        if (!body.trim()) return false;
        setIsAddingComment(true);
        try {
            const res = await rpcCall<PRResponse>('RPCHandler.EditComment', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                    ID: parseInt(comment.id, 10),
                    Body: body,
                },
            ]);
            setContent(res.content || '');
            applyFullDiff(res);
            setComments(res.comments || []);
            setOutdatedComments(res.outdated_comments || []);
            setReviews(res.reviews || []);
            return true;
        } catch (e) {
            console.error(e);
            showToast(`Couldn't save the edit: ${rpcErrorMessage(e)}`, 'danger');
            return false;
        } finally {
            setIsAddingComment(false);
        }
    };

    // The submit runs in the background: the modal closes at once and a toast
    // reports how it went, so the reviewer can read on — or move to the next
    // PR — while GitHub takes the review and the server refetches the PR.
    // Opens the Submit Review modal on the PR's saved draft when there is one,
    // else on the review feedback. `event` is the verdict the mobile bar picked.
    const openSubmitModal = (event?: string) => {
        const draft = loadReviewDraft(prRef);
        setReviewBody(draft ? draft.body : feedbackBody);
        setReviewEvent(event ?? draft?.event ?? reviewEvent);
        setSubmitting(true);
    };

    const changeReviewBody = (body: string) => {
        setReviewBody(body);
        saveReviewDraft(prRef, { body, event: reviewEvent });
    };

    const changeReviewEvent = (event: string) => {
        setReviewEvent(event);
        saveReviewDraft(prRef, { body: reviewBody, event });
    };

    const handleSubmitReview = async () => {
        const key = prRef;
        const event = reviewEvent;
        const body = reviewBody;
        setSubmitting(false);
        setSubmittingPRs(prev => new Set(prev).add(key));
        try {
            // The reply is the post-submission PR, fetched fresh from GitHub
            // by the server. Applying it directly is the refresh — calling
            // handleSync() here would throw this payload away and pay for the
            // identical forced refetch a second time.
            const res = await rpcCall<PRResponse>('RPCHandler.SubmitReview', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                    Event: event,
                    Body: body,
                },
            ]);
            clearReviewDraft(key);
            // Only a view still showing this PR takes the refreshed payload;
            // one the reviewer has moved on from gets just the toast.
            if (prKey.current === key) {
                setReviewBody('');
                applyPRResponse(res);
                loadPluginOutputs();
                loadAIOutputs();
            }
            // A reply GitHub refused is still in the pending list — say so
            // rather than letting the submit look clean while the reply
            // quietly stayed behind.
            const failed = res.failed_replies || [];
            if (failed.length > 0) {
                console.error('Replies GitHub refused:', failed);
            }
            showToast(
                reviewSubmittedMessage(event, key, failed.length),
                failed.length > 0 ? 'danger' : 'success'
            );
        } catch (e) {
            console.error(e);
            showToast(`Review on ${key} was not submitted: ${rpcErrorMessage(e)}`, 'danger');
            // Nothing went out, so hand the draft back for a retry, as it
            // was when Submit was clicked — unless the reviewer has moved on
            // to another PR.
            if (prKey.current === key) {
                setReviewEvent(event);
                setReviewBody(body);
                setSubmitting(true);
            }
        } finally {
            setSubmittingPRs(prev => {
                const next = new Set(prev);
                next.delete(key);
                return next;
            });
        }
    };

    const handleSaveFeedback = async () => {
        setIsSavingFeedback(true);
        try {
            await rpcCall('RPCHandler.SetFeedback', [
                {
                    Owner: owner,
                    Repo: repo,
                    Number: number,
                    Body: feedbackBody,
                },
            ]);
        } catch (e) {
            console.error(e);
            alert('Error saving feedback');
        } finally {
            setIsSavingFeedback(false);
        }
    };

    // Parsed diff lines — the shared input for the diff view, the file index,
    // and collapse-all.
    const parsedLines = useMemo(
        () => parseDiff(diff, expandedLineIndices),
        [diff, expandedLineIndices]
    );

    // Plugin annotations, anchored to the rows of the diff they refer to. Taken
    // from the loaded plugin outputs rather than the PR payload's identical
    // `annotations` field so rerunning a plugin refreshes the diff too.
    const annotationIndex = useMemo(
        () => indexAnnotations(collectPRAnnotations(pluginOutputs), parsedLines),
        [pluginOutputs, parsedLines]
    );
    const allAnnotationsVisible =
        annotationIndex.keys.length > 0 &&
        annotationIndex.keys.every(key => visibleAnnotationKeys.has(key));
    const toggleAllAnnotations = () =>
        setVisibleAnnotationKeys(allAnnotationsVisible ? new Set() : new Set(annotationIndex.keys));

    // File collapse handlers
    const toggleFileCollapse = (filename: string) => {
        setCollapsedFiles(prev => {
            const newSet = new Set(prev);
            if (newSet.has(filename)) {
                newSet.delete(filename);
            } else {
                newSet.add(filename);
            }
            return newSet;
        });
    };

    const collapseAllFiles = () => {
        const allFiles = new Set(
            parsedLines
                .filter(line => line.lineType === 'file-header' && line.file)
                .map(line => line.file!)
        );
        setCollapsedFiles(allFiles);
    };

    const expandAllFiles = () => {
        setCollapsedFiles(new Set());
    };

    const handleCommentClick = (idx: number, file: string, rowPos: number) => {
        if (activeLineIndex === idx) {
            setActiveLineIndex(null);
            setFilename('');
            setPosition('');
        } else {
            const pos = commentPosition(file, rowPos);
            if (pos === null) return;
            setFilename(file);
            setPosition(pos.toString());
            setActiveLineIndex(idx);
            setCommentBody('');
        }
    };

    const handleCodeClick = async (
        idx: number,
        _file: string,
        _pos: number,
        originalLineIndex: number,
        col: number
    ) => {
        if (!lsp.available || !metadata?.repo_path) return;
        if (activeLspIndex === idx) {
            setActiveLspIndex(null);
            lsp.clearData();
            return;
        }
        // Mark the line at once; the popover opens as answers arrive.
        setActiveLspIndex(idx);
        if ((await lsp.query(originalLineIndex, col)) === 'empty') {
            setActiveLspIndex(cur => (cur === idx ? null : cur));
        }
    };

    // Dock a floating code viewer as a tab
    const handleDockViewer = (viewerId: number, panel: PanelId = 'left') => {
        setDockState(prev => dockViewerState(prev, viewerId, panel));
    };

    // Undock a tab back to a floating modal
    const handleUndockTab = (tabId: number) => {
        setDockState(prev => undockTabState(prev, tabId));
    };

    // Close a docked tab
    const handleCloseDockedTab = (tabId: number) => {
        setDockState(prev => closeDockedTabState(prev, tabId));
    };

    // Dock a diff file as a tab
    const handleDockDiffFile = (filePath: string, panel: PanelId = 'left') => {
        setDockState(prev => dockDiffFileState(prev, filePath, panel));
    };

    // Move an AI report out of its modal into a pane beside the code: the
    // right panel of a split view, or a tab on a phone, where the view never
    // splits. A report already docked is brought to the front.
    const handleDockAIFeature = (featureId: string) => {
        setOpenAIFeature(null);
        setDockState(prev => dockAIFeature(prev, featureId, { beside: !isMobile }));
    };

    // Move a docked AI report back into its modal.
    const handleUndockAIFeature = (tabId: number, featureId: string) => {
        setDockState(prev => closeDockedTabState(prev, tabId));
        setOpenAIFeature(featureId);
    };

    // Toggle split pane
    const handleToggleSplit = () => {
        setDockState(prev => toggleSplit(prev));
    };

    // Swap the split view's two panels
    const handleSwapPanels = () => {
        setDockState(prev => swapPanels(prev));
    };

    // Set active tab for a specific panel
    const handleSetActiveTab = (panel: PanelId, tab: ActiveTab) => {
        setDockState(prev => ({
            ...prev,
            [panel]: { ...prev[panel], activeTab: tab },
        }));
    };

    // Handle drag-and-drop of tabs between panels
    const handleTabDragStart = useCallback(
        (e: React.DragEvent, tabId: number, sourcePanel: PanelId) => {
            e.dataTransfer.setData('application/x-tab', JSON.stringify({ tabId, sourcePanel }));
            e.dataTransfer.effectAllowed = 'move';
        },
        []
    );

    const handlePanelDragOver = useCallback((e: React.DragEvent) => {
        if (e.dataTransfer.types.includes('application/x-tab')) {
            e.preventDefault();
            e.dataTransfer.dropEffect = 'move';
        }
    }, []);

    const handlePanelDrop = useCallback((e: React.DragEvent, targetPanel: PanelId) => {
        e.preventDefault();
        setDragOverPanel(null);
        const raw = e.dataTransfer.getData('application/x-tab');
        if (!raw) return;
        const { tabId, sourcePanel } = JSON.parse(raw) as {
            tabId: number;
            sourcePanel: PanelId;
        };
        if (sourcePanel !== targetPanel) {
            setDockState(prev => moveTabToPanel(prev, tabId, targetPanel));
        }
    }, []);

    // Open a floating code viewer at a file/line (from LSP reference clicks).
    const handleOpenCodeViewer = (
        filePath: string,
        line: number,
        position: { x: number; y: number }
    ) => {
        setDockState(prev => ({
            ...prev,
            codeViewers: [
                ...prev.codeViewers,
                {
                    id: Date.now(),
                    filePath,
                    line,
                    position,
                },
            ],
        }));
    };

    // Custom Prism theme adjusted for diff context
    const customDiffTheme = useMemo(() => buildDiffTheme(theme), [theme]);

    // Comments as the diff on screen places them: on a filtered diff, those
    // on lines it shows, moved to their rows there.
    const displayedComments = useMemo(
        () => (filteredView ? commentsOnFilteredDiff(comments, filteredDiff) : comments),
        [filteredView, comments, filteredDiff]
    );

    // The full diff's rows while a filtered diff is on screen: what comment
    // positions count.
    const fullParsedLines = useMemo(
        () => (filteredView ? parseDiff(fullDiff) : null),
        [filteredView, fullDiff]
    );

    // What a submit would post: every comment left locally on this PR, each
    // anchored back to the diff rows it was left on.
    const pendingPreviews = useMemo(
        () => buildPendingPreviews(comments, fullParsedLines ?? parsedLines),
        [comments, fullParsedLines, parsedLines]
    );

    // Copy the GitHub link to the line whose number was clicked, as GitHub's
    // own Files changed view does: L for the base side's number, R for the
    // head's.
    const handleCopyLineLink = (row: ParsedLine, side: DiffSide) => {
        if (!metadata?.url || !row.file) return;
        const target = lineLinkTarget(
            row,
            side,
            filteredView && fullParsedLines
                ? {
                      fullRows: fullParsedLines,
                      toFullRow: (file, pos) => toFullPosition(filteredDiff, file, pos),
                  }
                : undefined
        );
        const url = githubDiffLink(metadata.url, row.file, target.side ?? undefined, target.line);
        const where = target.line != null ? `${row.file}:${target.side}${target.line}` : row.file;
        copyText(url).then(
            () => showToast(`Copied GitHub link to ${where}`, 'success'),
            e => {
                console.error(e);
                showToast(`Couldn't copy the link: ${url}`, 'danger');
            }
        );
    };

    const handleCancelInline = () => {
        setActiveLineIndex(null);
    };

    const scrollToFile = (file: string) => {
        // Expand the file if it was collapsed so the diff is visible.
        if (collapsedFiles.has(file)) {
            setCollapsedFiles(prev => {
                const next = new Set(prev);
                next.delete(file);
                return next;
            });
        }
        requestAnimationFrame(() => {
            // A large diff draws its rows progressively: draw everything
            // above the file first, so it doesn't move while the page scrolls.
            showRowsThrough(file);
            const el = document.getElementById(`file-${slugify(file)}`);
            if (!el) return;
            el.scrollIntoView({ behavior: 'smooth', block: 'start' });
            el.classList.remove('file-flash');
            // Re-trigger the CSS animation.
            void el.offsetWidth;
            el.classList.add('file-flash');
        });
    };

    // Scroll the diff to a thread's row and flash it. A thread the diff on
    // screen doesn't show (outdated, or off a filtered diff) goes to its file
    // instead; a PR-level conversation comment has nowhere to go.
    const revealThreadInDiff = (rootId: string, file: string) => {
        if (!file) return;
        if (collapsedFiles.has(file)) {
            setCollapsedFiles(prev => {
                const next = new Set(prev);
                next.delete(file);
                return next;
            });
        }
        // Two frames: one for the file to expand, one for layout.
        requestAnimationFrame(() =>
            requestAnimationFrame(() => {
                // A large diff draws its rows progressively.
                showRowsThrough(file);
                const row = document.querySelector<HTMLElement>(
                    `[data-thread-anchors~="${CSS.escape(rootId)}"]`
                );
                if (!row) {
                    scrollToFile(file);
                    return;
                }
                row.scrollIntoView({ behavior: 'smooth', block: 'center' });
                row.classList.remove('thread-flash');
                void row.offsetWidth; // re-trigger the animation
                row.classList.add('thread-flash');
            })
        );
    };

    // Select a thread in the tray; `reveal` also takes the diff to it. On a
    // phone the tray covers the diff, so revealing closes it.
    const selectThread = (thread: TrayThread, reveal: boolean) => {
        setSelectedThreadId(thread.rootId);
        if (!reveal) return;
        if (isMobile) setTrayOpen(false);
        revealThreadInDiff(thread.rootId, thread.path);
    };

    // A thread's file in the timeline: open it in the tray and take the diff
    // to its line. On a phone the tray would cover the diff it scrolled to.
    const openThreadFromTimeline = (rootId: string, path: string) => {
        setSelectedThreadId(rootId);
        if (!isMobile) setTrayOpen(true);
        revealThreadInDiff(rootId, path);
    };

    // A commented row's badge: open the tray on the row's first thread, or
    // close it when it is already showing one of them.
    const openThreadsInTray = (rootIds: string[]) => {
        if (trayOpen && selectedThreadId !== null && rootIds.includes(selectedThreadId)) {
            setTrayOpen(false);
            return;
        }
        setSelectedThreadId(rootIds[0] ?? null);
        setTrayOpen(true);
    };

    // Take the reviewer from an AI report item to its thread: open it in the
    // tray and scroll the diff to its line (or file, when it's outdated). The
    // modal closes; a docked report (`fromTab`) stays where it is, the review
    // shown beside it.
    const jumpToReportItem = (item: ReportItem, fromTab?: number) => {
        if (fromTab === undefined) {
            setOpenAIFeature(null);
        } else {
            setDockState(prev => revealReview(prev, fromTab, prev.split && !isMobile));
        }
        setSelectedThreadId(item.root_comment_id);
        setTrayOpen(true);
        if (!isMobile && item.path) revealThreadInDiff(item.root_comment_id, item.path);
    };

    // Scroll the diff to the code a change diagram's node stands for and
    // flash its lines. Lines the diff on screen doesn't show (a filtered diff
    // that leaves them out) take the reviewer to their file instead, as does
    // removed code while a filtered diff is on screen: its base-side lines are
    // numbered from the commit it starts at, so they can't be told apart.
    const revealSourceInDiff = (source: DiagramSource) => {
        if (collapsedFiles.has(source.path)) {
            setCollapsedFiles(prev => {
                const next = new Set(prev);
                next.delete(source.path);
                return next;
            });
        }
        // Two frames: one for the file to expand, one for layout.
        requestAnimationFrame(() =>
            requestAnimationFrame(() => {
                // A large diff draws its rows progressively.
                showRowsThrough(source.path);
                const rows = sourceRowsInDiff(source, { headOnly: filteredView });
                if (rows.length === 0) {
                    scrollToFile(source.path);
                    return;
                }
                rows[0].scrollIntoView({ behavior: 'smooth', block: 'center' });
                for (const row of rows) {
                    row.classList.remove('source-flash');
                    void row.offsetWidth; // re-trigger the animation
                    row.classList.add('source-flash');
                }
            })
        );
    };

    // Take the reviewer from a change diagram's node to its code. The modal
    // closes; a docked report (`fromTab`) stays where it is, the review shown
    // beside it.
    const jumpToDiagramSource = (source: DiagramSource, fromTab?: number) => {
        if (fromTab === undefined) {
            setOpenAIFeature(null);
        } else {
            setDockState(prev => revealReview(prev, fromTab, prev.split && !isMobile));
        }
        revealSourceInDiff(source);
    };

    const openFeature = aiFeatures.find(f => f.id === openAIFeature);

    // The auto-approve verdict, when a section holding the PR turns that on:
    // the metadata says whether there is one, the feature's output (which
    // follows every run) where it stands.
    const autoApproveBadge = currentAutoApproveBadge(
        metadata?.auto_approve,
        aiOutputs[AUTO_APPROVE]
    );
    const openAutoApproveReport = () =>
        findAITab(dockState, AUTO_APPROVE) !== null
            ? handleDockAIFeature(AUTO_APPROVE)
            : setOpenAIFeature(AUTO_APPROVE);
    const rerunAutoApprove = async () => {
        const key = prKey.current;
        setRerunningAutoApprove(true);
        try {
            const reply = await runAIFeature({
                Owner: owner,
                Repo: repo,
                Number: number,
                Feature: AUTO_APPROVE,
                Force: true,
            });
            if (prKey.current !== key) return;
            if (reply.output) setAIOutputs(prev => ({ ...prev, [AUTO_APPROVE]: reply.output! }));
            if (!reply.okay) showToast(reply.message || 'Auto-approve did not start', 'warning');
        } catch (e) {
            if (prKey.current === key) {
                showToast(`Could not start auto-approve: ${rpcErrorMessage(e)}`, 'danger');
            }
        } finally {
            if (prKey.current === key) setRerunningAutoApprove(false);
        }
    };

    // Every conversation on the PR, grouped for the tray. Positions count rows
    // of the full diff, so that's where each thread's line is looked up; the
    // files come in the order the diff view shows them.
    const trayGroups = useMemo(
        () =>
            buildTrayGroups(
                comments,
                outdatedComments,
                fullParsedLines ?? parsedLines,
                fileOrderOf(sortParsedLinesTestsLast(fullParsedLines ?? parsedLines))
            ),
        [comments, outdatedComments, fullParsedLines, parsedLines]
    );
    const trayCounts = useMemo(() => countTrayThreads(trayGroups), [trayGroups]);

    // The toolbar's actions, drawn in the sticky toolbar above the diff or,
    // while that toolbar is low in the window or below it (a long description
    // or Conversation), down the overview's sidebar.
    const actionsInSidebar = toolbarLow && !isMobile && !!metadata;
    const toolbarActions = (
        <>
            <Button onClick={handleSync} loading={loading}>
                {loading ? 'Syncing...' : '↻ Sync'}
            </Button>
            <Button
                onClick={() => {
                    if (collapsedFiles.size > 0) {
                        expandAllFiles();
                    } else {
                        collapseAllFiles();
                    }
                }}
                variant="secondary"
                size="sm"
                disabled={loading}
            >
                {collapsedFiles.size > 0 ? '▼ Expand All' : '◀ Collapse All'}
            </Button>
            <Button
                onClick={() => setWrapLines(w => !w)}
                variant={wrapLines ? 'primary' : 'secondary'}
                size="sm"
                disabled={loading}
                title={wrapLines ? 'Wrapping long lines' : 'Long lines scroll horizontally'}
            >
                ↩ Wrap
            </Button>
            {diffFilters.length > 0 && (
                <Select
                    aria-label="Diff range"
                    title={
                        diffFilters.find(f => f.id === diffFilter)?.description ??
                        "The PR's whole diff"
                    }
                    value={diffFilter}
                    disabled={loading || filterLoading}
                    onChange={e => selectDiffFilter(e.target.value)}
                    options={[
                        { value: '', label: 'Full diff' },
                        ...diffFilters.map(f => ({ value: f.id, label: f.name })),
                    ]}
                    style={{ minWidth: 0, fontSize: '13px' }}
                />
            )}
            <Button
                onClick={() => setTrayOpen(open => !open)}
                variant={trayOpen ? 'primary' : 'secondary'}
                aria-pressed={trayOpen}
                title={
                    trayOpen
                        ? 'Close the comment tray'
                        : 'Every comment on this PR, beside the diff'
                }
            >
                💬 Comments
                {trayCounts.all > 0 &&
                    (trayCounts.open > 0 ? ` (${trayCounts.open} open)` : ` (${trayCounts.all})`)}
            </Button>
            <Button
                onClick={() => openSubmitModal()}
                style={{ background: 'var(--success)' }}
                disabled={loading}
                loading={isSubmittingReview}
            >
                {isSubmittingReview ? 'Submitting Review...' : 'Submit Review'}
            </Button>
            {autoApproveBadge && (
                <AutoApproveBadge
                    badge={autoApproveBadge}
                    open={autoApproveOpen}
                    onOpenChange={setAutoApproveOpen}
                    report={parseAutoApproveReport(aiOutputs[AUTO_APPROVE]?.report)}
                    onOpenReport={openAutoApproveReport}
                    onApprove={() => openSubmitModal('APPROVE')}
                    onRerun={rerunAutoApprove}
                    rerunning={rerunningAutoApprove}
                    onRunChecks={plugins => plugins.forEach(executePlugin)}
                    isRunning={plugin =>
                        executingPlugins.has(plugin) || pluginOutputs[plugin]?.status === 'pending'
                    }
                    onAutoRun={onAutoRun}
                />
            )}
            <Button
                onClick={() => {
                    setShowPlugins(!showPlugins);
                    if (!showPlugins) loadPluginOutputs();
                }}
                variant={showPlugins ? 'primary' : 'secondary'}
            >
                Plugins{' '}
                {Object.keys(pluginOutputs).length > 0
                    ? `(${Object.keys(pluginOutputs).length})`
                    : ''}
            </Button>
            {aiFeatures.map(feature => {
                // Auto-approve has its badge beside Submit Review instead.
                if (feature.id === AUTO_APPROVE) return null;
                const output = aiOutputs[feature.id];
                const count = attentionCount(output);
                const generating = aiRuns.generating(feature.id);
                const docked = findAITab(dockState, feature.id) !== null;
                return (
                    <Button
                        key={feature.id}
                        // A docked report is brought to the front of its
                        // pane. Without a result there is nothing to open
                        // yet: generate one in the background instead.
                        onClick={() =>
                            docked
                                ? handleDockAIFeature(feature.id)
                                : hasResult(output)
                                  ? setOpenAIFeature(feature.id)
                                  : aiRuns.generate(feature)
                        }
                        variant={openAIFeature === feature.id || docked ? 'primary' : 'secondary'}
                        loading={generating}
                        title={generating ? `Generating ${feature.name}…` : feature.description}
                    >
                        ✦ {feature.name}
                        {count !== null && (count > 0 ? ` (${count})` : ' ✓')}
                    </Button>
                );
            })}
            {annotationIndex.count > 0 && (
                <Button
                    onClick={toggleAllAnnotations}
                    variant={allAnnotationsVisible ? 'primary' : 'secondary'}
                    size="sm"
                    title={
                        allAnnotationsVisible
                            ? 'Collapse every plugin annotation in the diff'
                            : 'Expand every plugin annotation in the diff'
                    }
                >
                    ⚑ Annotations ({annotationIndex.count})
                </Button>
            )}
        </>
    );

    if (loading && !content) return <div style={{ padding: '20px' }}>Loading PR...</div>;

    // `contained`: the diff is in a split panel or a docked diff tab rather
    // than across the page, so unwrapped lines scroll inside it.
    const renderDiff = (filterFile?: string, contained = false) => (
        <DiffView
            parsedLines={parsedLines}
            resetKey={prRef}
            filterFile={filterFile}
            comments={displayedComments}
            outdatedComments={outdatedComments}
            collapsedFiles={collapsedFiles}
            trayOpen={trayOpen}
            selectedThreadId={selectedThreadId}
            annotations={annotationIndex}
            visibleAnnotationKeys={visibleAnnotationKeys}
            activeLineIndex={activeLineIndex}
            activeLspIndex={activeLspIndex}
            commentBody={commentBody}
            isAddingComment={isAddingComment}
            isMobile={isMobile}
            contained={contained}
            wrapLines={wrapLines}
            diffTheme={customDiffTheme}
            lspData={lsp.lspData}
            onOpenThreads={openThreadsInTray}
            onToggleAnnotations={toggleAnnotations}
            onAnnotationToComment={handleAnnotationToComment}
            onCommentClick={handleCommentClick}
            onCodeClick={handleCodeClick}
            onToggleFileCollapse={toggleFileCollapse}
            onShowOutdated={setActiveOutdatedFile}
            onDockDiffFile={handleDockDiffFile}
            onExpandHunk={handleExpandHunk}
            onCopyLineLink={handleCopyLineLink}
            onOpenCodeViewer={handleOpenCodeViewer}
            onClearLspData={() => lsp.clearData()}
            onCloseLsp={() => {
                setActiveLspIndex(null);
                lsp.clearData();
            }}
            onCancelInline={handleCancelInline}
            onChangeCommentBody={setCommentBody}
            onSubmitInline={handleAddComment}
        />
    );

    return (
        <div className="review-container" style={isMobile ? { paddingBottom: '72px' } : undefined}>
            {/* The PR's title and description, then its Conversation: every
                commit, comment and review since, beside its reviewers */}
            {metadata && (
                <PROverview
                    metadata={metadata}
                    reviews={reviews}
                    comments={comments}
                    outdatedComments={outdatedComments}
                    commits={commits}
                    collapsed={conversationCollapsed}
                    onToggleCollapsed={toggleConversation}
                    onOpenThread={openThreadFromTimeline}
                    busy={isAddingComment}
                    resolvingThreadId={resolvingThreadId}
                    onReply={(thread, body) => replyToThread(thread, body, { openTray: false })}
                    onEdit={handleEditComment}
                    onDelete={c => handleDeleteComment(parseInt(c.id, 10))}
                    onResolve={handleResolveThread}
                    sideActions={actionsInSidebar ? toolbarActions : undefined}
                    onTogglePin={handleTogglePin}
                    pinBusy={pinBusy}
                />
            )}

            {/* Toolbar */}
            <div
                ref={toolbarRef}
                className="toolbar"
                style={{
                    display: 'flex',
                    flexWrap: 'wrap',
                    gap: '10px',
                    marginBottom: '16px',
                    padding: '12px 16px',
                    background: 'var(--bg-secondary)',
                    borderRadius: '8px',
                    border: '1px solid var(--border)',
                    position: 'sticky',
                    top: '10px',
                    zIndex: 10,
                }}
            >
                <div className={`toolbar-actions${actionsInSidebar ? ' is-in-sidebar' : ''}`}>
                    {toolbarActions}
                </div>

                <span
                    style={{
                        marginLeft: 'auto',
                        display: 'inline-flex',
                        alignItems: 'center',
                        gap: '10px',
                    }}
                >
                    <span
                        title="Click any line of code to comment. Click a file pill below to jump to that file."
                        style={{
                            display: 'inline-flex',
                            alignItems: 'center',
                            justifyContent: 'center',
                            width: '24px',
                            height: '24px',
                            borderRadius: '50%',
                            border: '1px solid var(--border)',
                            color: 'var(--text-secondary)',
                            fontSize: '12px',
                            cursor: 'help',
                            userSelect: 'none',
                        }}
                    >
                        ?
                    </span>
                    {onNavigatePR && onBackToList && (
                        <ReviewNav
                            onNavigatePR={onNavigatePR}
                            onBackToList={onBackToList}
                            navigating={navigating}
                        />
                    )}
                </span>
            </div>

            {/* File index — jump to any file in the diff */}
            <FileIndex
                parsed={parsedLines}
                testFiles={metadata?.diff_breakdown?.test_files}
                onSelectFile={scrollToFile}
            />

            {/* Dock zone for floating modal drag-to-dock */}
            {dockedTabs.length > 0 ? (
                <div
                    data-dock-zone
                    style={{
                        height: '0px',
                        overflow: 'hidden',
                    }}
                />
            ) : (
                <div
                    data-dock-zone
                    style={{
                        height: '0px',
                        overflow: 'hidden',
                        transition: 'all 0.2s ease',
                        borderRadius: '8px',
                        marginBottom: '0',
                    }}
                >
                    <style>{`
                        [data-dock-zone][data-dock-hover="true"] {
                            height: 40px !important;
                            overflow: visible !important;
                            background: var(--bg-secondary) !important;
                            border: 2px dashed var(--accent) !important;
                            margin-bottom: 8px !important;
                            display: flex !important;
                            align-items: center !important;
                            justify-content: center !important;
                        }
                    `}</style>
                    <span style={{ color: 'var(--accent)', fontSize: '13px', fontWeight: 500 }}>
                        Drop here to pin as tab
                    </span>
                </div>
            )}

            {/* Split Pane Layout */}
            {(() => {
                const hasTabs = dockedTabs.length > 0;

                // Render a panel's tab bar
                const renderTabBar = (
                    panelId: PanelId,
                    panel: PanelState,
                    showSplitBtn: boolean
                ) => (
                    <div
                        data-dock-zone={panelId === 'left' ? '' : undefined}
                        style={{
                            display: 'flex',
                            alignItems: 'stretch',
                            gap: '0',
                            marginBottom: '0',
                            background: 'var(--bg-secondary)',
                            borderRadius: '8px 8px 0 0',
                            border: '1px solid var(--border)',
                            borderBottom: 'none',
                            overflow: 'hidden',
                            transition: 'box-shadow 0.2s ease',
                            ...(dragOverPanel === panelId
                                ? { boxShadow: 'inset 0 0 0 2px var(--accent)' }
                                : {}),
                        }}
                        onDragOver={handlePanelDragOver}
                        onDragEnter={() => setDragOverPanel(panelId)}
                        onDragLeave={e => {
                            if (!e.currentTarget.contains(e.relatedTarget as Node)) {
                                setDragOverPanel(null);
                            }
                        }}
                        onDrop={e => handlePanelDrop(e, panelId)}
                    >
                        <button
                            onClick={() => handleSetActiveTab(panelId, 'review')}
                            style={{
                                padding: '10px 20px',
                                background:
                                    panel.activeTab === 'review'
                                        ? 'var(--bg-primary)'
                                        : 'transparent',
                                border: 'none',
                                borderBottom:
                                    panel.activeTab === 'review'
                                        ? '2px solid var(--accent)'
                                        : '2px solid transparent',
                                color:
                                    panel.activeTab === 'review'
                                        ? 'var(--text-primary)'
                                        : 'var(--text-secondary)',
                                fontSize: '13px',
                                fontWeight: panel.activeTab === 'review' ? 600 : 400,
                                cursor: 'pointer',
                                display: 'flex',
                                alignItems: 'center',
                                gap: '6px',
                                transition: 'all 0.15s ease',
                            }}
                        >
                            <span style={{ color: 'var(--accent)' }}>◈</span>
                            Review
                        </button>
                        {panel.dockedTabs.map(tab => {
                            const aiName =
                                tab.tabType === 'ai'
                                    ? (aiFeatures.find(f => f.id === tab.featureId)?.name ??
                                      tab.featureId)
                                    : undefined;
                            const tabFilename = tab.filePath.split('/').pop() || tab.filePath;
                            const isActive = panel.activeTab === tab.id;
                            return (
                                <div
                                    key={tab.id}
                                    draggable
                                    onDragStart={e => handleTabDragStart(e, tab.id, panelId)}
                                    style={{
                                        display: 'flex',
                                        alignItems: 'center',
                                        background: isActive ? 'var(--bg-primary)' : 'transparent',
                                        borderBottom: isActive
                                            ? '2px solid var(--accent)'
                                            : '2px solid transparent',
                                        transition: 'all 0.15s ease',
                                        cursor: 'grab',
                                    }}
                                >
                                    <button
                                        onClick={() => handleSetActiveTab(panelId, tab.id)}
                                        style={{
                                            padding: '10px 12px',
                                            background: 'transparent',
                                            border: 'none',
                                            color: isActive
                                                ? 'var(--text-primary)'
                                                : 'var(--text-secondary)',
                                            fontSize: '13px',
                                            fontWeight: isActive ? 600 : 400,
                                            cursor: 'inherit',
                                            fontFamily: aiName ? undefined : 'var(--font-mono)',
                                            display: 'flex',
                                            alignItems: 'center',
                                            gap: '6px',
                                        }}
                                        title={aiName ?? tab.filePath}
                                    >
                                        {aiName !== undefined ? (
                                            <>
                                                <span style={{ color: 'var(--accent)' }}>✦</span>
                                                {aiName}
                                            </>
                                        ) : (
                                            tabFilename
                                        )}
                                        {tab.line > 1 && (
                                            <span
                                                style={{
                                                    fontSize: '11px',
                                                    color: 'var(--text-tertiary)',
                                                }}
                                            >
                                                :{tab.line}
                                            </span>
                                        )}
                                    </button>
                                    <button
                                        onClick={e => {
                                            e.stopPropagation();
                                            handleCloseDockedTab(tab.id);
                                        }}
                                        style={{
                                            background: 'transparent',
                                            border: 'none',
                                            color: 'var(--text-tertiary)',
                                            fontSize: '14px',
                                            cursor: 'pointer',
                                            padding: '4px 8px 4px 0',
                                            lineHeight: 1,
                                        }}
                                        title="Close tab"
                                    >
                                        ×
                                    </button>
                                </div>
                            );
                        })}
                        {showSplitBtn && !isMobile && (
                            <button
                                onClick={handleToggleSplit}
                                style={{
                                    marginLeft: 'auto',
                                    padding: '6px 12px',
                                    background: 'transparent',
                                    border: 'none',
                                    color: dockState.split
                                        ? 'var(--accent)'
                                        : 'var(--text-tertiary)',
                                    fontSize: '14px',
                                    cursor: 'pointer',
                                    display: 'flex',
                                    alignItems: 'center',
                                    gap: '4px',
                                    transition: 'color 0.15s ease',
                                }}
                                title={
                                    dockState.split ? 'Close split view' : 'Split view vertically'
                                }
                            >
                                <span style={{ fontFamily: 'monospace', fontSize: '16px' }}>
                                    {dockState.split ? '◧' : '◫'}
                                </span>
                            </button>
                        )}
                    </div>
                );

                // Render the review content (diff + feedback)
                // Two panels side by side; never on a phone, where they'd be
                // too narrow to read.
                const splitView = dockState.split && !isMobile;

                const renderReviewContent = (inPanel: boolean) => (
                    <>
                        {/* Diff Section */}
                        <div
                            className="diff-section"
                            style={{
                                background: 'var(--bg-secondary)',
                                borderRadius: inPanel ? '0 0 8px 8px' : '8px',
                                border: '1px solid var(--border)',
                                borderTop: inPanel ? 'none' : undefined,
                                // No `overflow: hidden/auto/scroll` — those make this a
                                // scroll container, which would re-anchor descendant
                                // `position: sticky` rows (hunk + file headers) to this
                                // box instead of the viewport.
                            }}
                        >
                            <div
                                style={{
                                    padding: '12px 16px',
                                    borderBottom: '1px solid var(--border)',
                                    background: 'var(--bg-primary)',
                                    fontSize: '13px',
                                    fontWeight: 500,
                                    color: 'var(--text-secondary)',
                                    display: 'flex',
                                    alignItems: 'center',
                                    gap: '8px',
                                }}
                            >
                                <span style={{ color: 'var(--accent)' }}>◈</span>
                                Changes
                                {metadata && !metadata.repo_path && (
                                    <div
                                        style={{
                                            marginLeft: '12px',
                                            display: 'inline-flex',
                                            alignItems: 'center',
                                            gap: '6px',
                                            color: 'var(--warning)',
                                            fontSize: '12px',
                                            fontWeight: 400,
                                        }}
                                    >
                                        <span style={{ fontSize: '14px' }}>⚠️</span>
                                        Repo not found locally. LSP disabled.
                                    </div>
                                )}
                                {lsp.available === false && (
                                    <div
                                        style={{
                                            marginLeft: '12px',
                                            display: 'inline-flex',
                                            alignItems: 'center',
                                            gap: '6px',
                                            color: 'var(--warning)',
                                            fontSize: '12px',
                                            fontWeight: 400,
                                        }}
                                        title="diff-lsp binary not found on server path"
                                    >
                                        <span style={{ fontSize: '14px' }}>⚠️</span>
                                        LSP not active
                                    </div>
                                )}
                            </div>
                            {diffFilter && filteredDiff && (
                                <FilteredDiffBanner
                                    result={filteredDiff}
                                    filterName={
                                        diffFilters.find(f => f.id === diffFilter)?.name ??
                                        diffFilter
                                    }
                                    onShowFullDiff={() => selectDiffFilter('')}
                                />
                            )}
                            <div
                                style={{
                                    padding: '16px',
                                    fontFamily: 'var(--font-mono)',
                                    // Set from the Review Diff Font Size preference; the
                                    // diff's line numbers, +/- gutter and hunk headers
                                    // size themselves in `em` off this base.
                                    fontSize: 'var(--diff-font-size, 13px)',
                                    // No overflow:auto here — it would create a scroll
                                    // container and break sticky positioning of hunk
                                    // headers. Long lines are handled by per-line
                                    // overflow handling instead.
                                }}
                            >
                                {renderDiff(undefined, splitView)}
                            </div>
                        </div>

                        {/* Review Feedback Section (collapsed by default) */}
                        <div
                            style={{
                                background: 'var(--bg-secondary)',
                                borderRadius: '8px',
                                border: '1px solid var(--border)',
                                overflow: 'hidden',
                                marginTop: '16px',
                            }}
                        >
                            <button
                                type="button"
                                onClick={() => setFeedbackCollapsed(c => !c)}
                                aria-expanded={!feedbackCollapsed}
                                style={{
                                    width: '100%',
                                    background: 'var(--bg-primary)',
                                    borderTop: 'none',
                                    borderLeft: 'none',
                                    borderRight: 'none',
                                    borderBottom: feedbackCollapsed
                                        ? 'none'
                                        : '1px solid var(--border)',
                                    padding: '12px 16px',
                                    display: 'flex',
                                    alignItems: 'center',
                                    gap: '8px',
                                    cursor: 'pointer',
                                    color: 'var(--text-secondary)',
                                    fontSize: '13px',
                                    fontWeight: 500,
                                    textAlign: 'left',
                                }}
                            >
                                <span
                                    style={{
                                        display: 'inline-block',
                                        transform: feedbackCollapsed
                                            ? 'rotate(-90deg)'
                                            : 'rotate(0deg)',
                                        transition: 'transform 0.15s ease',
                                        fontSize: '10px',
                                    }}
                                >
                                    ▼
                                </span>
                                <span style={{ color: 'var(--accent)' }}>✎</span>
                                Review Feedback Draft
                                {feedbackBody.trim().length > 0 && (
                                    <span
                                        style={{
                                            fontSize: '11px',
                                            color: 'var(--accent)',
                                            background: 'var(--bg-info-dim)',
                                            border: '1px solid var(--border-info-dim)',
                                            borderRadius: '10px',
                                            padding: '1px 8px',
                                        }}
                                    >
                                        {feedbackBody.trim().length} chars
                                    </span>
                                )}
                                <span
                                    style={{
                                        marginLeft: 'auto',
                                        fontSize: '11px',
                                        color: 'var(--text-tertiary)',
                                        fontWeight: 400,
                                    }}
                                >
                                    pre-fills the Submit Review body
                                </span>
                            </button>
                            {!feedbackCollapsed && (
                                <div style={{ padding: '16px' }}>
                                    <textarea
                                        placeholder="Write your overall review feedback here... This will be pre-filled in the Submit Review body."
                                        value={feedbackBody}
                                        onChange={e => setFeedbackBody(e.target.value)}
                                        disabled={isSavingFeedback}
                                        style={{
                                            width: '100%',
                                            minHeight: '120px',
                                            padding: '10px',
                                            background: 'var(--bg-primary)',
                                            border: '1px solid var(--border)',
                                            color: 'var(--text-primary)',
                                            borderRadius: '6px',
                                            fontFamily: 'inherit',
                                            fontSize: '13px',
                                            resize: 'vertical',
                                            boxSizing: 'border-box',
                                        }}
                                    />
                                    <div
                                        style={{
                                            display: 'flex',
                                            gap: '10px',
                                            justifyContent: 'flex-end',
                                            marginTop: '10px',
                                        }}
                                    >
                                        <Button
                                            onClick={handleSaveFeedback}
                                            size="sm"
                                            loading={isSavingFeedback}
                                            disabled={isSavingFeedback}
                                        >
                                            Save Draft
                                        </Button>
                                    </div>
                                </div>
                            )}
                        </div>
                    </>
                );

                // Render a panel's content area
                const renderPanelContent = (_panelId: PanelId, panel: PanelState) => (
                    <>
                        {panel.activeTab === 'review' && renderReviewContent(true)}
                        {panel.dockedTabs.map(tab => (
                            <div
                                key={tab.id}
                                style={{
                                    display: panel.activeTab === tab.id ? 'block' : 'none',
                                    background: 'var(--bg-secondary)',
                                    borderRadius: '0 0 8px 8px',
                                    border: '1px solid var(--border)',
                                    borderTop: 'none',
                                    overflow: 'hidden',
                                    height: '70vh',
                                }}
                            >
                                {tab.tabType === 'ai' && tab.featureId ? (
                                    <AIReportPane
                                        // Mounted afresh for each PR, so one
                                        // never shows another's report.
                                        key={prRef}
                                        featureId={tab.featureId}
                                        name={aiFeatures.find(f => f.id === tab.featureId)?.name}
                                        owner={owner}
                                        repo={repo}
                                        number={number}
                                        initialOutput={aiOutputs[tab.featureId]}
                                        onOutput={output =>
                                            setAIOutputs(prev => ({
                                                ...prev,
                                                [output.feature]: output,
                                            }))
                                        }
                                        onJumpToItem={item => jumpToReportItem(item, tab.id)}
                                        onJumpToSource={source =>
                                            jumpToDiagramSource(source, tab.id)
                                        }
                                        onUndock={() =>
                                            handleUndockAIFeature(tab.id, tab.featureId!)
                                        }
                                    />
                                ) : tab.tabType === 'diff' ? (
                                    <div
                                        style={{
                                            height: '100%',
                                            overflowY: 'auto',
                                            padding: '16px',
                                            fontFamily: 'var(--font-mono)',
                                            fontSize: 'var(--diff-font-size, 13px)',
                                        }}
                                    >
                                        {renderDiff(tab.filePath, true)}
                                    </div>
                                ) : (
                                    <CodeViewerModal
                                        isOpen={true}
                                        onClose={() => handleCloseDockedTab(tab.id)}
                                        filePath={tab.filePath}
                                        repoPath={checkoutPath}
                                        initialLine={tab.line}
                                        theme={theme}
                                        docked={true}
                                        onUndock={() => handleUndockTab(tab.id)}
                                    />
                                )}
                            </div>
                        ))}
                    </>
                );

                // No tabs docked — just show review content directly
                if (!hasTabs) {
                    return renderReviewContent(false);
                }

                // Tabs docked, not split — single panel. Split view is also
                // forced off on phones, where two side-by-side panels are too
                // narrow to read.
                if (!splitView) {
                    return (
                        <div>
                            {renderTabBar('left', dockState.left, true)}
                            {renderPanelContent('left', dockState.left)}
                        </div>
                    );
                }

                // Split view — two panels side by side. Each clips what its
                // content can't fit (`clip`, unlike `hidden`, makes no scroll
                // container, so the review's sticky headers still pin to the
                // viewport) rather than letting it spill under the other panel;
                // the diff itself scrolls or wraps inside the panel.
                const panelStyle: React.CSSProperties = {
                    flex: 1,
                    minWidth: 0,
                    overflowX: 'clip',
                    position: 'sticky',
                    top: '70px',
                };
                return (
                    <div style={{ display: 'flex', alignItems: 'flex-start' }}>
                        <div style={panelStyle}>
                            {renderTabBar('left', dockState.left, true)}
                            {renderPanelContent('left', dockState.left)}
                        </div>
                        {/* The gutter between the panels, holding the swap
                            button: it sticks with the panels' tab bars at
                            the top of the viewport, straddling both. */}
                        <div
                            style={{
                                flex: '0 0 8px',
                                position: 'sticky',
                                top: '70px',
                                height: '40px',
                                display: 'flex',
                                alignItems: 'center',
                                justifyContent: 'center',
                                zIndex: 5,
                            }}
                        >
                            <button
                                className="swap-panels-btn"
                                onClick={handleSwapPanels}
                                title="Swap panels"
                                aria-label="Swap panels"
                                style={{
                                    flex: '0 0 auto',
                                    width: '24px',
                                    height: '24px',
                                    padding: 0,
                                    borderRadius: '50%',
                                    border: '1px solid var(--border)',
                                    background: 'var(--bg-primary)',
                                    color: 'var(--text-secondary)',
                                    fontSize: '13px',
                                    lineHeight: 1,
                                    cursor: 'pointer',
                                    display: 'flex',
                                    alignItems: 'center',
                                    justifyContent: 'center',
                                    boxShadow: '0 1px 3px rgba(0, 0, 0, 0.2)',
                                }}
                            >
                                ⇄
                            </button>
                        </div>
                        <div style={panelStyle}>
                            {renderTabBar('right', dockState.right, false)}
                            {renderPanelContent('right', dockState.right)}
                        </div>
                    </div>
                );
            })()}

            <ReviewSubmitModal
                isOpen={submitting}
                reviewEvent={reviewEvent}
                reviewBody={reviewBody}
                pendingPreviews={pendingPreviews}
                username={githubUsername}
                diffTheme={customDiffTheme}
                onChangeReviewEvent={changeReviewEvent}
                onChangeReviewBody={changeReviewBody}
                onClose={() => setSubmitting(false)}
                onSubmit={handleSubmitReview}
            />

            {showPlugins && (
                <PluginsPanel
                    pluginOutputs={pluginOutputs}
                    executingPlugins={executingPlugins}
                    onRefresh={loadPluginOutputs}
                    onExecutePlugin={executePlugin}
                    onClose={() => setShowPlugins(false)}
                />
            )}

            {openFeature && (
                <AIReportModal
                    feature={openFeature}
                    owner={owner}
                    repo={repo}
                    number={number}
                    initialOutput={aiOutputs[openFeature.id]}
                    onClose={() => setOpenAIFeature(null)}
                    onOutput={output =>
                        setAIOutputs(prev => ({ ...prev, [output.feature]: output }))
                    }
                    onJumpToItem={item => jumpToReportItem(item)}
                    onJumpToSource={source => jumpToDiagramSource(source)}
                    onDock={() => handleDockAIFeature(openFeature.id)}
                />
            )}

            {trayOpen && (
                <CommentTray
                    groups={trayGroups}
                    selectedId={selectedThreadId}
                    isMobile={isMobile}
                    width={trayWidth}
                    busy={isAddingComment}
                    resolvingThreadId={resolvingThreadId}
                    onResize={setTrayWidth}
                    onResizeEnd={saveTrayWidth}
                    onSelect={selectThread}
                    onReply={(thread, body) => replyToThread(thread, body, { openTray: true })}
                    onEdit={handleEditComment}
                    onDelete={c => handleDeleteComment(parseInt(c.id, 10))}
                    onDeleteAllLocal={handleDeleteAllLocalComments}
                    onResolve={handleResolveThread}
                    onJumpToFile={file => {
                        if (isMobile) setTrayOpen(false);
                        scrollToFile(file);
                    }}
                    onClose={() => setTrayOpen(false)}
                />
            )}

            {activeOutdatedFile && (
                <OutdatedCommentsPanel
                    file={activeOutdatedFile}
                    outdatedComments={outdatedComments}
                    diffTheme={customDiffTheme}
                    onClose={() => setActiveOutdatedFile(null)}
                />
            )}

            {/* Code Viewer Modals */}
            {codeViewers.map(viewer => (
                <CodeViewerModal
                    key={viewer.id}
                    isOpen={true}
                    onClose={() =>
                        setDockState(prev => ({
                            ...prev,
                            codeViewers: prev.codeViewers.filter(v => v.id !== viewer.id),
                        }))
                    }
                    filePath={viewer.filePath}
                    repoPath={checkoutPath}
                    initialLine={viewer.line}
                    theme={theme}
                    initialPosition={viewer.position}
                    onDock={() => handleDockViewer(viewer.id)}
                />
            ))}

            {isMobile && metadata && (
                <MobileReviewBar
                    loading={loading || isSubmittingReview}
                    onAction={openSubmitModal}
                />
            )}

            {/* Chat with a local agent about the PR, from the bottom-left corner */}
            <ChatWidget owner={owner} repo={repo} number={number} raised={isMobile && !!metadata} />
        </div>
    );
}
