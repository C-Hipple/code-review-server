/**
 * Pure helpers for the review list.
 *
 * The list view groups PRs by lifecycle state (open / draft / merged / closed),
 * which the backend does not send as a field — it has to be derived from the
 * `status` + `tags` pair the way the server itself does in `prStatusOrder`
 * (server/server.go). Everything here is deliberately side-effect free so the
 * derivations can be unit tested without rendering.
 */

import type { AutoApproveBadge } from './auto_approve_utils';
import { mapReviewEase, REVIEW_EASE_LEVELS, type ReviewEaseLevel } from './design/styles/utils';
import { teamSearchTerms, type RequiredTeam } from './team_utils';

/** The synthetic section the server prepends above every other section for pinned PRs. */
export const PINNED_SECTION = 'pinned';

/** Matches the ReviewItem struct from the Go backend. */
export interface ReviewItem {
    section: string;
    status: string;
    /** JSON-encoded tag array from the backend (or comma-joined in legacy/test fixtures): head repo name, plus "draft" / "merged". */
    tags?: string;
    title: string;
    owner: string;
    repo: string;
    number: number;
    author: string;
    url: string;
    /** LLM review-ease rating: "easy", "medium", "hard", or "". */
    review_ease?: string;
    /** The auto-approve verdict, when the item's section turns that on. */
    auto_approve?: AutoApproveBadge | null;
    /** True when the PR is pinned in the server DB. */
    pinned?: boolean;
    /** RFC3339 time the item was first recorded by a workflow. */
    created_at?: string;
    /**
     * Teams this PR needs a review from, each with its status and its relation
     * to the current user. Absent until a workflow cycle has resolved them.
     */
    required_teams?: RequiredTeam[];
    /**
     * Conversation plus review comments, the count GitHub's PR list shows.
     * 0 until a workflow cycle has cached the PR's comments.
     */
    comment_count?: number;
    /**
     * True when GitHub last reported that this open or draft PR conflicts with
     * its base branch. False until GitHub has answered for the current head.
     */
    merge_conflicts?: boolean;
    /**
     * Where the CI on this open or draft PR's head commit stands: "failure"
     * when any check or status failed (even while others still run),
     * "pending" when nothing failed but something hasn't finished, "success"
     * when everything finished. Empty while the server has no CI cached for
     * the current head, when the head has none, and for a closed or merged PR.
     */
    ci_status?: string;
    /** The checks and statuses that failed, when ci_status is "failure". */
    ci_failed_checks?: string[];
}

/** The lifecycle states the sidebar buckets PRs into. */
export type PRState = 'open' | 'draft' | 'merged' | 'closed';

export const PR_STATES: readonly PRState[] = ['open', 'draft', 'merged', 'closed'];

export type StateCounts = Record<PRState, number>;

/**
 * Parse the backend's tag string into normalized lowercase tags.
 * The Go backend stores tags as a JSON array (`["repo","merged"]`), while
 * some fixtures/tests pass a comma-joined string (`repo,merged`).
 */
export function parseTags(tags: string | undefined): string[] {
    const raw = (tags || '').trim();
    if (!raw) return [];
    if (raw.startsWith('[')) {
        try {
            const parsed: unknown = JSON.parse(raw);
            if (Array.isArray(parsed)) {
                return parsed
                    .filter((t): t is string => typeof t === 'string')
                    .map(t => t.trim().toLowerCase())
                    .filter(Boolean);
            }
        } catch {
            // Fall through to comma-separated parsing if malformed JSON.
        }
    }
    return raw
        .split(',')
        .map(tag => tag.trim().toLowerCase())
        .filter(Boolean);
}

/**
 * Derive a PR's lifecycle state. Mirrors the server's own bucketing: TODO is
 * open, WAITING is a draft, and DONE is merged or closed depending on whether
 * the workflow tagged it "merged". Items from other org sources can carry
 * statuses the server doesn't emit, so the tags are used as a fallback and
 * anything left over is treated as open rather than being dropped.
 */
export function prState(item: ReviewItem): PRState {
    const status = (item.status || '').toUpperCase();
    const tags = parseTags(item.tags);

    if (status === 'WAITING' || tags.includes('draft')) return 'draft';
    if (status === 'DONE' || status === 'CANCELLED') {
        return tags.includes('merged') ? 'merged' : 'closed';
    }
    if (tags.includes('merged')) return 'merged';
    return 'open';
}

/** Count items per lifecycle state. */
export function countByState(items: ReviewItem[]): StateCounts {
    const counts: StateCounts = { open: 0, draft: 0, merged: 0, closed: 0 };
    for (const item of items) {
        counts[prState(item)]++;
    }
    return counts;
}

const VALID_PR_STATES = new Set<string>(PR_STATES);
const VALID_REVIEW_EASE_LEVELS = new Set<string>(REVIEW_EASE_LEVELS);

export const STATE_FILTER_KEY = 'prListStateFilter';
export const PR_LIST_VIEW_STATE_KEY = 'crs.prListViewState';

/**
 * Parse a persisted state filter from localStorage into the active state set.
 * An empty set means "Everything" (no lifecycle filter). Accepts both the
 * legacy single-state strings ("open", "all", …) and comma-joined multi-state
 * selections ("open,draft"). Unrecognized or empty non-"all" values fall back
 * to the default ("open").
 */
export function parseStateFilter(saved: string | null): Set<PRState> {
    if (saved === null) return new Set<PRState>(['open']);
    const trimmed = saved.trim();
    if (trimmed === 'all') return new Set<PRState>();

    const states = new Set<PRState>();
    for (const part of trimmed.split(',')) {
        const state = part.trim();
        if (VALID_PR_STATES.has(state)) {
            states.add(state as PRState);
        }
    }
    if (states.size === 0) return new Set<PRState>(['open']);
    if (states.size === PR_STATES.length) return new Set<PRState>();
    return states;
}

/**
 * Serialize the active state set for localStorage in canonical PR_STATES order.
 * An empty set (or all states) persists as "all".
 */
export function serializeStateFilter(states: ReadonlySet<PRState>): string {
    const active = PR_STATES.filter(state => states.has(state));
    if (active.length === 0 || active.length === PR_STATES.length) return 'all';
    return active.join(',');
}

/** Load the persisted lifecycle state filter, falling back to "open" if storage is unavailable. */
export function loadStateFilter(): Set<PRState> {
    try {
        return parseStateFilter(localStorage.getItem(STATE_FILTER_KEY));
    } catch {
        return new Set<PRState>(['open']);
    }
}

/** Persist the lifecycle state filter to localStorage, ignoring storage errors. */
export function saveStateFilter(states: ReadonlySet<PRState>): void {
    try {
        localStorage.setItem(STATE_FILTER_KEY, serializeStateFilter(states));
    } catch {
        // Private mode or blocked storage: the list still works, just without remembering.
    }
}

/** Persisted narrowing filters and section collapse state for the PR list. */
export interface PRListViewState {
    query: string;
    repos: Set<string>;
    authors: Set<string>;
    ease: Set<string>;
    collapsedSections: Set<string>;
}

function emptyPRListViewState(): PRListViewState {
    return {
        query: '',
        repos: new Set(),
        authors: new Set(),
        ease: new Set(),
        collapsedSections: new Set(),
    };
}

function parseStringSet(value: unknown, allowed?: ReadonlySet<string>): Set<string> {
    const out = new Set<string>();
    if (!Array.isArray(value)) return out;
    for (const entry of value) {
        if (typeof entry !== 'string' || !entry) continue;
        if (allowed && !allowed.has(entry)) continue;
        out.add(entry);
    }
    return out;
}

/**
 * Parse the persisted PR list filters and collapsed sections from localStorage.
 * Malformed or partial payloads fall back field-by-field to empty defaults so a
 * corrupt entry never locks the list.
 */
export function parsePRListViewState(saved: string | null): PRListViewState {
    if (!saved) return emptyPRListViewState();
    try {
        const parsed: unknown = JSON.parse(saved);
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
            return emptyPRListViewState();
        }
        const record = parsed as Record<string, unknown>;
        return {
            query: typeof record.query === 'string' ? record.query : '',
            repos: parseStringSet(record.repos),
            authors: parseStringSet(record.authors),
            ease: parseStringSet(record.ease, VALID_REVIEW_EASE_LEVELS),
            collapsedSections: parseStringSet(record.collapsedSections),
        };
    } catch {
        return emptyPRListViewState();
    }
}

/** Serialize the PR list filters and collapsed sections for localStorage. */
export function serializePRListViewState(state: PRListViewState): string {
    return JSON.stringify({
        query: state.query,
        repos: Array.from(state.repos),
        authors: Array.from(state.authors),
        ease: Array.from(state.ease),
        collapsedSections: Array.from(state.collapsedSections),
    });
}

/** Load the persisted PR list view state, falling back to defaults if storage is unavailable. */
export function loadPRListViewState(): PRListViewState {
    try {
        return parsePRListViewState(localStorage.getItem(PR_LIST_VIEW_STATE_KEY));
    } catch {
        return emptyPRListViewState();
    }
}

/** Persist the PR list view state to localStorage, ignoring storage errors. */
export function savePRListViewState(state: PRListViewState): void {
    try {
        localStorage.setItem(PR_LIST_VIEW_STATE_KEY, serializePRListViewState(state));
    } catch {
        // Private mode or blocked storage: the list still works, just without remembering.
    }
}

/**
 * Toggle one lifecycle state in the active filter set. Selecting every state
 * collapses to "Everything" (empty set), and deselecting the last active state
 * does the same so the user never lands on an empty-by-construction filter.
 */
export function toggleStateFilter(current: ReadonlySet<PRState>, state: PRState): Set<PRState> {
    const next = new Set(current);
    if (next.has(state)) {
        next.delete(state);
    } else {
        next.add(state);
    }
    if (next.size === PR_STATES.length) return new Set<PRState>();
    return next;
}

/**
 * Whether an item passes the lifecycle state filter. Pinned-section items
 * always show up regardless of the lifecycle state filter; otherwise an empty
 * set ("Everything") matches every item, or the item's state must be selected.
 */
export function itemMatchesStates(item: ReviewItem, states: ReadonlySet<PRState>): boolean {
    if (item.section === PINNED_SECTION) return true;
    return states.size === 0 || states.has(prState(item));
}

/**
 * Format the selected state labels for the empty-state message:
 * "" for Everything, "Open" for one, "Open or Draft" for two,
 * "Open, Draft, or Merged" for three.
 */
export function formatStateFilterLabel(
    states: ReadonlySet<PRState>,
    labels: Record<PRState, string>
): string {
    const active = PR_STATES.filter(state => states.has(state)).map(state => labels[state]);
    if (active.length === 0 || active.length === PR_STATES.length) return '';
    if (active.length === 1) return active[0];
    if (active.length === 2) return `${active[0]} or ${active[1]}`;
    return `${active.slice(0, -1).join(', ')}, or ${active[active.length - 1]}`;
}

/**
 * The backend renders authors as `login` or `login (Full Name)`. Rows are dense,
 * so show just the login and keep the full string for the tooltip.
 */
export function authorLogin(author: string | undefined): string {
    return (author || '').replace(/\s*\(.*\)\s*$/, '').trim();
}

/**
 * Compact relative time for a row's timestamp: "just now", "14m", "today",
 * "yesterday", "3d", "2w", "5mo", "2y". Returns '' for missing or unparseable
 * timestamps (including Go's zero time, which arrives as year 1).
 */
export function formatRelativeTime(iso: string | undefined, now: Date = new Date()): string {
    if (!iso) return '';
    const then = new Date(iso);
    const thenMs = then.getTime();
    if (!Number.isFinite(thenMs)) return '';
    // Go serializes an unset time.Time as year 1; treat anything pre-1971 as unset.
    if (then.getFullYear() < 1971) return '';

    const diffMs = now.getTime() - thenMs;
    if (diffMs < 60_000) return 'just now';

    const minutes = Math.floor(diffMs / 60_000);
    if (minutes < 60) return `${minutes}m`;

    const days = calendarDaysBetween(then, now);
    if (days <= 0) return 'today';
    if (days === 1) return 'yesterday';
    if (days < 7) return `${days}d`;
    if (days < 30) return `${Math.floor(days / 7)}w`;
    if (days < 365) return `${Math.floor(days / 30)}mo`;
    return `${Math.floor(days / 365)}y`;
}

/** Whole calendar days from `from` to `to`, in local time. */
function calendarDaysBetween(from: Date, to: Date): number {
    const startOfDay = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
    return Math.round((startOfDay(to) - startOfDay(from)) / 86_400_000);
}

/** Absolute timestamp for a row's tooltip. */
export function formatAbsoluteTime(iso: string | undefined): string {
    if (!iso) return '';
    const date = new Date(iso);
    if (!Number.isFinite(date.getTime()) || date.getFullYear() < 1971) return '';
    return date.toLocaleString();
}

/** How many failed checks the CI pill's hover text names before "and N more". */
const CI_FAILED_CHECKS_SHOWN = 5;

/**
 * The hover text of a row's CI failing pill, naming the checks that failed, or
 * null when the PR's CI isn't failing (and the row shows no pill).
 */
export function ciFailingTitle(item: ReviewItem): string | null {
    if (item.ci_status !== 'failure') return null;
    const failed = item.ci_failed_checks ?? [];
    if (failed.length === 0) return 'CI failing';
    const shown = failed.slice(0, CI_FAILED_CHECKS_SHOWN).join(', ');
    const more = failed.length - CI_FAILED_CHECKS_SHOWN;
    return `CI failing: ${shown}${more > 0 ? ` and ${more} more` : ''}`;
}

/**
 * Free-text match across the fields shown in a row: title, repo, owner, author,
 * required teams, and PR number. A numeric query (with or without a leading
 * `#`) matches the number by prefix, so the list narrows as the number is typed.
 */
export function itemMatchesQuery(item: ReviewItem, query: string): boolean {
    const needle = query.trim().toLowerCase();
    if (!needle) return true;

    const fields = [
        item.title,
        item.repo,
        item.owner,
        item.author,
        ...teamSearchTerms(item.required_teams),
    ];
    if (fields.some(field => (field || '').toLowerCase().includes(needle))) {
        return true;
    }
    const numeric = needle.replace(/^#/, '');
    return /^\d+$/.test(numeric) && String(item.number).startsWith(numeric);
}

export interface Facet {
    value: string;
    /** How many of this value's rows are open PRs. */
    openCount: number;
}

/**
 * Build the checkable facet list for a field — every distinct value, ordered by
 * how many open PRs it has (busiest first) and alphabetically within a tie.
 *
 * Counts are rows, not distinct PRs: a PR that several workflows surface appears
 * once per section, exactly like the state counts in the sidebar above. They are
 * also taken over all items rather than the filtered set, so checking a box
 * never reshuffles the list under the pointer.
 */
export function facetsByOpenCount(items: ReviewItem[], key: (item: ReviewItem) => string): Facet[] {
    const counts = new Map<string, number>();
    for (const item of items) {
        const value = key(item).trim();
        if (!value) continue;
        const open = prState(item) === 'open' ? 1 : 0;
        counts.set(value, (counts.get(value) ?? 0) + open);
    }
    return Array.from(counts, ([value, openCount]) => ({ value, openCount })).sort(
        (a, b) =>
            b.openCount - a.openCount || a.value.toLowerCase().localeCompare(b.value.toLowerCase())
    );
}

/**
 * The level of an item's review-ease rating, or null while it has none: the
 * server sends a rating only once the review-ease AI feature is on and has
 * rated the PR. Read through mapReviewEase, like the row's pill, so the filter
 * and the pill can't disagree about what a rating means.
 */
export function reviewEaseLevel(item: ReviewItem): ReviewEaseLevel | null {
    return mapReviewEase(item.review_ease)?.level ?? null;
}

/**
 * Whether an item passes the review-ease filter. No level selected is no
 * constraint; otherwise the item must be rated one of the selected levels, so
 * an unrated PR drops out as soon as any level is checked.
 */
export function itemMatchesReviewEase(item: ReviewItem, levels: ReadonlySet<string>): boolean {
    if (levels.size === 0) return true;
    const level = reviewEaseLevel(item);
    return level !== null && levels.has(level);
}

/**
 * The review-ease filter's options: every level, easiest first, each with how
 * many open PRs are rated it. Counted like facetsByOpenCount (rows, over all
 * items), but kept in the scale's order rather than sorted by count.
 */
export function reviewEaseFacets(items: ReviewItem[]): Facet[] {
    return REVIEW_EASE_LEVELS.map(level => ({
        value: level,
        openCount: items.filter(item => prState(item) === 'open' && reviewEaseLevel(item) === level)
            .length,
    }));
}

/**
 * Where each repo lives, keyed by its short name like the repo facets. Read off
 * a PR's own URL so a GitHub Enterprise host is kept, falling back to
 * github.com from the owner. The facets fold same-named repos of different
 * owners into one row, so the first item that names a place wins.
 */
export function repoUrls(items: ReviewItem[]): Map<string, string> {
    const urls = new Map<string, string>();
    for (const item of items) {
        const repo = (item.repo || '').trim();
        if (!repo || urls.has(repo)) continue;
        const fromPR = (item.url || '').match(/^(https?:\/\/[^/]+\/[^/]+\/[^/]+)\/pull\/\d+/);
        if (fromPR) urls.set(repo, fromPR[1]);
        else if (item.owner) urls.set(repo, `https://github.com/${item.owner}/${repo}`);
    }
    return urls;
}

/** Unique, case-insensitively sorted values of a field across items. */
export function uniqueValues(items: ReviewItem[], field: keyof ReviewItem): string[] {
    const values = new Set<string>();
    for (const item of items) {
        const value = String(item[field] ?? '').trim();
        if (value) values.add(value);
    }
    return Array.from(values).sort((a, b) => a.toLowerCase().localeCompare(b.toLowerCase()));
}

export interface Section {
    name: string;
    items: ReviewItem[];
    /** False for synthetic buckets ("pinned" and section-less "Other"). */
    rerunnable: boolean;
}

/**
 * Group items into sections, preserving the order the server sent them in
 * (sections are already ordered by priority) and dropping empty groups.
 */
export function groupBySection(items: ReviewItem[]): Section[] {
    const sections: Section[] = [];
    const byName = new Map<string, Section>();
    for (const item of items) {
        const hasSection = Boolean(item.section?.trim());
        const name = hasSection ? item.section : 'Other';
        const rerunnable = hasSection && name !== PINNED_SECTION;
        let section = byName.get(name);
        if (!section) {
            section = { name, items: [], rerunnable };
            byName.set(name, section);
            sections.push(section);
        } else if (rerunnable) {
            section.rerunnable = true;
        }
        section.items.push(item);
    }
    return sections;
}

export interface ParsedPRUrl {
    owner: string;
    repo: string;
    number: number;
}

/** Parse a github.com pull request URL, so pasting one can open it directly. */
export function parseGitHubPRUrl(value: string): ParsedPRUrl | null {
    const match = value.match(/https?:\/\/github\.com\/([^/]+)\/([^/]+)\/pull\/(\d+)/);
    if (!match) return null;
    return { owner: match[1], repo: match[2], number: parseInt(match[3], 10) };
}

/** Human-readable toast text for a completed on-demand section re-run. */
export function formatRerunSectionMessage(
    section: string,
    counts: { added: number; updated: number; deleted: number }
): string {
    const parts: string[] = [];
    if (counts.added > 0) parts.push(`${counts.added} added`);
    if (counts.updated > 0) parts.push(`${counts.updated} updated`);
    if (counts.deleted > 0) parts.push(`${counts.deleted} removed`);
    if (parts.length === 0) return `Re-ran ${section} (no changes)`;
    return `Re-ran ${section} (${parts.join(', ')})`;
}
