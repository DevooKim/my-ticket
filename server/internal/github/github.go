// Package github talks to GitHub through the runner machine's `gh` (SPEC §8.8).
// Nothing here holds a token: gh keeps its own login, and the server never
// sees one.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"my-ticket/server/internal/ade"
)

// Failure reasons end up in the inbox, so they follow the UI language and
// say how to fix the problem.
var (
	ErrNotInstalled = errors.New("gh 없음: 러너 기기에 gh를 설치하세요 (brew install gh)")
	ErrNotLoggedIn  = errors.New("gh 로그인 필요: 러너 기기에서 gh auth login을 실행하세요")
)

// Host is the only GitHub host the runner opens pull requests on.
const Host = "github.com"

// Exec runs gh with args in dir, feeding stdin, and returns its standard
// output. Tests replace it with a fake.
type Exec func(ctx context.Context, dir, stdin string, args ...string) (string, error)

// Client calls gh. The zero value runs the real gh from PATH. Env is the
// runner's [env], which can point gh at another account (GH_CONFIG_DIR).
type Client struct {
	Exec Exec
	Env  ade.Env
}

// PR is a pull request as the runner reports it.
type PR struct {
	Number int
	URL    string
	State  string
}

func (c *Client) run(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	if c.Exec != nil {
		return c.Exec(ctx, dir, stdin, args...)
	}
	return execGH(ctx, c.Env, dir, stdin, args...)
}

// commandTimeout bounds one gh call; a hung network must not hold a run.
const commandTimeout = 2 * time.Minute

func execGH(ctx context.Context, env ade.Env, dir, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	// gh must never wait for a person, and its update check adds noise.
	cmd.Env = append(env.Environ(os.Environ()), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	cmd.Stdin = strings.NewReader(stdin)
	var out, errout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errout
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", err
		}
		return "", &ExecError{Cmd: args[0], Stderr: strings.TrimSpace(errout.String()), Err: err}
	}
	return out.String(), nil
}

// ExecError is a gh call that failed. Stderr keeps everything gh said, which
// carries GitHub's reason (a merge conflict, a rate limit).
type ExecError struct {
	Cmd    string
	Stderr string
	Err    error
}

func (e *ExecError) Error() string {
	if msg := lastLine(e.Stderr); msg != "" {
		return fmt.Sprintf("gh %s: %s: %v", e.Cmd, msg, e.Err)
	}
	return fmt.Sprintf("gh %s: %v", e.Cmd, e.Err)
}

func (e *ExecError) Unwrap() error { return e.Err }

// Reason is what GitHub said, on one line: the first line of gh's message
// without its leading mark.
func (e *ExecError) Reason() string {
	for line := range strings.SplitSeq(e.Stderr, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "X!")); line != "" {
			return line
		}
	}
	return ""
}

// RateLimited reports whether err is GitHub refusing calls for a while.
func RateLimited(err error) bool {
	text := strings.ToLower(err.Error())
	if e, ok := errors.AsType[*ExecError](err); ok {
		text += strings.ToLower(e.Stderr)
	}
	return strings.Contains(text, "rate limit") || strings.Contains(text, "abuse detection")
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Check says whether gh is installed and logged in to GitHub. Only the exit
// code counts: gh's output may name the account or a token source.
func (c *Client) Check(ctx context.Context) error {
	if _, err := c.run(ctx, "", "", "auth", "status", "--hostname", Host); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return ErrNotInstalled
		}
		return ErrNotLoggedIn
	}
	return nil
}

// Find returns the open pull request from branch of repo itself into base,
// or nil. A fork's pull request may use the same branch name; it is not ours.
func (c *Client) Find(ctx context.Context, repo, branch, base string) (*PR, error) {
	out, err := c.run(ctx, "", "", "pr", "list", "--repo", repo, "--head", branch, "--state", "open",
		"--json", "number,url,state,isCrossRepository,baseRefName", "--limit", "20")
	if err != nil {
		return nil, fmt.Errorf("PR 찾기 실패: %w", err)
	}
	var list []struct {
		Number      int    `json:"number"`
		URL         string `json:"url"`
		State       string `json:"state"`
		CrossRepo   bool   `json:"isCrossRepository"`
		BaseRefName string `json:"baseRefName"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return nil, fmt.Errorf("PR 목록 읽기 실패: %w", err)
	}
	for _, item := range list {
		if item.CrossRepo || item.BaseRefName != base {
			continue
		}
		pr := &PR{Number: item.Number, URL: item.URL, State: strings.ToLower(item.State)}
		if !ValidURL(pr.URL, repo, pr.Number) {
			return nil, fmt.Errorf("PR 주소가 올바르지 않음: %s", pr.URL)
		}
		return pr, nil
	}
	return nil, nil
}

// Checks of a pull request as the runner reports them. Empty means not known
// yet; None means the pull request has no checks at all.
const (
	ChecksNone    = "none"
	ChecksPending = "pending"
	ChecksPassing = "passing"
	ChecksFailing = "failing"
)

// Status is where a pull request stands on GitHub.
type Status struct {
	State  string
	Checks string
}

// View reads the state and the checks of one pull request.
func (c *Client) View(ctx context.Context, repo string, number int) (*Status, error) {
	out, err := c.run(ctx, "", "", "pr", "view", strconv.Itoa(number), "--repo", repo, "--json", "state,statusCheckRollup")
	if err != nil {
		return nil, fmt.Errorf("PR 읽기 실패: %w", err)
	}
	var view struct {
		State  string  `json:"state"`
		Rollup []Check `json:"statusCheckRollup"`
	}
	if err := json.Unmarshal([]byte(out), &view); err != nil {
		return nil, fmt.Errorf("PR 상태 읽기 실패: %w", err)
	}
	state := strings.ToLower(view.State)
	if state != "open" && state != "merged" && state != "closed" {
		return nil, fmt.Errorf("PR 상태를 알 수 없음: %q", view.State)
	}
	return &Status{State: state, Checks: Summarize(view.Rollup)}, nil
}

// Check is one entry of GitHub's status check rollup: a check run (status and
// conclusion) or a commit status (state).
type Check struct {
	Name         string `json:"name"`
	WorkflowName string `json:"workflowName"`
	Context      string `json:"context"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	State        string `json:"state"`
	StartedAt    string `json:"startedAt"`
}

// latest keeps one entry per check, the newest one. GitHub lists every run of
// a check on the head commit, so an old failure would outlive the re-run that
// fixed it. A run that has not started has no start time and counts as newest.
func latest(rollup []Check) []Check {
	rank := func(c Check) string {
		if c.StartedAt == "" || strings.HasPrefix(c.StartedAt, "0001-") {
			return "9999"
		}
		return c.StartedAt
	}
	index := map[string]int{}
	var out []Check
	for _, c := range rollup {
		key := c.WorkflowName + "\x00" + c.Name + "\x00" + c.Context
		if i, seen := index[key]; seen {
			if rank(c) >= rank(out[i]) {
				out[i] = c
			}
			continue
		}
		index[key] = len(out)
		out = append(out, c)
	}
	return out
}

// Summarize folds the rollup into one word. A failure wins over unfinished
// checks, so a red pull request shows at once.
func Summarize(rollup []Check) string {
	if len(rollup) == 0 {
		return ChecksNone
	}
	pending := false
	for _, c := range latest(rollup) {
		result := c.Conclusion
		if result == "" {
			result = c.State
		}
		switch strings.ToUpper(result) {
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "STALE":
			return ChecksFailing
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		default:
			// No conclusion yet (queued, in progress), or a status that is pending or expected.
			pending = true
		}
	}
	if pending {
		return ChecksPending
	}
	return ChecksPassing
}

// Merge merges the pull request the way the project asks (merge commit or
// squash). With head set, GitHub refuses when the pull request's head moved
// on from that commit. The branch on GitHub is left alone. A refusal carries
// GitHub's reason.
func (c *Client) Merge(ctx context.Context, repo string, number int, method, head string) error {
	flag := "--merge"
	if method == "squash" {
		flag = "--squash"
	}
	args := []string{"pr", "merge", strconv.Itoa(number), "--repo", repo, flag}
	if head != "" {
		args = append(args, "--match-head-commit", head)
	}
	if _, err := c.run(ctx, "", "", args...); err != nil {
		if e, ok := errors.AsType[*ExecError](err); ok && e.Reason() != "" {
			return fmt.Errorf("PR 머지 실패: %s", e.Reason())
		}
		return fmt.Errorf("PR 머지 실패: %w", err)
	}
	return nil
}

var pullPath = regexp.MustCompile(`^https://` + regexp.QuoteMeta(Host) + `/([^/]+/[^/]+)/pull/([1-9][0-9]*)$`)

// Create opens a pull request. The body goes through stdin, so no argument
// can be taken for a flag and a long summary has no length limit.
func (c *Client) Create(ctx context.Context, repo, branch, base, title, body string) (*PR, error) {
	out, err := c.run(ctx, "", body, "pr", "create", "--repo", repo, "--head", branch, "--base", base,
		"--title", title, "--body-file", "-")
	if err != nil {
		return nil, fmt.Errorf("PR 열기 실패: %w", err)
	}
	// gh prints the new pull request's address as its last line.
	url := lastLine(out)
	m := pullPath.FindStringSubmatch(url)
	if m == nil || !strings.EqualFold(m[1], repo) {
		return nil, fmt.Errorf("PR 주소를 읽지 못함: %s", url)
	}
	number, _ := strconv.Atoi(m[2])
	return &PR{Number: number, URL: url, State: "open"}, nil
}

// PullRepo reads `owner/name` and the number out of a pull request address.
func PullRepo(url string) (string, int, bool) {
	m := pullPath.FindStringSubmatch(url)
	if m == nil || !ValidRepo(m[1]) {
		return "", 0, false
	}
	number, err := strconv.Atoi(m[2])
	return m[1], number, err == nil
}

// ValidURL reports whether url is the address of pull request number in repo.
// The web renders it as a link, so nothing else is stored.
func ValidURL(url, repo string, number int) bool {
	m := pullPath.FindStringSubmatch(url)
	return m != nil && strings.EqualFold(m[1], repo) && m[2] == strconv.Itoa(number)
}

var (
	repoName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9_.-]+$`)
	remoteURL = regexp.MustCompile(`^(?:https?://(?:[^@/]+@)?` + regexp.QuoteMeta(Host) + `/|ssh://git@` + regexp.QuoteMeta(Host) + `(?::[0-9]+)?/|git@` + regexp.QuoteMeta(Host) + `:)([^/]+/[^/]+?)(?:\.git)?/?$`)
)

// ValidRepo reports whether s has the `owner/name` shape of a GitHub repository.
func ValidRepo(s string) bool { return repoName.MatchString(s) && !strings.HasSuffix(s, ".git") }

// ParseRemote reads `owner/name` out of a git remote address, or returns ""
// for anything that is not a GitHub address.
func ParseRemote(remote string) string {
	m := remoteURL.FindStringSubmatch(strings.TrimSpace(remote))
	if m == nil || !ValidRepo(m[1]) {
		return ""
	}
	return m[1]
}

// Title is the pull request title: the issue key and title on one line.
func Title(key, title string) string {
	line := strings.Join(strings.Fields(key+" "+title), " ")
	if r := []rune(line); len(r) > 200 {
		line = string(r[:200])
	}
	return line
}
