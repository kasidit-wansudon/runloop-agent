package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
)

// GitHubConnector lets agents interact with GitHub — read issues, PRs, repos, and code.
type GitHubConnector struct {
	token  string
	client *http.Client
}

func NewGitHubConnector() *GitHubConnector {
	return &GitHubConnector{
		token:  os.Getenv("GITHUB_TOKEN"),
		client: &http.Client{},
	}
}

func (c *GitHubConnector) ID() string { return "github" }

func (c *GitHubConnector) Description() string {
	return "Interact with GitHub: list issues, read PRs, search code, post comments."
}

func (c *GitHubConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action": map[string]interface{}{
				"type": "string",
				"enum": []string{"list_issues", "get_issue", "create_issue", "list_prs", "get_repo", "search_code"},
			},
			"owner":  map[string]interface{}{"type": "string"},
			"repo":   map[string]interface{}{"type": "string"},
			"number": map[string]interface{}{"type": "integer", "description": "Issue or PR number"},
			"query":  map[string]interface{}{"type": "string", "description": "Search query for search_code action"},
			"title":  map[string]interface{}{"type": "string"},
			"body":   map[string]interface{}{"type": "string"},
		},
		"required": []string{"action", "owner", "repo"},
	}
}

func (c *GitHubConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	action, _ := input["action"].(string)
	owner, _ := input["owner"].(string)
	repo, _ := input["repo"].(string)

	switch action {
	case "list_issues":
		return c.apiGet(ctx, fmt.Sprintf("/repos/%s/%s/issues?state=open&per_page=20", owner, repo))
	case "get_issue":
		num := int(input["number"].(float64))
		return c.apiGet(ctx, fmt.Sprintf("/repos/%s/%s/issues/%d", owner, repo, num))
	case "list_prs":
		return c.apiGet(ctx, fmt.Sprintf("/repos/%s/%s/pulls?state=open&per_page=20", owner, repo))
	case "get_repo":
		return c.apiGet(ctx, fmt.Sprintf("/repos/%s/%s", owner, repo))
	case "search_code":
		query, _ := input["query"].(string)
		return c.apiGet(ctx, fmt.Sprintf("/search/code?q=%s+repo:%s/%s", query, owner, repo))
	case "create_issue":
		// POST to create issue
		title, _ := input["title"].(string)
		body, _ := input["body"].(string)
		payload, _ := json.Marshal(map[string]string{"title": title, "body": body})
		return c.apiPost(ctx, fmt.Sprintf("/repos/%s/%s/issues", owner, repo), payload)
	default:
		return "", fmt.Errorf("unknown action: %s", action)
	}
}

func (c *GitHubConnector) apiGet(ctx context.Context, path string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com"+path, nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return string(data), nil
}

func (c *GitHubConnector) apiPost(ctx context.Context, path string, body []byte) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://api.github.com"+path, io.NopCloser(jsonReader(body)))
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, _ := io.ReadAll(resp.Body)
	return string(data), nil
}

// jsonReader wraps []byte for io.Reader interface
type jsonReaderType struct{ *io.SectionReader }

func jsonReader(b []byte) io.Reader {
	return io.NewSectionReader(nopReaderAt(b), 0, int64(len(b)))
}

type nopReaderAt []byte

func (r nopReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n := copy(p, r[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
