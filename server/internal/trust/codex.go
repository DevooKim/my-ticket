package trust

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"
)

// trustCodex adds `[projects."<root>"] trust_level = "trusted"` to codex's
// config.toml, as codex itself writes it when the dialog is accepted. A
// config.toml codex cannot read stops every codex session, so anything other
// than the plain table form codex writes is left alone.
func trustCodex(path, root string) Result {
	if path == "" {
		return failed(ReasonNoFile)
	}
	if strings.ContainsAny(root, "\"\\'") || strings.ContainsFunc(root, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return failed(ReasonPath)
	}
	return edit(path, func(old []byte) ([]byte, Result) {
		next, result := addCodexTrust(old, root)
		if result.Result != Registered {
			return nil, result
		}
		return next, result
	})
}

var (
	// A `[projects."…"]` or `[projects.'…']` header; a comment may follow.
	projectHeader = regexp.MustCompile(`^\[\s*projects\s*\.\s*(?:"([^"\\]*)"|'([^']*)')\s*\]\s*(?:#.*)?$`)
	trustLevel    = regexp.MustCompile(`^trust_level\s*=\s*(?:"([^"\\]*)"|'([^']*)')\s*(?:#.*)?$`)
	// Any other way of defining the projects table.
	otherProjects = regexp.MustCompile(`^\[\[?\s*["']?projects\b`)
	topProjects   = regexp.MustCompile(`^["']?projects["']?\s*[.=]`)
)

// addCodexTrust returns the new contents and Registered, or nil and the
// outcome when nothing is written.
func addCodexTrust(data []byte, root string) ([]byte, Result) {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, failed(ReasonShape)
	}
	lines := strings.SplitAfter(string(data), "\n")
	header, level, levelLine := -1, "", -1
	inTable, top := false, true
	var quote string
	for i, line := range lines {
		text := strings.TrimSpace(line)
		if quote != "" {
			if strings.Count(text, quote)%2 == 1 {
				quote = ""
			}
			continue
		}
		for _, q := range []string{`"""`, `'''`} {
			if strings.Count(text, q)%2 == 1 {
				quote = q
			}
		}
		if strings.HasPrefix(text, "[") {
			top, inTable = false, false
			match := projectHeader.FindStringSubmatch(text)
			switch {
			case match != nil:
				if match[1]+match[2] == root {
					if header >= 0 {
						return nil, failed(ReasonShape)
					}
					header, inTable = i, true
				}
			case otherProjects.MatchString(text):
				return nil, failed(ReasonShape)
			}
			continue
		}
		if top && topProjects.MatchString(text) {
			return nil, failed(ReasonShape)
		}
		if inTable && strings.HasPrefix(text, "trust_level") {
			match := trustLevel.FindStringSubmatch(text)
			if match == nil || levelLine >= 0 {
				return nil, failed(ReasonShape)
			}
			level, levelLine = match[1]+match[2], i
		}
	}
	if quote != "" {
		return nil, failed(ReasonShape)
	}
	switch {
	case level == "trusted":
		return nil, Result{Result: Trusted}
	case levelLine >= 0:
		// The person chose this; it is theirs to change.
		return nil, failed(ReasonDistrusted)
	}
	entry := `trust_level = "trusted"` + "\n"
	var b strings.Builder
	if header >= 0 {
		for i, line := range lines {
			b.WriteString(line)
			if i == header {
				if !strings.HasSuffix(line, "\n") {
					b.WriteString("\n")
				}
				b.WriteString(entry)
			}
		}
		return []byte(b.String()), Result{Result: Registered}
	}
	b.Write(data)
	if len(data) > 0 {
		if !bytes.HasSuffix(data, []byte("\n")) {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(`[projects."` + root + `"]` + "\n" + entry)
	return []byte(b.String()), Result{Result: Registered}
}
