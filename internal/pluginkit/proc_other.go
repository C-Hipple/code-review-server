//go:build !unix

package pluginkit

import "os/exec"

// startInGroup leaves cmd as it is: without process groups, its context kills
// the command alone.
func startInGroup(cmd *exec.Cmd) {}
