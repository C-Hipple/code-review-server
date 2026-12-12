interface ReviewNavProps {
    /** Opens the previous (`true`) or next (`false`) PR in the review list. */
    onNavigatePR: (previous: boolean) => void;
    onBackToList: () => void;
    /** A move to another PR is under way. */
    navigating: boolean;
}

// The way out of a review — previous PR, the list, next PR — as three icons
// at the end of the review's sticky toolbar. The app's top bar has the same
// buttons, but it scrolls away with the overview; these ride with the
// toolbar, so having approved at the bottom of a long diff, the next PR is a
// click away.
export default function ReviewNav({ onNavigatePR, onBackToList, navigating }: ReviewNavProps) {
    return (
        <div className="review-nav" role="group" aria-label="Pull requests">
            <button
                type="button"
                onClick={() => onNavigatePR(true)}
                disabled={navigating}
                title="Previous PR"
                aria-label="Previous PR"
            >
                ←
            </button>
            <button
                type="button"
                onClick={onBackToList}
                title="Back to the list"
                aria-label="Back to the list"
            >
                ☰
            </button>
            <button
                type="button"
                onClick={() => onNavigatePR(false)}
                disabled={navigating}
                title="Next PR"
                aria-label="Next PR"
            >
                →
            </button>
        </div>
    );
}
