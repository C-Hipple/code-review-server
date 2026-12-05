import {
    CHANGE_DIAGRAM,
    reportImageName,
    type AIFeatureInfo,
    type AIFeatureOutput,
    type ReportItem,
} from '../ai_utils';
import { Button, Modal } from '../design';
import type { DiagramSource } from '../diagram_sources';
import { useAIReport } from '../hooks/useAIReport';
import AIReportView, { AIRerunButton } from './AIReportView';

interface AIReportModalProps {
    feature: AIFeatureInfo;
    owner: string;
    repo: string;
    number: number;
    /** What the review view already has for the feature, shown until the modal's own load lands. */
    initialOutput?: AIFeatureOutput;
    onClose: () => void;
    /** Every output the modal loads, so the toolbar count stays current. */
    onOutput: (output: AIFeatureOutput) => void;
    /** Takes the reviewer to an item's thread in the diff. */
    onJumpToItem: (item: ReportItem) => void;
    /** Takes the reviewer to the code a change diagram's node stands for. */
    onJumpToSource?: (source: DiagramSource) => void;
    /**
     * Moves the report out of the modal into a pane of the review, beside
     * the code (see AIReportPane). Without it, the modal offers no such move.
     */
    onDock?: () => void;
}

/**
 * One AI feature's result for the PR under review.
 *
 * Opening it asks the server for a run when there is no result yet or the
 * stored one no longer describes the PR, then shows the new result as soon as
 * the server says it landed (see useAIReport). The previous result stays on screen, marked as
 * refreshing, until the new one lands.
 *
 * The change diagram takes most of the screen, so a large diagram stays
 * legible; every other report opens at the usual width. "Pin beside code"
 * moves the report into a pane of the review instead, to read beside the
 * diff.
 */
export default function AIReportModal({
    feature,
    owner,
    repo,
    number,
    initialOutput,
    onClose,
    onOutput,
    onJumpToItem,
    onJumpToSource,
    onDock,
}: AIReportModalProps) {
    const report = useAIReport({
        owner,
        repo,
        number,
        feature: feature.id,
        initialOutput,
        onOutput,
    });

    const diagram = feature.id === CHANGE_DIAGRAM;

    return (
        <Modal
            isOpen={true}
            onClose={onClose}
            title={feature.name}
            size={diagram ? 'full' : 'xl'}
            footer={
                <>
                    <AIRerunButton pending={report.pending} onRerun={report.rerun} />
                    {onDock && (
                        <Button
                            variant="secondary"
                            onClick={onDock}
                            title="Show this report in a pane beside the code"
                        >
                            ◫ Pin beside code
                        </Button>
                    )}
                    <Button variant="secondary" onClick={onClose}>
                        Close
                    </Button>
                </>
            }
        >
            <AIReportView
                output={report.output}
                error={report.error}
                notice={report.notice}
                onJumpToItem={onJumpToItem}
                onJumpToSource={onJumpToSource}
                fill={diagram}
                imageName={reportImageName(owner, repo, number, feature.id)}
            />
        </Modal>
    );
}
