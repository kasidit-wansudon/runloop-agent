package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// GitHub reads issues, pull requests and code, and can open issues and write
// comments. Public repositories can be read without a token.
type GitHub struct {
	token  string
	base   string
	client *http.Client
}

// NewGitHub returns the tool. The token may be empty.
func NewGitHub(token string) *GitHub {
	return &GitHub{token: token, base: "https://api.github.com", client: &http.Client{}}
}

// ID implements Connector.
func (c *GitHub) ID() string { return "github" }

// Description implements Connector.
func (c *GitHub) Description() string {
	return "Work with a GitHub repository: read it, list and read issues and pull requests, search code, open an issue, comment."
}

// InputSchema implements Connector.
func (c *GitHub) InputSchema() map[string]any {
	return object([]string{"action", "owner", "repo"}, map[string]any{
		"action": map[string]any{
			"type": "string",
			"enum": []string{"get_repo", "list_issues", "get_issue", "list_prs", "get_pr", "search_code", "create_issue", "comment"},
		},
		"owner":  property("string", "Owner of the repository"),
		"repo":   property("string", "Name of the repository"),
		"number": property("integer", "Issue or pull request, for get_issue, get_pr and comment"),
		"query":  property("string", "Words to find, for search_code"),
		"title":  property("string", "Title, for create_issue"),
		"body":   property("string", "Text, for create_issue and comment"),
	})
}

// SideEffect implements Connector.
func (c *GitHub) SideEffect(input map[string]any) bool {
	a := text(input, "action")
	return a == "create_issue" || a == "comment"
}

// Ready implements Connector.
func (c *GitHub) Ready() error { return nil }

const (
	maxItems   = 50  // issues or pull requests that a list shows
	githubPage = 100 // the most that GitHub sends at once
	maxPages   = 5   // without a token GitHub answers 60 requests in an hour
)

var githubName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

type githubItem struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	User        githubUser      `json:"user"`
	Labels      []githubLabel   `json:"labels"`
	Comments    int             `json:"comments"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
	HTMLURL     string          `json:"html_url"`
	Body        string          `json:"body"`
	Draft       bool            `json:"draft"`
	Files       int             `json:"changed_files"`
	Additions   int             `json:"additions"`
	Deletions   int             `json:"deletions"`
	PullRequest json.RawMessage `json:"pull_request"`
}

type githubUser struct {
	Login string `json:"login"`
}

type githubLabel struct {
	Name string `json:"name"`
}

func (i githubItem) line() string {
	labels := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		labels = append(labels, l.Name)
	}
	return fmt.Sprintf("#%d %s [%s] by %s, updated %s, %d comments", i.Number, i.Title, strings.Join(labels, ", "), i.User.Login, i.UpdatedAt, i.Comments)
}

// Execute implements Connector. It returns short text instead of the raw
// answer, which is mostly links that cost tokens.
func (c *GitHub) Execute(ctx context.Context, input map[string]any) (string, error) {
	owner, repo := text(input, "owner"), text(input, "repo")
	for _, name := range []string{owner, repo} {
		if !githubName.MatchString(name) || strings.Trim(name, ".") == "" {
			return "", fmt.Errorf("%q is not a valid owner or repository", name)
		}
	}
	number, _ := input["number"].(float64)
	action := text(input, "action")
	if number < 1 && (action == "get_issue" || action == "get_pr" || action == "comment") {
		return "", fmt.Errorf("%q needs a number", action)
	}
	path := "/repos/" + owner + "/" + repo

	switch action {
	case "get_repo":
		var r struct {
			FullName    string `json:"full_name"`
			Description string `json:"description"`
			Language    string `json:"language"`
			Branch      string `json:"default_branch"`
			Stars       int    `json:"stargazers_count"`
			OpenIssues  int    `json:"open_issues_count"`
			PushedAt    string `json:"pushed_at"`
		}
		if err := c.call(ctx, http.MethodGet, path, nil, &r); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: %s\nlanguage %s, branch %s, %d stars, %d open issues and pull requests, last push %s",
			r.FullName, r.Description, r.Language, r.Branch, r.Stars, r.OpenIssues, r.PushedAt), nil

	case "list_issues", "list_prs":
		kind := "/issues"
		if action == "list_prs" {
			kind = "/pulls"
		}
		var lines []string
		for page := 1; ; page++ {
			var items []githubItem
			if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%s%s?state=open&per_page=%d&page=%d", path, kind, githubPage, page), nil, &items); err != nil {
				return "", err
			}
			for _, i := range items {
				// GitHub also lists pull requests as issues.
				if action == "list_issues" && len(i.PullRequest) > 0 {
					continue
				}
				if len(lines) == maxItems {
					return strings.Join(lines, "\n") + fmt.Sprintf("\n... only the newest %d are listed", maxItems), nil
				}
				lines = append(lines, i.line())
			}
			if len(items) < githubPage { // the last page
				break
			}
			if page == maxPages {
				lines = append(lines, fmt.Sprintf("... only the newest %d issues and pull requests were searched, there can be older ones", maxPages*githubPage))
				break
			}
		}
		if len(lines) == 0 {
			return "Nothing is open.", nil
		}
		return strings.Join(lines, "\n"), nil

	case "get_issue":
		var i githubItem
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%s/issues/%d", path, int(number)), nil, &i); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s\nstate %s, opened %s\n\n%s", i.line(), i.State, i.CreatedAt, i.Body), nil

	case "get_pr":
		var i githubItem
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("%s/pulls/%d", path, int(number)), nil, &i); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s\nstate %s, draft %t, %d files, +%d -%d\n\n%s", i.line(), i.State, i.Draft, i.Files, i.Additions, i.Deletions, i.Body), nil

	case "search_code":
		query := text(input, "query")
		if query == "" {
			return "", errors.New("search_code needs a query")
		}
		var r struct {
			Total int `json:"total_count"`
			Items []struct {
				Path string `json:"path"`
			} `json:"items"`
		}
		q := url.QueryEscape(fmt.Sprintf("%s repo:%s/%s", query, owner, repo))
		if err := c.call(ctx, http.MethodGet, "/search/code?per_page=30&q="+q, nil, &r); err != nil {
			return "", err
		}
		out := fmt.Sprintf("%d results", r.Total)
		for _, i := range r.Items {
			out += "\n" + i.Path
		}
		return out, nil

	case "create_issue", "comment":
		payload := map[string]string{"body": text(input, "body")}
		target := path + "/issues"
		if action == "create_issue" {
			if payload["title"] = text(input, "title"); payload["title"] == "" {
				return "", errors.New("create_issue needs a title")
			}
		} else {
			if payload["body"] == "" {
				return "", errors.New("comment needs a body")
			}
			target = fmt.Sprintf("%s/issues/%d/comments", path, int(number))
		}
		if c.token == "" {
			return "", errors.New("GITHUB_TOKEN is not set, only reading is possible")
		}
		var i githubItem
		if err := c.call(ctx, http.MethodPost, target, payload, &i); err != nil {
			return "", err
		}
		return "Created " + i.HTMLURL, nil
	}
	return "", fmt.Errorf("unknown action %q", action)
}

func (c *GitHub) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		var problem struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&problem)
		return fmt.Errorf("GitHub answered with status %d: %s", resp.StatusCode, problem.Message)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8*maxBody)).Decode(out)
}
