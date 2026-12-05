package project

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// SiteAuth is the HTTP basic auth (the browser's own sign-in box) that keeps
// one of the project's sites private, such as a staging site behind a
// password. Every persona's browser answers it; the model never sees it.
type SiteAuth struct {
	// Site is one of the project's sites, or any URL on its origin.
	Site     string `json:"site"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// The names the site's basic auth is scrubbed out of uploads as. The director
// swaps both out of what a run uploads: the password as typed, and the
// Authorization header's value, which traces record.
const (
	SitePasswordSecret = "BP_SITE_PASSWORD"
	SiteAuthSecret     = "BP_SITE_AUTH"
)

// HTTPCredentials is what a run's browser answers basic auth with, and only
// on Origin (scheme://host[:port]), as Playwright's httpCredentials.
type HTTPCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Origin   string `json:"origin"`
}

// HTTPCredentials returns the browser's answer to the site's basic auth,
// nil when the project has none.
func (p Project) HTTPCredentials() *HTTPCredentials {
	a := p.SiteAuth
	if a == nil {
		return nil
	}
	return &HTTPCredentials{Username: a.Username, Password: a.Password, Origin: origin(a.Site)}
}

// siteAuthSecrets adds the site's basic auth to what a run's uploads are
// scrubbed of.
func (p Project) siteAuthSecrets(out map[string]string) {
	if a := p.SiteAuth; a != nil && a.Password != "" {
		out[SitePasswordSecret] = a.Password
		out[SiteAuthSecret] = base64.StdEncoding.EncodeToString([]byte(a.Username + ":" + a.Password))
	}
}

// origin returns s's scheme://host[:port] in the form browsers compare:
// lower case, without the scheme's default port. Empty if s is not an
// http(s) URL with a host.
func origin(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && !(u.Scheme == "https" && port == "443") && !(u.Scheme == "http" && port == "80") {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

// normaliseSiteAuth trims the site's basic auth and checks it names one of
// the project's sites. The password is kept as given.
func (p Project) normaliseSiteAuth() error {
	a := p.SiteAuth
	if a == nil {
		return nil
	}
	a.Site, a.Username = strings.TrimSpace(a.Site), strings.TrimSpace(a.Username)
	o, ok := origin(a.Site), false
	for _, s := range p.Sites {
		if o != "" && origin(s) == o {
			ok = true
		}
	}
	switch {
	case !ok:
		return fmt.Errorf("site password: %q must be one of the project's sites", a.Site)
	case a.Username == "" || len(a.Username) > MaxLoginField || strings.ContainsRune(a.Username, ':') || hasControl(a.Username):
		return fmt.Errorf("site password: username must be 1 to %d characters, without a colon", MaxLoginField)
	case a.Password == "" || len(a.Password) > MaxLoginField || hasControl(a.Password):
		return fmt.Errorf("site password: password must be 1 to %d characters, on one line", MaxLoginField)
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}
