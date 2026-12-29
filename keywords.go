package groups

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const keywordMaxAge = 120

type KeywordRule struct {
	Word  string `json:"word"`
	Mode  string `json:"mode"`
	Reply string `json:"reply"`
}

func (r *Rules) validateKeywords() error {
	if len(r.Keywords) > 10 || r.KeywordEnabled && len(r.Keywords) == 0 {
		return errors.New("开启关键词回复时至少需要一条规则，每群最多 10 条")
	}
	seen := make(map[[2]string]bool)
	for i := range r.Keywords {
		k := &r.Keywords[i]
		k.Word = strings.TrimSpace(k.Word)
		k.Reply = strings.TrimSpace(k.Reply)
		if k.Mode != "exact" && k.Mode != "contains" {
			return errors.New("请选择精确匹配或包含匹配")
		}
		if k.Word == "" || strings.HasPrefix(k.Word, "/") || utf8.RuneCountInString(k.Word) > 64 ||
			k.Reply == "" || utf8.RuneCountInString(k.Reply) > 500 {
			return errors.New("关键词需为 1–64 字且不能以 / 开头，回复需为 1–500 字")
		}
		key := [2]string{k.Mode, strings.ToLower(k.Word)}
		if seen[key] {
			return errors.New("同一匹配方式下关键词不能重复")
		}
		seen[key] = true
	}
	return nil
}

func keywordCandidate(m *Message) bool {
	if m == nil || m.ID <= 0 || m.Chat.ID >= 0 || (m.Chat.Type != "group" && m.Chat.Type != "supergroup") ||
		m.From.ID <= 0 || m.From.Bot || m.Sender != nil || m.Date < now()-keywordMaxAge {
		return false
	}
	text := strings.TrimSpace(m.Text)
	return text != "" && !strings.HasPrefix(text, "/")
}

func (r Rules) matchKeyword(text string) *KeywordRule {
	if !r.KeywordEnabled {
		return nil
	}
	text = strings.ToLower(strings.TrimSpace(text))
	var first *KeywordRule
	for i := range r.Keywords {
		k := &r.Keywords[i]
		word := strings.ToLower(k.Word)
		if k.Mode == "exact" && text == word {
			return k
		}
		if first == nil && k.Mode == "contains" && strings.Contains(text, word) {
			first = k
		}
	}
	return first
}
