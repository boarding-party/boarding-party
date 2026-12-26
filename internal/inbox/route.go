package inbox

import (
	"slices"

	"github.com/boarding-party/boardingparty/internal/project"
)

// Filtered reasons set by Route.
const (
	FilteredNoPersona    = "no persona has this address"
	FilteredSenderDenied = "sender not allowed"
	FilteredUnverified   = "sender not verified"
)

// Route finds the persona a message is addressed to and checks the sender against
// the project's allow-list. The address is checked first; persona is empty when no
// persona owns any recipient address.
func Route(m Message, p project.Project) (persona, filtered string) {
	type owner struct{ name, email string }
	var owners []owner
	for _, r := range p.Roles {
		for _, pe := range r.Personas {
			if e := pe.Identity["email"]; e != "" {
				owners = append(owners, owner{pe.Name, e})
			}
		}
	}
	// Match an incoming address to the most specific persona: an exact address
	// or a per-run signup variant (see project.AddressMatches). The longest
	// owner email wins, so info+megan@ beats info@ for info+megan-<run>@.
	for _, to := range append(slices.Clone(m.Delivered), m.To...) {
		best := -1
		for i, o := range owners {
			if project.AddressMatches(o.email, to) && (best < 0 || len(o.email) > len(owners[best].email)) {
				best = i
			}
		}
		if best >= 0 {
			persona = owners[best].name
			break
		}
	}
	if persona == "" {
		return "", FilteredNoPersona
	}
	if p.Inbox == nil || !project.SenderMatches(m.From, p.Inbox.AllowFrom) {
		return persona, FilteredSenderDenied
	}
	if !m.Verified || m.AuthServ != trustedAuthServ(p) {
		return persona, FilteredUnverified
	}
	return persona, ""
}

// DefaultAuthServID is the authserv-id trusted when the project sets none: Gmail, where persona mailboxes live.
const DefaultAuthServID = "mx.google.com"

func trustedAuthServ(p project.Project) string {
	if p.Inbox != nil && p.Inbox.AuthServID != "" {
		return p.Inbox.AuthServID
	}
	return DefaultAuthServID
}
