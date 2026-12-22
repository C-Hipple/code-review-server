import type { DiffSize } from './types';

interface LineCountsProps {
    // Everything that isn't a test, and the tests.
    code: DiffSize;
    tests: DiffSize;
}

const counts = (size: DiffSize) => `+${size.additions} −${size.deletions}`;

const files = (size: DiffSize) => `${size.files} file${size.files === 1 ? '' : 's'}`;

function Counts({ size }: { size: DiffSize }) {
    return (
        <>
            <span className="line-add">+{size.additions}</span>{' '}
            <span className="line-del">−{size.deletions}</span>
        </>
    );
}

/**
 * Lines added and removed, the tests' apart from the rest once there are any:
 * "code +20 −3 · tests +77 −10". The total is in the tooltip.
 */
export default function LineCounts({ code, tests }: LineCountsProps) {
    if (tests.files === 0) {
        return (
            <span className="line-counts" title="Lines added and removed">
                <Counts size={code} />
            </span>
        );
    }
    const total: DiffSize = {
        files: code.files + tests.files,
        additions: code.additions + tests.additions,
        deletions: code.deletions + tests.deletions,
    };
    const title = [
        `Lines added and removed: ${counts(total)}`,
        `Code (everything but tests): ${counts(code)} in ${files(code)}`,
        `Tests: ${counts(tests)} in ${files(tests)}`,
    ].join('\n');
    return (
        <span className="line-counts" title={title}>
            {code.files > 0 && (
                <>
                    code <Counts size={code} /> ·{' '}
                </>
            )}
            tests <Counts size={tests} />
        </span>
    );
}
