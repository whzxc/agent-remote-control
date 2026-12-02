package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func firstTaskValue(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstTaskText(values ...any) string {
	for _, value := range values {
		if text, ok := value.(string); ok {
			return text
		}
	}
	return ""
}

func nonemptyTaskText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func trackedCodexTitle(thread any) *string {
	spawn := field(field(field(thread, "source"), "subAgent"), "thread_spawn")
	for _, name := range []string{text(thread, "agentNickname"), text(spawn, "agent_nickname"), text(thread, "name")} {
		if name = strings.TrimSpace(name); name != "" {
			return &name
		}
	}
	return nil
}

const rustSpace = `\t-\r \x{85}\p{Z}`

// Why: Go RE2 \s is ASCII-only; rewrite \s/\S to match legacy Rust regex Unicode whitespace semantics.
func trackingRegex(pattern string) *regexp.Regexp {
	var compiled strings.Builder
	inClass := false
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) {
				i++
				if pattern[i] == 's' || pattern[i] == 'S' {
					if !inClass {
						compiled.WriteByte('[')
					}
					if pattern[i] == 'S' {
						compiled.WriteByte('^')
					}
					compiled.WriteString(rustSpace)
					if !inClass {
						compiled.WriteByte(']')
					}
				} else {
					compiled.WriteByte('\\')
					compiled.WriteByte(pattern[i])
				}
				continue
			}
		case '[':
			inClass = true
		case ']':
			inClass = false
		}
		compiled.WriteByte(pattern[i])
	}
	return regexp.MustCompile(compiled.String())
}

var taskPrivateKey = trackingRegex(`(?is)-----BEGIN (?:[A-Z ]+ )?PRIVATE KEY-----.*?(?:-----END (?:[A-Z ]+ )?PRIVATE KEY-----|\z)`)

var taskAuthorization = trackingRegex(`(?i)(?:Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)

var taskTokens = trackingRegex(`(?:sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]+|xox[baprs]-[A-Za-z0-9-]+|AKIA[A-Z0-9]{16}|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`)

var taskSecretAssignment = trackingRegex(`(?i)(?:[A-Z0-9_]*(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|secret|authorization|cookie)[A-Z0-9_]*|token)\s*["']?\s*[:=]\s*(?:"[^"]*"|'[^']*'|[^\s,;}]+)`)

var taskSecretURL = trackingRegex(`(?i)https?://[^\s/@:]+:[^\s/@]+@`)

func taskWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) || unicode.In(r, unicode.Other_Alphabetic, unicode.Pc, unicode.Join_Control, unicode.Nl)
}

func replaceTaskTokens(value string, pattern *regexp.Regexp, endBoundary bool) string {
	var result strings.Builder
	beginning := 0
	for _, position := range pattern.FindAllStringIndex(value, -1) {
		start, end := position[0], position[1]
		previous, _ := utf8.DecodeLastRuneInString(value[:start])
		next, _ := utf8.DecodeRuneInString(value[end:])
		last, _ := utf8.DecodeLastRuneInString(value[start:end])
		if taskWord(previous) || endBoundary && taskWord(last) == taskWord(next) {
			continue
		}
		result.WriteString(value[beginning:start])
		result.WriteString("[REDACTED]")
		beginning = end
	}
	result.WriteString(value[beginning:])
	return result.String()
}

func redactTaskOutput(value string) string {
	value = taskPrivateKey.ReplaceAllString(value, "[REDACTED]")
	value = replaceTaskTokens(value, taskAuthorization, false)
	value = replaceTaskTokens(value, taskTokens, true)
	value = taskSecretAssignment.ReplaceAllString(value, "[REDACTED]")
	return taskSecretURL.ReplaceAllString(value, "[REDACTED]")
}

func taskSecretKey(key string) bool {
	key = strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
	return slices.ContainsFunc([]string{"password", "passwd", "secret", "token", "apikey", "authorization", "cookie", "privatekey", "credential"}, func(part string) bool { return strings.Contains(key, part) })
}

func sanitizeTaskValue(value any) any {
	switch v := value.(type) {
	case object:
		result := object{}
		for key, item := range v {
			if taskSecretKey(key) {
				result[key] = "[REDACTED]"
			} else {
				result[key] = sanitizeTaskValue(item)
			}
		}
		return result
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = sanitizeTaskValue(item)
		}
		return result
	case string:
		return redactTaskOutput(v)
	default:
		return v
	}
}

func cutTaskText(value string, limit int) (string, bool) {
	end := min(len(value), limit)
	for end < len(value) && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end], end < len(value)
}

func boundedTaskText(value string, limit int) string {
	text, _ := cutTaskText(redactTaskOutput(value), limit)
	return text
}

const transcriptBlockNames = `system-reminder|system_reminder|environment_context|environment_details|image_resize_notice|total_tokens|token_budget|instructions|INSTRUCTIONS|app-context|permissions instructions|collaboration_mode|skills_instructions`

var transcriptBlocks = trackingRegex(`(?is)<(?:` + transcriptBlockNames + `)(?:\s[^>]*)?>.*?(?:</(?:` + transcriptBlockNames + `)>|\z)`)

var transcriptTagLine = trackingRegex(`^\s*(?:</?[A-Za-z_][^>]*>\s*)+$`)

func cleanTaskTranscript(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "# AGENTS.md instructions") || strings.HasPrefix(value, "<INSTRUCTIONS>") {
		return ""
	}
	raw := transcriptBlocks.ReplaceAllString(value, "")
	lines := []string{}
	for line := range strings.Lines(raw) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if !transcriptTagLine.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

var taskHeadlineRules = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{trackingRegex(`!?\[([^]\n]+)\]\([^\n)]*(?:\([^\n)]*\)[^\n)]*)*\)`), "$1"},
	{trackingRegex(`!?\[([^]\n]+)\]\[[^]\n]*\]`), "$1"},
	{trackingRegex(`<((?:https?://|mailto:)[^>\s]+)>`), "$1"},
	{trackingRegex(`(?m)^\s{0,3}(?:#{1,6}\s+|>\s*|[-*+]\s+|[0-9]+[.)]\s+)`), ""},
	{trackingRegex(`(?m)\s+#+\s*$`), ""},
	{regexp.MustCompile("\\*\\*|__|~~|`+"), ""},
	{trackingRegex(`\*([^*\s][^*\n]*?)\*`), "$1"},
	{trackingRegex(`(^|[\s(])_([^_\s][^_\n]*?)_($|[\s).,!?:;。！？])`), "${1}${2}${3}"},
	{trackingRegex(`(?m)^\s*[*_]([^\s])`), "$1"},
}

func taskHeadline(kind, value string) string {
	if kind == "text" || kind == "thinking" {
		for _, rule := range taskHeadlineRules {
			value = rule.pattern.ReplaceAllString(value, rule.replacement)
		}
	}
	value = strings.TrimSpace(value)
	line := ""
	if kind == "text" {
		const punctuation = ".!?。！？"
		prefix := strings.TrimRight(value, punctuation)
		start := 0
		for index, r := range prefix {
			width := utf8.RuneLen(r)
			next, _ := utf8.DecodeRuneInString(prefix[index+width:])
			if r == '\n' || strings.ContainsRune(punctuation, r) && (r != '.' || unicode.IsSpace(next)) {
				start = index + width
			}
		}
		line = strings.TrimSpace(value[start:])
	} else {
		for _, part := range slices.Backward(strings.Split(value, "\n")) {
			if strings.TrimSpace(part) != "" {
				line = part
				break
			}
		}
	}
	return boundedTaskText(line, taskSummaryBytes)
}

func summarizeTaskValue(value any) object {
	clean := sanitizeTaskValue(value)
	if text, ok := clean.(string); ok {
		return contextExcerpt(text)
	}
	return contextExcerpt(wire(clean))
}

func contentOfTaskValue(value any) string {
	switch raw := value.(type) {
	case string:
		return raw
	case []any:
		parts := []string{}
		for _, item := range raw {
			if text := contentOfTaskValue(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	case object:
		for _, key := range []string{"text", "thinking", "content", "output", "summary"} {
			if raw[key] != nil {
				return contentOfTaskValue(raw[key])
			}
		}
	}
	return ""
}
