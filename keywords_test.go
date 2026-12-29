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
	if r.matchKeyword("API") != nil {
		t.Fatal("disabled by default")
	}
	r.KeywordEnabled = true
	must(t, r.validateKeywords())
	for text, want := range map[string]string{" 如何用api\n": "exact", "如何用Api？": "first", "如何": "second"} {
		if k := r.matchKeyword(text); k == nil || k.Reply != want {
			t.Errorf("%q matched %v", text, k)
		}
	}
	if r.matchKeyword("问好") != nil {
		t.Fatal("unexpected match")
	}
	for _, bad := range []KeywordRule{
		{"Api", "contains", "duplicate"}, {" ", "exact", "test"}, {"test", "regex", "text"},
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
