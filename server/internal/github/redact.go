package github

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The pull request lives on a public host, so what a bot wrote in its summary
// must not carry the server's address or a path on the runner's machine.
var (
	homePath  = regexp.MustCompile(`(?:/Users|/home)/[^\s"'<>)\]]+`)
	tailnet   = regexp.MustCompile(`(?:https?://)?[A-Za-z0-9.-]+\.ts\.net(?::[0-9]+)?[^\s"'<>)\]]*`)
	ipAddress = regexp.MustCompile(`(?:https?://)?\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b(?::[0-9]+)?[^\s"'<>)\]]*`)
	// Only Tailscale's IPv6 range: a general pattern would eat `a::b` in code.
	tailnetIPv6 = regexp.MustCompile(`(?i)(?:https?://)?\[?\bfd7a:115c:a1e0:[0-9a-f:]*\]?(?::[0-9]+)?[^\s"'<>)\]]*`)
	githubToken = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})\b`)
	hiddenText  = "…"
)

// Hidden lists values to keep out of PR text: the server address and the
// paths the runner works in. Empty values are skipped.
func Hidden(server string, paths ...string) []string {
	hide := slices.Clone(paths)
	if server = strings.TrimRight(strings.TrimSpace(server), "/"); server != "" {
		hide = append(hide, server)
		if u, err := url.Parse(server); err == nil && u.Host != "" {
			hide = append(hide, u.Host)
		}
	}
	return hide
}

// Redact replaces anything shaped like a home directory path, a tailnet name,
// an IP address or a GitHub token, and then every hidden value, with an
// ellipsis. The shapes
// go first so a home path goes whole, not just its prefix.
func Redact(text string, hide []string) string {
	for _, re := range []*regexp.Regexp{tailnet, tailnetIPv6, ipAddress, homePath, githubToken} {
		text = re.ReplaceAllString(text, hiddenText)
	}
	hide = slices.DeleteFunc(slices.Clone(hide), func(s string) bool { return len(strings.TrimSpace(s)) < 3 })
	// Longest first, so a path is not left half replaced by its parent.
	slices.SortFunc(hide, func(a, b string) int { return len(b) - len(a) })
	for _, value := range hide {
		text = strings.ReplaceAll(text, value, hiddenText)
	}
	return text
}
