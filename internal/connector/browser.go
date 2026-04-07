package connector

import (
	"context"
	"fmt"

	"github.com/playwright-community/playwright-go"
)

// BrowserConnector lets agents browse the web, extract content, and interact with pages.
type BrowserConnector struct{}

func NewBrowserConnector() *BrowserConnector { return &BrowserConnector{} }

func (c *BrowserConnector) ID() string { return "browser" }

func (c *BrowserConnector) Description() string {
	return "Browse a webpage and extract its text content. Use for reading websites, docs, or any URL."
}

func (c *BrowserConnector) InputSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"url":    map[string]interface{}{"type": "string", "description": "URL to visit"},
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"extract_text", "screenshot", "click", "fill_form"},
				"description": "Action to perform on the page",
				"default":     "extract_text",
			},
			"selector": map[string]interface{}{"type": "string", "description": "CSS selector for click/fill actions"},
			"value":    map[string]interface{}{"type": "string", "description": "Value to fill into form field"},
		},
		"required": []string{"url"},
	}
}

func (c *BrowserConnector) Execute(ctx context.Context, input map[string]interface{}) (string, error) {
	url, _ := input["url"].(string)
	action, _ := input["action"].(string)
	if action == "" {
		action = "extract_text"
	}

	// Install playwright browsers if needed
	if err := playwright.Install(&playwright.RunOptions{Verbose: false}); err != nil {
		return "", fmt.Errorf("install playwright: %w", err)
	}

	pw, err := playwright.Run()
	if err != nil {
		return "", fmt.Errorf("start playwright: %w", err)
	}
	defer pw.Stop()

	browser, err := pw.Chromium.Launch(playwright.BrowserTypeLaunchOptions{
		Headless: playwright.Bool(true),
	})
	if err != nil {
		return "", fmt.Errorf("launch browser: %w", err)
	}
	defer browser.Close()

	page, err := browser.NewPage()
	if err != nil {
		return "", fmt.Errorf("new page: %w", err)
	}

	if _, err := page.Goto(url, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateNetworkidle,
	}); err != nil {
		return "", fmt.Errorf("navigate to %s: %w", url, err)
	}

	switch action {
	case "extract_text":
		// Extract visible text from the page
		text, err := page.InnerText("body")
		if err != nil {
			return "", fmt.Errorf("extract text: %w", err)
		}
		// Truncate large pages
		if len(text) > 8000 {
			text = text[:8000] + "\n... [truncated]"
		}
		return fmt.Sprintf("Page: %s\n\nContent:\n%s", url, text), nil

	case "screenshot":
		path := fmt.Sprintf("/tmp/screenshot-%s.png", ctx.Value("run_id"))
		_, err := page.Screenshot(playwright.PageScreenshotOptions{Path: playwright.String(path)})
		if err != nil {
			return "", fmt.Errorf("screenshot: %w", err)
		}
		return fmt.Sprintf("Screenshot saved to %s", path), nil

	case "click":
		selector, _ := input["selector"].(string)
		if err := page.Click(selector); err != nil {
			return "", fmt.Errorf("click %s: %w", selector, err)
		}
		return fmt.Sprintf("Clicked element: %s", selector), nil

	case "fill_form":
		selector, _ := input["selector"].(string)
		value, _ := input["value"].(string)
		if err := page.Fill(selector, value); err != nil {
			return "", fmt.Errorf("fill %s: %w", selector, err)
		}
		return fmt.Sprintf("Filled %s with value", selector), nil

	default:
		return "", fmt.Errorf("unknown action: %s", action)
	}
}
