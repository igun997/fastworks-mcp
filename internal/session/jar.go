package session

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"sync"
	"time"
)

// Cookie is a persistable cookie record. Origin records the URL the cookie was
// received from so it can be re-seeded into a fresh jar with identical scope.
type Cookie struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain,omitempty"`
	Path     string    `json:"path,omitempty"`
	Origin   string    `json:"origin"`
	Expires  time.Time `json:"expires,omitempty"`
	Secure   bool      `json:"secure,omitempty"`
	HTTPOnly bool      `json:"http_only,omitempty"`
}

func (c Cookie) expired(now time.Time) bool {
	return !c.Expires.IsZero() && c.Expires.Before(now)
}

type jarKey struct {
	origin string
	domain string
	path   string
	name   string
}

// Jar is a http.CookieJar that keeps a serialisable snapshot of every cookie it
// stores, so sessions survive across CLI invocations.
type Jar struct {
	mu      sync.Mutex
	jar     *cookiejar.Jar
	entries map[jarKey]Cookie
}

// NewJar builds an empty persistable cookie jar.
func NewJar() (*Jar, error) {
	inner, err := cookiejar.New(&cookiejar.Options{})
	if err != nil {
		return nil, err
	}
	return &Jar{jar: inner, entries: map[jarKey]Cookie{}}, nil
}

// SetCookies implements http.CookieJar.
func (j *Jar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.jar.SetCookies(u, cookies)

	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, c := range cookies {
		record := Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Origin:   originOf(u),
			Expires:  c.Expires.UTC(),
			Secure:   c.Secure,
			HTTPOnly: c.HttpOnly,
		}
		key := jarKey{origin: record.Origin, domain: record.Domain, path: record.Path, name: record.Name}
		if c.MaxAge < 0 || c.Value == "" || record.expired(now) {
			delete(j.entries, key)
			continue
		}
		if c.MaxAge > 0 {
			record.Expires = now.Add(time.Duration(c.MaxAge) * time.Second).UTC()
		}
		j.entries[key] = record
	}
}

// Cookies implements http.CookieJar.
func (j *Jar) Cookies(u *url.URL) []*http.Cookie {
	return j.jar.Cookies(u)
}

// Set stores cookies for a URL as if a server had sent them.
func (j *Jar) Set(rawURL string, cookies ...*http.Cookie) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	j.SetCookies(u, cookies)
	return nil
}

// Value returns the value of a named cookie visible at rawURL.
func (j *Jar) Value(rawURL, name string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	for _, c := range j.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

// Snapshot returns all live cookies sorted for stable persistence.
func (j *Jar) Snapshot() []Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	out := make([]Cookie, 0, len(j.entries))
	for key, c := range j.entries {
		if c.expired(now) {
			delete(j.entries, key)
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Origin != out[b].Origin {
			return out[a].Origin < out[b].Origin
		}
		return out[a].Name < out[b].Name
	})
	return out
}

// Restore seeds the jar from a persisted snapshot, dropping expired cookies.
func (j *Jar) Restore(cookies []Cookie) {
	now := time.Now()
	for _, c := range cookies {
		if c.expired(now) {
			continue
		}
		u, err := url.Parse(c.Origin)
		if err != nil {
			continue
		}
		j.SetCookies(u, []*http.Cookie{{
			Name:     c.Name,
			Value:    c.Value,
			Domain:   c.Domain,
			Path:     c.Path,
			Expires:  c.Expires,
			Secure:   c.Secure,
			HttpOnly: c.HTTPOnly,
		}})
	}
}

// Reset drops every stored cookie.
func (j *Jar) Reset() error {
	inner, err := cookiejar.New(&cookiejar.Options{})
	if err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jar = inner
	j.entries = map[jarKey]Cookie{}
	return nil
}

func originOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}
