package api

import (
	"html"
	"strings"
)

// resultStyle is the one inline style of a rendered markdown result.
const resultStyle = "body{font:16px/1.5 system-ui,sans-serif;max-width:48rem;margin:2rem auto;padding:0 1rem}" +
	"pre{background:#f4f4f4;padding:.75rem;overflow:auto}code{font-family:monospace}"

// markdownPage renders the markdown source of a result file to a self-contained html page. It knows headings,
// fenced code, bullet lists and paragraphs; every text is escaped, so the source can inject no markup.
func markdownPage(title, src string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>" + html.EscapeString(title) +
		"</title><style>" + resultStyle + "</style></head><body>\n")
	var para []string
	list, code := false, false
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + html.EscapeString(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	closeList := func() {
		if list {
			b.WriteString("</ul>\n")
			list = false
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case code && strings.HasPrefix(trim, "```"):
			b.WriteString("</code></pre>\n")
			code = false
		case code:
			b.WriteString(html.EscapeString(line) + "\n")
		case strings.HasPrefix(trim, "```"):
			flush()
			closeList()
			b.WriteString("<pre><code>")
			code = true
		case trim == "":
			flush()
			closeList()
		case heading(trim) > 0:
			flush()
			closeList()
			n := heading(trim)
			tag := "h" + string(rune('0'+n))
			b.WriteString("<" + tag + ">" + html.EscapeString(strings.TrimSpace(trim[n:])) + "</" + tag + ">\n")
		case strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* "):
			flush()
			if !list {
				b.WriteString("<ul>\n")
				list = true
			}
			b.WriteString("<li>" + html.EscapeString(strings.TrimSpace(trim[2:])) + "</li>\n")
		default:
			closeList()
			para = append(para, trim)
		}
	}
	flush()
	closeList()
	if code {
		b.WriteString("</code></pre>\n")
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// heading returns the level 1..6 of an atx heading line, 0 for any other line.
func heading(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || line[n] != ' ' {
		return 0
	}
	return n
}
