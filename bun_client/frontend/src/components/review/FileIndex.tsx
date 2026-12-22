import { isTestFile, type ParsedLine } from '../../diff_utils';
import LineCounts from './LineCounts';
import { type DiffSize, getFileStatusInfo } from './types';

interface FileIndexProps {
    parsed: ParsedLine[];
    // The PR's files that are tests, as the server tells them apart.
    testFiles?: string[];
    onSelectFile: (file: string) => void;
}

// File index — jump to any file in the diff, with per-file +/- counts.
export default function FileIndex({ parsed, testFiles, onSelectFile }: FileIndexProps) {
    const fileHeaders = parsed.filter(p => p.lineType === 'file-header' && p.file);
    if (fileHeaders.length === 0) return null;

    // Tally additions/deletions per file from the parsed lines.
    const counts = new Map<string, { add: number; del: number }>();
    let curFile: string | null = null;
    for (const p of parsed) {
        if (p.lineType === 'file-header') {
            curFile = p.file;
            if (curFile && !counts.has(curFile)) {
                counts.set(curFile, { add: 0, del: 0 });
            }
        } else if (curFile && counts.has(curFile)) {
            const c = counts.get(curFile)!;
            if (p.lineType === 'addition') c.add++;
            else if (p.lineType === 'deletion') c.del++;
        }
    }

    const testPaths = new Set(testFiles);
    const code: DiffSize = { files: 0, additions: 0, deletions: 0 };
    const tests: DiffSize = { files: 0, additions: 0, deletions: 0 };
    for (const [file, c] of counts) {
        // A filtered diff can hold a file the PR's own diff, which the server
        // sorted, no longer does.
        const size = testPaths.has(file) || isTestFile(file) ? tests : code;
        size.files++;
        size.additions += c.add;
        size.deletions += c.del;
    }

    return (
        <div className="file-index" aria-label="Files changed">
            <span
                style={{
                    fontSize: '11px',
                    color: 'var(--text-tertiary)',
                    textTransform: 'uppercase',
                    letterSpacing: '0.5px',
                    marginRight: '4px',
                    alignSelf: 'center',
                }}
            >
                {fileHeaders.length} file{fileHeaders.length === 1 ? '' : 's'}
            </span>
            <span className="file-index-counts">
                <LineCounts code={code} tests={tests} />
            </span>
            {fileHeaders.map(p => {
                if (!p.file) return null;
                const info = getFileStatusInfo(p.fileStatus);
                const c = counts.get(p.file) || { add: 0, del: 0 };
                return (
                    <button
                        key={p.file}
                        type="button"
                        onClick={() => onSelectFile(p.file!)}
                        className="file-index-item"
                    >
                        <span style={{ color: info.color, fontWeight: 600 }}>{info.icon}</span>
                        <span className="file-index-name">{p.file}</span>
                        {c.add > 0 && <span className="delta-add">+{c.add}</span>}
                        {c.del > 0 && <span className="delta-del">−{c.del}</span>}
                    </button>
                );
            })}
        </div>
    );
}
