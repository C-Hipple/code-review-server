import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { listAIFeatures, pinPR, rerunSection, rpcCall, rpcErrorMessage, unpinPR } from '../api';
import { reportFeatures, type AIFeatureInfo } from '../ai_utils';
import { autoApproveDisplay, type AutoApproveDisplay } from '../auto_approve_utils';
import { useIsMobile } from '../hooks/useMediaQuery';
import { usePRUpdates } from '../hooks/usePRUpdates';
import { useReviewsChanged } from '../hooks/useReviewsChanged';
import {
    Button,
    Input,
    Select,
    cn,
    getStatusTone,
    mapReviewEase,
    reviewEaseDisplay,
    Theme,
    ReviewLocation,
    type ReviewEaseDisplay,
    type ReviewEaseLevel,
    type StatusVariant,
} from '../design';
import {
    PINNED_SECTION,
    PR_STATES,
    authorLogin,
    ciFailingTitle,
    countByState,
    facetsByOpenCount,
    formatAbsoluteTime,
    formatRelativeTime,
    formatRerunSectionMessage,
    formatStateFilterLabel,
    groupBySection,
    itemMatchesQuery,
    itemMatchesReviewEase,
    itemMatchesStates,
    loadPRListViewState,
    loadStateFilter,
    parseGitHubPRUrl,
    prState,
    reviewEaseFacets,
    reviewEaseLevel,
    repoUrls,
    savePRListViewState,
    saveStateFilter,
    toggleStateFilter,
    uniqueValues,
} from '../pr_list_utils';
import type { Facet, PRState, ReviewItem } from '../pr_list_utils';
import { teamChips } from '../team_utils';
import {
    CHANGE_SECTIONS,
    isChangeFor,
    listChangeSeen,
    mergeReviewsChanged,
    prUpdateMessage,
    reviewsChangedMessage,
    type PRUpdate,
    type ReviewsChanged,
} from '../server_events';

interface PRListProps {
    onOpenReview: (owner: string, repo: string, number: number) => void;
    onOpenPluginOutput: (owner: string, repo: string, number: number) => void;
    onOpenAIOutput: (owner: string, repo: string, number: number) => void;
    theme: Theme;
    reviewLocation: ReviewLocation;
    onThemeChange: (theme: Theme) => void;
    /** Raises a transient notification, e.g. that a listed PR just changed. */
    onToast?: (message: string, variant?: StatusVariant) => void;
}

interface GetReviewsResponse {
    content: string;
    items: ReviewItem[];
}

/** How long a row the server just reported a change to stays highlighted. */
const UPDATED_HIGHLIGHT_MS = 2500;

/** Names a PR the same however its owner and repository are capitalized. */
const prKeyOf = (owner: string, repo: string, number: number) =>
    `${owner}/${repo}#${number}`.toLowerCase();

/** The sidebar's lifecycle buckets, plus the catch-all. */
type StateFilter = PRState | 'all';

const STATE_LABELS: Record<StateFilter, string> = {
    open: 'Open',
    draft: 'Draft',
    merged: 'Merged',
    closed: 'Closed',
    all: 'Everything',
};

/**
 * Stand-in value for the dropdowns when the facet list below them has several
 * boxes checked — a single-value control has nothing truthful to show, so it
 * names the size of the selection and does nothing when picked.
 */
const MULTIPLE = '__multiple__';

function selectValue(selection: Set<string>): string {
    if (selection.size === 1) return Array.from(selection)[0];
    return selection.size > 1 ? MULTIPLE : '';
}

function selectionFor(value: string): (prev: Set<string>) => Set<string> {
    return prev => (value === MULTIPLE ? prev : new Set(value ? [value] : []));
}

function repoHeading(selection: Set<string>): string {
    if (selection.size === 1) return Array.from(selection)[0];
    return selection.size > 1 ? `${selection.size} repositories` : 'All repositories';
}

/** Dim tone per lifecycle state, borrowed from the shared status palette. */
function stateTone(state: PRState) {
    switch (state) {
        case 'open':
            return getStatusTone('success');
        case 'merged':
            return {
                fg: 'var(--text-merged)',
                bg: 'var(--bg-merged-dim)',
                border: 'var(--border-merged-dim)',
            };
        case 'closed':
            return getStatusTone('danger');
        default:
            return getStatusTone('neutral');
    }
}

function Icon({ children, size = 16 }: { children: ReactNode; size?: number }) {
    return (
        <svg
            width={size}
            height={size}
            viewBox="0 0 16 16"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.4"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            style={{ flex: '0 0 auto' }}
        >
            {children}
        </svg>
    );
}

/** One glyph per sidebar bucket: open, draft, merged, closed, everything. */
const STATE_ICONS: Record<StateFilter, ReactNode> = {
    open: (
        <Icon>
            <circle cx="8" cy="8" r="5.25" />
            <circle cx="8" cy="8" r="1.6" fill="currentColor" stroke="none" />
        </Icon>
    ),
    draft: (
        <Icon>
            <circle cx="8" cy="8" r="5.25" strokeDasharray="2.2 2.2" />
            <circle cx="8" cy="8" r="1.6" fill="currentColor" stroke="none" />
        </Icon>
    ),
    merged: (
        <Icon>
            <circle cx="5" cy="3.6" r="1.7" />
            <circle cx="5" cy="12.4" r="1.7" />
            <circle cx="11.4" cy="5.4" r="1.7" />
            <path d="M5 5.3v5.4" />
            <path d="M10.4 7c-.7 1.9-2.5 3.1-5.4 3.4" />
        </Icon>
    ),
    closed: (
        <Icon>
            <circle cx="8" cy="8" r="5.25" />
            <path d="M6.2 6.2l3.6 3.6M9.8 6.2l-3.6 3.6" />
        </Icon>
    ),
    all: (
        <Icon>
            <path d="M2.8 4.5h10.4M2.8 8h10.4M2.8 11.5h10.4" />
        </Icon>
    ),
};

const REPO_ICON = (
    <Icon>
        <rect x="2.4" y="2.8" width="11.2" height="3.2" rx="1" />
        <path d="M3.6 6.4v6a1 1 0 0 0 1 1h6.8a1 1 0 0 0 1-1v-6" />
        <path d="M6.6 9.2h2.8" />
    </Icon>
);

const SEARCH_ICON = (
    <Icon>
        <circle cx="7" cy="7" r="4.3" />
        <path d="M10.2 10.2L14 14" />
    </Icon>
);

const REFRESH_ICON = (
    <Icon>
        <path d="M13.3 8a5.3 5.3 0 1 1-1.7-3.9" />
        <path d="M13.4 2.6v3.6H9.8" />
    </Icon>
);

const SECTION_REFRESH_ICON = (
    <Icon size={13}>
        <path d="M13.3 8a5.3 5.3 0 1 1-1.7-3.9" />
        <path d="M13.4 2.6v3.6H9.8" />
    </Icon>
);

const COMMENT_ICON = (
    <Icon size={14}>
        <path d="M4 3h8a1.5 1.5 0 0 1 1.5 1.5v5A1.5 1.5 0 0 1 12 11H7.5L5 13.3V11H4a1.5 1.5 0 0 1-1.5-1.5v-5A1.5 1.5 0 0 1 4 3z" />
    </Icon>
);

const LINK_ICON = (
    <Icon size={14}>
        <path d="M6.7 8.7a3.3 3.3 0 0 0 5 .4l2-2a3.3 3.3 0 0 0-4.7-4.7l-1.1 1.1" />
        <path d="M9.3 7.3a3.3 3.3 0 0 0-5-.4l-2 2a3.3 3.3 0 0 0 4.7 4.7l1.1-1.1" />
    </Icon>
);

const CONFLICT_ICON = (
    <Icon size={11}>
        <path d="M7.1 2.6a1 1 0 0 1 1.8 0l5.2 9.6a1 1 0 0 1-.9 1.5H2.8a1 1 0 0 1-.9-1.5z" />
        <path d="M8 6.2v3" />
        <path d="M8 11.4v.1" />
    </Icon>
);

const PIN_ICON = (
    <Icon size={13}>
        <path d="M9.8 2.4l3.8 3.8-1.1 1.1-.8-.3-2.6 2.6.4 1.6-1 1-2.5-2.5-3.2 3.2-0.7-.7 3.2-3.2L2.8 6.5l1-1 1.6.4L8 3.3l-.3-.8 1.1-1.1z" />
    </Icon>
);

/**
 * Beside the title of a PR that conflicts with its base branch: it can't merge
 * until someone resolves them. A warning glyph and mixed case keep it apart
 * from the review-ease pills, which can be red too.
 */
function ConflictPill() {
    const tone = getStatusTone('danger');
    return (
        <span
            className="crs-conflict-pill"
            style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
            title="Merge conflicts: this branch conflicts with its base and can't merge until they are resolved"
        >
            {CONFLICT_ICON}
            Conflicts
        </span>
    );
}

/** An auto-approve verdict as the pill a row carries: a suggestion, never an approval. */
function AutoApprovePill({ display }: { display: AutoApproveDisplay }) {
    const tone = getStatusTone(display.variant);
    return (
        <span
            className={cn(
                'crs-auto-approve-pill',
                display.stale && 'crs-auto-approve-pill--stale',
                display.pending && 'crs-auto-approve-pill--pending'
            )}
            style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
            title={display.title}
        >
            {display.text}
        </span>
    );
}

const CI_FAILING_ICON = (
    <Icon size={11}>
        <circle cx="8" cy="8" r="5.6" />
        <path d="M6 6l4 4" />
        <path d="M10 6l-4 4" />
    </Icon>
);

/**
 * Beside the title of an open or draft PR whose head commit has a failing
 * check, naming the failed checks on hover. Shaped like the conflicts pill,
 * with a crossed circle in place of its warning glyph.
 */
function CIFailingPill({ title }: { title: string }) {
    const tone = getStatusTone('danger');
    return (
        <span
            className="crs-ci-pill"
            style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
            title={title}
        >
            {CI_FAILING_ICON}
            CI failing
        </span>
    );
}

/** A review-ease rating as the pill a row carries; the ease filter shows the same. */
function EasePill({ ease }: { ease: ReviewEaseDisplay }) {
    const tone = getStatusTone(ease.variant);
    return (
        <span
            className="crs-ease-pill"
            style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
            title={`Review ease: ${ease.label.toLowerCase()}`}
        >
            {ease.label}
        </span>
    );
}

export default function PRList({
    onOpenReview,
    onOpenPluginOutput,
    onOpenAIOutput,
    theme: _theme,
    reviewLocation,
    onThemeChange: _onThemeChange,
    onToast,
}: PRListProps) {
    const isMobile = useIsMobile();
    const [items, setItems] = useState<ReviewItem[]>([]);
    const [loading, setLoading] = useState(true);
    const [loadError, setLoadError] = useState(false);
    // The AI features the server has switched on; rows offer the AI view
    // only when there is at least one.
    const [aiFeatures, setAIFeatures] = useState<AIFeatureInfo[]>([]);
    // Narrowing filters and collapsed sections stick across reloads and PR
    // navigation so returning to the list picks up right where the reviewer
    // left off.
    const [initialViewState] = useState(loadPRListViewState);
    const [query, setQuery] = useState(initialViewState.query);
    // Repo / author narrowing is a set: the checkable facet lists select several,
    // and the dropdowns above them are single-value shortcuts into the same set,
    // so the two controls can never disagree about what is filtered.
    const [repoFilters, setRepoFilters] = useState<Set<string>>(initialViewState.repos);
    const [authorFilters, setAuthorFilters] = useState<Set<string>>(initialViewState.authors);
    // Review-ease levels, checked the same way: easy and medium together hide
    // just the hard ones.
    const [easeFilters, setEaseFilters] = useState<Set<string>>(initialViewState.ease);
    const [collapsedSections, setCollapsedSections] = useState<Set<string>>(
        initialViewState.collapsedSections
    );
    // Sections whose workflows are currently re-running on demand.
    const [rerunningSections, setRerunningSections] = useState<Set<string>>(new Set());

    // The list opens on the PRs that still need a review; the choice sticks so
    // someone who lives in "Everything" or "Open + Draft" isn't reset on every
    // visit. An empty set means "Everything" (no lifecycle filter).
    const [stateFilters, setStateFilters] = useState<Set<PRState>>(loadStateFilter);

    // Manual "go to PR" form
    const [owner, setOwner] = useState('C-Hipple');
    const [repo, setRepo] = useState('code-review-server');
    const [prNumber, setPrNumber] = useState('');
    const [pinningKeys, setPinningKeys] = useState<Set<string>>(new Set());

    useEffect(() => {
        saveStateFilter(stateFilters);
    }, [stateFilters]);

    useEffect(() => {
        savePRListViewState({
            query,
            repos: repoFilters,
            authors: authorFilters,
            ease: easeFilters,
            collapsedSections,
        });
    }, [query, repoFilters, authorFilters, easeFilters, collapsedSections]);

    useEffect(() => {
        loadList();
    }, []);

    // Rows a webhook delivery just changed, by prKeyOf, highlighted for a
    // moment so the eye finds what moved.
    const [updatedRows, setUpdatedRows] = useState<Set<string>>(new Set());
    const highlightTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
    useEffect(() => () => clearTimeout(highlightTimer.current), []);
    // Bumped per live refresh, so a slow one can't land over a newer one.
    const refreshSeq = useRef(0);

    // A webhook delivery changed a PR, or the sections listing it, or the
    // server says the list changed (a workflow cycle): fetch the list again in
    // place — no spinner, filters and collapsed sections kept — and say what
    // happened to the PRs it shows.
    // What the refreshes since the last report were for. A refresh that a
    // newer one overtakes drops its list, not what it was told: the newest
    // reports everything accumulated.
    const pendingReport = useRef<{ updates: PRUpdate[]; listChanges: ReviewsChanged[] }>({
        updates: [],
        listChanges: [],
    });
    // Whether a list has loaded on this page.
    const loadedOnce = useRef(false);
    const refreshLive = async (newUpdates: PRUpdate[], newListChange?: ReviewsChanged) => {
        pendingReport.current.updates.push(...newUpdates);
        if (newListChange) pendingReport.current.listChanges.push(newListChange);
        const seq = ++refreshSeq.current;
        let loaded: ReviewItem[];
        try {
            const res = await rpcCall<GetReviewsResponse>('RPCHandler.GetAllReviews', [{}]);
            loaded = res.items || [];
        } catch (e) {
            console.error('Could not refresh the list after the server reported a change:', e);
            return;
        }
        if (seq !== refreshSeq.current) return;
        const { updates, listChanges } = pendingReport.current;
        pendingReport.current = { updates: [], listChanges: [] };
        // A PR it showed, or shows now: one that just left a section was in it.
        const shown = updates.filter(update =>
            [...items, ...loaded].some(item => isChangeFor(update, item))
        );
        setItems(loaded);
        setLoadError(false);
        // A page that never had a list has nothing to say changed: every row
        // would read as new.
        const hadList = loadedOnce.current;
        loadedOnce.current = true;
        const merged = hadList ? mergeReviewsChanged(listChanges) : null;
        // Named from this page's own list: the server's may be measured from
        // a list another tab read.
        const listChange = merged && listChangeSeen(items, loaded, merged);
        const message = [
            listChange && reviewsChangedMessage(listChange),
            prUpdateMessage(shown, true),
        ]
            .filter(Boolean)
            .join('\n');
        if (message) onToast?.(message, 'info');

        // Rows that came or read differently, highlighted for a moment.
        const listRows = listChange ? [...listChange.added, ...listChange.changed] : [];
        if (shown.length === 0 && listRows.length === 0) return;
        setUpdatedRows(
            new Set([
                ...shown.map(u => prKeyOf(u.owner, u.repo, u.number)),
                ...listRows.map(r => prKeyOf(r.owner, r.repo, r.number)),
            ])
        );
        clearTimeout(highlightTimer.current);
        highlightTimer.current = setTimeout(() => setUpdatedRows(new Set()), UPDATED_HIGHLIGHT_MS);
    };

    // Only a section change can bring in a PR the list doesn't show yet; any
    // other is about a PR the server holds but no section lists.
    usePRUpdates(
        update =>
            update.changes.includes(CHANGE_SECTIONS) ||
            items.some(item => isChangeFor(update, item)),
        refreshLive
    );

    // A workflow cycle (or anything else) changed the list as the server
    // serves it.
    useReviewsChanged(change => refreshLive([], change));

    // The AI features are optional: none are enabled by default, and an older
    // server has no AI RPCs at all. Either way the rows simply show no AI
    // button.
    const loadAIFeatures = async () => {
        try {
            setAIFeatures(reportFeatures(await listAIFeatures()));
        } catch (e) {
            console.error('Failed to load AI features:', e);
            setAIFeatures([]);
        }
    };

    const loadList = async () => {
        setLoading(true);
        loadAIFeatures();
        try {
            const res = await rpcCall<GetReviewsResponse>('RPCHandler.GetAllReviews', [{}]);
            const loaded = res.items || [];
            setItems(loaded);
            setLoadError(false);
            loadedOnce.current = true;

            // Warm up plugin output for every visible PR so execution is already
            // underway by the time the user opens a PR or its plugin panel.
            // AI features get no such warm-up: a run can call a model, so they
            // run when someone asks (the AI view, or the review's toolbar) or,
            // for features configured Automatic, after a workflow sees the PR
            // update.
            for (const item of loaded) {
                if (item.owner && item.repo && item.number) {
                    rpcCall('RPCHandler.GetPluginOutput', [
                        { Owner: item.owner, Repo: item.repo, Number: item.number },
                    ]).catch(() => {});
                }
            }
        } catch (e) {
            console.error(e);
            setItems([]);
            setLoadError(true);
        } finally {
            setLoading(false);
        }
    };

    const repoOptions = useMemo(
        () =>
            Array.from(new Set([...uniqueValues(items, 'repo'), ...repoFilters])).sort((a, b) =>
                a.toLowerCase().localeCompare(b.toLowerCase())
            ),
        [items, repoFilters]
    );
    const authorOptions = useMemo(
        () =>
            Array.from(
                new Set([
                    ...items.map(i => authorLogin(i.author)).filter(Boolean),
                    ...authorFilters,
                ])
            ).sort((a, b) => a.toLowerCase().localeCompare(b.toLowerCase())),
        [items, authorFilters]
    );
    const repoFacets = useMemo(() => facetsByOpenCount(items, i => i.repo), [items]);
    const repoLinks = useMemo(() => repoUrls(items), [items]);
    const authorFacets = useMemo(
        () => facetsByOpenCount(items, i => authorLogin(i.author)),
        [items]
    );
    const easeFacets = useMemo(() => reviewEaseFacets(items), [items]);
    // The server sends ratings only while the review-ease AI feature is on, so
    // its filter appears once a PR has one. A checked level keeps it up too, or
    // a refresh that drops the ratings would leave a filter nobody can see.
    const showEaseFilter = useMemo(
        () => easeFilters.size > 0 || items.some(item => reviewEaseLevel(item) !== null),
        [items, easeFilters]
    );

    // Narrowing (repo / author / review ease / text) applies first, so the
    // sidebar counts describe what the current search would actually turn up.
    // An empty set means "no constraint" rather than "nothing matches".
    const narrowed = useMemo(
        () =>
            items.filter(
                item =>
                    (repoFilters.size === 0 || repoFilters.has(item.repo)) &&
                    (authorFilters.size === 0 || authorFilters.has(authorLogin(item.author))) &&
                    itemMatchesReviewEase(item, easeFilters) &&
                    itemMatchesQuery(item, query)
            ),
        [items, repoFilters, authorFilters, easeFilters, query]
    );

    const counts = useMemo(() => countByState(narrowed), [narrowed]);

    const visible = useMemo(
        () => narrowed.filter(item => itemMatchesStates(item, stateFilters)),
        [narrowed, stateFilters]
    );

    const sections = useMemo(() => groupBySection(visible), [visible]);

    const hasNarrowFilters =
        query.trim() !== '' ||
        repoFilters.size > 0 ||
        authorFilters.size > 0 ||
        easeFilters.size > 0;
    const allCollapsed =
        sections.length > 0 && sections.every(section => collapsedSections.has(section.name));

    const clearFilters = () => {
        setQuery('');
        setRepoFilters(new Set());
        setAuthorFilters(new Set());
        setEaseFilters(new Set());
    };

    const toggleFacet = (
        setFilters: React.Dispatch<React.SetStateAction<Set<string>>>,
        value: string
    ) => {
        setFilters(prev => {
            const next = new Set(prev);
            if (next.has(value)) next.delete(value);
            else next.add(value);
            return next;
        });
    };

    const toggleSection = (name: string) => {
        setCollapsedSections(prev => {
            const next = new Set(prev);
            if (next.has(name)) next.delete(name);
            else next.add(name);
            return next;
        });
    };

    const handleRerunSection = async (sectionName: string) => {
        if (rerunningSections.has(sectionName)) return;
        setRerunningSections(prev => {
            const next = new Set(prev);
            next.add(sectionName);
            return next;
        });
        const reloadQuietly = async () => {
            const seq = ++refreshSeq.current;
            try {
                const res = await rpcCall<GetReviewsResponse>('RPCHandler.GetAllReviews', [{}]);
                if (seq === refreshSeq.current) {
                    setItems(res.items || []);
                    setLoadError(false);
                    loadedOnce.current = true;
                }
            } catch (e) {
                console.error('Could not reload reviews after re-running section:', e);
            }
        };
        try {
            const reply = await rerunSection(sectionName);
            await reloadQuietly();
            onToast?.(formatRerunSectionMessage(sectionName, reply), 'info');
        } catch (e) {
            await reloadQuietly();
            onToast?.(`Couldn't re-run ${sectionName}: ${rpcErrorMessage(e)}`, 'danger');
        } finally {
            setRerunningSections(prev => {
                const next = new Set(prev);
                next.delete(sectionName);
                return next;
            });
        }
    };

    const toggleAllSections = () => {
        setCollapsedSections(prev => {
            const next = new Set(prev);
            if (allCollapsed) {
                for (const section of sections) next.delete(section.name);
            } else {
                for (const section of sections) next.add(section.name);
            }
            return next;
        });
    };

    const handleTogglePin = async (item: ReviewItem) => {
        const key = prKeyOf(item.owner, item.repo, item.number);
        if (pinningKeys.has(key)) return;
        setPinningKeys(prev => new Set(prev).add(key));
        try {
            const ref = { Owner: item.owner, Repo: item.repo, Number: item.number };
            if (item.pinned) {
                await unpinPR(ref);
            } else {
                await pinPR(ref);
            }
            const res = await rpcCall<GetReviewsResponse>('RPCHandler.GetAllReviews', [{}]);
            setItems(res.items || []);
            setLoadError(false);
            loadedOnce.current = true;
        } catch (e) {
            onToast?.(
                `Couldn't ${item.pinned ? 'unpin' : 'pin'} #${item.number}: ${rpcErrorMessage(e)}`,
                'danger'
            );
        } finally {
            setPinningKeys(prev => {
                const next = new Set(prev);
                next.delete(key);
                return next;
            });
        }
    };

    const handleSubmit = (e: React.FormEvent) => {
        e.preventDefault();
        const num = parseInt(prNumber, 10);
        if (owner && repo && !isNaN(num)) {
            onOpenReview(owner, repo, num);
        }
    };

    const navItem = (filter: StateFilter, count: number) => {
        const active = filter === 'all' ? stateFilters.size === 0 : stateFilters.has(filter);
        return (
            <button
                key={filter}
                type="button"
                className="crs-nav-item"
                aria-pressed={active}
                onClick={() =>
                    setStateFilters(prev =>
                        filter === 'all' ? new Set() : toggleStateFilter(prev, filter)
                    )
                }
            >
                {STATE_ICONS[filter]}
                <span>{STATE_LABELS[filter]}</span>
                <span className="crs-nav-count">{count}</span>
            </button>
        );
    };

    const gotoForm = (
        <form onSubmit={handleSubmit} className="crs-goto-form">
            <Input
                type="text"
                value={owner}
                onChange={e => setOwner(e.target.value)}
                placeholder="owner"
                aria-label="Owner"
                style={{ padding: '6px 8px', fontSize: '13px' }}
            />
            <Input
                type="text"
                value={repo}
                onChange={e => setRepo(e.target.value)}
                placeholder="repo"
                aria-label="Repo"
                style={{ padding: '6px 8px', fontSize: '13px' }}
            />
            <Input
                type="number"
                value={prNumber}
                onChange={e => setPrNumber(e.target.value)}
                placeholder="number"
                aria-label="PR number"
                style={{ padding: '6px 8px', fontSize: '13px' }}
            />
            <Button type="submit" size="sm" variant="secondary" style={{ width: '100%' }}>
                Open PR
            </Button>
        </form>
    );

    return (
        <div className="crs-list">
            <aside className="crs-sidebar">
                <div className="crs-sidebar-head">
                    <span style={{ color: 'var(--accent)' }}>{REPO_ICON}</span>
                    <div style={{ minWidth: 0 }}>
                        <div className="crs-sidebar-title">{repoHeading(repoFilters)}</div>
                        <div className="crs-sidebar-subtitle">
                            {loading ? 'Loading…' : `${items.length} reviews tracked`}
                        </div>
                    </div>
                </div>

                <nav className="crs-nav" aria-label="Filter by state">
                    {PR_STATES.map(state => navItem(state, counts[state]))}
                    {navItem('all', narrowed.length)}
                </nav>

                <div className="crs-sidebar-section">
                    <div className="crs-sidebar-label">
                        Narrow
                        {hasNarrowFilters && (
                            <button type="button" className="crs-link-btn" onClick={clearFilters}>
                                clear
                            </button>
                        )}
                    </div>
                    <div className="crs-narrow">
                        <Select
                            aria-label="Filter by repo"
                            value={selectValue(repoFilters)}
                            onChange={e => setRepoFilters(selectionFor(e.target.value))}
                        >
                            <option value="">All repos</option>
                            {repoFilters.size > 1 && (
                                <option value={MULTIPLE}>{repoFilters.size} repos selected</option>
                            )}
                            {repoOptions.map(value => (
                                <option key={value} value={value}>
                                    {value}
                                </option>
                            ))}
                        </Select>
                        <Select
                            aria-label="Filter by author"
                            value={selectValue(authorFilters)}
                            onChange={e => setAuthorFilters(selectionFor(e.target.value))}
                        >
                            <option value="">All authors</option>
                            {authorFilters.size > 1 && (
                                <option value={MULTIPLE}>
                                    {authorFilters.size} authors selected
                                </option>
                            )}
                            {authorOptions.map(value => (
                                <option key={value} value={value}>
                                    {value}
                                </option>
                            ))}
                        </Select>
                    </div>
                </div>

                {showEaseFilter && (
                    <FacetList
                        label="Review ease"
                        facets={easeFacets}
                        selected={easeFilters}
                        onToggle={value => toggleFacet(setEaseFilters, value)}
                        onClear={() => setEaseFilters(new Set())}
                        collapsible={isMobile}
                        renderValue={level => (
                            <EasePill ease={reviewEaseDisplay(level as ReviewEaseLevel)} />
                        )}
                    />
                )}
                <FacetList
                    label="Repos"
                    facets={repoFacets}
                    selected={repoFilters}
                    onToggle={value => toggleFacet(setRepoFilters, value)}
                    onClear={() => setRepoFilters(new Set())}
                    collapsible={isMobile}
                    hrefFor={value => repoLinks.get(value)}
                />
                <FacetList
                    label="Authors"
                    facets={authorFacets}
                    selected={authorFilters}
                    onToggle={value => toggleFacet(setAuthorFilters, value)}
                    onClear={() => setAuthorFilters(new Set())}
                    collapsible={isMobile}
                />

                {/* Collapsed by default: reaching a PR no workflow tracks is the
                    exception, and the filter box already opens pasted PR URLs. */}
                <details className="crs-sidebar-section">
                    <summary className="crs-sidebar-label">Open a PR by number</summary>
                    {gotoForm}
                </details>
            </aside>

            <div className="crs-main">
                <div className="crs-toolbar">
                    <div style={{ flex: 1, minWidth: 0 }}>
                        <Input
                            type="text"
                            value={query}
                            onChange={e => {
                                const value = e.target.value;
                                const pasted = parseGitHubPRUrl(value);
                                if (pasted) {
                                    onOpenReview(pasted.owner, pasted.repo, pasted.number);
                                    return;
                                }
                                setQuery(value);
                            }}
                            placeholder="Filter by title, repo, author, number… (or paste a GitHub PR URL)"
                            aria-label="Filter reviews"
                            icon={SEARCH_ICON}
                            clearable
                            onClear={() => setQuery('')}
                        />
                    </div>
                    <span className="crs-count">
                        {visible.length} of {items.length}
                    </span>
                    <button
                        type="button"
                        className="crs-icon-btn"
                        onClick={toggleAllSections}
                        disabled={sections.length === 0}
                        title={allCollapsed ? 'Expand all sections' : 'Collapse all sections'}
                        aria-label={allCollapsed ? 'Expand all sections' : 'Collapse all sections'}
                    >
                        <Icon>
                            {allCollapsed ? (
                                <path d="M4.5 6.2L8 9.8l3.5-3.6" />
                            ) : (
                                <path d="M4.5 9.8L8 6.2l3.5 3.6" />
                            )}
                        </Icon>
                    </button>
                    <button
                        type="button"
                        className="crs-icon-btn"
                        onClick={loadList}
                        disabled={loading}
                        title="Refresh"
                        aria-label="Refresh"
                    >
                        <span className={loading ? 'crs-spin' : undefined}>{REFRESH_ICON}</span>
                    </button>
                </div>

                {loading && items.length === 0 ? (
                    <div className="crs-empty">Loading reviews…</div>
                ) : loadError ? (
                    <div className="crs-empty">
                        <div>Couldn&apos;t load reviews.</div>
                        <div className="crs-empty-hint">
                            The server may not be running — check the bridge and try again.
                        </div>
                        <div className="crs-empty-actions">
                            <Button size="sm" variant="secondary" onClick={loadList}>
                                Retry
                            </Button>
                        </div>
                    </div>
                ) : sections.length === 0 ? (
                    <div className="crs-empty">
                        {items.length === 0 ? (
                            <>
                                <div>No reviews tracked yet.</div>
                                <div className="crs-empty-hint">
                                    Workflows populate this list on their next run.
                                </div>
                            </>
                        ) : (
                            <>
                                <div>
                                    No{' '}
                                    {(() => {
                                        const label = formatStateFilterLabel(
                                            stateFilters,
                                            STATE_LABELS
                                        );
                                        return label ? `${label} ` : '';
                                    })()}
                                    PRs match{hasNarrowFilters ? ' the current filters' : ''}.
                                </div>
                                <div className="crs-empty-actions">
                                    {hasNarrowFilters && (
                                        <Button
                                            size="sm"
                                            variant="secondary"
                                            onClick={clearFilters}
                                        >
                                            Clear filters
                                        </Button>
                                    )}
                                    {stateFilters.size > 0 && narrowed.length > visible.length && (
                                        <Button
                                            size="sm"
                                            variant="secondary"
                                            onClick={() => setStateFilters(new Set())}
                                        >
                                            Show everything ({narrowed.length})
                                        </Button>
                                    )}
                                </div>
                            </>
                        )}
                    </div>
                ) : (
                    sections.map(section => {
                        const isCollapsed = collapsedSections.has(section.name);
                        const isRerunning = rerunningSections.has(section.name);
                        return (
                            <section
                                key={section.name}
                                className="crs-section"
                                aria-label={section.name}
                            >
                                <div className="crs-section-header">
                                    <button
                                        type="button"
                                        className="crs-section-toggle"
                                        onClick={() => toggleSection(section.name)}
                                        aria-expanded={!isCollapsed}
                                    >
                                        <span
                                            className="crs-chevron"
                                            style={{
                                                transform: isCollapsed
                                                    ? 'rotate(-90deg)'
                                                    : 'rotate(0deg)',
                                            }}
                                        >
                                            <Icon size={12}>
                                                <path d="M4 6l4 4 4-4" />
                                            </Icon>
                                        </span>
                                        <span>
                                            {section.name === PINNED_SECTION && (
                                                <span
                                                    style={{
                                                        display: 'inline-flex',
                                                        verticalAlign: 'middle',
                                                        marginRight: '5px',
                                                        color: 'var(--accent)',
                                                    }}
                                                >
                                                    {PIN_ICON}
                                                </span>
                                            )}
                                            {section.name}
                                        </span>
                                        <span className="crs-section-count">
                                            {section.items.length}
                                        </span>
                                    </button>
                                    {section.rerunnable && (
                                        <button
                                            type="button"
                                            className="crs-section-rerun-btn"
                                            onClick={() => handleRerunSection(section.name)}
                                            disabled={isRerunning}
                                            title={
                                                isRerunning
                                                    ? `Re-running workflows for ${section.name}…`
                                                    : `Re-run workflows for ${section.name}`
                                            }
                                            aria-label="Re-run section"
                                        >
                                            <span className={isRerunning ? 'crs-spin' : undefined}>
                                                {SECTION_REFRESH_ICON}
                                            </span>
                                        </button>
                                    )}
                                </div>
                                {!isCollapsed &&
                                    section.items.map(item => (
                                        <PRRow
                                            key={`${item.section}-${item.repo}-${item.number}-${item.title}`}
                                            item={item}
                                            updated={updatedRows.has(
                                                prKeyOf(item.owner, item.repo, item.number)
                                            )}
                                            pinning={pinningKeys.has(
                                                prKeyOf(item.owner, item.repo, item.number)
                                            )}
                                            reviewLocation={reviewLocation}
                                            aiFeatures={aiFeatures}
                                            onOpenReview={onOpenReview}
                                            onOpenPluginOutput={onOpenPluginOutput}
                                            onOpenAIOutput={onOpenAIOutput}
                                            onTogglePin={handleTogglePin}
                                        />
                                    ))}
                            </section>
                        );
                    })
                )}
            </div>
        </div>
    );
}

interface FacetListProps {
    label: string;
    facets: Facet[];
    selected: Set<string>;
    onToggle: (value: string) => void;
    onClear: () => void;
    /** Fold into a disclosure — on phones the lists would bury the reviews. */
    collapsible: boolean;
    /** Draws a value in place of its plain text. */
    renderValue?: (value: string) => ReactNode;
    /** A value's page on GitHub, offered as a link icon at the end of its row. */
    hrefFor?: (value: string) => string | undefined;
}

/**
 * A checkable list of values with their open-PR counts. Ten rows are visible
 * (see `--facet-row-height` in App.css); the rest scroll.
 */
function FacetList({
    label,
    facets,
    selected,
    onToggle,
    onClear,
    collapsible,
    renderValue,
    hrefFor,
}: FacetListProps) {
    if (facets.length === 0) return null;

    const header = (
        <>
            {label}
            {selected.size > 0 &&
                (collapsible ? (
                    // A button inside a <summary> would toggle the disclosure.
                    <span className="crs-facet-selected">{selected.size} selected</span>
                ) : (
                    <button type="button" className="crs-link-btn" onClick={onClear}>
                        clear
                    </button>
                ))}
        </>
    );

    const list = (
        <div className="crs-facet">
            {facets.map(facet => {
                const href = hrefFor?.(facet.value);
                return (
                    // The link sits beside the label, not in it: inside, its
                    // name would join the checkbox's.
                    <div className="crs-facet-row" key={facet.value}>
                        <label className="crs-facet-item">
                            <input
                                type="checkbox"
                                checked={selected.has(facet.value)}
                                onChange={() => onToggle(facet.value)}
                            />
                            {renderValue ? (
                                renderValue(facet.value)
                            ) : (
                                <span className="crs-facet-name" title={facet.value}>
                                    {facet.value}
                                </span>
                            )}
                            <span
                                className="crs-facet-count"
                                title={`${facet.openCount} open ${facet.openCount === 1 ? 'PR' : 'PRs'}`}
                            >
                                {facet.openCount}
                            </span>
                        </label>
                        {href && (
                            <a
                                className="crs-facet-link"
                                href={href}
                                target="_blank"
                                rel="noopener noreferrer"
                                title={`Open ${facet.value} on GitHub`}
                                aria-label={`Open ${facet.value} on GitHub`}
                            >
                                {LINK_ICON}
                            </a>
                        )}
                    </div>
                );
            })}
        </div>
    );

    return collapsible ? (
        <details className="crs-sidebar-section">
            <summary className="crs-sidebar-label">{header}</summary>
            {list}
        </details>
    ) : (
        <div className="crs-sidebar-section">
            <div className="crs-sidebar-label">{header}</div>
            {list}
        </div>
    );
}

interface PRRowProps {
    item: ReviewItem;
    /** The server just reported a change to this PR. */
    updated?: boolean;
    /** A pin/unpin request for this PR is currently in flight. */
    pinning?: boolean;
    reviewLocation: ReviewLocation;
    /** The enabled AI features; the row offers the AI view when there are any. */
    aiFeatures: AIFeatureInfo[];
    onOpenReview: (owner: string, repo: string, number: number) => void;
    onOpenPluginOutput: (owner: string, repo: string, number: number) => void;
    onOpenAIOutput: (owner: string, repo: string, number: number) => void;
    onTogglePin: (item: ReviewItem) => void;
}

function PRRow({
    item,
    updated,
    pinning,
    reviewLocation,
    aiFeatures,
    onOpenReview,
    onOpenPluginOutput,
    onOpenAIOutput,
    onTogglePin,
}: PRRowProps) {
    const isPR = item.number > 0;
    const state = prState(item);
    const tone = stateTone(state);
    const ease = mapReviewEase(item.review_ease);
    const autoApprove = autoApproveDisplay(item.auto_approve);
    const ciFailing = isPR ? ciFailingTitle(item) : null;
    const relative = formatRelativeTime(item.created_at);
    const teams = teamChips(item.required_teams);
    const comments = item.comment_count ?? 0;
    const commentsLabel = `${comments} ${comments === 1 ? 'comment' : 'comments'}`;
    // Rows open wherever the preference points; the action buttons cover the
    // other destination so both are always one click away.
    const rowOpensGitHub = reviewLocation === 'github';

    const openRow = () => {
        if (!isPR) return;
        if (rowOpensGitHub) window.open(item.url, '_blank');
        else onOpenReview(item.owner, item.repo, item.number);
    };

    return (
        <div className={updated ? 'crs-row crs-row-updated' : 'crs-row'}>
            <a
                className="crs-row-link"
                href={
                    rowOpensGitHub
                        ? item.url
                        : `/?owner=${item.owner}&repo=${item.repo}&number=${item.number}`
                }
                onClick={e => {
                    if (!isPR) {
                        e.preventDefault();
                        return;
                    }
                    // Let ctrl/cmd/shift/alt clicks behave like normal links.
                    if (e.button === 0 && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey) {
                        e.preventDefault();
                        openRow();
                    }
                }}
            >
                <span
                    className="crs-row-state"
                    style={{ color: tone.fg, background: tone.bg, borderColor: tone.border }}
                >
                    {isPR ? state : 'item'}
                </span>
                <span className="crs-row-body">
                    <span className="crs-row-title-line">
                        <span className="crs-row-title">{item.title}</span>
                        {isPR && item.merge_conflicts && <ConflictPill />}
                        {ciFailing && <CIFailingPill title={ciFailing} />}
                        {ease && <EasePill ease={ease} />}
                        {isPR && autoApprove && <AutoApprovePill display={autoApprove} />}
                    </span>
                    <span className="crs-row-meta">
                        {isPR ? (
                            <>
                                <span className="crs-row-repo" title={`${item.owner}/${item.repo}`}>
                                    {item.repo}
                                </span>
                                <span className="crs-row-number">#{item.number}</span>
                                {item.author && (
                                    <span title={item.author}>{authorLogin(item.author)}</span>
                                )}
                                {relative && (
                                    <span title={formatAbsoluteTime(item.created_at)}>
                                        {relative}
                                    </span>
                                )}
                                {teams.length > 0 && (
                                    <span className="crs-row-teams">
                                        {teams.map(team => {
                                            const tone = getStatusTone(team.variant);
                                            return (
                                                <span
                                                    key={team.key}
                                                    className={`crs-row-team crs-row-team--${team.relationship}`}
                                                    style={{
                                                        color: tone.fg,
                                                        background: tone.bg,
                                                        borderColor: tone.border,
                                                    }}
                                                    title={team.title}
                                                >
                                                    {team.label}
                                                </span>
                                            );
                                        })}
                                    </span>
                                )}
                            </>
                        ) : (
                            <span style={{ fontStyle: 'italic' }}>Non-PR item</span>
                        )}
                    </span>
                </span>
                {/* Like GitHub's list: a right-hand column, left off at zero. The
                    bare number means nothing without its icon, so it carries a
                    label for screen readers too. */}
                {isPR && comments > 0 && (
                    <span
                        className="crs-row-comments"
                        role="img"
                        aria-label={commentsLabel}
                        title={commentsLabel}
                    >
                        {COMMENT_ICON}
                        {comments}
                    </span>
                )}
            </a>
            {isPR && (
                <div className="crs-row-actions">
                    <Button
                        variant="ghost"
                        size="sm"
                        icon={PIN_ICON}
                        disabled={pinning}
                        aria-pressed={!!item.pinned}
                        title={item.pinned ? 'Unpin PR' : 'Pin PR to top'}
                        onClick={() => onTogglePin(item)}
                    >
                        {item.pinned ? 'Unpin' : 'Pin'}
                    </Button>
                    <Button
                        variant="ghost"
                        size="sm"
                        onClick={() => onOpenPluginOutput(item.owner, item.repo, item.number)}
                    >
                        Plugins
                    </Button>
                    {aiFeatures.length > 0 && (
                        <Button
                            variant="ghost"
                            size="sm"
                            icon={<span aria-hidden="true">✦</span>}
                            onClick={() => onOpenAIOutput(item.owner, item.repo, item.number)}
                            title={`AI reports: ${aiFeatures.map(f => f.name).join(', ')}`}
                        >
                            AI
                        </Button>
                    )}
                    {rowOpensGitHub ? (
                        <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => onOpenReview(item.owner, item.repo, item.number)}
                        >
                            Review
                        </Button>
                    ) : (
                        <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => window.open(item.url, '_blank')}
                        >
                            GitHub
                        </Button>
                    )}
                </div>
            )}
        </div>
    );
}
