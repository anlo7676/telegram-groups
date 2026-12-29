package groups

import (
	"strings"
	"testing"
)

func TestKeywordMatching(t *testing.T) {
	r := defaults()
	r.Keywords = []KeywordRule{
		{" api ", "contains", "first"},
		{"如何", "contains", "second"},
		{" 如何用API ", "exact", " exact "},
	}
	m, err := r.compileKeywords()
	must(t, err)
	if i, _ := m.match("API"); i >= 0 {
		t.Fatal("disabled by default")
	}
	r.KeywordEnabled = true
	m, err = r.compileKeywords()
	must(t, err)
	for text, want := range map[string]string{" 如何用api\n": "exact", "如何用Api？": "first", "如何": "second"} {
		if _, got := m.match(text); got != want {
			t.Errorf("%q matched %v", text, got)
		}
	}
	if i, _ := m.match("问好"); i >= 0 {
		t.Fatal("unexpected match")
	}
	for _, bad := range []KeywordRule{
		{"Api", "contains", "duplicate"}, {" ", "exact", "test"}, {"test", "invalid", "text"},
		{"/help", "contains", "text"}, {"x", "exact", " "}, {"x", "exact", strings.Repeat("答", 501)},
		{strings.Repeat("词", 65), "exact", "text"},
	} {
		cfg := r
		cfg.Keywords = append(r.Keywords, bad)
		if cfg.validateKeywords() == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, n := range []int{0, 11} {
		r.Keywords = make([]KeywordRule, n)
		if r.validateKeywords() == nil {
			t.Fatal(n)
		}
	}
}

func TestRegexKeywords(t *testing.T) {
	for _, pattern := range []string{"[", "(?=abc)", "(a)\\1", ".*", "^$", "a?", "a|", "(a*)+", "a{0,3}", `\b`, `^\b|hi`, strings.Repeat("字", 257)} {
		r := Rules{Keywords: []KeywordRule{{pattern, "regex", "no"}}}
		if r.validateKeywords() == nil {
			t.Errorf("accepted %q", pattern)
		}
	}
	for _, reply := range []string{"$2", "${2}", "$999999999999999999999999"} {
		r := Rules{Keywords: []KeywordRule{{"(a)", "regex", reply}}}
		if r.validateKeywords() == nil {
			t.Errorf("accepted %q", reply)
		}
	}
	r := Rules{KeywordEnabled: true, Keywords: []KeywordRule{
		{`(?i)^查([a-z]+)-(\d+)$`, "regex", "$1编号${2}，$$ $0"},
		{"查abc-1", "exact", "精确$1"},
		{`^A$`, "regex", "大写"},
		{`^a$`, "regex", "小写"},
		{`^(问)?答$`, "regex", "$1"},
		{"查", "contains", "包含"},
		{`^回(.+)$`, "regex", "$1$1"},
	}}
	m, err := r.compileKeywords()
	must(t, err)
	for text, want := range map[string]string{
		" 查aBC-123 ": "aBC编号123，$ 查aBC-123", "查ABC-1": "精确$1", "查": "包含",
		"A": "大写", "a": "小写", "答": "", "问答": "问", "/查": "", "回$2": "$2$2",
		"回" + strings.Repeat("中", 400): strings.Repeat("中", 500),
	} {
		if _, got := m.match(text); got != want {
			t.Errorf("%q => %q, want %q", text, got, want)
		}
	}
}

func TestKeywordCandidate(t *testing.T) {
	m := Message{ID: 1, From: User{ID: 1}, Chat: Chat{ID: -1, Type: "group"}, Text: "群规", Date: now()}
	if !keywordCandidate(&m) {
		t.Fatal("ordinary text ignored")
	}
	for _, change := range []func(*Message){
		func(m *Message) { m.From.Bot = true },
		func(m *Message) { m.Sender = &Chat{} },
		func(m *Message) { m.Chat.Type = "private" },
		func(m *Message) { m.Chat.Type = "channel" },
		func(m *Message) { m.Text = " /other 群规" },
		func(m *Message) { m.Text = " " },
		func(m *Message) { m.Date -= 121 },
	} {
		copy := m
		change(&copy)
		if keywordCandidate(&copy) {
			t.Errorf("unexpected candidate %v", copy)
		}
	}
}
