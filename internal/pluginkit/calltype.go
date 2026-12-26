package pluginkit

import "flag"

// CallType is the value the server passes to a plugin via --call-type,
// describing why the plugin is being run.
type CallType string

const (
	// CallTypeAutomatic is a run the server triggered on its own, when a PR was
	// fetched or its head SHA changed.
	CallTypeAutomatic CallType = "automatic"
	// CallTypeExplicit is a run of a deferred (OnlyOnDemand) plugin, which only
	// ever executes because someone asked for it by name, or a run of any
	// plugin because the PR is in a section that always runs it as though
	// someone had.
	CallTypeExplicit CallType = "explicit"
	// CallTypeRerun is a requested rerun of a plugin that would otherwise have
	// run automatically.
	CallTypeRerun CallType = "rerun"
	// CallTypePoll is the server asking a plugin how a job is doing. The
	// plugin's last answer was an intermediate response (IntermediateResponse),
	// and the server hands back that response's token in --poll-token
	// (RegisterPollTokenFlag). The server only polls a plugin that gave an
	// intermediate response, so a plugin that never gives one never sees this
	// call type.
	CallTypePoll CallType = "poll"
)

// ParseCallType turns the raw --call-type value into a CallType, falling back
// to CallTypeAutomatic for an empty or unrecognised value so a plugin built
// against an older or newer server still behaves sensibly.
func ParseCallType(s string) CallType {
	switch CallType(s) {
	case CallTypeExplicit:
		return CallTypeExplicit
	case CallTypeRerun:
		return CallTypeRerun
	case CallTypePoll:
		return CallTypePoll
	default:
		return CallTypeAutomatic
	}
}

// Requested reports whether the run was asked for by a person, rather than
// triggered by the server. Plugins that cache or throttle expensive work
// should treat a requested run as a reason to redo it. A poll is never a
// requested run: it continues one. A plugin that wants to know at poll time
// whether the run was requested can record that in its poll token.
func (c CallType) Requested() bool {
	return c == CallTypeExplicit || c == CallTypeRerun
}

// Poll reports whether the server is polling the plugin about a job it
// started (see CallTypePoll), rather than running it afresh.
func (c CallType) Poll() bool {
	return c == CallTypePoll
}

// RegisterCallTypeFlag declares --call-type on the default flag set and returns
// a resolver to call after flag.Parse. Every plugin has to accept the flag,
// since the server always passes it, so plugins that don't act on the value can
// call this and discard the resolver. RegisterInputFlags declares it along with
// the rest of what the server passes.
func RegisterCallTypeFlag() func() CallType { return registerCallTypeFlag(flag.CommandLine) }

func registerCallTypeFlag(fs *flag.FlagSet) func() CallType {
	raw := fs.String("call-type", string(CallTypeAutomatic), "why this run was triggered: automatic, explicit, rerun or poll")
	return func() CallType { return ParseCallType(*raw) }
}

// RegisterPollTokenFlag declares --poll-token on the default flag set and
// returns a resolver to call after flag.Parse. On a poll (CallTypePoll), the
// server passes the token from the plugin's last intermediate response here,
// or an empty value if that response gave none. Other runs never get the
// flag, so the resolver returns "". A plugin that answers with intermediate
// responses has to declare the flag.
func RegisterPollTokenFlag() func() string {
	raw := flag.String("poll-token", "", "on a poll (--call-type poll): the poll_token of the plugin's last intermediate response")
	return func() string { return *raw }
}
