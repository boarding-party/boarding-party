package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/boarding-party/boardingparty/internal/runs"
	"github.com/boarding-party/boardingparty/internal/store"
)

// fenceBlockedIn returns a host the fence refused during run r that the
// bug summary names, or "". Such a report is about boardingparty's own
// network fence, not the site: the run already lists the host as blocked.
func fenceBlockedIn(ctx context.Context, svc *runs.Service, r store.Run, summary string) string {
	hosts, err := svc.Blocked(ctx, r)
	if err != nil {
		return "" // best effort: an unreadable refusal log blocks no report
	}
	for _, h := range hosts {
		if mentionsHost(summary, h) {
			return h
		}
	}
	return ""
}

// fenceRefusal is report_bug's answer when the summary names a refused host.
func fenceRefusal(host string) string {
	return fmt.Sprintf("not stored: %s was refused by boardingparty's network fence during this run, not by the site, so it would not fail for real visitors. "+
		"The run already lists it as a blocked host for the owner. Do not report it as a bug; carry on with your story. "+
		"Report a bug only for a problem in the site itself.", host)
}

// mentionsHost reports whether text names host as a whole host name, not
// as part of a longer one (staging.example.com does not name example.com).
func mentionsHost(text, host string) bool {
	text, host = strings.ToLower(text), strings.ToLower(host)
	for from := 0; ; {
		i := strings.Index(text[from:], host)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(host)
		before := i == 0 || !hostChar(text[i-1]) && text[i-1] != '.'
		after := end == len(text) || !hostChar(text[end]) && !(text[end] == '.' && end+1 < len(text) && hostChar(text[end+1]))
		if before && after {
			return true
		}
		from = i + 1
	}
}

func hostChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-'
}
