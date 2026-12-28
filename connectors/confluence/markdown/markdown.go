package markdown

import (
	"strings"
)

// ToMarkdown converts Confluence ADF JSON to Markdown.
func ToMarkdown(adfJSON string) (string, error) {
	return adfToMarkdown(adfJSON)
}

// normalizeMarkdown collapses blank-line runs and cleans up spacing around
// headings, tables and horizontal rules. Fenced code blocks are passed through
// verbatim: collapsing happens per line in the loop below and only outside a
// fence, never as a whole-document replacement, which would also rewrite code
// content.
func normalizeMarkdown(s string) string {
	lines := strings.Split(s, "\n")
	var result []string
	inFence := false
	fenceLen := 0
	inTable := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if inFence {
			if isFenceClose(trimmed, fenceLen) {
				inFence = false
				fenceLen = 0
				result = append(result, trimmed)
				continue
			}
			result = append(result, line)
			continue
		}

		if n := leadingBackticks(trimmed); n >= 3 {
			if inTable && len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			inTable = false
			inFence = true
			fenceLen = n
			result = append(result, trimmed)
			continue
		}

		if isHorizontalRule(trimmed) {
			if inTable && len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			inTable = false
			if len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			result = append(result, trimmed)
			result = append(result, "")
			continue
		}

		isTableLine := strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|")
		if isTableLine {
			if !inTable && len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			inTable = true
			result = append(result, trimmed)
			continue
		}

		if inTable && trimmed != "" {
			if len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			inTable = false
		}

		if isMarkdownHeading(trimmed) {
			if len(result) > 0 && result[len(result)-1] != "" {
				result = append(result, "")
			}
			result = append(result, trimmed)
			result = append(result, "")
			continue
		}

		if trimmed != "" {
			result = append(result, line)
			continue
		}

		if len(result) > 0 && result[len(result)-1] != "" {
			result = append(result, "")
		}
	}

	return strings.Join(result, "\n")
}

func leadingBackticks(s string) int {
	n := 0
	for n < len(s) && s[n] == '`' {
		n++
	}
	return n
}

func isFenceClose(line string, fenceLen int) bool {
	n := leadingBackticks(line)

	return n >= fenceLen && strings.TrimSpace(line[n:]) == ""
}

func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	return longest
}

func isMarkdownHeading(line string) bool {
	if line == "" || line[0] != '#' {
		return false
	}

	count := 0
	for count < len(line) && line[count] == '#' {
		count++
	}

	if count == 0 || count > 6 {
		return false
	}

	if len(line) == count {
		return false
	}

	return line[count] == ' '
}

func isHorizontalRule(line string) bool {
	return line == "---" || line == "***" || line == "___"
}
