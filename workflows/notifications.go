package workflows

import (
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
)

// notifyPRAdded sends a desktop notification when a PR is added to a section.
// Currently only macOS (osascript) is supported. The caller is responsible for
// deciding whether notifications should fire (global or per-workflow override).
// A variable so tests can count notifications instead of sending them.
var notifyPRAdded = func(sectionName, prTitle string) {
	switch runtime.GOOS {
	case "darwin":
		message := fmt.Sprintf("PR Added to Section %s - %s", sectionName, prTitle)
		script := fmt.Sprintf(`display notification %q with title "Code Review Server"`, message)
		if err := exec.Command("osascript", "-e", script).Run(); err != nil {
			slog.Warn("Failed to send macOS notification", "error", err)
		}
	default:
		slog.Error("DesktopNotifications is enabled but is not supported on this OS", "os", runtime.GOOS)
	}
}

// notifyOncePerRow leaves one notification per section row among changes.
// Several workflows can write into one section, and each judges the section as
// it was before any of them wrote, so two that both list a new PR both send an
// Addition for it. Both are applied (each records its claim on the row), but
// the PR joined the section once: the first Addition notifies if any of them
// wanted to, and the rest don't.
func notifyOncePerRow(changes []*FileChanges) {
	first := map[string]*FileChanges{}
	for _, change := range changes {
		if change == nil || change.ChangeType != "Addition" {
			continue
		}
		row := fmt.Sprintf("%d\x00%s", change.SectionID, change.Identifier)
		kept, seen := first[row]
		if !seen {
			first[row] = change
			continue
		}
		kept.NotifyOnAdd = kept.NotifyOnAdd || change.NotifyOnAdd
		change.NotifyOnAdd = false
	}
}
