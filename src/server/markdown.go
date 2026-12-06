package server

import (
	"bytes"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
)

var htmlHeadingTag = regexp.MustCompile(`(?i)(</?)h([1-6])(\b[^>]*)>`)

func relevelHTMLHeadings(content string) string {
	matches := htmlHeadingTag.FindAllStringSubmatchIndex(content, -1)
	levels := make([]int, 0, len(matches)/2)
	shallowest := 7
	for _, match := range matches {
		if content[match[2]:match[3]] == "</" {
			continue
		}
		level := int(content[match[4]] - '0')
		levels = append(levels, level)
		if level < shallowest {
			shallowest = level
		}
	}
	if len(levels) == 0 {
		return content
	}
	openingLevels := make([]int, 0, len(levels))
	previous := 2
	previousOriginal := shallowest
	for _, level := range levels {
		releveled := level - shallowest + 3
		if level < previousOriginal && releveled > previous {
			releveled = previous
		}
		if releveled > previous+1 {
			releveled = previous + 1
		}
		if releveled > 6 {
			releveled = 6
		}
		openingLevels = append(openingLevels, releveled)
		previous = releveled
		previousOriginal = level
	}
	var stack []int
	openingIndex := 0
	var result strings.Builder
	result.Grow(len(content))
	previousEnd := 0
	for _, match := range matches {
		result.WriteString(content[previousEnd:match[0]])
		result.WriteString(content[match[0]:match[4]])
		if content[match[2]:match[3]] == "</" {
			level := int(content[match[4]] - '0')
			if len(stack) > 0 {
				level = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			}
			result.WriteString(strconv.Itoa(level))
		} else {
			level := openingLevels[openingIndex]
			openingIndex++
			stack = append(stack, level)
			result.WriteString(strconv.Itoa(level))
		}
		result.WriteString(content[match[5]:match[1]])
		previousEnd = match[1]
	}
	result.WriteString(content[previousEnd:])
	return result.String()
}

// markdownInstance is the shared goldmark renderer used to convert operator-set
// privacy/config Markdown into HTML. It runs with CommonMark defaults and does
// NOT enable raw-HTML passthrough (WithUnsafe), so operator content cannot
// inject <script> or other active markup.
var (
	markdownOnce     sync.Once
	markdownInstance goldmark.Markdown
)

// markdownEngine lazily builds the shared goldmark instance.
func markdownEngine() goldmark.Markdown {
	markdownOnce.Do(func() {
		markdownInstance = goldmark.New()
	})
	return markdownInstance
}

// renderMarkdown converts trusted operator-configured Markdown to template.HTML.
// Only operator config content (server.privacy.content.*) is passed here — never
// end-user paste content, which must always flow through html/template escaping.
func renderMarkdown(src string) template.HTML {
	if src == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := markdownEngine().Convert([]byte(src), &buf); err != nil {
		// Fall back to escaped plain text on conversion failure.
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(buf.String())
}

var pasteMarkdownPolicy = bluemonday.UGCPolicy()

// renderPasteMarkdown renders user markdown with raw HTML disabled and applies
// the UGC allow-list before marking the result safe for the template.
func renderPasteMarkdown(src string) template.HTML {
	if src == "" {
		return ""
	}
	var buf bytes.Buffer
	if err := markdownEngine().Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(pasteMarkdownPolicy.Sanitize(buf.String()))
}
