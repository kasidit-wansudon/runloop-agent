package connector

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"regexp"
	"strings"
)

// ReadPage returns the text of a web page. It does not run JavaScript.
type ReadPage struct{ client *http.Client }

// ID implements Connector.
func (c *ReadPage) ID() string { return "read_page" }

// Description implements Connector.
func (c *ReadPage) Description() string {
	return "Fetch a public web page and return its text without markup. JavaScript is not executed."
}

// InputSchema implements Connector.
func (c *ReadPage) InputSchema() map[string]any {
	return object([]string{"url"}, map[string]any{"url": property("string", "Address of the page")})
}

// SideEffect implements Connector.
func (c *ReadPage) SideEffect(map[string]any) bool { return false }

// Ready implements Connector.
func (c *ReadPage) Ready() error { return nil }

// Execute implements Connector.
func (c *ReadPage) Execute(ctx context.Context, input map[string]any) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, text(input, "url"), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "runloop-agent")
	req.Header.Set("Accept", "text/html, text/plain")
	resp, body, err := send(c.client, req)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("the page answered with status %d", resp.StatusCode)
	}
	kind := resp.Header.Get("Content-Type")
	switch {
	case strings.Contains(kind, "html"):
		return pageText(body), nil
	case strings.HasPrefix(kind, "text/"), strings.Contains(kind, "json"), strings.Contains(kind, "xml"):
		return body, nil
	default:
		return "", fmt.Errorf("the address returns %q, not a page with text", kind)
	}
}

var (
	spaces     = regexp.MustCompile(`[ \t\r\f\x{00a0}]+`)
	blankLines = regexp.MustCompile(`\n\s*\n+`)
)

// pageText removes markup. Block elements become line breaks.
func pageText(src string) string {
	var out strings.Builder
	for {
		open := strings.IndexByte(src, '<')
		if open < 0 || open == len(src)-1 {
			out.WriteString(src)
			break
		}
		out.WriteString(src[:open])
		src = src[open:]
		if strings.HasPrefix(src, "<!--") {
			src = after(src, "-->")
			continue
		}
		if !strings.ContainsRune("/!?", rune(src[1])) && !isLetter(src[1]) {
			out.WriteByte('<') // a plain "less than"
			src = src[1:]
			continue
		}
		name, end := tag(src)
		src = src[end:]
		switch name {
		case "script", "style", "noscript", "template", "svg", "head":
			src = skipElement(src, name, &out)
		case "a", "abbr", "b", "code", "em", "i", "small", "span", "strong", "sub", "sup", "u":
		case "td", "th":
			out.WriteByte(' ')
		default:
			out.WriteByte('\n')
		}
	}
	text := spaces.ReplaceAllString(html.UnescapeString(out.String()), " ")
	return strings.TrimSpace(blankLines.ReplaceAllString(text, "\n"))
}

// skipElement drops everything up to the end tag. The title is worth keeping.
func skipElement(src, name string, out *strings.Builder) string {
	end, from := -1, 0
	for {
		i := indexFold(src[from:], "</"+name)
		if i < 0 {
			break
		}
		// "</header>" does not end a "<head>".
		next := from + i + len(name) + 2
		if next == len(src) || !isLetter(src[next]) {
			end = from + i
			break
		}
		from = next
	}
	inner, rest := src, ""
	if end >= 0 {
		inner, rest = src[:end], after(src[end:], ">")
	}
	if name == "head" {
		if start := indexFold(inner, "<title"); start >= 0 {
			title := after(inner[start:], ">")
			if stop := indexFold(title, "</title"); stop >= 0 {
				out.WriteString(title[:stop] + "\n")
			}
		}
	}
	return rest
}

// tag returns the lower case name of the tag at the start of src and the
// position behind it.
func tag(src string) (string, int) {
	i := 1
	if src[i] == '/' {
		i++
	}
	start := i
	for i < len(src) && (isLetter(src[i]) || src[i] >= '0' && src[i] <= '9') {
		i++
	}
	name := strings.ToLower(src[start:i])
	if src[1] == '/' {
		switch name {
		case "script", "style", "noscript", "template", "svg", "head":
			name = "" // an end tag without a start has nothing to skip
		}
	}
	quote := byte(0)
	for ; i < len(src); i++ {
		switch c := src[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return name, i + 1
		}
	}
	return name, len(src)
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func after(s, mark string) string {
	if i := strings.Index(s, mark); i >= 0 {
		return s[i+len(mark):]
	}
	return ""
}

func indexFold(s, mark string) int {
	for i := 0; i+len(mark) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(mark)], mark) {
			return i
		}
	}
	return -1
}
