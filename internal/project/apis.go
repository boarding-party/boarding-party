package project

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// API is a service the director may read on a run's behalf, so a persona
// can check what its actions caused somewhere a browser can't go: a
// marketplace's seller API after a product was changed, say. The director
// makes the call and adds the key; the run's pod never reaches the host and
// the model never sees the key. Reads only.
type API struct {
	// Name is how stories and personas refer to it: lower-case letters,
	// digits and dashes.
	Name string `json:"name"`
	// URL is where every call starts, such as https://api.shop.example/v2.
	// A call may go to any path under it and nowhere else.
	URL string `json:"url"`
	// Header is the request header that carries Key. Optional; empty means
	// Authorization.
	Header string `json:"header,omitempty"`
	// Key is that header's whole value, such as "Bearer abc123". Optional:
	// without it the API is called with no key.
	Key string `json:"key,omitempty"`
}

// API limits.
const (
	MaxAPIs   = 10
	MaxAPIKey = 4096
	// DefaultAPIHeader carries an API's key when it names no header.
	DefaultAPIHeader = "Authorization"
)

var (
	apiName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	headerTok = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$`)
)

// apiHeadersRefused are headers a key may not ride in: they steer the
// connection or the request itself.
var apiHeadersRefused = map[string]bool{"host": true, "content-length": true, "transfer-encoding": true, "connection": true, "upgrade": true}

// APINamed returns the project's API of that name.
func (p Project) APINamed(name string) (API, bool) {
	for _, a := range p.APIs {
		if a.Name == name {
			return a, true
		}
	}
	return API{}, false
}

// normaliseAPIs trims the APIs and checks them. An API's URL must be a
// public https address: the director calls it from inside the cluster, with
// the key, so it may not name the cluster's own network.
func (p Project) normaliseAPIs() error {
	if len(p.APIs) > MaxAPIs {
		return fmt.Errorf("a project has at most %d APIs", MaxAPIs)
	}
	seen := map[string]bool{}
	for i := range p.APIs {
		a := &p.APIs[i]
		a.Name, a.Header = strings.TrimSpace(a.Name), strings.TrimSpace(a.Header)
		if !apiName.MatchString(a.Name) {
			return fmt.Errorf("API name %q must be 1 to 32 lower-case letters, digits and dashes", a.Name)
		}
		if seen[a.Name] {
			return fmt.Errorf("API %q is listed twice", a.Name)
		}
		seen[a.Name] = true
		base, err := apiBase(a.URL)
		if err != nil {
			return fmt.Errorf("API %q: %w", a.Name, err)
		}
		a.URL = base
		if a.Header == "" {
			a.Header = DefaultAPIHeader
		}
		switch {
		case !headerTok.MatchString(a.Header) || apiHeadersRefused[strings.ToLower(a.Header)]:
			return fmt.Errorf("API %q: %q can't carry the key; name a header such as Authorization or X-API-Key", a.Name, a.Header)
		case len(a.Key) > MaxAPIKey || hasControl(a.Key) || a.Key != strings.TrimSpace(a.Key):
			return fmt.Errorf("API %q: the key must be at most %d characters, on one line, with no space around it", a.Name, MaxAPIKey)
		}
	}
	return nil
}

// apiBase returns an API's URL in the form calls are built from: https, a
// public host name in lower case, no port, user, query or fragment, and no
// slash at the end.
func apiBase(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	switch {
	case err != nil || u.Scheme != "https" || u.Hostname() == "":
		return "", fmt.Errorf("the URL must be an https address, such as https://api.shop.example/v2")
	case u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", fmt.Errorf("the URL must have no user, query or fragment")
	case u.Port() != "":
		return "", fmt.Errorf("the URL must use the standard https port")
	case len(s) > 500 || strings.Contains(u.Path, ".."):
		return "", fmt.Errorf("the URL must be a plain address of at most 500 characters")
	}
	host := strings.ToLower(u.Hostname())
	if why := publicHostProblem(host); why != "" {
		return "", fmt.Errorf("%s %s", host, why)
	}
	return "https://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// apiKeySecrets adds every API key to what a run's uploads are scrubbed of:
// the header value whole, and its last word (the token after "Bearer ").
func (p Project) apiKeySecrets(out map[string]string) {
	for _, a := range p.APIs {
		if a.Key == "" {
			continue
		}
		// Two prefixes, so no API's token shares a name with another's key.
		name := strings.ToUpper(strings.ReplaceAll(a.Name, "-", "_"))
		out["BP_API_KEY_"+name] = a.Key
		if i := strings.LastIndexByte(a.Key, ' '); i >= 0 && len(a.Key)-i > 8 {
			out["BP_API_TOKEN_"+name] = a.Key[i+1:]
		}
	}
}

// hasAPIKey reports whether any API has a key.
func (p Project) hasAPIKey() bool {
	for _, a := range p.APIs {
		if a.Key != "" {
			return true
		}
	}
	return false
}
