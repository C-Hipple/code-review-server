package pluginkit

import (
	"flag"
	"testing"
)

func TestParseCallType(t *testing.T) {
	tests := []struct {
		in   string
		want CallType
	}{
		{"automatic", CallTypeAutomatic},
		{"explicit", CallTypeExplicit},
		{"rerun", CallTypeRerun},
		{"poll", CallTypePoll},
		{"", CallTypeAutomatic},
		{"something-new", CallTypeAutomatic},
	}
	for _, tt := range tests {
		if got := ParseCallType(tt.in); got != tt.want {
			t.Errorf("ParseCallType(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestCallTypeRequested(t *testing.T) {
	if CallTypeAutomatic.Requested() {
		t.Error("automatic runs should not report as requested")
	}
	if !CallTypeExplicit.Requested() {
		t.Error("explicit runs should report as requested")
	}
	if !CallTypeRerun.Requested() {
		t.Error("reruns should report as requested")
	}
}

func TestCallTypePoll(t *testing.T) {
	if !CallTypePoll.Poll() {
		t.Error("a poll should report as one")
	}
	// A poll continues a run rather than being asked for.
	if CallTypePoll.Requested() {
		t.Error("a poll should not report as requested")
	}
	for _, c := range []CallType{CallTypeAutomatic, CallTypeExplicit, CallTypeRerun} {
		if c.Poll() {
			t.Errorf("%s reports as a poll", c)
		}
	}
}

func TestRegisterPollTokenFlag(t *testing.T) {
	parse := func(args ...string) (CallType, string) {
		t.Helper()
		saved := flag.CommandLine
		t.Cleanup(func() { flag.CommandLine = saved })
		flag.CommandLine = flag.NewFlagSet("plugin", flag.ContinueOnError)
		callType := RegisterCallTypeFlag()
		token := RegisterPollTokenFlag()
		if err := flag.CommandLine.Parse(args); err != nil {
			t.Fatalf("parsing %q: %v", args, err)
		}
		return callType(), token()
	}

	// What the server passes on a poll, an empty token included.
	if c, token := parse("--call-type", "poll", "--poll-token", `{"job": 7}`); c != CallTypePoll || token != `{"job": 7}` {
		t.Errorf("poll = %q, %q", c, token)
	}
	if c, token := parse("--call-type", "poll", "--poll-token", ""); c != CallTypePoll || token != "" {
		t.Errorf("poll without a token = %q, %q", c, token)
	}
	// And on a run, which gets no token.
	if c, token := parse("--call-type", "rerun"); c != CallTypeRerun || token != "" {
		t.Errorf("run = %q, %q", c, token)
	}
}
