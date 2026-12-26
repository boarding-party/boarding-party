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
	sep := "+"
	if strings.Contains(pl, "+") {
		sep = "-"
	}
	rest, ok := strings.CutPrefix(il, pl+sep)
	// The suffix must be one SignupEmail could have added: nothing else is a
	// run variant. This keeps info@ from swallowing a sibling's base address
	// such as info+a-b@ (a child named "A-B"), which is matched exactly, not
	// as a variant.
	return ok && isRunSeed(rest)
}

// isRunSeed reports whether s is a suffix SignupEmail / data.plusEmail emits:
// non-empty, [a-z0-9] only, at most 20 characters.
func isRunSeed(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

// VariantKin reports whether two addresses could receive each other's mail once
// per-run signup variants are allowed: both carry a +tag and one is, or could
// be, a run variant of the other. Plain-base addresses are excluded, so a lead
// at info@ and its info+child@ children are not kin — that overlap is intended.
func VariantKin(a, b string) bool {
	al, _, aok := splitAddr(a)
	bl, _, bok := splitAddr(b)
	if !aok || !bok || !strings.Contains(al, "+") || !strings.Contains(bl, "+") {
		return false
	}
	return AddressMatches(a, b) || AddressMatches(b, a)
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
