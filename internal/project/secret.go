package project

// LoginSecret is the word a persona signed in with an owner's login types as
// its password. The browser tool swaps the real password in as it types, and
// swaps the word back into anything it reports, so the model never holds the
// owner's password.
const LoginSecret = "BP_LOGIN_PASSWORD"

// Secrets returns what the named persona's browser swaps in for its words:
// the password of its owner's login, when it has one. Empty otherwise.
func (p Project) Secrets(persona string) map[string]string {
	pe, _, ok := p.Persona(persona)
	if !ok || pe.Login == "" {
		return map[string]string{}
	}
	l, ok := p.LoginFor(pe.Login)
	if !ok || l.Password == "" {
		return map[string]string{}
	}
	return map[string]string{LoginSecret: l.Password}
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
