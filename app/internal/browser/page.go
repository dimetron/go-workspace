package browser

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// Page is the state of a tab.
type Page struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Loading bool   `json:"loading"`
	Back    bool   `json:"back"`
	Forward bool   `json:"forward"`
	Error   string `json:"error,omitempty"`
	File    string `json:"file,omitempty"` // instead of the URL
}

var errNoTab = errors.New("this tab is closed")

// webAddress turns what a person types into a URL.
func webAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		host, _, _ := strings.Cut(s, "/")
		if h, _, ok := strings.Cut(host, ":"); ok {
			host = h
		}
		scheme := "https://"
		if _, err := netip.ParseAddr(host); err == nil || !strings.Contains(host, ".") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
			scheme = "http://" // routers and test servers
		}
		s = scheme + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("enter a web address, such as example.com")
	}
	return u.String(), nil
}
