import { useEffect, useRef } from 'react';
import {
    onReviewsChanged,
    serverEvents,
    type ReviewsChanged,
    type ServerEvents,
} from '../server_events';

/**
 * Calls `onChange` each time the server says the review list changed
 * (Server.ReviewsChanged): a workflow cycle added or dropped PRs, or a row
 * reads differently. Read fresh on every change, so it can close over the
 * latest state without the stream being re-subscribed each render.
 */
export function useReviewsChanged(
    onChange: (change: ReviewsChanged) => void,
    events: ServerEvents = serverEvents
) {
    const onChangeRef = useRef(onChange);
    onChangeRef.current = onChange;

    useEffect(() => onReviewsChanged(events, change => onChangeRef.current(change)), [events]);
}
