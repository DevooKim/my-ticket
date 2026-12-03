package trust

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// claudeLockWait is how long a busy ~/.claude.json lock is waited for.
// Claude Code holds it only while it writes the file.
const claudeLockWait = 5 * time.Second

// claudeProject is the entry Claude Code writes when a person accepts the
// dialog for a folder it has no entry for: its defaults with the dialog accepted.
type claudeProject struct {
	AllowedTools                            []string       `json:"allowedTools"`
	MCPContextURIs                          []string       `json:"mcpContextUris"`
	MCPServers                              map[string]any `json:"mcpServers"`
	EnabledMcpjsonServers                   []string       `json:"enabledMcpjsonServers"`
	DisabledMcpjsonServers                  []string       `json:"disabledMcpjsonServers"`
	HasTrustDialogAccepted                  bool           `json:"hasTrustDialogAccepted"`
	HasClaudeMdExternalIncludesApproved     bool           `json:"hasClaudeMdExternalIncludesApproved"`
	HasClaudeMdExternalIncludesWarningShown bool           `json:"hasClaudeMdExternalIncludesWarningShown"`
}

const trustKey = "hasTrustDialogAccepted"

// trustClaude sets projects[root].hasTrustDialogAccepted in Claude Code's
// settings file. Claude Code rewrites that file often, from every session; it
// takes `<file>.lock` (a directory) and re-reads the file before each write,
// so holding the same lock keeps the entry from being lost.
func trustClaude(path, root string, wait time.Duration) Result {
	if path == "" {
		return failed(ReasonNoFile)
	}
	unlock, err := lock(path+".lock", wait)
	if err != nil {
		return failed(ReasonLocked)
	}
	defer unlock()
	return edit(path, func(old []byte) ([]byte, Result) {
		next, already, err := addClaudeTrust(old, root)
		switch {
		case err != nil:
			return nil, failed(ReasonShape)
		case already:
			return nil, Result{Result: Trusted}
		}
		return next, Result{Result: Registered}
	})
}

var errShape = errors.New("settings file is not shaped as expected")

// span is where a value sits in the file.
type span struct{ start, end int }

// addClaudeTrust returns data with root's entry trusted, changing nothing
// else. already is true when the entry is trusted. It refuses data that is
// not the JSON object Claude Code writes.
func addClaudeTrust(data []byte, root string) (next []byte, already bool, err error) {
	if !json.Valid(data) {
		return nil, false, errShape
	}
	top, err := objectSpans(data, span{0, len(data)})
	if err != nil {
		return nil, false, err
	}
	projects, ok := top["projects"]
	if !ok {
		return nil, false, errShape
	}
	entries, err := objectSpans(data, projects)
	if err != nil {
		return nil, false, err
	}
	var insert span
	var text []byte
	if entry, ok := entries[root]; ok {
		fields, err := objectSpans(data, entry)
		if err != nil {
			return nil, false, err
		}
		if value, ok := fields[trustKey]; ok {
			switch string(data[value.start:value.end]) {
			case "true":
				return nil, true, nil
			case "false":
				insert, text = value, []byte("true")
			default:
				return nil, false, errShape
			}
		} else {
			// Right after the entry's opening brace.
			at := bytes.IndexByte(data[entry.start:entry.end], '{') + entry.start + 1
			insert, text = span{at, at}, []byte(`"`+trustKey+`": true`)
			if len(fields) > 0 {
				text = append(text, ',')
			}
		}
	} else {
		value, err := encode(claudeProject{
			AllowedTools: []string{}, MCPContextURIs: []string{}, MCPServers: map[string]any{},
			EnabledMcpjsonServers: []string{}, DisabledMcpjsonServers: []string{}, HasTrustDialogAccepted: true,
		}, "    ")
		if err != nil {
			return nil, false, err
		}
		key, err := encode(root, "")
		if err != nil {
			return nil, false, err
		}
		at := bytes.IndexByte(data[projects.start:projects.end], '{') + projects.start + 1
		insert, text = span{at, at}, append(append(append([]byte("\n    "), key...), ": "...), value...)
		if len(entries) > 0 {
			text = append(text, ',')
		} else {
			text = append(text, "\n  "...)
		}
	}
	next = append(append(append([]byte{}, data[:insert.start]...), text...), data[insert.end:]...)
	if err := checkClaudeEdit(data, next, root); err != nil {
		return nil, false, err
	}
	return next, false, nil
}

func encode(value any, prefix string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent(prefix, "  ")
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// objectSpans lists where each member value of the object at s sits. A
// value that is not an object, or a repeated key, is refused: a JSON reader
// keeps the last of repeated keys, so editing the first would do nothing.
func objectSpans(data []byte, s span) (map[string]span, error) {
	dec := json.NewDecoder(bytes.NewReader(data[s.start:s.end]))
	dec.UseNumber()
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errShape
	}
	out := map[string]span{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errShape
		}
		key, ok := tok.(string)
		if _, seen := out[key]; !ok || seen {
			return nil, errShape
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, errShape
		}
		end := int(dec.InputOffset())
		out[key] = span{s.start + end - len(raw), s.start + end}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errShape
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errShape
	}
	return out, nil
}

// checkClaudeEdit confirms that next differs from old only in root's entry,
// and that the entry is now trusted with its other fields as they were.
func checkClaudeEdit(old, next []byte, root string) error {
	var before, after map[string]json.RawMessage
	if json.Unmarshal(old, &before) != nil || json.Unmarshal(next, &after) != nil || len(before) != len(after) {
		return errShape
	}
	for key, value := range before {
		if key != "projects" && !bytes.Equal(value, after[key]) {
			return errShape
		}
	}
	var was, now map[string]json.RawMessage
	if json.Unmarshal(before["projects"], &was) != nil || json.Unmarshal(after["projects"], &now) != nil {
		return errShape
	}
	for key, value := range was {
		if key != root && !bytes.Equal(value, now[key]) {
			return errShape
		}
	}
	added := 1
	if _, ok := was[root]; ok {
		added = 0
	}
	if len(now) != len(was)+added {
		return errShape
	}
	var entryWas, entryNow map[string]any
	if raw, ok := was[root]; ok && json.Unmarshal(raw, &entryWas) != nil {
		return errShape
	}
	if json.Unmarshal(now[root], &entryNow) != nil || entryNow[trustKey] != true {
		return errShape
	}
	for key, value := range entryWas {
		if key != trustKey && !equalJSON(value, entryNow[key]) {
			return errShape
		}
	}
	return nil
}

func equalJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}
