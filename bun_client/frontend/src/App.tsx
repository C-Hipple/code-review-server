import { useState, useEffect, useCallback } from 'react';
import PRList from './components/PRList';
import Review from './components/Review';
import PluginOutput from './components/PluginOutput';
import AIOutput from './components/AIOutput';
import ConfigManager from './components/ConfigManager';
import DeviceQRCode from './components/DeviceQRCode';
import RateLimitHistory from './components/RateLimitHistory';
import ServerStatus from './components/ServerStatus';
import { rpcCall } from './api';
import { handOffPR } from './pr_handoff';
import { useIsMobile } from './hooks/useMediaQuery';
import { useServerHeartbeat } from './hooks/useServerHeartbeat';
import type { AutoRunRequest } from './config_utils';
import {
    Modal,
    Select,
    StatusVariant,
    Theme,
    Toast,
    resolveTheme,
    THEME_OPTIONS,
    ReviewLocation,
    REVIEW_LOCATION_OPTIONS,
    DiffFontSize,
    VALID_DIFF_FONT_SIZES,
    DEFAULT_DIFF_FONT_SIZE,
    DIFF_FONT_SIZE_OPTIONS,
    DIFF_FONT_SIZE_PX,
} from './design';

interface PRParams {
    owner: string;
    repo: string;
    number: number;
}

type View = 'LIST' | 'REVIEW' | 'PLUGIN_OUTPUT' | 'AI_OUTPUT';

/** The `view` URL parameter of each PR view besides the review, which has none. */
const VIEW_PARAMS: Partial<Record<View, string>> = {
    PLUGIN_OUTPUT: 'plugins',
    AI_OUTPUT: 'ai',
};

/** The PR view a `view` URL parameter names; the review when it names none. */
function viewFromParam(param: string | null): View {
    const match = Object.entries(VIEW_PARAMS).find(([, value]) => value === param);
    return match ? (match[0] as View) : 'REVIEW';
}

const VIEW_TITLES: Record<Exclude<View, 'LIST'>, string> = {
    REVIEW: 'Review',
    PLUGIN_OUTPUT: 'Plugins',
    AI_OUTPUT: 'AI',
};

function App() {
    const [view, setView] = useState<View>('LIST');
    const [currentPR, setCurrentPR] = useState<PRParams | null>(null);
    const [showPrefs, setShowPrefs] = useState(false);
    const [prefsTab, setPrefsTab] = useState<'appearance' | 'server' | 'ratelimit' | 'devices'>(
        'appearance'
    );
    // Plugins a review asked to have set to auto-run, for the server
    // configuration to open with; and how often that has been saved, which the
    // review reads its PR again on.
    const [autoRunRequest, setAutoRunRequest] = useState<AutoRunRequest | null>(null);
    const [configVersion, setConfigVersion] = useState(0);
    const openAutoRun = (request: AutoRunRequest) => {
        setAutoRunRequest(request);
        setPrefsTab('server');
        setShowPrefs(true);
    };
    const closePrefs = () => {
        setShowPrefs(false);
        setAutoRunRequest(null);
    };
    const [navigating, setNavigating] = useState(false);
    const isMobile = useIsMobile();
    const serverHeartbeat = useServerHeartbeat();
    // Transient toast notification; keyed by id so a new message restarts the
    // timer. Held here rather than in the view that raised it so work that
    // finishes in the background — a review submit — can still report after
    // the reviewer has moved on to another view.
    const [toast, setToast] = useState<{
        id: number;
        message: string;
        variant: StatusVariant;
    } | null>(null);
    const showToast = useCallback(
        (message: string, variant: StatusVariant = 'info') =>
            setToast({ id: Date.now(), message, variant }),
        []
    );
    const [theme, setTheme] = useState<Theme>(() => {
        const saved = resolveTheme(localStorage.getItem('theme'));
        if (saved) return saved;
        return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
    });
    const [reviewLocation, setReviewLocation] = useState<ReviewLocation>(() => {
        const saved = localStorage.getItem('reviewLocation') as ReviewLocation;
        if (saved === 'local' || saved === 'github') return saved;
        return 'local';
    });
    const [diffFontSize, setDiffFontSize] = useState<DiffFontSize>(() => {
        const saved = localStorage.getItem('diffFontSize') as DiffFontSize;
        if (saved && VALID_DIFF_FONT_SIZES.includes(saved)) return saved;
        return DEFAULT_DIFF_FONT_SIZE;
    });

    // Apply theme
    useEffect(() => {
        document.documentElement.setAttribute('data-theme', theme);
        localStorage.setItem('theme', theme);
    }, [theme]);

    // Save review location
    useEffect(() => {
        localStorage.setItem('reviewLocation', reviewLocation);
    }, [reviewLocation]);

    // Publish the review diff font size as a CSS variable. The diff containers
    // read `--diff-font-size` and everything inside the diff sizes off it in
    // `em`, so the whole diff scales from this one value.
    useEffect(() => {
        document.documentElement.style.setProperty(
            '--diff-font-size',
            `${DIFF_FONT_SIZE_PX[diffFontSize]}px`
        );
        localStorage.setItem('diffFontSize', diffFontSize);
    }, [diffFontSize]);

    // Dynamic Title
    useEffect(() => {
        if (view === 'LIST') {
            document.title = 'Code Review';
        } else if (currentPR) {
            document.title = `${VIEW_TITLES[view]} ${currentPR.owner}/${currentPR.repo}::${currentPR.number}`;
        }
    }, [view, currentPR]);

    // Initial load from URL
    useEffect(() => {
        const params = new URLSearchParams(window.location.search);
        const owner = params.get('owner');
        const repo = params.get('repo');
        const number = params.get('number');
        const viewParam = params.get('view');

        if (owner && repo && number) {
            setCurrentPR({ owner, repo, number: parseInt(number, 10) });
            setView(viewFromParam(viewParam));
        }

        const handlePopState = () => {
            const newParams = new URLSearchParams(window.location.search);
            const newOwner = newParams.get('owner');
            const newRepo = newParams.get('repo');
            const newNumber = newParams.get('number');
            const newViewParam = newParams.get('view');

            if (newOwner && newRepo && newNumber) {
                setCurrentPR({ owner: newOwner, repo: newRepo, number: parseInt(newNumber, 10) });
                setView(viewFromParam(newViewParam));
            } else {
                setView('LIST');
                setCurrentPR(null);
            }
        };

        window.addEventListener('popstate', handlePopState);
        return () => window.removeEventListener('popstate', handlePopState);
    }, []);

    const openPRView = (next: View, owner: string, repo: string, number: number) => {
        const params = new URLSearchParams();
        params.set('owner', owner);
        params.set('repo', repo);
        params.set('number', number.toString());
        const viewParam = VIEW_PARAMS[next];
        if (viewParam) params.set('view', viewParam);

        window.history.pushState({}, '', `?${params.toString()}`);

        setCurrentPR({ owner, repo, number });
        setView(next);
    };

    const handleOpenReview = (owner: string, repo: string, number: number) =>
        openPRView('REVIEW', owner, repo, number);

    const handleOpenPluginOutput = (owner: string, repo: string, number: number) =>
        openPRView('PLUGIN_OUTPUT', owner, repo, number);

    const handleOpenAIOutput = (owner: string, repo: string, number: number) =>
        openPRView('AI_OUTPUT', owner, repo, number);

    const handleBack = () => {
        window.history.pushState({}, '', window.location.pathname);
        setView('LIST');
        setCurrentPR(null);
    };

    const handleNavigatePR = async (previous: boolean) => {
        if (!currentPR) return;
        setNavigating(true);
        try {
            const res = await rpcCall<{
                adjacent_owner: string;
                adjacent_repo: string;
                adjacent_number: number;
            }>('RPCHandler.GetAdjacentPR', [
                {
                    Owner: currentPR.owner,
                    Repo: currentPR.repo,
                    Number: currentPR.number,
                    Previous: previous,
                },
            ]);
            const owner = res.adjacent_owner || currentPR.owner;
            const repo = res.adjacent_repo || currentPR.repo;
            // The reply is the PR's whole payload, as GetPR would send it:
            // the review opens on it rather than asking again.
            handOffPR(owner, repo, res.adjacent_number, res);
            handleOpenReview(owner, repo, res.adjacent_number);
            window.scrollTo(0, 0);
        } catch (e: any) {
            const msg = e?.message || String(e);
            const parsed = (() => {
                try {
                    return JSON.parse(msg);
                } catch {
                    return null;
                }
            })();
            alert(parsed?.message ?? msg);
        } finally {
            setNavigating(false);
        }
    };

    return (
        <div
            className="app-container"
            style={{ minHeight: '100vh', display: 'flex', flexDirection: 'column' }}
        >
            <header
                className="app-topbar"
                // Only the list pins its bar: the review view's own sticky
                // toolbar measures itself against the viewport top, so a pinned
                // bar there would cover it.
                style={{ position: view === 'LIST' ? 'sticky' : 'static', top: 0 }}
            >
                <div style={{ display: 'flex', alignItems: 'center', gap: '16px', minWidth: 0 }}>
                    <a
                        href="/"
                        onClick={e => {
                            // Only handle standard left-click without modifiers for SPA navigation
                            if (
                                e.button === 0 &&
                                !e.ctrlKey &&
                                !e.metaKey &&
                                !e.shiftKey &&
                                !e.altKey
                            ) {
                                e.preventDefault();
                                handleBack();
                            }
                        }}
                        style={{ textDecoration: 'none', color: 'inherit' }}
                    >
                        <h1
                            style={{
                                margin: 0,
                                fontSize: '18px',
                                fontWeight: 600,
                                cursor: 'pointer',
                                whiteSpace: 'nowrap',
                            }}
                        >
                            <span style={{ color: 'var(--accent)' }}>Code</span>Review
                        </h1>
                    </a>
                    {view === 'LIST' && !isMobile && <span className="app-tab">Pull Requests</span>}
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                    {view === 'REVIEW' && (
                        <>
                            <button
                                onClick={() => handleNavigatePR(true)}
                                disabled={navigating}
                                style={{
                                    background: 'transparent',
                                    border: '1px solid var(--border)',
                                    color: 'var(--text-secondary)',
                                    padding: '6px 12px',
                                    borderRadius: '6px',
                                    fontSize: '14px',
                                    cursor: navigating ? 'not-allowed' : 'pointer',
                                    opacity: navigating ? 0.5 : 1,
                                }}
                                title="Previous PR"
                            >
                                {isMobile ? '←' : '← Prev PR'}
                            </button>
                            <button
                                onClick={() => handleNavigatePR(false)}
                                disabled={navigating}
                                style={{
                                    background: 'transparent',
                                    border: '1px solid var(--border)',
                                    color: 'var(--text-secondary)',
                                    padding: '6px 12px',
                                    borderRadius: '6px',
                                    fontSize: '14px',
                                    cursor: navigating ? 'not-allowed' : 'pointer',
                                    opacity: navigating ? 0.5 : 1,
                                }}
                                title="Next PR"
                            >
                                {isMobile ? '→' : 'Next PR →'}
                            </button>
                        </>
                    )}
                    {view !== 'LIST' && (
                        <button
                            onClick={handleBack}
                            style={{
                                background: 'transparent',
                                border: '1px solid var(--border)',
                                color: 'var(--text-secondary)',
                                padding: '6px 12px',
                                borderRadius: '6px',
                                fontSize: '14px',
                                cursor: 'pointer',
                            }}
                            title="Back to list"
                        >
                            {isMobile ? '☰ List' : '← Back to List'}
                        </button>
                    )}
                    <ServerStatus {...serverHeartbeat} compact={isMobile} />
                    <button
                        onClick={() => setShowPrefs(true)}
                        style={{
                            background: 'transparent',
                            border: 'none',
                            fontSize: '18px',
                            cursor: 'pointer',
                            color: 'var(--text-secondary)',
                            display: 'flex',
                            alignItems: 'center',
                            padding: '4px',
                            borderRadius: '4px',
                        }}
                        title="Preferences"
                    >
                        ⚙️
                    </button>
                </div>
            </header>

            <main
                style={{
                    flex: 1,
                    minWidth: 0,
                    padding: view === 'LIST' ? 0 : isMobile ? '12px' : '20px',
                }}
            >
                {view === 'LIST' && (
                    <PRList
                        onOpenReview={handleOpenReview}
                        onOpenPluginOutput={handleOpenPluginOutput}
                        onOpenAIOutput={handleOpenAIOutput}
                        theme={theme}
                        reviewLocation={reviewLocation}
                        onThemeChange={setTheme}
                        onToast={showToast}
                    />
                )}
                {view === 'REVIEW' && currentPR && (
                    <Review
                        owner={currentPR.owner}
                        repo={currentPR.repo}
                        number={currentPR.number}
                        theme={theme}
                        onThemeChange={setTheme}
                        onToast={showToast}
                        onNavigatePR={handleNavigatePR}
                        onBackToList={handleBack}
                        navigating={navigating}
                        onAutoRun={openAutoRun}
                        configVersion={configVersion}
                    />
                )}
                {view === 'PLUGIN_OUTPUT' && currentPR && (
                    <PluginOutput
                        owner={currentPR.owner}
                        repo={currentPR.repo}
                        number={currentPR.number}
                        theme={theme}
                        onThemeChange={setTheme}
                        onClose={handleBack}
                    />
                )}
                {view === 'AI_OUTPUT' && currentPR && (
                    <AIOutput
                        owner={currentPR.owner}
                        repo={currentPR.repo}
                        number={currentPR.number}
                        onOpenReview={handleOpenReview}
                        onClose={handleBack}
                    />
                )}
            </main>

            <Modal isOpen={showPrefs} onClose={closePrefs} title="Preferences" size="lg">
                <div
                    style={{
                        display: 'flex',
                        gap: '4px',
                        borderBottom: '1px solid var(--border)',
                        marginBottom: '16px',
                        // Four tabs are wider than a phone.
                        overflowX: 'auto',
                    }}
                >
                    {(
                        [
                            ['appearance', 'Appearance'],
                            ['server', 'Server Configuration'],
                            ['ratelimit', 'Rate Limit'],
                            ['devices', 'Other Devices'],
                        ] as const
                    ).map(([tab, label]) => (
                        <button
                            key={tab}
                            onClick={() => {
                                setPrefsTab(tab);
                                setAutoRunRequest(null);
                            }}
                            style={{
                                background: 'transparent',
                                border: 'none',
                                borderBottom: `2px solid ${
                                    prefsTab === tab ? 'var(--accent)' : 'transparent'
                                }`,
                                color:
                                    prefsTab === tab
                                        ? 'var(--text-primary)'
                                        : 'var(--text-secondary)',
                                padding: '8px 12px',
                                fontSize: '14px',
                                fontWeight: prefsTab === tab ? 600 : 400,
                                cursor: 'pointer',
                                whiteSpace: 'nowrap',
                                flexShrink: 0,
                            }}
                        >
                            {label}
                        </button>
                    ))}
                </div>

                {prefsTab === 'server' && (
                    <ConfigManager
                        autoRun={autoRunRequest}
                        onSaved={() => setConfigVersion(version => version + 1)}
                    />
                )}

                {prefsTab === 'ratelimit' && <RateLimitHistory />}

                {prefsTab === 'devices' && <DeviceQRCode />}

                <div
                    style={{
                        display: prefsTab === 'appearance' ? 'flex' : 'none',
                        flexDirection: 'column',
                        gap: '20px',
                        padding: '10px 0',
                    }}
                >
                    <div>
                        <div
                            style={{
                                fontSize: '13px',
                                fontWeight: 600,
                                color: 'var(--text-secondary)',
                                marginBottom: '8px',
                                textTransform: 'uppercase',
                                letterSpacing: '0.5px',
                            }}
                        >
                            Theme
                        </div>
                        <Select
                            value={theme}
                            onChange={e => setTheme(e.target.value as Theme)}
                            options={THEME_OPTIONS}
                        />
                    </div>
                    <div>
                        <div
                            style={{
                                fontSize: '13px',
                                fontWeight: 600,
                                color: 'var(--text-secondary)',
                                marginBottom: '8px',
                                textTransform: 'uppercase',
                                letterSpacing: '0.5px',
                            }}
                        >
                            Preferred Review Location
                        </div>
                        <Select
                            value={reviewLocation}
                            onChange={e => setReviewLocation(e.target.value as ReviewLocation)}
                            options={REVIEW_LOCATION_OPTIONS}
                        />
                        <div
                            style={{
                                fontSize: '11px',
                                color: 'var(--text-tertiary)',
                                marginTop: '6px',
                            }}
                        >
                            Determines where to open PRs when clicking their title in the list.
                        </div>
                    </div>
                    <div>
                        <div
                            style={{
                                fontSize: '13px',
                                fontWeight: 600,
                                color: 'var(--text-secondary)',
                                marginBottom: '8px',
                                textTransform: 'uppercase',
                                letterSpacing: '0.5px',
                            }}
                        >
                            Review Diff Font Size
                        </div>
                        <Select
                            value={diffFontSize}
                            onChange={e => setDiffFontSize(e.target.value as DiffFontSize)}
                            options={DIFF_FONT_SIZE_OPTIONS}
                        />
                        <div
                            style={{
                                fontFamily: 'var(--font-mono)',
                                fontSize: `${DIFF_FONT_SIZE_PX[diffFontSize]}px`,
                                color: 'var(--text-secondary)',
                                background: 'var(--bg-tertiary)',
                                border: '1px solid var(--border)',
                                borderRadius: '4px',
                                padding: '6px 8px',
                                marginTop: '8px',
                                whiteSpace: 'pre',
                                overflowX: 'auto',
                            }}
                        >
                            {'+ func preview(size int) error {'}
                        </div>
                        <div
                            style={{
                                fontSize: '11px',
                                color: 'var(--text-tertiary)',
                                marginTop: '6px',
                            }}
                        >
                            Size of the diff text (and its line numbers) when reviewing a PR.
                        </div>
                    </div>
                </div>
                <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: '20px' }}>
                    <button
                        onClick={closePrefs}
                        style={{
                            padding: '8px 16px',
                            background: 'var(--accent)',
                            color: 'white',
                            border: 'none',
                            borderRadius: '6px',
                            cursor: 'pointer',
                            fontWeight: 500,
                        }}
                    >
                        Close
                    </button>
                </div>
            </Modal>

            {toast && (
                <Toast
                    key={toast.id}
                    message={toast.message}
                    variant={toast.variant}
                    // Clear the review view's mobile action bar.
                    bottomOffset={isMobile && view === 'REVIEW' ? 84 : 24}
                    onDismiss={() => setToast(null)}
                />
            )}
        </div>
    );
}

export default App;
