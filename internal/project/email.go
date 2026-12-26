package project

import (
	"net/mail"
	"strings"
)

// SignupEmail returns a per-run variant of base that still reaches the same
// mailbox, for a persona registering a NEW account: base "info@ex.test"
// becomes "info+<seed>@ex.test", base "info+megan@ex.test" becomes
// "info+megan-<seed>@ex.test" — the same shape data.plusEmail uses in a
// journey, so AddressMatches routes the confirmation back to the persona.
// seed is reduced to [a-z0-9] and capped; an empty base, an unparseable base,
// or a seed with no usable characters returns "".
func SignupEmail(base, seed string) string {
	seed = sanitiseSeed(seed)
	if seed == "" {
		return ""
	}
	a, err := mail.ParseAddress(base)
	if err != nil {
		return ""
	}
	local, domain, ok := strings.Cut(a.Address, "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	if strings.Contains(local, "+") {
		return local + "-" + seed + "@" + domain
	}
	return local + "+" + seed + "@" + domain
}

// AddressMatches reports whether incoming is addressed to the persona whose
// identity email is personaEmail: either the same address, or a per-run
// variant SignupEmail would produce from it. Case is ignored. The tag
// boundary ("-" after an existing +tag, "+" after a plain mailbox) keeps
// "info+meg@" from swallowing mail for "info+megan@".
func AddressMatches(personaEmail, incoming string) bool {
	pl, pd, ok := splitAddr(personaEmail)
	if !ok {
		return false
	}
	il, id, ok := splitAddr(incoming)
	if !ok || id != pd {
		return false
	}
	if il == pl {
		return true
	}
	if strings.Contains(pl, "+") {
		return strings.HasPrefix(il, pl+"-")
	}
	return strings.HasPrefix(il, pl+"+")
}

// splitAddr parses an address and returns its lowercased local part and domain.
func splitAddr(addr string) (local, domain string, ok bool) {
	a, err := mail.ParseAddress(addr)
	if err != nil {
		return "", "", false
	}
	local, domain, ok = strings.Cut(strings.ToLower(a.Address), "@")
	if !ok || local == "" || domain == "" {
		return "", "", false
	}
	return local, domain, true
}

// sanitiseSeed keeps the lowercase letters and digits of s, capped so the
// address stays a sensible length.
func sanitiseSeed(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
		if b.Len() >= 20 {
			break
		}
	}
	return b.String()
}
