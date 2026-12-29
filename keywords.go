package groups

import (
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const keywordMaxAge = 120

type KeywordRule struct {
	Word  string `json:"word"`
	Mode  string `json:"mode"`
	Reply string `json:"reply"`
}

func (r *Rules) validateKeywords() error {
	_, err := r.compileKeywords()
	return err
}

type keywordMatcher struct {
	rules    []KeywordRule
	patterns map[int]*regexp.Regexp
}

func (r *Rules) compileKeywords() (keywordMatcher, error) {
	var empty keywordMatcher
	if len(r.Keywords) > 10 || r.KeywordEnabled && len(r.Keywords) == 0 {
		return empty, errors.New("开启关键词回复时至少需要一条规则，每群最多 10 条")
	}
	m := keywordMatcher{rules: r.Keywords, patterns: make(map[int]*regexp.Regexp)}
	seen := make(map[[2]string]bool)
	for i := range r.Keywords {
		k := &r.Keywords[i]
		k.Word = strings.TrimSpace(k.Word)
		k.Reply = strings.TrimSpace(k.Reply)
		if k.Mode != "exact" && k.Mode != "contains" && k.Mode != "regex" {
			return empty, errors.New("请选择精确、包含或正则匹配")
		}
		limit := 64
		if k.Mode == "regex" {
			limit = 256
		}
		if k.Word == "" || strings.HasPrefix(k.Word, "/") || utf8.RuneCountInString(k.Word) > limit ||
			k.Reply == "" || utf8.RuneCountInString(k.Reply) > 500 {
			return empty, fmt.Errorf("第 %d 条关键词需为 1–%d 字且不能以 / 开头，回复需为 1–500 字", i+1, limit)
		}
		key := [2]string{k.Mode, strings.ToLower(k.Word)}
		if k.Mode == "regex" {
			key[1] = k.Word
			re, err := compilePattern(*k)
			if err != nil {
				return empty, fmt.Errorf("第 %d 条正则规则：%w", i+1, err)
			}
			m.patterns[i] = re
		}
		if seen[key] {
			return empty, errors.New("同一匹配方式下关键词不能重复")
		}
		seen[key] = true
	}
	if !r.KeywordEnabled {
		return empty, nil
	}
	return m, nil
}

// Assertions such as \b can match zero characters even when MatchString("") is false.
func nullable(re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary, syntax.OpStar, syntax.OpQuest:
		return true
	case syntax.OpCapture, syntax.OpPlus, syntax.OpRepeat:
		return re.Op == syntax.OpRepeat && re.Min == 0 || nullable(re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !nullable(sub) {
				return false
			}
		}
		return true
	case syntax.OpAlternate:
		for _, sub := range re.Sub {
			if nullable(sub) {
				return true
			}
		}
	}
	return false
}

var replyVariable = regexp.MustCompile(`\$(?:\$|[0-9]+|\{[0-9]+\})`)

func compilePattern(k KeywordRule) (*regexp.Regexp, error) {
	tree, err := syntax.Parse(k.Word, syntax.Perl)
	if err != nil {
		return nil, fmt.Errorf("表达式无效，%w", err)
	}
	if nullable(tree) {
		return nil, errors.New("表达式可能匹配空文本，请至少匹配一个字符")
	}
	re, err := regexp.Compile(k.Word)
	if err != nil {
		return nil, err
	}
	for _, v := range replyVariable.FindAllString(k.Reply, -1) {
		if v == "$$" {
			continue
		}
		n, err := strconv.Atoi(strings.Trim(v[1:], "{}"))
		if err != nil || n > re.NumSubexp() {
			return nil, fmt.Errorf("捕获组 %s 不存在", v)
		}
	}
	return re, nil
}

// Stop expanding once the reply is full, even for repeated large captures.
func expandReply(template string, groups []string) string {
	out := make([]rune, 0, 500)
	appendText := func(s string) {
		for _, ch := range s {
			if len(out) == cap(out) {
				break
			}
			out = append(out, ch)
		}
	}
	start := 0
	for _, pos := range replyVariable.FindAllStringIndex(template, -1) {
		appendText(template[start:pos[0]])
		v := template[pos[0]:pos[1]]
		if v == "$$" {
			appendText("$")
		} else {
			n, _ := strconv.Atoi(strings.Trim(v[1:], "{}"))
			appendText(groups[n])
		}
		start = pos[1]
	}
	appendText(template[start:])
	return strings.TrimSpace(string(out))
}

func keywordCandidate(m *Message) bool {
	if m == nil || m.ID <= 0 || m.Chat.ID >= 0 || (m.Chat.Type != "group" && m.Chat.Type != "supergroup") ||
		m.From.ID <= 0 || m.From.Bot || m.Sender != nil || m.Date < now()-keywordMaxAge {
		return false
	}
	text := strings.TrimSpace(m.Text)
	return text != "" && !strings.HasPrefix(text, "/")
}

func (m keywordMatcher) match(text string) (int, string) {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasPrefix(text, "/") {
		return -1, ""
	}
	lower := strings.ToLower(text)
	for i, k := range m.rules {
		if k.Mode == "exact" && lower == strings.ToLower(k.Word) {
			return i, k.Reply
		}
	}
	for i, k := range m.rules {
		if k.Mode == "contains" && strings.Contains(lower, strings.ToLower(k.Word)) {
			return i, k.Reply
		}
		if re := m.patterns[i]; re != nil {
			if groups := re.FindStringSubmatch(text); len(groups) > 0 && groups[0] != "" {
				if reply := expandReply(k.Reply, groups); reply != "" {
					return i, reply
				}
			}
		}
	}
	return -1, ""
}

// Captures can contain private chat text. Keep them out of durable job payloads.
func (s *Service) cacheReply(reply string) string {
	key := randomID()
	s.keywordReplies.Store(key, reply)
	time.AfterFunc(keywordMaxAge*time.Second, func() { s.keywordReplies.Delete(key) })
	return key
}
