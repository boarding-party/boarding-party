package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"
)

type deniedEgress struct{ hosts []string }

func (deniedEgress) Sync(context.Context, []string) error { return nil }
func (d deniedEgress) Denied(context.Context, time.Time, time.Time) ([]string, error) {
	return d.hosts, nil
}

func TestReportBugRefusesFenceBlockedHost(t *testing.T) {
	svc, st, srv, run := setup(t)
	svc.Egress = deniedEgress{hosts: []string{"smesolutions.uk", "fonts.gstatic.com"}}
	cs := connect(t, srv, run.Token)
	text, isErr := call(t, cs, "report_bug", map[string]any{"summary": "Evidence frames are broken because they load from the production host smesolutions.uk",
		"step": "s", "evidence": "e", "note": "", "severity_guess": "medium"})
	if !isErr || !strings.Contains(text, "smesolutions.uk") || !strings.Contains(text, "fence") {
		t.Fatalf("not refused: %q", text)
	}
	if bugs := mustBugs(t, st, run.ID); len(bugs) != 0 {
		t.Fatalf("stored %d bugs", len(bugs))
	}
}

func TestReportBugAllowsOtherHostsAndNotes(t *testing.T) {
	svc, st, srv, run := setup(t)
	svc.Egress = deniedEgress{hosts: []string{"smesolutions.uk", "fonts.gstatic.com"}}
	cs := connect(t, srv, run.Token)
	// The staging host merely contains the blocked name, and the note
	// mentions an unrelated refusal: both are fine.
	if text, isErr := call(t, cs, "report_bug", map[string]any{"summary": "Price on staging.smesolutions.uk/pricing shows £0",
		"step": "s", "evidence": "e", "note": "fonts.gstatic.com errors are unrelated", "severity_guess": "low"}); isErr {
		t.Fatalf("refused: %q", text)
	}
	if bugs := mustBugs(t, st, run.ID); len(bugs) != 1 {
		t.Fatalf("stored %d bugs", len(bugs))
	}
}

func TestMentionsHost(t *testing.T) {
	for _, c := range []struct {
		text, host string
		want       bool
	}{
		{"loads from smesolutions.uk.", "smesolutions.uk", true},
		{"loads from https://smesolutions.uk/artifacts", "smesolutions.uk", true},
		{"(SMESolutions.uk)", "smesolutions.uk", true},
		{"staging.smesolutions.uk is slow", "smesolutions.uk", false},
		{"smesolutions.uk.example.org", "smesolutions.uk", false},
		{"mysmesolutions.uk", "smesolutions.uk", false},
	} {
		if got := mentionsHost(c.text, c.host); got != c.want {
			t.Errorf("mentionsHost(%q, %q) = %v", c.text, c.host, got)
		}
	}
}
