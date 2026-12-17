import { useEffect, useRef } from 'react';

export type EscapeHandler = (e: KeyboardEvent) => boolean | void;

// LIFO stack of Escape handlers: the most recently opened layer handles
// Escape first. Returning `false` declines the event so lower layers can try.
const stack: EscapeHandler[] = [];

function onKeyDown(e: KeyboardEvent) {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    for (let i = stack.length - 1; i >= 0; i--) {
        if (stack[i](e) !== false) return;
    }
}

/**
 * Registers a handler on the shared LIFO Escape stack while `active` is true.
 * Return `false` from `handler` to decline the Escape and let a lower layer
 * handle it instead.
 */
export function useEscape(handler: EscapeHandler, active = true) {
    const ref = useRef(handler);
    ref.current = handler;

    useEffect(() => {
        if (!active) return;
        const entry: EscapeHandler = e => ref.current(e);
        if (stack.length === 0) window.addEventListener('keydown', onKeyDown);
        stack.push(entry);
        return () => {
            const idx = stack.lastIndexOf(entry);
            if (idx !== -1) stack.splice(idx, 1);
            if (stack.length === 0) window.removeEventListener('keydown', onKeyDown);
        };
    }, [active]);
}

/** True when `el` is an editable form control or contenteditable element. */
export function isEditableElement(el: Element): boolean {
    const tag = el.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
    return el instanceof HTMLElement && el.isContentEditable;
}
