package pluginkit

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

// Inputs are what the server passes a plugin about the PR it runs on. Diff,
// Headers, Comments and Branch are there when the plugin's config includes
// them (IncludeDiff and the rest), and empty otherwise.
type Inputs struct {
	Owner, Repo string
	Number      int
	CallType    CallType

	Diff string
	// Headers is the PR's metadata as JSON (see Metadata).
	Headers string
	// Comments is the PR's review comments as JSON.
	Comments string
	// Branch is the PR's head branch.
	Branch string
}

// Metadata reads the PR's metadata out of Headers. Without any it is empty,
// and no error.
func (in Inputs) Metadata() (PRMetadata, error) {
	var md PRMetadata
	if in.Headers == "" {
		return md, nil
	}
	if err := json.Unmarshal([]byte(in.Headers), &md); err != nil {
		return PRMetadata{}, fmt.Errorf("the PR's metadata (--headers) can't be read: %w", err)
	}
	return md, nil
}

// RegisterInputFlags declares every flag the server passes a plugin's run on
// the default flag set, --call-type included, and returns a resolver to call
// after flag.Parse.
//
// A system limits how much a command line holds — Linux allows no argument of
// 128 KiB or more — and a large PR's diff outgrows it. The server then writes
// what is too long to a file and passes --diff-file, --headers-file or
// --comments-file in place of the flag, for as long as the plugin runs. The
// resolver reads either, so a plugin that takes its inputs from here never
// sees the difference; it fails when such a file can't be read.
func RegisterInputFlags() func() (Inputs, error) {
	return registerInputFlags(flag.CommandLine)
}

func registerInputFlags(fs *flag.FlagSet) func() (Inputs, error) {
	var in Inputs
	fs.StringVar(&in.Owner, "owner", "", "PR owner")
	fs.StringVar(&in.Repo, "repo", "", "PR repo")
	fs.IntVar(&in.Number, "number", 0, "PR number")
	fs.StringVar(&in.Branch, "branch", "", "PR head branch name")
	callType := registerCallTypeFlag(fs)

	files := map[string]*string{}
	large := func(value *string, name, usage string) {
		fs.StringVar(value, name, "", usage)
		files[name] = fs.String(name+"-file", "", "a file holding what --"+name+" would, when it is too long for a command line")
	}
	large(&in.Diff, "diff", "PR diff content")
	large(&in.Headers, "headers", "PR metadata JSON")
	large(&in.Comments, "comments", "PR comments JSON")

	return func() (Inputs, error) {
		in.CallType = callType()
		for name, value := range map[string]*string{"diff": &in.Diff, "headers": &in.Headers, "comments": &in.Comments} {
			path := *files[name]
			if path == "" {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return in, fmt.Errorf("reading --%s-file: %w", name, err)
			}
			*value = string(data)
		}
		return in, nil
	}
}
