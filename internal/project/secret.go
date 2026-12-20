package project

// LoginSecret is the word a persona signed in with an owner's login types as
// its password. The browser tool swaps the real password in as it types, and
// swaps the word back into anything it reports, so the model never holds the
// owner's password.
const LoginSecret = "BP_LOGIN_PASSWORD"

// Secrets returns what the named persona's browser swaps in for the words
// the agent types: the password of its owner's login, when it has one.
// Empty otherwise.
func (p Project) Secrets(persona string) map[string]string {
	out := map[string]string{}
	pe, _, ok := p.Persona(persona)
	if !ok || pe.Login == "" {
		return out
	}
	if l, ok := p.LoginFor(pe.Login); ok && l.Password != "" {
		out[LoginSecret] = l.Password
	}
	return out
}

// MaskIdentity returns a copy of the persona's identity for the model: with
// an owner's login, the password is LoginSecret. A password the persona made
// for itself is its own and stays.
func MaskIdentity(pe Persona) map[string]string {
	out := make(map[string]string, len(pe.Identity))
	for k, v := range pe.Identity {
		out[k] = v
	}
	if pe.Login != "" {
		if _, ok := out["password"]; ok {
			out["password"] = LoginSecret
		}
	}
	return out
}

// ScrubSecrets returns what the director swaps out of the named persona's
// uploads: its Secrets, the site's basic auth, which the browser context
// answers and the agent can never type, and the API keys, which only the
// director holds.
func (p Project) ScrubSecrets(persona string) map[string]string {
	out := p.Secrets(persona)
	p.siteAuthSecrets(out)
	p.apiKeySecrets(out)
	return out
}
